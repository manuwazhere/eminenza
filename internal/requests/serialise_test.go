package requests

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/scoring"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/tmdb"
)

// movieDest is where the monitor env's movie is imported.
func movieDest(root string) string {
	return filepath.Join(root, "movies", "Il nome della rosa (1986) [tmdbid-192]", "Il nome della rosa (1986).mkv")
}

func (e *monitorEnv) deleter() *Deleter {
	return &Deleter{Store: e.st, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
}

// A deletion confirmed while the monitor is importing the same request waits
// for the import, then finds that the plan changed (a file was imported) and
// deletes nothing: no file is left in the library that no request knows.
func TestDeleteWaitsForAnImportOfTheRequest(t *testing.T) {
	t.Parallel()
	e := newMonitorEnv(t)
	im, root := withLibrary(t, e, map[string]int{"Rosa/rosa.1986.mkv": 100})
	d := e.deleter()
	plan, err := d.Plan(context.Background(), e.req.ID, DBOnly)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	im.Link = func(o, n string) error {
		go func() {
			_, err := d.Execute(context.Background(), plan)
			done <- err
		}()
		// Without a lock the deletion is over in a moment; with it, it
		// waits for the end of the import.
		select {
		case err := <-done:
			done <- err
		case <-time.After(300 * time.Millisecond):
		}
		return os.Link(o, n)
	}
	e.check(t)
	err = <-done

	// Only the lock gives this outcome: without it the deletion is over
	// before the import records its file, and the import takes the file
	// back (TestImportTakesBackAFileItCannotRecord), which would leave no
	// file either.
	if !errors.Is(err, ErrDeleteChanged) {
		t.Errorf("Execute err = %v, want ErrDeleteChanged", err)
	}
	if _, rerr := e.st.Request(context.Background(), e.req.ID); rerr != nil {
		t.Fatalf("request: %v, want it kept", rerr)
	}
	_, statErr := os.Stat(movieDest(root))
	if ims, _ := e.st.Imports(context.Background(), e.req.ID); len(ims) != 1 || statErr != nil {
		t.Errorf("imports = %+v, file: %v; want the import recorded and its file", ims, statErr)
	}
}

// A grab that turns up after the plan (a search of the server, or of the
// command line, sent a torrent) stops the deletion before anything is
// removed: its torrent would be left in qBittorrent with no request.
func TestDeleteRefusesAPlanThatChanged(t *testing.T) {
	t.Parallel()
	e := newMonitorEnv(t)
	d := e.deleter()
	plan, err := d.Plan(context.Background(), e.req.ID, DBOnly)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.st.AddGrab(context.Background(), store.Grab{RequestID: e.req.ID, ReleaseID: "guid:z", InfoHash: hash('9'), Title: "Arrivato.Dopo",
		Method: "torrent", State: store.GrabReserved}); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Execute(context.Background(), plan); !errors.Is(err, ErrDeleteChanged) {
		t.Errorf("err = %v, want ErrDeleteChanged", err)
	}
	if _, err := e.st.Request(context.Background(), e.req.ID); err != nil {
		t.Errorf("request deleted: %v", err)
	}
}

// When the request goes while a file is being placed (deleted by another
// process, which the locks do not reach), the file just placed is taken
// away again: it is ours and nothing records it.
func TestImportTakesBackAFileItCannotRecord(t *testing.T) {
	t.Parallel()
	e := newMonitorEnv(t)
	im, root := withLibrary(t, e, map[string]int{"Rosa/rosa.1986.mkv": 100})
	im.Link = func(o, n string) error {
		if err := e.st.DeleteRequest(context.Background(), e.req.ID); err != nil {
			t.Error(err)
		}
		return os.Link(o, n)
	}
	e.svc.Check(context.Background(), false)
	if _, err := os.Stat(movieDest(root)); err == nil {
		t.Error("the file placed for a request deleted meanwhile is still in the library")
	}
	if _, err := os.Stat(filepath.Dir(movieDest(root))); err == nil {
		t.Error("its empty folder is still in the library")
	}
}

// The monitor never waits for a request that is busy (a search sending, an
// adoption, a deletion): it leaves it to the next round, counts it as
// active so that the next round comes soon, and does not take its torrent
// for an orphan.
func TestCheckSkipsABusyRequest(t *testing.T) {
	t.Parallel()
	e := newMonitorEnv(t)
	unlock, ok := e.st.RequestLocks().TryLock(e.req.ID)
	if !ok {
		t.Fatal("lock not free")
	}
	e.now = e.now.Add(7 * time.Hour) // blocked: it would be replaced
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	rep, err := e.svc.Check(ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Checks) != 0 || len(rep.Busy) != 1 || len(rep.Orphans) != 0 || !Active(rep) {
		t.Errorf("report = %+v", rep)
	}
	e.untouched(t)
	unlock()
	if rep := e.check(t); len(rep.Checks) != 1 || len(rep.Busy) != 0 {
		t.Errorf("next round = %+v", rep)
	}
}

// A search waits for the indexers without holding any lock: a round of the
// monitor runs to the end meanwhile (imports, blocked downloads), and the
// request being searched is not locked either.
func TestCheckRunsWhileASearchWaitsForTheIndexers(t *testing.T) {
	t.Parallel()
	e := newMonitorEnv(t)
	profile, err := scoring.Load("", 1)
	if err != nil {
		t.Fatal(err)
	}
	e.svc.Profile = profile
	e.svc.TMDB = &fakeTMDB{movie: tmdb.Movie{Details: tmdb.Details{ID: 7, Title: "Lento", OriginalTitle: "Lento", OriginalLanguage: "it", Year: 2001}, Runtime: 100}}
	other, _, err := e.st.AddRequest(context.Background(), store.Request{Kind: "movie", TMDBID: 7, Title: "Lento", Year: 2001}, []store.Item{{}})
	if err != nil {
		t.Fatal(err)
	}
	started, release := make(chan struct{}), make(chan struct{})
	e.ix.search = func(indexer.Query) []indexer.Release {
		select {
		case started <- struct{}{}:
		default:
		}
		<-release
		return nil
	}
	searched := make(chan error, 1)
	go func() {
		_, err := e.svc.ProcessItem(context.Background(), other.ID, 0, 0, false)
		searched <- err
	}()
	<-started
	defer func() {
		close(release)
		if err := <-searched; err != nil {
			t.Errorf("ProcessItem: %v", err)
		}
	}()

	checked := make(chan CheckReport, 1)
	go func() {
		rep, err := e.svc.Check(context.Background(), false)
		if err != nil {
			t.Error(err)
		}
		checked <- rep
	}()
	select {
	case rep := <-checked:
		if len(rep.Checks) != 1 || rep.Checks[0].Grab.ID != e.grab.ID {
			t.Errorf("round = %+v", rep)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the round of the monitor waited for a search")
	}
	if unlock, ok := e.st.RequestLocks().TryLock(other.ID); !ok {
		t.Error("the request is locked while its search waits for the indexers")
	} else {
		unlock()
	}
}

// The search for a blocked download lets its request go while the indexers
// answer, so the monitor may replace the grab meanwhile: the grab is read
// again afterwards, and one that is no longer blocked is left alone.
func TestRefreshBlockedReadsTheGrabAgainAfterTheSearch(t *testing.T) {
	t.Parallel()
	e := blockedEnv(t, "stalledDL")
	e.ix.search = func(indexer.Query) []indexer.Release {
		g := e.grab
		g.State, g.Note = store.GrabReplaced, "sostituito nel frattempo"
		if err := e.st.UpdateGrab(context.Background(), g); err != nil {
			t.Error(err)
		}
		return []indexer.Release{rel(blockedName, 4*gib, 10), rel(alt720, 4*gib, 10)}
	}
	res, err := e.svc.RefreshBlocked(context.Background(), e.req.ID, e.grab.ID)
	if err != nil {
		t.Fatal(err)
	}
	if res.Check != nil || res.Alternatives != 0 {
		t.Errorf("result = %+v", res)
	}
	e.untouched(t)
}

// A request deleted while the indexers answer: the search saves and sends
// nothing for it.
func TestSearchForARequestDeletedMeanwhileSendsNothing(t *testing.T) {
	t.Parallel()
	e := newMonitorEnv(t)
	profile, err := scoring.Load("", 1)
	if err != nil {
		t.Fatal(err)
	}
	e.svc.Profile = profile
	e.svc.TMDB = &fakeTMDB{movie: tmdb.Movie{Details: tmdb.Details{ID: 7, Title: "Lento", OriginalTitle: "Lento", OriginalLanguage: "it", Year: 2001}, Runtime: 100}}
	other, _, err := e.st.AddRequest(context.Background(), store.Request{Kind: "movie", TMDBID: 7, Title: "Lento", Year: 2001}, []store.Item{{}})
	if err != nil {
		t.Fatal(err)
	}
	e.ix.search = func(indexer.Query) []indexer.Release {
		if err := e.st.DeleteRequest(context.Background(), other.ID); err != nil && !errors.Is(err, store.ErrNotFound) {
			t.Error(err)
		}
		return []indexer.Release{rel("Lento.2001.1080p.BluRay.x264.ITA-GRP", 4*gib, 10)}
	}
	// Not an error: the search ends as one stopped by the delete.
	if _, err := e.svc.ProcessItem(context.Background(), other.ID, 0, 0, false); !errors.Is(err, ErrSearchStopped) {
		t.Errorf("err = %v, want ErrSearchStopped", err)
	}
	e.untouched(t)
}

// A wait for the turn of a search that fails (the database busy because of
// another process, say) does not leave the run without the lock of its
// request: the season after it writes its state only once it has the lock
// back. Before, it wrote it while another held the lock.
func TestAFailedWaitForTheTurnTakesTheLockBack(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.tmdb.seasons[1] = season(1, 3, "2025-01-01")
	eps := map[int][]indexer.Release{}
	for n := 1; n <= 3; n++ {
		eps[n] = []indexer.Release{ep(n, "ITA.1080p.WEB-DL.x264-GRP", gibs(3))}
	}
	e.ix.search = showIndexer(nil, eps)
	req := e.showRequest(t, 1)

	clock := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	var mu sync.Mutex
	locked := make(chan func())
	sleeps := 0
	e.svc.Pace = &Pacer{Store: e.st, Pause: pause,
		Now: func() time.Time { mu.Lock(); defer mu.Unlock(); return clock },
		Sleep: func(ctx context.Context, d time.Duration) error {
			mu.Lock()
			clock = clock.Add(d)
			sleeps++
			n := sleeps
			mu.Unlock()
			// The pack is searched first, without a wait; the first wait
			// is the first episode's.
			if n < 2 {
				return nil
			}
			// The wait of the second episode: someone takes the lock of
			// the request while the run waits without it, and the wait
			// fails.
			unlock, err := e.st.RequestLocks().Lock(ctx, req.ID)
			if err != nil {
				return err
			}
			locked <- unlock
			return errors.New("database is locked")
		}}
	done := make(chan error, 1)
	go func() {
		_, err := e.svc.Process(context.Background(), req.ID, false)
		done <- err
	}()
	unlock := <-locked
	// The run waits for the lock before writing the season; without the fix
	// it returns while the lock is held. No time decides which: the guard
	// only stops a test that would hang.
	locks := e.st.RequestLocks()
	var err error
	for guard := time.Now().Add(10 * time.Second); locks.Waiting(req.ID) == 0; time.Sleep(time.Millisecond) {
		select {
		case err = <-done:
			unlock()
			t.Fatalf("Process returned (%v) while another held the lock of its request: the season was written without it", err)
		default:
		}
		if time.Now().After(guard) {
			t.Fatal("Process neither returned nor waited for the lock")
		}
	}
	unlock()
	err = <-done
	if err == nil {
		t.Error("Process err = nil, want the failed wait")
	}
	if it := e.item(t, req.ID, 1, 0); it.State != store.StatePartial {
		t.Errorf("season = %s %q, want partial (one episode sent)", it.State, it.Note)
	}
}
