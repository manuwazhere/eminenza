package requests

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/scoring"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/tmdb"
)

// slowIndexer is the fake indexer whose searches wait for their context, as
// a slow Prowlarr would, or for answer to be closed.
type slowIndexer struct {
	*fakeIndexer
	started chan struct{} // gets a value when a search starts
	answer  chan struct{}
}

func (s *slowIndexer) Search(ctx context.Context, q indexer.Query) ([]indexer.Release, []indexer.Status, error) {
	s.started <- struct{}{}
	select {
	case <-ctx.Done():
		return nil, nil, ctx.Err()
	case <-s.answer:
	}
	return s.fakeIndexer.Search(ctx, q)
}

// stopEnv is a movie request, "Lento", whose search waits in a slow indexer,
// with the pace of the searches kept in the database.
type stopEnv struct {
	*monitorEnv
	slow *slowIndexer
	id   int64
}

func newStopEnv(t *testing.T) *stopEnv {
	t.Helper()
	e := newMonitorEnv(t)
	profile, err := scoring.Load("", 1)
	if err != nil {
		t.Fatal(err)
	}
	e.svc.Profile = profile
	e.svc.TMDB = &fakeTMDB{movie: tmdb.Movie{Details: tmdb.Details{ID: 7, Title: "Lento", OriginalTitle: "Lento", OriginalLanguage: "it", Year: 2001}, Runtime: 100}}
	e.svc.Pace = &Pacer{Store: e.st, Pause: time.Millisecond, Hold: time.Hour}
	req, _, err := e.st.AddRequest(context.Background(), store.Request{Kind: "movie", TMDBID: 7, Title: "Lento", Year: 2001}, []store.Item{{}})
	if err != nil {
		t.Fatal(err)
	}
	e.ix.search = func(indexer.Query) []indexer.Release {
		return []indexer.Release{rel("Lento.2001.1080p.BluRay.x264.ITA-GRP", 4*gib, 10)}
	}
	s := &stopEnv{monitorEnv: e, id: req.ID,
		slow: &slowIndexer{fakeIndexer: e.ix, started: make(chan struct{}, 4), answer: make(chan struct{})}}
	e.svc.Indexer = s.slow
	return s
}

// process runs Process in the background and returns where its error goes.
func (e *stopEnv) process() <-chan error {
	done := make(chan error, 1)
	go func() {
		_, err := e.svc.Process(context.Background(), e.id, false)
		done <- err
	}()
	return done
}

func (e *stopEnv) waitSearch(t *testing.T) {
	t.Helper()
	select {
	case <-e.slow.started:
	case <-time.After(5 * time.Second):
		t.Fatal("the search did not start")
	}
}

func (e *stopEnv) ended(t *testing.T, done <-chan error) error {
	t.Helper()
	select {
	case err := <-done:
		return err
	case <-time.After(5 * time.Second):
		close(e.slow.answer) // let it go, so that the test ends
		<-done
		t.Fatal("the search was not stopped: it still waited for the indexers")
		return nil
	}
}

