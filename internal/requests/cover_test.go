package requests

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/download/downloadtest"
	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/tmdb"
)

// raceEnv is the env of the search tests with the client in memory
// of this package, and a second service on the same database file through a
// second connection, as the command line is next to the server.
type raceEnv struct {
	*env
	q    *fakeClient
	svc2 *Service
	ix2  *fakeIndexer
	log  *syncBuffer
}

type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

func newRaceEnv(t *testing.T) *raceEnv {
	t.Helper()
	e := newEnv(t)
	q := newFakeClient()
	st2, err := store.Open(e.path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st2.Close() })
	r := &raceEnv{env: e, q: q, ix2: &fakeIndexer{search: func(indexer.Query) []indexer.Release { return nil }}, log: &syncBuffer{}}
	logger := slog.New(slog.NewTextHandler(r.log, &slog.HandlerOptions{Level: slog.LevelInfo}))
	e.svc.Torrents, e.svc.Log, e.svc.AddedWait = q, logger, []time.Duration{}
	tm := *e.tmdb
	r.svc2 = &Service{Store: st2, TMDB: &tm, Indexer: r.ix2, Torrents: q, Profile: e.svc.Profile, Now: e.svc.Now, Log: logger, AddedWait: []time.Duration{}}
	return r
}

// gate holds searches until the test lets them go, and tells when each began.
type gate struct {
	in  chan struct{}
	out chan struct{}
}

func newGate() *gate { return &gate{in: make(chan struct{}, 4), out: make(chan struct{})} }

func (g *gate) search(rels ...indexer.Release) func(indexer.Query) []indexer.Release {
	return func(indexer.Query) []indexer.Release {
		g.in <- struct{}{}
		<-g.out
		return rels
	}
}

func (g *gate) started(t *testing.T) {
	t.Helper()
	select {
	case <-g.in:
	case <-time.After(5 * time.Second):
		t.Fatal("the search did not start")
	}
}

// hasTorrent puts a torrent of our category in the fake qBittorrent.
func (r *raceEnv) hasTorrent(name string) string {
	h, err := indexer.TorrentInfoHash(torrentOf(name))
	if err != nil {
		panic(err)
	}
	r.q.Lock()
	defer r.q.Unlock()
	r.q.Entries = append(r.q.Entries, downloadtest.Ours(download.Torrent{Hash: h, Name: name, State: download.StateActive, Progress: 0.1, Size: 1 << 30}))
	return h
}

func (r *raceEnv) added() []string {
	r.q.Lock()
	defer r.q.Unlock()
	return append([]string(nil), r.q.added...)
}

// waitGrabs waits until the request has n grabs.
func (r *raceEnv) waitGrabs(t *testing.T, id int64, n int) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		if gs, _ := r.st.Grabs(context.Background(), id); len(gs) >= n {
			return
		}
	}
	t.Fatalf("request %d never got %d grabs", id, n)
}

func (r *raceEnv) schedule(t *testing.T, id int64, rows ...[2]int) {
	t.Helper()
	for _, row := range rows {
		err := r.st.SaveSchedule(context.Background(), store.Schedule{RequestID: id, Season: row[0], Episode: row[1], AnchorAt: today, NextAt: today})
		if err != nil {
			t.Fatal(err)
		}
	}
}

