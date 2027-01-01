package web

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/tmdb"
)

// readTMDB is the TMDB of the page for the reading of the specials: it counts
// the calls of Show, lists the seasons asked for, can wait at a gate and can
// fail.
type readTMDB struct {
	*fakeTMDB
	mu      sync.Mutex
	shows   int
	listed  []int
	gate    chan struct{} // Show waits for it to be closed; nil: no wait
	started chan struct{} // gets a value when a Show call starts
	err     error
}

func (r *readTMDB) Show(ctx context.Context, id int) (tmdb.Show, error) {
	r.mu.Lock()
	r.shows++
	gate, err := r.gate, r.err
	r.mu.Unlock()
	if r.started != nil {
		select {
		case r.started <- struct{}{}:
		default:
		}
	}
	if gate != nil {
		<-gate
	}
	if err != nil {
		return tmdb.Show{}, err
	}
	var sh tmdb.Show
	for _, n := range r.listed {
		sh.Seasons = append(sh.Seasons, tmdb.SeasonSummary{Number: n})
	}
	return sh, nil
}

func (r *readTMDB) calls() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.shows
}

func newReadEnv(t *testing.T, rt *readTMDB) *env {
	t.Helper()
	return newEnvWith(t, func(o *Options) {
		rt.fakeTMDB = o.TMDB.(*fakeTMDB)
		o.TMDB = rt
	})
}

func waitSeason0(t *testing.T, e *env, id int64) {
	t.Helper()
	for range 200 {
		saved, err := e.st.Seasons(context.Background(), id)
		if err != nil {
			t.Fatal(err)
		}
		for _, sn := range saved {
			if sn.Season == 0 {
				return
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("season 0 not saved in time")
}

// The panel of a show whose specials were never read says it is reading them,
// reads them once in the background (a second refresh while it waits starts
// no second reading), and at the next refresh shows the row.
func TestPanelReadsUnreadSpecialsInTheBackground(t *testing.T) {
	rt := &readTMDB{listed: []int{0, 1}, gate: make(chan struct{}), started: make(chan struct{}, 1)}
	e := newReadEnv(t, rt)
	r := e.addShow()
	rt.fakeTMDB.seasons = map[int]map[int]tmdb.Season{87108: {0: {Episodes: []tmdb.Episode{{Number: 1}, {Number: 2}, {Number: 3}}}}}

	panel := e.panelOf(r)
	if !strings.Contains(panel, "Speciali: lettura da TMDB…") {
		t.Fatalf("no reading note:\n%s", panel)
	}
	if !strings.Contains(panel, `hx-trigger="every 2s"`) {
		t.Errorf("the panel does not refresh quickly while it reads:\n%s", panel)
	}
	<-rt.started
	if again := e.panelOf(r); !strings.Contains(again, "Speciali: lettura da TMDB…") {
		t.Errorf("second refresh lost the note:\n%s", again)
	}
	close(rt.gate)
	waitSeason0(t, e, r.ID)
	var done string
	for range 200 { // the goroutine clears its mark right after the save
		if done = e.panelOf(r); !strings.Contains(done, "lettura da TMDB") {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !strings.Contains(done, "<summary>Speciali — 3") || strings.Contains(done, "lettura da TMDB") {
		t.Errorf("no row of specials after the reading:\n%s", done)
	}
	if n := rt.calls(); n != 1 {
		t.Errorf("TMDB asked %d times for the show, want 1", n)
	}
}

// A show with no specials on TMDB is read once and marked: no row, no note,
// and no new reading when the panel refreshes.
func TestPanelMarksAShowWithoutSpecials(t *testing.T) {
	rt := &readTMDB{listed: []int{1}, started: make(chan struct{}, 1)}
	e := newReadEnv(t, rt)
	r := e.addShow()
	e.panelOf(r)
	waitSeason0(t, e, r.ID)
	for range 3 {
		if p := e.panelOf(r); strings.Contains(p, "Speciali") {
			t.Fatalf("a row or a note of specials for a show without them:\n%s", p)
		}
	}
	if n := rt.calls(); n != 1 {
		t.Errorf("TMDB asked %d times, want 1", n)
	}
}

// A failing TMDB is asked once: the panel does not start the reading again at
// every refresh, and has no note once it failed.
func TestPanelDoesNotLoopOnAFailingTMDB(t *testing.T) {
	rt := &readTMDB{err: errors.New("tmdb down"), started: make(chan struct{}, 1)}
	e := newReadEnv(t, rt)
	r := e.addShow()
	e.panelOf(r)
	<-rt.started
	var p string
	for range 200 {
		if p = e.panelOf(r); !strings.Contains(p, "lettura da TMDB") {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if strings.Contains(p, "lettura da TMDB") {
		t.Fatalf("the note stays after the failure:\n%s", p)
	}
	for range 5 {
		e.panelOf(r)
	}
	if n := rt.calls(); n != 1 {
		t.Errorf("TMDB asked %d times, want 1", n)
	}
	if saved, _ := e.st.Seasons(context.Background(), r.ID); len(saved) != 0 {
		t.Errorf("seasons = %+v after a failure", saved)
	}
	// After the wait, the page tries again.
	e.now = e.now.Add(specialsRetry + time.Minute)
	e.panelOf(r)
	for range 200 {
		if rt.calls() == 2 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Errorf("TMDB asked %d times after the wait, want 2", rt.calls())
}