// paceFree checks that no search counts as running in the database: the
// stopped one saved its end.
func (e *stopEnv) paceFree(t *testing.T) {
	t.Helper()
	c, err := e.st.ClaimSearch(context.Background(), time.Now().Add(time.Second), time.Time{}, 0, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if c.Busy {
		t.Errorf("a search still counts as running, until %v", c.Until)
	}
}

// A search stopped while the indexers answer (a delete of its request in
// this process) ends at once with ErrSearchStopped: the end of the search is
// saved in the pace of the searches, and nothing else is: no releases, no
// state or note of the item, no grab, nothing sent.
func TestAStoppedSearchSavesNothingAndFreesThePace(t *testing.T) {
	t.Parallel()
	e := newStopEnv(t)
	done := e.process()
	e.waitSearch(t)
	if n, ended := e.st.RequestSearches().Stop(context.Background(), e.id, 5*time.Second); n != 1 || !ended {
		t.Errorf("Stop = %d, %v; want 1 run, ended", n, ended)
	}
	if err := e.ended(t, done); !errors.Is(err, ErrSearchStopped) {
		t.Errorf("err = %v, want ErrSearchStopped", err)
	}
	e.paceFree(t)
	if f, _ := e.st.Found(context.Background(), e.id, 0, 0); len(f) != 0 {
		t.Errorf("%d releases saved", len(f))
	}
	items, _ := e.st.Items(context.Background(), e.id)
	if len(items) != 1 || items[0].State != store.StateRequested || items[0].Note != "" {
		t.Errorf("item changed: %+v", items)
	}
	if g, _ := e.st.Grabs(context.Background(), e.id); len(g) != 0 {
		t.Errorf("grabs: %+v", g)
	}
	e.untouched(t)
	if n := e.st.RequestSearches().Len(); n != 0 {
		t.Errorf("%d requests still have runs", n)
	}
}

// A delete while a search of the request waits for the indexers (in this
// process: «Elimina» on the web during «Cerca ora» or a search of the
// scheduler) stops the search and deletes the request. Before, the delete
// went through but the search went on until the indexers answered, counted
// as running in the pace all that time, and then failed.
func TestDeleteStopsASearchOfTheRequest(t *testing.T) {
	t.Parallel()
	e := newStopEnv(t)
	done := e.process()
	e.waitSearch(t)
	d := &Deleter{Store: e.st}
	plan, err := d.Plan(context.Background(), e.id, DBOnly)
	if err != nil {
		t.Fatal(err)
	}
	deleted := make(chan error, 1)
	go func() {
		_, err := d.Execute(context.Background(), plan)
		deleted <- err
	}()
	if err := e.ended(t, done); !errors.Is(err, ErrSearchStopped) {
		t.Errorf("search: err = %v, want ErrSearchStopped", err)
	}
	if err := <-deleted; err != nil {
		t.Fatalf("delete: %v", err)
	}
	if _, err := e.st.Request(context.Background(), e.id); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("the request is still there: %v", err)
	}
	e.paceFree(t)
	e.untouched(t)
}

// A send to qBittorrent already started when the delete comes is not cut:
// the delete waits for it under the lock of the request, then finds a grab
// its plan did not list and removes nothing (ErrDeleteChanged); the next
// plan has the torrent, and removes it as any other.
func TestDeleteWaitsForASendInProgress(t *testing.T) {
	t.Parallel()
	e := newStopEnv(t)
	sending, gate := make(chan struct{}), make(chan struct{})
	var opened sync.Once
	open := func() { opened.Do(func() { close(gate) }) }
	t.Cleanup(open) // a failing test still lets the fake qBittorrent answer
	e.qbt.beforeAdd = func() {
		close(sending)
		<-gate
	}
	// The plan the person reads and confirms, before the send.
	d := &Deleter{Store: e.st, Torrents: e.svc.Torrents.(TorrentRemover), SavePath: "/downloads", StopWait: 50 * time.Millisecond}
	plan, err := d.Plan(context.Background(), e.id, DeleteAll)
	if err != nil {
		t.Fatal(err)
	}
	done := e.process()
	e.waitSearch(t)
	close(e.slow.answer)
	<-sending
	deleted := make(chan error, 1)
	go func() {
		_, err := d.Execute(context.Background(), plan)
		deleted <- err
	}()
	select {
	case err := <-deleted:
		t.Fatalf("the delete did not wait for the send: %v", err)
	case <-time.After(200 * time.Millisecond):
	}
	open()
	if err := <-done; err != nil {
		t.Fatalf("the send was cut: %v", err)
	}
	if err := <-deleted; !errors.Is(err, ErrDeleteChanged) {
		t.Fatalf("delete: err = %v, want ErrDeleteChanged", err)
	}
	grabs, _ := e.st.Grabs(context.Background(), e.id)
	if len(grabs) != 1 || len(e.qbt.added) != 1 || len(e.qbt.deletes) != 0 {
		t.Fatalf("grabs %+v, added %v, deletes %v", grabs, e.qbt.added, e.qbt.deletes)
	}
	plan, err = d.Plan(context.Background(), e.id, DeleteAll)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Torrents) != 1 || !plan.Torrents[0].Remove {
		t.Fatalf("the new plan does not remove the torrent: %+v", plan.Torrents)
	}
	if _, err := d.Execute(context.Background(), plan); err != nil {
		t.Fatal(err)
	}
	if len(e.qbt.deletes) != 1 || !strings.HasPrefix(e.qbt.deletes[0], grabs[0].InfoHash) {
		t.Errorf("deletes = %v", e.qbt.deletes)
	}
	if _, err := e.st.Request(context.Background(), e.id); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("the request is still there: %v", err)
	}
	e.paceFree(t)
}