func (r *raceEnv) scheduled(t *testing.T, id int64) [][2]int {
	t.Helper()
	rows, err := r.st.Schedules(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	var out [][2]int
	for _, s := range rows {
		out = append(out, [2]int{s.Season, s.Episode})
	}
	return out
}

func (r *raceEnv) kinds(t *testing.T, id int64) string {
	t.Helper()
	ev, _ := r.st.Events(context.Background(), id)
	var k []string
	for _, e := range ev {
		k = append(k, e.Kind)
	}
	return strings.Join(k, ",")
}

// An adoption that arrives while a search is running wins: the search finds
// the item covered when it is about to send, sends nothing, writes an event
// and leaves the state of the item as the adoption made it.
func TestAdoptDuringSlowSearch(t *testing.T) {
	t.Parallel()
	r := newRaceEnv(t)
	ctx := context.Background()
	m := r.movieRequest(t)
	r.schedule(t, m.ID, [2]int{0, 0})
	hash := r.hasTorrent("Il.Nome.Della.Rosa.1986.1080p.BluRay.x264.ITA-MANO")
	g := newGate()
	r.ix.search = g.search(rel(goodMovie, gibs(8), 9))

	type out struct {
		res ItemResult
		err error
	}
	searched := make(chan out, 1)
	go func() {
		res, err := r.svc.ProcessItem(ctx, m.ID, 0, 0, false)
		searched <- out{res, err}
	}()
	g.started(t)

	adopted := make(chan error, 1)
	go func() {
		plan, err := r.svc2.PlanAdopt(ctx, AdoptRequest{RequestID: m.ID, Hash: hash})
		if err == nil {
			_, err = r.svc2.Adopt(ctx, plan)
		}
		adopted <- err
	}()
	r.waitGrabs(t, m.ID, 1) // the adoption is recorded while the search still waits
	close(g.out)

	if err := <-adopted; err != nil {
		t.Fatalf("Adopt: %v", err)
	}
	s := <-searched
	if !errors.Is(s.err, ErrItemCovered) || !errors.Is(s.err, ErrAlreadySent) || s.res.Status == ItemSent {
		t.Errorf("search: %+v, %v; want ErrItemCovered", s.res, s.err)
	}
	gs, _ := r.st.Grabs(ctx, m.ID)
	if len(gs) != 1 || gs[0].Method != MethodAdopted || gs[0].InfoHash != hash {
		t.Errorf("grabs = %+v, want the adopted one only", gs)
	}
	if len(r.added()) != 0 {
		t.Errorf("added to qBittorrent: %v", r.added())
	}
	if got := r.kinds(t, m.ID); got != "adopted,search_discarded" {
		t.Errorf("events = %s", got)
	}
	if it := r.item(t, m.ID, 0, 0); it.State != store.StateSent || it.Note != "torrent adottato a mano" {
		t.Errorf("item = %+v, the search must not rewrite it", it)
	}
	if rows := r.scheduled(t, m.ID); len(rows) != 0 {
		t.Errorf("schedule = %v, want none", rows)
	}
	if !strings.Contains(r.log.String(), "level=INFO msg=\"search discarded: the item is already covered by a download\"") {
		t.Errorf("log lacks the INFO line:\n%s", r.log.String())
	}
}

// The same for an episode and for a season pack, with the other rows of the
// request left in the schedule.
func TestAdoptDuringSlowSearchEpisodeAndPack(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name     string
		episode  int // searched; 0 = the pack
		torrent  string
		target   AdoptTarget
		release  indexer.Release
		wantLeft [][2]int
	}{
		{"episode", 2, "Serie.Finta.S01E02.1080p.WEB-DL.ITA-MANO", AdoptTarget{Season: 1, Episodes: []int{2}}, goodEpisode(2), [][2]int{{1, 1}, {1, 3}, {2, 0}, {2, 1}}},
		{"pack", 0, "Serie.Finta.S01.1080p.WEB-DL.ITA-MANO", AdoptTarget{Season: 1}, pack("ITA.1080p.WEB-DL.x264-GRP", gibs(6)), [][2]int{{2, 0}, {2, 1}}},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := newRaceEnv(t)
			ctx := context.Background()
			r.tmdb.seasons[1] = season(1, 3, "2025-05-01")
			r.tmdb.seasons[2] = season(2, 3, "2025-05-01")
			s := r.showRequest(t, 1, 2)
			r.svc2.TMDB.(*fakeTMDB).seasons = r.tmdb.seasons
			r.schedule(t, s.ID, [2]int{1, 0}, [2]int{1, 1}, [2]int{1, 2}, [2]int{1, 3}, [2]int{2, 0}, [2]int{2, 1})
			hash := r.hasTorrent(c.torrent)
			g := newGate()
			r.ix.search = g.search(c.release)

			searched := make(chan error, 1)
			go func() {
				_, err := r.svc.ProcessItem(ctx, s.ID, 1, c.episode, false)
				searched <- err
			}()
			g.started(t)
			tg := c.target
			adopted := make(chan error, 1)
			go func() {
				plan, err := r.svc2.PlanAdopt(ctx, AdoptRequest{RequestID: s.ID, Hash: hash, Target: &tg})
				if err == nil {
					_, err = r.svc2.Adopt(ctx, plan)
				}
				adopted <- err
			}()
			r.waitGrabs(t, s.ID, 1)
			close(g.out)

			if err := <-adopted; err != nil {
				t.Fatalf("Adopt: %v", err)
			}
			if err := <-searched; !errors.Is(err, ErrItemCovered) {
				t.Errorf("search: err = %v, want ErrItemCovered", err)
			}
			if gs, _ := r.st.Grabs(ctx, s.ID); len(gs) != 1 || gs[0].Method != MethodAdopted {
				t.Errorf("grabs = %+v", gs)
			}
			if len(r.added()) != 0 {
				t.Errorf("added to qBittorrent: %v", r.added())
			}
			if got := r.kinds(t, s.ID); got != "adopted,search_discarded" {
				t.Errorf("events = %s", got)
			}
			if rows := r.scheduled(t, s.ID); len(rows) != len(c.wantLeft) {
				t.Errorf("schedule = %v, want %v", rows, c.wantLeft)
			} else {
				for i := range rows {
					if rows[i] != c.wantLeft[i] {
						t.Errorf("schedule = %v, want %v", rows, c.wantLeft)
						break
					}
				}
			}
			if c.episode > 0 {
				// The episode stays sent and the season keeps the state the adoption gave it.
				if it := r.item(t, s.ID, 1, 2); it.State != store.StateSent {
					t.Errorf("episode = %+v", it)
				}
				if it := r.item(t, s.ID, 1, 0); it.State != store.StatePartial || it.Note != "1 di 3 episodi inviati" {
					t.Errorf("season = %+v", it)
				}
			} else if it := r.item(t, s.ID, 1, 0); it.State != store.StateSent {
				t.Errorf("season = %+v", it)
			}
		})
	}
}

