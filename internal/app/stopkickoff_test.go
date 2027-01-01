package app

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
	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/schedule"
	"github.com/manuwazhere/eminenza/internal/scheduler"
	"github.com/manuwazhere/eminenza/internal/scoring"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/store/storetest"
	"github.com/manuwazhere/eminenza/internal/tmdb"
)

// oldShow is TMDB for one show over long ago, six seasons of four episodes.
type oldShow struct{}

var oldAir = time.Date(1998, 6, 6, 0, 0, 0, 0, time.UTC)

func (oldShow) Movie(context.Context, int) (tmdb.Movie, error) { return tmdb.Movie{}, tmdb.ErrNotFound }
func (oldShow) Show(_ context.Context, id int) (tmdb.Show, error) {
	sh := tmdb.Show{Details: tmdb.Details{ID: id, Title: "Sex and the City", OriginalTitle: "Sex and the City", OriginalLanguage: "en", Year: 1998},
		EpisodeRuntime: 30, Status: "Ended", NumberOfSeasons: 6}
	for n := 0; n <= 6; n++ {
		sh.Seasons = append(sh.Seasons, tmdb.SeasonSummary{Number: n, EpisodeCount: 4, AirDate: oldAir.AddDate(n, 0, 0)})
	}
	return sh, nil
}
func (oldShow) Season(_ context.Context, _, n int) (tmdb.Season, error) {
	s := tmdb.Season{Number: n}
	for i := 1; i <= 4; i++ {
		s.Episodes = append(s.Episodes, tmdb.Episode{Number: i, AirDate: oldAir.AddDate(n, 0, 7*(i-1)), Runtime: 30})
	}
	return s, nil
}

// heldIndexer holds every search until its context ends, and records them.
type heldIndexer struct {
	mu      sync.Mutex
	queries []indexer.Query
	started chan struct{}
}

func (*heldIndexer) Name() string { return "Prowlarr" }
func (ix *heldIndexer) Search(ctx context.Context, q indexer.Query) ([]indexer.Release, []indexer.Status, error) {
	ix.mu.Lock()
	ix.queries = append(ix.queries, q)
	if len(ix.queries) == 1 {
		close(ix.started)
	}
	ix.mu.Unlock()
	<-ctx.Done()
	return nil, nil, ctx.Err()
}
func (*heldIndexer) Download(context.Context, indexer.Release) (indexer.Payload, error) {
	return indexer.Payload{}, errors.New("not here")
}

// noTorrents is a downloader with nothing in it.
type noTorrents struct{}

func (noTorrents) Add(context.Context, download.AddOptions) error         { return errors.New("not here") }
func (noTorrents) List(context.Context) ([]download.Torrent, error)       { return nil, nil }
func (noTorrents) Files(context.Context, string) ([]download.File, error) { return nil, nil }
func (noTorrents) Get(context.Context, string) (download.Torrent, error) {
	return download.Torrent{}, download.ErrNoTorrent
}
func (noTorrents) Delete(context.Context, string, bool) error { return nil }