// A search whose request was deleted by another process (request delete on
// the command line while the server searches) cannot be stopped from there:
// when it ends it finds the request gone and ends as a stopped one, with
// nothing saved or sent and the pace free. Before, it was an error
// (store.ErrNotFound): the web showed it as a failed search.
func TestASearchOfARequestDeletedByAnotherProcessEndsAsStopped(t *testing.T) {
	t.Parallel()
	for _, auto := range []bool{false, true} {
		e := newStopEnv(t)
		other, err := store.Open(e.path)
		if err != nil {
			t.Fatal(err)
		}
		done := make(chan error, 1)
		go func() {
			var err error
			if auto {
				_, err = e.svc.ProcessItem(context.Background(), e.id, 0, 0, false)
			} else {
				_, err = e.svc.Process(context.Background(), e.id, false)
			}
			done <- err
		}()
		e.waitSearch(t)
		d := &Deleter{Store: other}
		plan, err := d.Plan(context.Background(), e.id, DBOnly)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := d.Execute(context.Background(), plan); err != nil {
			t.Fatalf("delete from the other process: %v", err)
		}
		other.Close()
		close(e.slow.answer)
		if err := <-done; !errors.Is(err, ErrSearchStopped) {
			t.Errorf("auto=%v: err = %v, want ErrSearchStopped", auto, err)
		}
		e.paceFree(t)
		e.untouched(t)
	}
}