// An episode adopted while «Cerca ora» searches for it is covered, and the
// search goes on with the next episodes of the season. Before, the whole
// action stopped there and the other episodes were not searched.
func TestAnEpisodeCoveredMeanwhileDoesNotStopTheSeason(t *testing.T) {
	t.Parallel()
	r := newRaceEnv(t)
	ctx := context.Background()
	r.tmdb.seasons[1] = season(1, 3, "2025-05-01")
	s := r.showRequest(t, 1)
	r.svc2.TMDB.(*fakeTMDB).seasons = r.tmdb.seasons
	hash := r.hasTorrent("Serie.Finta.S01E01.1080p.WEB-DL.ITA-MANO")
	g := newGate()
	gated := g.search(goodEpisode(1))
	r.ix.search = func(q indexer.Query) []indexer.Release {
		switch q.Episode {
		case 0:
			return nil // no pack
		case 1:
			return gated(q)
		}
		return []indexer.Release{goodEpisode(q.Episode)}
	}
	searched := make(chan error, 1)
	go func() {
		_, err := r.svc.Process(ctx, s.ID, false)
		searched <- err
	}()
	g.started(t)
	adopted := make(chan error, 1)
	go func() {
		plan, err := r.svc2.PlanAdopt(ctx, AdoptRequest{RequestID: s.ID, Hash: hash, Target: &AdoptTarget{Season: 1, Episodes: []int{1}}})
		if err == nil {
			_, err = r.svc2.Adopt(ctx, plan)
		}
		adopted <- err
	}()
	r.waitGrabs(t, s.ID, 1)
	close(g.out)
	if err := <-adopted; err != nil {
		t.Fatalf("Adopt: %v", err)
	}
	if err := <-searched; err != nil {
		t.Errorf("Process: %v", err)
	}
	var got []string
	gs, _ := r.st.Grabs(ctx, s.ID)
	for _, g := range gs {
		got = append(got, fmt.Sprintf("E%02d %s", g.Episode, g.Method))
	}
	if want := []string{"E01 adopted", "E02 torrent", "E03 torrent"}; !slices.Equal(got, want) {
		t.Errorf("grabs = %v, want %v", got, want)
	}
	if it := r.item(t, s.ID, 1, 0); it.State != store.StateSent {
		t.Errorf("season = %s %q, want sent", it.State, it.Note)
	}
}

