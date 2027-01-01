package requests

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/download/downloadtest"
	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/scoring"
	"github.com/manuwazhere/eminenza/internal/store"
)

// inHand is a seek with the files of the alternatives fetched already.
func inHand(t *testing.T, s *Service, alts []store.FoundRelease) *seek {
	t.Helper()
	w := &seek{files: map[string]indexer.Payload{}}
	for _, f := range alts {
		p, err := s.Indexer.Download(context.Background(), pickOfFound(0, 0, f).Release)
		if err != nil {
			t.Fatal(err)
		}
		w.files[f.ReleaseID] = p
	}
	return w
}

// onFile calls f before each file is given.
func (e *monitorEnv) onFile(f func(ctx context.Context, r indexer.Release) error) {
	e.svc.Indexer = &hookIndexer{Indexer: e.svc.Indexer, file: f}
}

// moves makes the blocked torrent go on again.
func (e *monitorEnv) moves() {
	b := e.torrent(e.grab.InfoHash)
	b.State, b.Progress, b.Availability = download.StateActive, 0.5, 3
}

// No lock while the alternative of a blocked download is fetched, whoever
// found it blocked: the round, or the new search of the blocked downloads.
func TestNoLockWhileAnAlternativeIsFetched(t *testing.T) {
	for name, run := range map[string]func(t *testing.T, e *monitorEnv){
		"round":          func(t *testing.T, e *monitorEnv) { e.check(t) },
		"RefreshBlocked": func(t *testing.T, e *monitorEnv) { e.refresh(t) },
		"firstCheck": func(t *testing.T, e *monitorEnv) {
			// A grab never checked, its torrent blocked at the first look.
			if err := e.st.DeleteGrab(ctx, e.grab.ID); err != nil {
				t.Fatal(err)
			}
			e.torrent(e.grab.InfoHash).Progress = 0
			g := e.grab
			g.ID = 0
			g, err := e.st.AddGrab(ctx, g)
			if err != nil {
				t.Fatal(err)
			}
			res, err := e.svc.firstCheck(ctx, AdoptResult{Grab: g})
			if err != nil || res.Check == nil || res.Check.Replacement == nil {
				t.Errorf("%+v, %v; want it replaced", res, err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			e := blockedEnv(t, "stalledDL")
			e.ix.search = func(indexer.Query) []indexer.Release {
				return []indexer.Release{rel(blockedName, 4*gib, 10), rel(alt720, 4*gib, 10)}
			}
			if name != "RefreshBlocked" {
				e.saveAlternative(t, alt720)
			}
			files := 0
			e.onFile(func(context.Context, indexer.Release) error {
				files++
				unlocked(t, e.svc, e.req.ID, "the file of an alternative")
				return nil
			})
			run(t, e)
			if gs := e.grabs(t); files != 1 || len(gs) != 2 || gs[0].State != store.GrabReplaced || gs[1].Title != alt720 {
				t.Errorf("%d files, grabs %+v", files, gs)
			}
		})
	}
}

// saveAlternative saves a last search with the blocked release and name.
func (e *monitorEnv) saveAlternative(t *testing.T, name string) {
	t.Helper()
	var rows []store.FoundRelease
	for _, n := range []string{blockedName, name} {
		r := rel(n, 4*gib, 10)
		rows = append(rows, store.FoundRelease{ReleaseID: r.ID(), Status: store.FoundAccepted, Title: n, Indexer: r.Indexer,
			GUID: r.GUID, InfoHash: r.InfoHash, DownloadURL: r.DownloadURL, Size: r.Size, Score: 100, Quality: "Bluray-720p"})
	}
	if err := e.st.ReplaceFound(ctx, e.req.ID, 0, 0, rows); err != nil {
		t.Fatal(err)
	}
}

// What happens to the blocked download while the file of its alternative is
// fetched wins, and the file is thrown away: nothing removed, nothing sent.
// The most important is the torrent that moves again (message 521, 2).
func TestWhatComesWhileAnAlternativeIsFetched(t *testing.T) {
	discard := func(t *testing.T, e *monitorEnv) {
		if err := e.st.Discard(ctx, e.req.ID, e.found[1].ID(), alt720, "scartata altrove"); err != nil {
			t.Error(err)
		}
	}
	for name, tc := range map[string]struct {
		during func(t *testing.T, e *monitorEnv)
		state  store.GrabState // of the blocked grab after
		events string          // since the block
	}{
		"moves again": {func(_ *testing.T, e *monitorEnv) { e.moves() }, store.GrabDownloading, ""},
		"complete": {func(_ *testing.T, e *monitorEnv) {
			b := e.torrent(e.grab.InfoHash)
			b.State, b.Progress = download.StateActive, 1
		}, store.GrabCompleted, "completed"},
		"gone from the client":            {func(_ *testing.T, e *monitorEnv) { e.qbt.Entries = nil }, store.GrabMissing, "missing"},
		"alternative discarded meanwhile": {discard, store.GrabStalled, "stalled"},
		"a new search without it": {func(t *testing.T, e *monitorEnv) {
			if err := e.st.ReplaceFound(ctx, e.req.ID, 0, 0, nil); err != nil {
				t.Error(err)
			}
		}, store.GrabStalled, "stalled"},
		"replaced by hand": {func(t *testing.T, e *monitorEnv) {
			g := e.grabs(t)[0]
			g.State, g.Note = store.GrabReplaced, "sostituito a mano"
			if err := e.st.UpdateGrab(ctx, g); err != nil {
				t.Error(err)
			}
		}, store.GrabReplaced, ""},
	} {
		t.Run(name, func(t *testing.T) {
			e := newMonitorEnv(t, alt720)
			e.now = e.now.Add(7 * time.Hour)
			e.onFile(func(context.Context, indexer.Release) error {
				if g := e.grabs(t)[0]; g.State != store.GrabStalled || !strings.HasSuffix(g.Note, "; "+seekingNote) {
					t.Errorf("grab while the file is fetched: %s %q", g.State, g.Note)
				}
				tc.during(t, e)
				return nil
			})
			e.check(t)
			e.untouched(t)
			if gs := e.grabs(t); len(gs) != 1 || gs[0].State != tc.state || strings.Contains(gs[0].Note, "cerco") {
				t.Errorf("grabs = %+v, want one %s", gs, tc.state)
			}
			if ev := e.events(t); ev != tc.events {
				t.Errorf("events = %q, want %q", ev, tc.events)
			}
			if d, _ := e.st.Discarded(ctx, e.req.ID); d[e.grab.ReleaseID] {
				t.Error("the release of the blocked download was discarded")
			}
			if e.svc.Seeking(e.grab.ID) {
				t.Error("the grab is still left alone by the rounds")
			}
		})
	}
}

// A delete of the request stops the file being fetched and waits for nothing.
func TestADeleteStopsAnAlternative(t *testing.T) {
	e := newMonitorEnv(t, alt720)
	e.now = e.now.Add(7 * time.Hour)
	done := make(chan error, 1)
	e.onFile(func(c context.Context, _ indexer.Release) error {
		return (&env{st: e.st}).deleting(t, e.req.ID, done)(c)
	})
	e.check(t)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	e.untouched(t)
	if _, err := e.st.Request(ctx, e.req.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("request: %v, want none", err)
	}
}

// «Annulla scelta» of the blocked download while its alternative is fetched.
func TestAChoiceCancelledWhileItsAlternativeIsFetched(t *testing.T) {
	w, _, _ := importedFilm(t)
	plan, err := w.adoptPlan(t, "Rosa.1986.NEW", nil)
	if err != nil {
		t.Fatal(err)
	}
	res, err := w.svc.Adopt(ctx, plan)
	if err != nil {
		t.Fatal(err)
	}
	r := rel(alt720, 4*gib, 10)
	before := len(grabsOf2(t, w.st, w.req.ID))
	w.svc.Indexer = &hookIndexer{Indexer: &fakeIndexer{}, file: func(context.Context, indexer.Release) error {
		cancelNow(t, w.svc, w.req.ID, res.Grab.ID)
		return nil
	}}
	_, left, err := w.svc.runSeek(ctx, &seek{grab: res.Grab, want: &Pick{Release: r, Decision: scoring.Decision{}}, wantID: r.ID()})
	if err != nil || !left {
		t.Fatalf("left %v, %v; want the grab left alone", left, err)
	}
	if n := len(grabsOf2(t, w.st, w.req.ID)); n != before {
		t.Errorf("%d grabs, want %d", n, before)
	}
}

// A site that does not answer stops neither the rounds nor the import of the
// others, and the grab that waits is not taken up again (serve: Seeks).
func TestTheRoundsGoOnWhileASiteIsMute(t *testing.T) {
	e := newMonitorEnv(t, alt720)
	e.svc.Seeks = NewSeekQueue()
	other, _, err := e.st.AddRequest(ctx, store.Request{Kind: "movie", TMDBID: 7, Title: "Altro", Year: 2000}, []store.Item{{}})
	if err != nil {
		t.Fatal(err)
	}
	o := rel("Altro.2000.ITA.1080p.WEB-DL.x264-GRP", 4*gib, 5)
	og, err := e.st.AddGrab(ctx, store.Grab{RequestID: other.ID, ReleaseID: o.ID(), InfoHash: o.InfoHash, Title: o.Title, Method: "torrent"})
	if err != nil {
		t.Fatal(err)
	}
	e.qbt.Entries = append(e.qbt.Entries, downloadtest.Ours(download.Torrent{Hash: o.InfoHash, Name: o.Title, State: download.StateActive, Progress: .2, Availability: 3}))
	e.now = e.now.Add(7 * time.Hour)
	asked, answer := make(chan struct{}, 9), make(chan struct{})
	e.onFile(func(c context.Context, _ indexer.Release) error {
		asked <- struct{}{}
		select {
		case <-answer:
			return nil
		case <-c.Done():
			return c.Err()
		}
	})
	rctx, stop := context.WithCancel(ctx)
	ended := make(chan struct{})
	go func() { defer close(ended); e.svc.RunSeeks(rctx) }()
	defer func() { stop(); <-ended }()

	e.check(t)
	<-asked
	e.qbt.Entries[1].State, e.qbt.Entries[1].Progress = download.StateActive, 1
	for range 3 {
		if rep := e.check(t); len(rep.Checks) != 2 || rep.Checks[0].Action != seekingNote {
			t.Fatalf("checks = %+v", rep.Checks)
		}
	}
	if g, err := e.st.Grab(ctx, og.ID); err != nil || g.State != store.GrabCompleted {
		t.Errorf("the other download = %s, %v; want completed meanwhile", g.State, err)
	}
	if len(asked) != 0 {
		t.Error("the file was asked again by a round")
	}
	e.untouched(t)
	for len(e.svc.wakeChan()) > 0 {
		<-e.svc.wakeChan()
	}
	close(answer)
	select {
	case <-e.svc.Woken():
	case <-time.After(5 * time.Second):
		t.Fatal("the alternative was not sent")
	}
	for e.svc.Seeking(e.grab.ID) {
		time.Sleep(time.Millisecond)
	}
	if gs := e.grabs(t); len(gs) != 2 || gs[0].State != store.GrabReplaced || gs[1].Title != alt720 {
		t.Errorf("grabs = %+v", gs)
	}
	if ev := e.events(t); ev != "sent,replaced" && ev != "replaced,sent" {
		t.Errorf("events = %q", ev)
	}
}

// The service stops while the file is fetched: nothing is removed or sent,
// and the first round after the start finds the grab blocked and replaces
// it, telling the block no twice.
func TestAStopWhileAnAlternativeIsFetched(t *testing.T) {
	e := newMonitorEnv(t, alt720)
	e.now = e.now.Add(7 * time.Hour)
	e.svc.Seeks = NewSeekQueue()
	inner := e.svc.Indexer
	asked := make(chan struct{})
	e.onFile(func(c context.Context, _ indexer.Release) error { close(asked); <-c.Done(); return c.Err() })
	rctx, stop := context.WithCancel(ctx)
	ended := make(chan struct{})
	go func() { defer close(ended); e.svc.RunSeeks(rctx) }()
	e.check(t)
	<-asked
	stop()
	<-ended
	e.untouched(t)
	if ev := e.events(t); ev != "" {
		t.Errorf("events = %q, want none", ev)
	}
	e.svc = &Service{Store: e.st, Indexer: inner, Torrents: e.svc.Torrents, StallAfter: e.svc.StallAfter, SavePath: e.svc.SavePath, Now: e.svc.Now, Log: e.svc.Log}
	e.check(t)
	if gs := e.grabs(t); len(gs) != 2 || gs[0].State != store.GrabReplaced {
		t.Errorf("grabs after the start = %+v", gs)
	}
}

// The new search of a blocked download and the rounds, together: no deadlock
// and one alternative sent.
func TestARefreshAndTheRoundsTogether(t *testing.T) {
	e := blockedEnv(t, "stalledDL")
	e.ix.search = func(indexer.Query) []indexer.Release {
		return []indexer.Release{rel(blockedName, 4*gib, 10), rel(alt720, 4*gib, 10)}
	}
	e.onFile(func(context.Context, indexer.Release) error { time.Sleep(5 * time.Millisecond); return nil })
	done, stop, over := make(chan error, 1), make(chan struct{}), make(chan struct{})
	go func() {
		_, err := e.svc.RefreshBlocked(ctx, e.req.ID, e.grab.ID)
		close(stop)
		done <- err
	}()
	go func() {
		defer close(over)
		for {
			select {
			case <-stop:
				return
			default:
				if _, err := e.svc.Check(ctx, false); err != nil {
					t.Error(err)
				}
			}
		}
	}()
	select {
	case err := <-done:
		if err != nil && !errors.Is(err, ErrNotBlocked) {
			t.Fatal(err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("the search and the rounds wait for each other")
	}
	<-over
	if len(e.qbt.added) != 1 {
		t.Errorf("%d sent, want one alternative", len(e.qbt.added))
	}
}

// The files of one replacement have the limits of an item: the time over,
// the others are not asked and the download stays blocked.
func TestTheAlternativesHaveALimit(t *testing.T) {
	e := newMonitorEnv(t, alt720, alt720b)
	e.now = e.now.Add(7 * time.Hour)
	e.svc.FileTimeout, e.svc.ItemFilesTimeout = 20*time.Millisecond, 20*time.Millisecond
	asked := 0
	e.onFile(func(c context.Context, _ indexer.Release) error { asked++; <-c.Done(); return c.Err() })
	e.check(t)
	e.untouched(t)
	if g := e.grabs(t)[0]; asked != 1 || g.State != store.GrabStalled || !strings.HasSuffix(g.Note, "nessuna alternativa scaricabile") {
		t.Errorf("asked %d, grab %s %q", asked, g.State, g.Note)
	}
}

// Two files are never asked at once to one indexer read through the solver,
// and one chosen by hand goes before the others that wait. When its time is
// over in the wait, the error says why.
func TestFilesOfASlowSiteOneAtATime(t *testing.T) {
	q := NewCopyQueue()
	end, err := q.fetching(ctx, slowIx, false)
	if err != nil {
		t.Fatal(err)
	}
	order := make(chan string, 2)
	wait := func(who string, byHand bool) {
		end, err := q.fetching(ctx, slowIx, byHand)
		if err != nil {
			t.Error(err)
			return
		}
		order <- who
		time.Sleep(5 * time.Millisecond)
		end()
	}
	waiting := func(n int) {
		for {
			q.mu.Lock()
			ok := q.files[slowIx] == n
			q.mu.Unlock()
			if ok {
				return
			}
			time.Sleep(time.Millisecond)
		}
	}
	go wait("search", false)
	waiting(2)
	go wait("hand", true)
	waiting(3)
	if len(order) != 0 {
		t.Error("two files at once from one slow site")
	}
	end()
	if a, b := <-order, <-order; a != "hand" || b != "search" {
		t.Errorf("order: %s, %s", a, b)
	}
	waiting(0)

	e := newEnv(t)
	e.svc.Copies = q
	var asked atomic.Int32
	e.svc.Indexer = &slowSite{Indexer: e.svc.Indexer, asked: &asked}
	end, err = q.fetching(ctx, slowIx, false)
	if err != nil {
		t.Fatal(err)
	}
	defer end()
	short, cancel := context.WithTimeout(ctx, 20*time.Millisecond)
	defer cancel()
	r := rel(movieA, gibs(8), 9)
	r.Indexer = slowIx
	var fe *FetchError
	if _, err := e.svc.Fetch(short, r); !errors.Is(err, ErrSiteBusy) || !errors.As(err, &fe) || asked.Load() != 0 {
		t.Errorf("err = %v, asked %d", err, asked.Load())
	}
}

// slowSite is an indexer read through the solver.
type slowSite struct {
	indexer.Indexer
	asked *atomic.Int32
}

func (s *slowSite) UsesSolver(context.Context, indexer.Release) bool { return true }
func (s *slowSite) Download(ctx context.Context, r indexer.Release) (indexer.Payload, error) {
	s.asked.Add(1)
	return s.Indexer.Download(ctx, r)
}

// Only fetchFile asks an indexer for a file: a new way that does not pass
// from there would ask twice at once, or with a lock held.
func TestOnePlaceFetchesFiles(t *testing.T) {
	names, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, name := range names {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		b, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		if c := strings.Count(string(b), "Indexer.Download("); c > 0 {
			n += c
			if name != "unlocked.go" {
				t.Errorf("%s asks for a file by itself", name)
			}
		}
	}
	if n != 1 {
		t.Errorf("%d places ask for a file, want fetchFile only", n)
	}
}

// While the file of an alternative is on its way (or waits for its turn) the
// blocked download is not searched again: a new list without that alternative
// would throw the file away (message 531, 2).
func TestNoNewSearchWhileAnAlternativeIsOnItsWay(t *testing.T) {
	e := newMonitorEnv(t, alt720)
	e.now = e.now.Add(7 * time.Hour)
	e.svc.Seeks = NewSeekQueue()
	searches := 0
	e.ix.search = func(indexer.Query) []indexer.Release { searches++; return nil }
	e.check(t)
	if !e.svc.Seeking(e.grab.ID) {
		t.Fatal("no alternative on its way")
	}
	res, err := e.svc.RefreshBlocked(ctx, e.req.ID, e.grab.ID)
	if err != nil || !res.Seeking || res.Failed || searches != 0 {
		t.Errorf("new search meanwhile: %+v, %v, %d searches; want none", res, err, searches)
	}
	w, err := e.svc.Seeks.next(ctx)
	if err != nil {
		t.Fatal(err)
	}
	c, left, err := e.svc.runSeek(ctx, w)
	if err != nil || left || c.Replacement == nil || c.Replacement.Title != alt720 {
		t.Errorf("after the file: %+v, left %v, %v; want replaced by %s", c, left, err, alt720)
	}
}

// Alternatives that give no file are not asked for at every round, but every
// SEARCH_RETRY_MINUTES; a new search does not wait (message 531, 4).
func TestAlternativesNotHadWaitBeforeTheNextTry(t *testing.T) {
	e := blockedEnv(t, "stalledDL")
	e.saveAlternative(t, alt720)
	asked, answer := 0, errors.New("502")
	e.onFile(func(context.Context, indexer.Release) error { asked++; return answer })
	first := e.now
	for range 10 {
		e.check(t)
		e.now = e.now.Add(15 * time.Second)
	}
	if asked != 1 {
		t.Errorf("10 rounds in 150 seconds asked %d times, want 1", asked)
	}
	if g := e.grabs(t)[0]; g.State != store.GrabStalled || !strings.HasSuffix(g.Note, "nessuna alternativa scaricabile") {
		t.Errorf("grab = %s %q", g.State, g.Note)
	}
	e.now = first.Add(DefaultSeekRetry)
	e.check(t)
	if asked != 2 {
		t.Errorf("after the wait: asked %d times, want 2", asked)
	}

	// A new list, saved by a new search: at once, and it works.
	e.now = e.now.Add(15 * time.Second)
	e.st.SetClock(func() time.Time { return time.Now().Add(time.Minute) })
	answer = nil
	e.ix.search = func(indexer.Query) []indexer.Release {
		return []indexer.Release{rel(blockedName, 4*gib, 10), rel(alt720, 4*gib, 10)}
	}
	res, err := e.svc.RefreshBlocked(ctx, e.req.ID, e.grab.ID)
	if err != nil || asked != 3 || res.Check == nil || res.Check.Replacement == nil {
		t.Errorf("new search: %+v, %v, asked %d times; want the alternative sent", res, err, asked)
	}
}