// A run that waits for the lock of its request while a delete holds it (the
// delete removes the torrents, which takes seconds with qBittorrent) finds
// the request gone when it takes the lock: it ends as a stopped one, in each
// of the three entry points. Before, it was store.ErrNotFound: the scheduler
// logged an error, counted a failure and ended its round, the blocked ones
// were marked failed and the web showed a failed search.
func TestARunQueuedBehindADeleteEndsAsStopped(t *testing.T) {
	t.Parallel()
	entries := map[string]func(*monitorEnv) error{
		"Process": func(e *monitorEnv) error {
			_, err := e.svc.Process(context.Background(), e.req.ID, false)
			return err
		},
		"ProcessItem": func(e *monitorEnv) error {
			_, err := e.svc.ProcessItem(context.Background(), e.req.ID, 0, 0, false)
			return err
		},
		"RefreshBlocked": func(e *monitorEnv) error {
			_, err := e.svc.RefreshBlocked(context.Background(), e.req.ID, e.grab.ID)
			return err
		},
	}
	for name, entry := range entries {
		t.Run(name, func(t *testing.T) {
			e := newMonitorEnv(t)
			d := &Deleter{Store: e.st, Torrents: e.svc.Torrents.(TorrentRemover), SavePath: "/downloads"}
			plan, err := d.Plan(context.Background(), e.req.ID, KeepFiles)
			if err != nil {
				t.Fatal(err)
			}
			if len(plan.Torrents) != 1 || !plan.Torrents[0].Remove {
				t.Fatalf("the plan does not remove the torrent: %+v", plan.Torrents)
			}
			locks := e.st.RequestLocks()
			done := make(chan error, 1)
			e.qbt.during = func(op string) {
				if op != "delete" {
					return
				}
				// The delete holds the lock: the run queues behind it.
				go func() { done <- entry(e) }()
				for locks.Waiting(e.req.ID) != 1 {
					time.Sleep(time.Millisecond)
				}
			}
			if _, err := d.Execute(context.Background(), plan); err != nil {
				t.Fatalf("delete: %v", err)
			}
			select {
			case err := <-done:
				if !errors.Is(err, ErrSearchStopped) {
					t.Errorf("err = %v, want ErrSearchStopped", err)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("the run did not end")
			}
			if n := e.st.RequestSearches().Len(); n != 0 {
				t.Errorf("%d requests still have runs", n)
			}
		})
	}
}

// A run that takes the lock of the request after the delete stopped the
// searches and before it took the lock (so the stop did not see it) is
// stopped too, once the delete holds the lock: it does not go on waiting
// for the indexers, counted as running in the pace, until they answer.
func TestARunStartedBetweenTheStopAndTheLockIsStopped(t *testing.T) {
	t.Parallel()
	e := newStopEnv(t)
	var done <-chan error
	d := &Deleter{Store: e.st, afterStop: func() {
		done = e.process()
		e.waitSearch(t) // registered, in its search, the lock let go
	}}
	plan, err := d.Plan(context.Background(), e.id, DBOnly)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.Execute(context.Background(), plan); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if err := e.ended(t, done); !errors.Is(err, ErrSearchStopped) {
		t.Errorf("search: err = %v, want ErrSearchStopped", err)
	}
	if _, err := e.st.Request(context.Background(), e.id); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("the request is still there: %v", err)
	}
	e.paceFree(t)
	e.untouched(t)
}

// showStopEnv turns e into a show, "Serie", whose season 1 has two episodes
// out and one to come (no pack): a search by hand is one search per episode.
// The pause between the episodes passes on a clock of the test.
func (e *stopEnv) showStopEnv(t *testing.T) {
	t.Helper()
	now := time.Now()
	sd := tmdb.Season{Number: 1, Episodes: []tmdb.Episode{
		{Number: 1, AirDate: now.AddDate(0, 0, -14)}, {Number: 2, AirDate: now.AddDate(0, 0, -7)}, {Number: 3, AirDate: now.AddDate(0, 0, 30)}}}
	e.svc.TMDB = &fakeTMDB{show: tmdb.Show{Details: tmdb.Details{ID: 300, Title: "Serie", OriginalTitle: "Serie", OriginalLanguage: "it", Year: 2026},
		EpisodeRuntime: 50, Seasons: []tmdb.SeasonSummary{{Number: 1}}}, seasons: map[int]tmdb.Season{1: sd}}
	req, _, err := e.st.AddRequest(context.Background(), store.Request{Kind: "tv", TMDBID: 300, Title: "Serie", Year: 2026}, []store.Item{{Season: 1}})
	if err != nil {
		t.Fatal(err)
	}
	e.id = req.ID
	e.ix.search = func(q indexer.Query) []indexer.Release {
		return []indexer.Release{rel(fmt.Sprintf("Serie.S01E%02d.1080p.WEB-DL.x264.ITA-GRP", q.Episode), 2*gib, 10)}
	}
	var mu sync.Mutex
	clock := time.Now()
	e.svc.Pace.Now = func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return clock
	}
	e.svc.Pace.Sleep = func(ctx context.Context, d time.Duration) error {
		mu.Lock()
		clock = clock.Add(d)
		mu.Unlock()
		return ctx.Err()
	}
}