// coverLastEpisode searches a season of three episodes by hand, with the
// third search held until the torrent is adopted for target from the second
// service: what was covered last is the run's last episode. found lists the
// episodes the indexer has a release for; no pack is found.
func coverLastEpisode(t *testing.T, torrent string, target AdoptTarget, found ...int) (*raceEnv, int64, error) {
	t.Helper()
	r := newRaceEnv(t)
	ctx := context.Background()
	r.tmdb.seasons[1] = season(1, 3, "2025-05-01")
	s := r.showRequest(t, 1)
	r.svc2.TMDB.(*fakeTMDB).seasons = r.tmdb.seasons
	hash := r.hasTorrent(torrent)
	g := newGate()
	gated := g.search(goodEpisode(3))
	r.ix.search = func(q indexer.Query) []indexer.Release {
		switch {
		case q.Episode == 3:
			return gated(q)
		case slices.Contains(found, q.Episode):
			return []indexer.Release{goodEpisode(q.Episode)}
		}
		return nil
	}
	searched := make(chan error, 1)
	go func() {
		_, err := r.svc.Process(ctx, s.ID, false)
		searched <- err
	}()
	g.started(t)
	plan, err := r.svc2.PlanAdopt(ctx, AdoptRequest{RequestID: s.ID, Hash: hash, Target: &target})
	if err == nil {
		_, err = r.svc2.Adopt(ctx, plan)
	}
	if err != nil {
		t.Fatalf("Adopt: %v", err)
	}
	close(g.out)
	return r, s.ID, <-searched
}

// The last episode of the season adopted while it is searched: the season
// counts it. Before, the state written after the loop did not see it and
// said «2 di 3 episodi inviati».
func TestAnEpisodeCoveredLastCountsForTheSeason(t *testing.T) {
	t.Parallel()
	r, id, err := coverLastEpisode(t, "Serie.Finta.S01E03.1080p.WEB-DL.ITA-MANO", AdoptTarget{Season: 1, Episodes: []int{3}}, 1, 2)
	if err != nil {
		t.Errorf("Process: %v", err)
	}
	if it := r.item(t, id, 1, 0); it.State != store.StateSent {
		t.Errorf("season = %s %q, want sent", it.State, it.Note)
	}
}

// The pack adopted while the last episode is searched: the season stays as
// the adoption wrote it, sent, and is not searched again. Before, the run
// wrote it not found over the adoption and every later search ended in
// ErrItemCovered.
func TestAPackAdoptedDuringTheLastEpisodeKeepsTheSeasonSent(t *testing.T) {
	t.Parallel()
	r, id, err := coverLastEpisode(t, "Serie.Finta.S01.1080p.WEB-DL.ITA-MANO", AdoptTarget{Season: 1})
	if !errors.Is(err, ErrItemCovered) {
		t.Errorf("Process: %v, want ErrItemCovered", err)
	}
	if it := r.item(t, id, 1, 0); it.State != store.StateSent {
		t.Fatalf("season = %s %q, want sent", it.State, it.Note)
	}
	searches := 0
	r.ix.search = func(indexer.Query) []indexer.Release { searches++; return nil }
	if _, err := r.svc.Process(context.Background(), id, false); err != nil || searches != 0 {
		t.Errorf("Process again: %d searches, %v; want none", searches, err)
	}
}

