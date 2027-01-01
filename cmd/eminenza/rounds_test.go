package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/download/downloadtest"
	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/library"
	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/schedule"
	"github.com/manuwazhere/eminenza/internal/scheduler"
	"github.com/manuwazhere/eminenza/internal/scoring"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/tmdb"
	"github.com/manuwazhere/eminenza/internal/view"
)

var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

// fakeDownloads and fakeSearches count their rounds.
type fakeDownloads struct {
	looks atomic.Int32
	look  func(n int32) error
	woken chan struct{}
}

func (f *fakeDownloads) Check(context.Context, bool) (requests.CheckReport, error) {
	return requests.CheckReport{}, f.look(f.looks.Add(1))
}
func (f *fakeDownloads) Woken() <-chan struct{} { return f.woken }

type fakeSearches struct {
	rounds, specials atomic.Int32
	round            func(ctx context.Context)
}

func (f *fakeSearches) ReadMissingSpecials(context.Context) error { f.specials.Add(1); return nil }
func (f *fakeSearches) Tick(ctx context.Context, _ bool) (scheduler.Report, error) {
	f.rounds.Add(1)
	if f.round != nil {
		f.round(ctx)
	}
	return scheduler.Report{}, ctx.Err()
}

func until(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(10 * time.Second); !ok(); time.Sleep(2 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("not in 10 s: %s", what)
		}
	}
}

// started runs serveRounds and returns the function that stops it and waits.
func started(t *testing.T, svc downloads, sc searches, interval, active time.Duration, daily func(context.Context)) (stop func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		serveRounds(ctx, svc, sc, interval, active, quiet, &view.Rounds{}, daily)
	}()
	stop = sync.OnceFunc(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			t.Error("the rounds did not end")
		}
	})
	t.Cleanup(stop)
	return stop
}

// No search before the first look at the downloads that goes well.
func TestTheSearchesWaitForTheFirstLook(t *testing.T) {
	t.Parallel()
	var sc fakeSearches
	early := atomic.Bool{}
	svc := &fakeDownloads{woken: make(chan struct{})}
	svc.look = func(n int32) error {
		if sc.rounds.Load() > 0 && n <= 3 {
			early.Store(true)
		}
		if n < 3 {
			return errors.New("the downloader does not answer")
		}
		return nil
	}
	started(t, svc, &sc, 5*time.Millisecond, 0, nil)
	until(t, "a round of the searches", func() bool { return sc.rounds.Load() > 1 })
	if early.Load() {
		t.Error("a search before a look that went well")
	}
	if sc.specials.Load() != 1 {
		t.Errorf("specials read %d times, want once a start", sc.specials.Load())
	}
}

// The downloads are looked at while a round of the searches does not end, and
// the pace of the searches is their own, however often the monitor looks.
func TestAMuteSearchDoesNotStopTheMonitor(t *testing.T) {
	t.Parallel()
	svc := &fakeDownloads{woken: make(chan struct{}, 1), look: func(int32) error { return nil }}
	sc := &fakeSearches{round: func(ctx context.Context) { <-ctx.Done() }}
	stop := started(t, svc, sc, 5*time.Millisecond, 0, nil)
	until(t, "a search that never ends", func() bool { return sc.rounds.Load() > 0 })
	from := svc.looks.Load()
	until(t, "20 looks during it", func() bool { return svc.looks.Load() > from+20 })
	stop()
	if sc.rounds.Load() != 1 {
		t.Errorf("%d rounds of the searches", sc.rounds.Load())
	}

	slow := &fakeSearches{}
	wake := &fakeDownloads{woken: make(chan struct{}, 1), look: func(int32) error { return nil }}
	stop = started(t, wake, slow, time.Hour, 0, nil)
	for range 50 {
		wake.woken <- struct{}{}
	}
	until(t, "50 looks and a round of the searches", func() bool { return wake.looks.Load() >= 50 && slow.rounds.Load() > 0 })
	stop()
	if slow.rounds.Load() != 1 {
		t.Errorf("%d rounds of the searches in an interval, want 1", slow.rounds.Load())
	}
}

// The daily check is made without automatic searches too.
func TestTheDailyCheckWithoutSearches(t *testing.T) {
	t.Parallel()
	var checks atomic.Int32
	svc := &fakeDownloads{woken: make(chan struct{}), look: func(int32) error { return nil }}
	started(t, svc, nil, 5*time.Millisecond, 0, func(context.Context) { checks.Add(1) })
	until(t, "two checks", func() bool { return checks.Load() > 1 })
}

// muteIndexer never answers a search.
type muteIndexer struct{ asked atomic.Int32 }

func (m *muteIndexer) Name() string { return "muto" }
func (m *muteIndexer) Search(ctx context.Context, _ indexer.Query) ([]indexer.Release, []indexer.Status, error) {
	m.asked.Add(1)
	<-ctx.Done()
	return nil, nil, ctx.Err()
}
func (m *muteIndexer) Download(context.Context, indexer.Release) (indexer.Payload, error) {
	return indexer.Payload{}, errors.New("no")
}