// A search of a show stopped after it sent an episode (the next episode
// waits for the indexers): the episode sent stays sent, with its grab, and
// the season gets the state of what was sent ("1 di 3 episodi inviati"),
// written after the stop: those sends have grabs, so a delete whose plan did
// not list them is refused (ErrDeleteChanged). Nothing of the episode that
// was stopped is saved, and the pace is free.
func TestAStoppedSearchOfAShowKeepsWhatItSent(t *testing.T) {
	t.Parallel()
	e := newStopEnv(t)
	e.showStopEnv(t)
	var res Result
	done := make(chan error, 1)
	go func() {
		var err error
		res, err = e.svc.Process(context.Background(), e.id, false)
		done <- err
	}()
	e.waitSearch(t)
	e.slow.answer <- struct{}{} // E01 is found and sent
	e.waitSearch(t)             // E02 waits for the indexers
	if n, ended := e.st.RequestSearches().Stop(context.Background(), e.id, 5*time.Second); n != 1 || !ended {
		t.Errorf("Stop = %d, %v; want 1 run, ended", n, ended)
	}
	if err := e.ended(t, done); !errors.Is(err, ErrSearchStopped) {
		t.Fatalf("err = %v, want ErrSearchStopped", err)
	}
	if len(res.Outcomes) != 1 || len(res.Outcomes[0].Picks) != 1 || res.Outcomes[0].Picks[0].Grab == nil {
		t.Errorf("outcomes = %+v, want the season with the episode sent", res.Outcomes)
	}
	if g, _ := e.st.Grabs(context.Background(), e.id); len(g) != 1 || g[0].Episode != 1 || len(e.qbt.added) != 1 {
		t.Errorf("grabs %+v, added %v", g, e.qbt.added)
	}
	states := map[int]store.Item{}
	items, _ := e.st.Items(context.Background(), e.id)
	for _, it := range items {
		states[it.Episode] = it
	}
	if s := states[0]; s.State != store.StatePartial || s.Note != "1 di 3 episodi inviati" {
		t.Errorf("season: %+v", s)
	}
	if s := states[1]; s.State != store.StateSent {
		t.Errorf("E01: %+v", s)
	}
	if s, ok := states[2]; ok {
		t.Errorf("E02 saved: %+v", s)
	}
	if f, _ := e.st.Found(context.Background(), e.id, 1, 2); len(f) != 0 {
		t.Errorf("%d releases of E02 saved", len(f))
	}
	e.paceFree(t)
}

// A search stopped while it waits for its turn (SEARCH_PAUSE), before it
// claims it: it ends with ErrSearchStopped without reaching the indexers,
// and nothing counts as running in the pace. This is the path that does not
// go through Pacer.Done.
func TestASearchStoppedBeforeItsTurn(t *testing.T) {
	t.Parallel()
	e := newStopEnv(t)
	e.svc.Pace.Pause = time.Hour
	// A search just ended: the next turn is an hour away.
	turn, err := e.svc.Pace.Wait(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.svc.Pace.Done(context.Background(), turn); err != nil {
		t.Fatal(err)
	}
	sleeping := make(chan struct{}, 1)
	e.svc.Pace.Sleep = func(ctx context.Context, _ time.Duration) error {
		sleeping <- struct{}{}
		<-ctx.Done()
		return ctx.Err()
	}
	done := e.process()
	select {
	case <-sleeping:
	case <-time.After(5 * time.Second):
		t.Fatal("the search did not wait for its turn")
	}
	if n, ended := e.st.RequestSearches().Stop(context.Background(), e.id, 5*time.Second); n != 1 || !ended {
		t.Errorf("Stop = %d, %v; want 1 run, ended", n, ended)
	}
	if err := e.ended(t, done); !errors.Is(err, ErrSearchStopped) {
		t.Errorf("err = %v, want ErrSearchStopped", err)
	}
	select {
	case <-e.slow.started:
		t.Error("the indexers were asked")
	default:
	}
	e.paceFree(t)
	if f, _ := e.st.Found(context.Background(), e.id, 0, 0); len(f) != 0 {
		t.Errorf("%d releases saved", len(f))
	}
	e.untouched(t)
}