// Two searches for the same item, from two connections to the database, both
// choose a release; only one is sent.
func TestConcurrentSearchesSendOnce(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name string
		run  func(t *testing.T, r *raceEnv) (int64, func(s *Service) error)
		a, b indexer.Release
	}{
		{"movie", func(t *testing.T, r *raceEnv) (int64, func(*Service) error) {
			m := r.movieRequest(t)
			return m.ID, func(s *Service) error { _, err := s.ProcessItem(context.Background(), m.ID, 0, 0, false); return err }
		}, rel(goodMovie, gibs(8), 9), rel("Il.Nome.Della.Rosa.1986.ITA.1080p.BluRay.x265-ALTRO", gibs(5), 5)},
		{"episode", func(t *testing.T, r *raceEnv) (int64, func(*Service) error) {
			r.tmdb.seasons[1] = season(1, 3, "2025-05-01")
			s := r.showRequest(t, 1)
			r.svc2.TMDB.(*fakeTMDB).seasons = r.tmdb.seasons
			return s.ID, func(sv *Service) error { _, err := sv.ProcessItem(context.Background(), s.ID, 1, 2, false); return err }
		}, goodEpisode(2), ep(2, "ITA.1080p.WEB-DL.x265-ALTRO", gibs(2))},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := newRaceEnv(t)
			id, process := c.run(t, r)
			g := newGate()
			r.ix.search, r.ix2.search = g.search(c.a), g.search(c.b)

			errs := make(chan error, 2)
			go func() { errs <- process(r.svc) }()
			go func() { errs <- process(r.svc2) }()
			g.started(t)
			g.started(t)
			close(g.out)

			var sent, covered int
			for i := 0; i < 2; i++ {
				switch err := <-errs; {
				case err == nil:
					sent++
				case errors.Is(err, ErrItemCovered):
					covered++
				default:
					t.Errorf("unexpected error: %v", err)
				}
			}
			if sent != 1 || covered != 1 {
				t.Errorf("sent %d, covered %d; want one of each", sent, covered)
			}
			if gs, _ := r.st.Grabs(context.Background(), id); len(gs) != 1 {
				t.Errorf("grabs = %+v, want one", gs)
			}
			if got := r.added(); len(got) != 1 {
				t.Errorf("added to qBittorrent: %v, want one", got)
			}
			if got := r.kinds(t, id); got != "search_discarded" {
				t.Errorf("events = %s, want one search_discarded", got)
			}
		})
	}
}

// A refused send takes its grab back: the item is free for the next search,
// and nothing stays that would cover it.
func TestRefusedSendFreesTheItem(t *testing.T) {
	t.Parallel()
	r := newRaceEnv(t)
	m := r.movieRequest(t)
	r.ix.search = func(indexer.Query) []indexer.Release { return []indexer.Release{rel(goodMovie, gibs(8), 9)} }
	r.q.Lock()
	r.q.AddErr = download.ErrRejected
	r.q.Unlock()
	res, err := r.svc.ProcessItem(context.Background(), m.ID, 0, 0, false)
	if err != nil || res.Status != ItemChosen || res.Err == nil {
		t.Fatalf("result = %+v, %v; want chosen, refused", res, err)
	}
	if gs, _ := r.st.Grabs(context.Background(), m.ID); len(gs) != 0 {
		t.Errorf("grabs = %+v, the refused send left a grab", gs)
	}
	r.q.Lock()
	r.q.AddErr = nil
	r.q.Unlock()
	if res, err := r.svc.ProcessItem(context.Background(), m.ID, 0, 0, false); err != nil || res.Status != ItemSent {
		t.Errorf("second try = %+v, %v", res, err)
	}
}

// A search that finds the same release already recorded (an earlier run that
// did not finish) is not a cover.
func TestSameReleaseIsNotACover(t *testing.T) {
	t.Parallel()
	r := newRaceEnv(t)
	ctx := context.Background()
	m := r.movieRequest(t)
	rl := rel(goodMovie, gibs(8), 9)
	r.st.AddGrab(ctx, store.Grab{RequestID: m.ID, ReleaseID: rl.ID(), InfoHash: rl.InfoHash, Title: rl.Title, Method: "torrent"})
	r.ix.search = func(indexer.Query) []indexer.Release { return []indexer.Release{rl} }
	res, err := r.svc.ProcessItem(ctx, m.ID, 0, 0, false)
	if err != nil || res.Status != ItemSent {
		t.Fatalf("result = %+v, %v", res, err)
	}
	if gs, _ := r.st.Grabs(ctx, m.ID); len(gs) != 1 {
		t.Errorf("grabs = %+v", gs)
	}
	if len(r.added()) != 1 {
		t.Errorf("added = %v, the torrent of the unfinished run must be sent", r.added())
	}
}