// R21e, the steps of a trial by hand: a
// show over, with the seasons 3-6 sent, is followed with «Tutte» (the
// seasons 1 and 2 are added and the search of a request just made starts),
// not followed any more, and its seasons 1 and 2 are deleted while that
// search is on the pack of the season 1. The search stops altogether: no
// search of an item of the seasons deleted, the events of the following and
// of the deletes, their lines in the log, and nothing left to search for
// (the panel then has no summary of the stopped search: web,
// TestADeleteOfASeasonSettlesTheSearchItStopped). Before, the search went
// on with S1E1, and following from the form left no event.
func TestFollowAllThenDeleteTheNewSeasonsDuringTheFirstSearch(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := storetest.Open(t)
	t.Cleanup(func() { st.Close() })
	profile, err := scoring.Load("", 1)
	if err != nil {
		t.Fatal(err)
	}
	logged := &syncWriter{w: &bytes.Buffer{}}
	log := slog.New(slog.NewTextHandler(logged, nil))
	now := time.Now()
	ix := &heldIndexer{started: make(chan struct{})}
	svc := &requests.Service{Store: st, TMDB: oldShow{}, Indexer: ix, Torrents: noTorrents{}, Profile: profile, SavePath: "/downloads",
		Now: func() time.Time { return now }, Log: log}
	pol := schedule.Policy{Delay: 12 * time.Hour, Fast: 6 * time.Hour, FastFor: 72 * time.Hour, DailyFor: 14 * 24 * time.Hour, Retry: 30 * time.Minute}
	sc := &scheduler.Scheduler{Store: st, TMDB: oldShow{}, Items: svc, Episode: pol, Movie: pol, MaxPerTick: 3, MetadataTTL: 24 * time.Hour,
		Now: func() time.Time { return now }, Log: log}
	searcher := &Searcher{Store: st, Scheduler: sc}

	var items []store.Item
	for n := 3; n <= 6; n++ {
		items = append(items, store.Item{Season: n})
	}
	r, _, err := st.AddRequest(ctx, store.Request{Kind: "tv", TMDBID: 105, Title: "Sex and the City", Year: 1998}, items)
	if err != nil {
		t.Fatal(err)
	}
	for n := 3; n <= 6; n++ {
		if err := st.SetItem(ctx, r.ID, n, 0, store.StateSent, ""); err != nil {
			t.Fatal(err)
		}
	}

	// A pack per season, imported; a round of the scheduler reads TMDB and
	// completes the request, as the 72 was.
	for n := 3; n <= 6; n++ {
		g, err := st.AddGrab(ctx, store.Grab{RequestID: r.ID, Season: n, ReleaseID: fmt.Sprint("pack", n), InfoHash: strings.Repeat(fmt.Sprint(n), 40), Title: fmt.Sprintf("Sex.and.the.City.S%02d", n), Method: "magnet"})
		if err != nil {
			t.Fatal(err)
		}
		g.State, g.Progress = store.GrabImported, 1
		if err := st.UpdateGrab(ctx, g); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := sc.Tick(ctx, false); err != nil {
		t.Fatal(err)
	}
	if r, err = st.Request(ctx, r.ID); err != nil || r.CompletedAt.IsZero() {
		t.Fatalf("the request is not completed before the trial: %+v, %v", r, err)
	}
	// «Segui» with the seasons 1 and 2 asked for, and the search of a request just made.
	if _, _, err := svc.Create(ctx, tmdb.KindShow, 105, []int{1, 2}, requests.Follow()); err != nil {
		t.Fatal(err)
	}
	kicked := make(chan error, 1)
	go func() {
		_, err := searcher.Kickoff(ctx, r.ID)
		kicked <- err
	}()
	select {
	case <-ix.started:
	case <-time.After(10 * time.Second):
		t.Fatal("the first search did not start")
	}
	// «Non seguire più», then «Elimina» on the season 1 and on the season 2.
	if _, err := svc.SetFollowed(ctx, r.ID, false); err != nil {
		t.Fatal(err)
	}
	del := &requests.Deleter{Store: st, Torrents: noTorrents{}, SavePath: "/downloads", TVDir: t.TempDir(), Log: log}
	for _, n := range []int{1, 2} {
		plan, err := del.PlanSeason(ctx, r.ID, n, requests.DeleteAll)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := del.Execute(ctx, plan); err != nil {
			t.Fatalf("delete of the season %d: %v", n, err)
		}
	}
	select {
	case err = <-kicked:
	case <-time.After(10 * time.Second):
		t.Fatal("the search of the request just made did not end")
	}
	var se *requests.StoppedError
	if !errors.As(err, &se) || se.Sent != 0 {
		t.Errorf("kickoff: %v, want a search stopped by a delete, nothing sent", err)
	}

	ix.mu.Lock()
	queries := slices.Clone(ix.queries)
	ix.mu.Unlock()
	if len(queries) != 1 || queries[0].Season != 1 || queries[0].Episode != 0 {
		t.Errorf("searches = %+v, want only the pack of the season 1, stopped", queries)
	}

	evs, err := st.Events(ctx, r.ID)
	if err != nil {
		t.Fatal(err)
	}
	var kinds []string
	for _, ev := range evs {
		switch ev.Kind {
		case requests.EventFollowed, requests.EventUnfollowed, requests.EventReopened, requests.EventSeasonDeleted:
			kinds = append(kinds, ev.Kind)
		}
	}
	want := []string{requests.EventFollowed, requests.EventReopened, requests.EventUnfollowed, requests.EventSeasonDeleted, requests.EventSeasonDeleted}
	if !slices.Equal(kinds, want) {
		t.Errorf("events = %q, want %q", kinds, want)
	}
	text := logged.String()
	for _, line := range []string{`msg="request followed" request=1 title="Sex and the City" seen_season=6 was_followed=false`,
		`msg="request unfollowed" request=1 title="Sex and the City" was_followed=true`} {
		if !strings.Contains(text, line) {
			t.Errorf("no %s in the log:\n%s", line, text)
		}
	}

	rows, err := st.Schedules(ctx, r.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range rows {
		if row.State == store.ScheduleActive {
			t.Errorf("a row left to search for: %+v", row)
		}
	}
}

// syncWriter makes a buffer safe for the goroutines that log.
type syncWriter struct {
	mu sync.Mutex
	w  *bytes.Buffer
}

func (s *syncWriter) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.w.Write(p)
}

func (s *syncWriter) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.w.String()
}