type oneShow struct{ season tmdb.Season }

func (oneShow) Movie(context.Context, int) (tmdb.Movie, error) {
	return tmdb.Movie{}, tmdb.ErrNotFound
}
func (o oneShow) Show(context.Context, int) (tmdb.Show, error) {
	return tmdb.Show{Details: tmdb.Details{ID: 7, Title: "Serie Finta", OriginalTitle: "Serie Finta", OriginalLanguage: "it", Year: 2025}, Seasons: []tmdb.SeasonSummary{{Number: 1}}}, nil
}
func (o oneShow) Season(context.Context, int, int) (tmdb.Season, error) { return o.season, nil }

// The real services: an indexer that never answers holds the search of an
// episode, and meanwhile the other episodes complete and are imported; then
// the server stops, with both at work, and the search leaves its row as it was.
func TestImportsGoOnDuringASearch(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	root := t.TempDir()
	st, err := store.Open(filepath.Join(root, "eminenza.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	const n = 6
	now := time.Now()
	sd := tmdb.Season{Number: 1}
	for e := 1; e <= n; e++ {
		sd.Episodes = append(sd.Episodes, tmdb.Episode{Number: e, AirDate: now.AddDate(0, -2, e), Runtime: 50})
	}
	show := oneShow{sd}
	profile, err := scoring.Load("", 1)
	if err != nil {
		t.Fatal(err)
	}
	naming, err := library.ParseNaming("", "")
	if err != nil {
		t.Fatal(err)
	}
	save := filepath.Join(root, "downloads")
	client := &downloadtest.Fake{Root: save}
	ix := &muteIndexer{}
	svc := &requests.Service{Store: st, TMDB: show, Torrents: client, Indexer: ix, Profile: profile, SavePath: save, Log: quiet,
		Library: &library.Importer{MoviesDir: filepath.Join(root, "movies"), TVDir: filepath.Join(root, "series"), Naming: naming, Log: quiet}}
	pol := schedule.Policy{Fast: time.Hour, FastFor: 24 * time.Hour, DailyFor: 14 * 24 * time.Hour, GiveUp: 900 * 24 * time.Hour, Retry: 30 * time.Minute}
	sc := &scheduler.Scheduler{Store: st, TMDB: show, Items: svc, Absolute: svc, Episode: pol, Movie: pol, MaxPerTick: 10, MetadataTTL: time.Hour, Seeking: svc.Seeking, Log: quiet}
	svc.SendFailed, svc.PackNotFetched = sc.SendFailed, sc.PackNotFetched

	r, _, err := svc.Create(ctx, tmdb.KindShow, 7, []int{1})
	if err != nil {
		t.Fatal(err)
	}
	var grabs []store.Grab
	for e := 2; e <= n; e++ { // episode 1 is the one searched
		hash := fmt.Sprintf("%040d", e)
		g, err := st.AddGrab(ctx, store.Grab{RequestID: r.ID, Season: 1, Episode: e, ReleaseID: hash, InfoHash: hash, Title: fmt.Sprintf("Serie.Finta.S01E%02d.1080p.ITA", e), Method: "torrent"})
		if err != nil {
			t.Fatal(err)
		}
		if err := st.SetItem(ctx, r.ID, 1, e, store.StateSent, ""); err != nil {
			t.Fatal(err)
		}
		name := g.Title + "/" + g.Title + ".mkv"
		if err := os.MkdirAll(filepath.Join(save, g.Title), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(save, name), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		client.Seed(download.Torrent{Hash: hash, InfoHashV1: hash, Name: g.Title, Progress: 0.5, SavePath: save, ContentPath: filepath.Join(save, g.Title)}, true,
			download.File{Name: name, Size: 1, Progress: 1, Wanted: true})
		grabs = append(grabs, g)
	}

	stop := started(t, svc, sc, 20*time.Millisecond, 0, nil)
	until(t, "a search asked for", func() bool { return ix.asked.Load() > 0 })
	for i := range grabs {
		client.Lock()
		client.Entries[i].Progress = 1
		client.Unlock()
		until(t, fmt.Sprintf("episode %d imported during the search", grabs[i].Episode), func() bool {
			g, err := st.Grab(ctx, grabs[i].ID)
			return err == nil && g.State == store.GrabImported
		})
	}
	if ix.asked.Load() != 1 {
		t.Errorf("%d searches, want the one that never ends", ix.asked.Load())
	}
	stop()
	rows, err := st.Schedules(ctx, r.ID)
	if err != nil || len(rows) == 0 {
		t.Fatalf("rows = %+v, %v", rows, err)
	}
	for _, row := range rows {
		if row.Attempts != 0 || row.Failures != 0 {
			t.Errorf("row %+v: a search cut by the stop counts as nothing", row)
		}
	}
}

// After a restore with every file missing, once the person says to go on: the
// services themselves, round after round and a day further at each, ask no
// indexer and send nothing for what the copy says was there, whether it was
// imported, complete and not imported yet, or halfway (paused by the restore).
//
// Halfway and not paused, an alternative is searched for: the pause is what
// keeps it still, and the rounds of this test do search.
func TestWhatIsMissingAfterARestoreIsNotFetchedAgain(t *testing.T) {
	t.Parallel()
	if asked := roundsAfterARestore(t, download.StatePaused); asked != 0 {
		t.Errorf("%d searches", asked)
	}
	if asked := roundsAfterARestore(t, download.StateStalled); asked == 0 {
		t.Error("the rounds never search")
	}
}

func roundsAfterARestore(t *testing.T, halfway download.State) (asked int32) {
	t.Helper()
	ctx := context.Background()
	root := t.TempDir()
	st, err := store.Open(filepath.Join(root, "eminenza.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	var days atomic.Int64
	now := func() time.Time { return time.Now().AddDate(0, 0, int(days.Load())) }
	sd := tmdb.Season{Number: 1}
	for e := 1; e <= 3; e++ {
		sd.Episodes = append(sd.Episodes, tmdb.Episode{Number: e, AirDate: time.Now().AddDate(0, -2, e), Runtime: 50})
	}
	show := oneShow{sd}
	profile, err := scoring.Load("", 1)
	if err != nil {
		t.Fatal(err)
	}
	naming, err := library.ParseNaming("", "")
	if err != nil {
		t.Fatal(err)
	}
	save := filepath.Join(root, "downloads")
	client := &downloadtest.Fake{Root: save}
	ix := &muteIndexer{}
	svc := &requests.Service{Store: st, TMDB: show, Torrents: client, Indexer: ix, Profile: profile, SavePath: save, Log: quiet, Now: now,
		Library: &library.Importer{MoviesDir: filepath.Join(root, "movies"), TVDir: filepath.Join(root, "series"), Naming: naming, Log: quiet}}
	pol := schedule.Policy{Fast: time.Hour, FastFor: 24 * time.Hour, DailyFor: 14 * 24 * time.Hour, GiveUp: 900 * 24 * time.Hour, Retry: 30 * time.Minute}
	sc := &scheduler.Scheduler{Store: st, TMDB: show, Items: svc, Absolute: svc, Episode: pol, Movie: pol, MaxPerTick: 10, MetadataTTL: time.Hour, Seeking: svc.Seeking, Log: quiet, Now: now,
		AutoUpgrade: true, UpgradeEvery: time.Hour, RefreshStalled: 24 * time.Hour}
	svc.SendFailed, svc.PackNotFetched = sc.SendFailed, sc.PackNotFetched
	r, _, err := svc.Create(ctx, tmdb.KindShow, 7, []int{1})
	if err != nil {
		t.Fatal(err)
	}
	for e, what := range []struct {
		state    store.GrabState
		progress float64
		client   download.State
	}{{store.GrabImported, 1, download.StateError}, {store.GrabCompleted, 1, download.StateError}, {store.GrabDownloading, 0.5, halfway}} {
		hash := fmt.Sprintf("%040d", e+1)
		title := fmt.Sprintf("Serie.Finta.S01E%02d.1080p.ITA", e+1)
		g, err := st.AddGrab(ctx, store.Grab{RequestID: r.ID, Season: 1, Episode: e + 1, ReleaseID: hash, InfoHash: hash, Title: title, Quality: "1080p", Method: "torrent"})
		if err != nil {
			t.Fatal(err)
		}
		g.State, g.Progress = what.state, what.progress
		if err := errors.Join(st.UpdateGrab(ctx, g), st.SetItem(ctx, r.ID, 1, e+1, store.StateSent, "")); err != nil {
			t.Fatal(err)
		}
		if what.state == store.GrabImported {
			if err := st.AddImport(ctx, store.Import{RequestID: r.ID, GrabID: g.ID, Season: 1, Episode: e + 1, Source: filepath.Join(save, title+".mkv"), Dest: filepath.Join(root, "series", title+".mkv"), Method: "hardlink"}); err != nil {
				t.Fatal(err)
			}
		}
		client.Seed(download.Torrent{Hash: hash, InfoHashV1: hash, Name: title, Progress: what.progress, State: what.client, SavePath: save, ContentPath: filepath.Join(save, title+".mkv")}, true)
	}
	for range 40 {
		days.Add(1)
		if _, err := svc.Check(ctx, false); err != nil {
			t.Fatal(err)
		}
		tctx, cancel := context.WithTimeout(ctx, 2*time.Second)
		if _, err := sc.Tick(tctx, false); err != nil && ix.asked.Load() == 0 {
			t.Errorf("a round of the searches: %v", err)
		}
		cancel()
		if t.Failed() || ix.asked.Load() > 0 {
			break
		}
	}
	if len(client.Added) != 0 || len(client.Deletes) != 0 {
		t.Errorf("on day %d: sent %v, removed %v", days.Load(), client.Added, client.Deletes)
	}
	return ix.asked.Load()
}