// Adopting an item that is in the schedule takes its rows out, in the same
// transaction: movie, episodes (and the pack of their season), season pack.
func TestAdoptRemovesScheduleRows(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name  string
		req   func(e *adoptEnv) store.Request
		name2 string
		tg    *AdoptTarget
		rows  [][2]int
		left  [][2]int
	}{
		{"movie", func(e *adoptEnv) store.Request { return e.movie }, movieName, nil, [][2]int{{0, 0}}, nil},
		{"episodes", func(e *adoptEnv) store.Request { return e.show }, "Serie.Finta.S01E02E03.1080p.ITA", nil,
			[][2]int{{1, 0}, {1, 1}, {1, 2}, {1, 3}, {2, 0}}, [][2]int{{1, 1}, {2, 0}}},
		{"pack", func(e *adoptEnv) store.Request { return e.show }, showPack, nil,
			[][2]int{{1, 0}, {1, 1}, {1, 2}, {2, 0}, {2, 1}}, [][2]int{{2, 0}, {2, 1}}},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newAdoptEnv(t)
			req := c.req(e)
			for _, row := range c.rows {
				err := e.st.SaveSchedule(context.Background(), store.Schedule{RequestID: req.ID, Season: row[0], Episode: row[1], AnchorAt: today, NextAt: today})
				if err != nil {
					t.Fatal(err)
				}
			}
			e.mustAdopt(t, AdoptRequest{RequestID: req.ID, Hash: e.ours(c.name2, 0.1), Target: c.tg})
			rows, _ := e.st.Schedules(context.Background(), req.ID)
			var got [][2]int
			for _, s := range rows {
				got = append(got, [2]int{s.Season, s.Episode})
			}
			if len(got) != len(c.left) {
				t.Fatalf("schedule = %v, want %v", got, c.left)
			}
			for i := range got {
				if got[i] != c.left[i] {
					t.Errorf("schedule = %v, want %v", got, c.left)
				}
			}
		})
	}
}

// If a search sent a release between the plan and the confirmation, the
// adoption is refused before it sends anything.
func TestAdoptLosesToASendThatCameFirst(t *testing.T) {
	t.Parallel()
	r := newRaceEnv(t)
	ctx := context.Background()
	m := r.movieRequest(t)
	pl := indexer.Payload{Torrent: torrentOf(movieName)}
	plan, err := r.svc2.PlanAdopt(ctx, AdoptRequest{RequestID: m.ID, Payload: &pl})
	if err != nil {
		t.Fatal(err)
	}
	r.ix.search = func(indexer.Query) []indexer.Release { return []indexer.Release{rel(goodMovie, gibs(8), 9)} }
	if res, err := r.svc.ProcessItem(ctx, m.ID, 0, 0, false); err != nil || res.Status != ItemSent {
		t.Fatalf("search: %+v, %v", res, err)
	}
	if _, err := r.svc2.Adopt(ctx, plan); !errors.Is(err, ErrAdoptCovered) {
		t.Fatalf("Adopt: err = %v, want ErrAdoptCovered", err)
	}
	gs, _ := r.st.Grabs(ctx, m.ID)
	if len(gs) != 1 || gs[0].Method == MethodAdopted {
		t.Errorf("grabs = %+v, want the search's only", gs)
	}
	h, _ := pl.InfoHash()
	if got := r.added(); len(got) != 1 || got[0] == h {
		t.Errorf("added = %v, only the search's torrent", got)
	}
}

// A process that dies between recording the grab and sending the torrent
// leaves a reserved grab. The monitor settles it once it is old enough: no
// torrent in qBittorrent, the reservation is cancelled and the item is free;
// the torrent there, the send is completed (grab downloading, items sent).
func TestSettleReservedGrab(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	later := func(r *raceEnv, d time.Duration) { r.svc.Now = func() time.Time { return time.Now().Add(d) } }

	t.Run("died before the send", func(t *testing.T) {
		r := newRaceEnv(t)
		m := r.movieRequest(t)
		r.schedule(t, m.ID, [2]int{0, 0})
		rl := rel(goodMovie, gibs(8), 9)
		g, err := r.svc.reserveGrab(ctx, store.Grab{RequestID: m.ID, ReleaseID: rl.ID(), InfoHash: rl.InfoHash, Title: rl.Title, Method: "torrent"}, AdoptTarget{})
		if err != nil || g.State != store.GrabReserved {
			t.Fatalf("reserve: %+v, %v", g, err)
		}
		// While it is fresh it covers the item and the monitor leaves it alone.
		r.ix.search = func(indexer.Query) []indexer.Release {
			return []indexer.Release{rel("Il.Nome.Della.Rosa.1986.ITA.1080p.BluRay.x265-ALTRO", gibs(5), 5)}
		}
		if _, err := r.svc.ProcessItem(ctx, m.ID, 0, 0, false); !errors.Is(err, ErrItemCovered) {
			t.Errorf("search while reserved: err = %v, want ErrItemCovered", err)
		}
		later(r, 5*time.Minute)
		if _, err := r.svc.Check(ctx, false); err != nil {
			t.Fatal(err)
		}
		if gs, _ := r.st.Grabs(ctx, m.ID); len(gs) != 1 || gs[0].State != store.GrabReserved {
			t.Fatalf("grabs after 5 minutes = %+v, want the reservation kept", gs)
		}

		later(r, 11*time.Minute)
		if _, err := r.svc.Check(ctx, true); err != nil { // a dry run changes nothing
			t.Fatal(err)
		}
		if gs, _ := r.st.Grabs(ctx, m.ID); len(gs) != 1 {
			t.Fatalf("grabs after a dry run = %+v", gs)
		}
		if _, err := r.svc.Check(ctx, false); err != nil {
			t.Fatal(err)
		}
		if gs, _ := r.st.Grabs(ctx, m.ID); len(gs) != 0 {
			t.Errorf("grabs = %+v, want the reservation cancelled", gs)
		}
		if it := r.item(t, m.ID, 0, 0); it.State == store.StateSent {
			t.Errorf("item = %+v, must not be sent", it)
		}
		if got := r.kinds(t, m.ID); !strings.Contains(got, "send_interrupted") {
			t.Errorf("events = %s", got)
		}
		// The item is free: the next search sends.
		if res, err := r.svc.ProcessItem(ctx, m.ID, 0, 0, false); err != nil || res.Status != ItemSent {
			t.Errorf("search after: %+v, %v", res, err)
		}
	})

	for _, c := range []struct {
		name    string
		episode int
		release indexer.Release
	}{
		{"movie", 0, rel(goodMovie, gibs(8), 9)},
		{"episode", 2, goodEpisode(2)},
	} {
		t.Run("died after the send: "+c.name, func(t *testing.T) {
			r := newRaceEnv(t)
			var req store.Request
			season, episode := 0, 0
			if c.name == "movie" {
				req = r.movieRequest(t)
			} else {
				r.tmdb.seasons[1] = season1()
				req = r.showRequest(t, 1)
				season, episode = 1, c.episode
			}
			r.schedule(t, req.ID, [2]int{season, episode})
			tg := AdoptTarget{Season: season}
			if episode > 0 {
				tg.Episodes = []int{episode}
			}
			g, err := r.svc.reserveGrab(ctx, store.Grab{RequestID: req.ID, Season: season, Episode: episode, ReleaseID: c.release.ID(),
				InfoHash: c.release.InfoHash, Title: c.release.Title, Method: "torrent"}, tg)
			if err != nil {
				t.Fatal(err)
			}
			r.hasTorrent(c.release.Title)
			later(r, 11*time.Minute)
			if _, err := r.svc.Check(ctx, false); err != nil {
				t.Fatal(err)
			}
			gs, _ := r.st.Grabs(ctx, req.ID)
			if len(gs) != 1 || gs[0].ID != g.ID || gs[0].State != store.GrabDownloading {
				t.Fatalf("grabs = %+v, want the grab downloading", gs)
			}
			if it := r.item(t, req.ID, season, episode); it.State != store.StateSent {
				t.Errorf("item = %+v, want sent", it)
			}
			if rows := r.scheduled(t, req.ID); len(rows) != 0 {
				t.Errorf("schedule = %v, want none", rows)
			}
			if _, err := r.svc.ProcessItem(ctx, req.ID, season, episode, false); !errors.Is(err, ErrAlreadySent) {
				t.Errorf("search after: err = %v, want ErrAlreadySent", err)
			}
			if len(r.added()) != 0 {
				t.Errorf("added = %v, nothing is sent again", r.added())
			}
		})
	}
}

func season1() tmdb.Season { return season(1, 3, "2025-05-01") }
