package scheduler

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/tmdb"
)

// The pass at the start reads the specials of a request that never had them,
// without waiting for the metadata to expire.
func TestStartPassReadsMissingSpecials(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	s := e.show(t, 7, true, store.StateRequested, 1)
	e.tmdb.seasons[0] = season(2, day0(-400))
	e.tmdb.seasons[1] = season(2, day0(-60))
	if err := e.sc.ReadMissingSpecials(ctx); err != nil {
		t.Fatal(err)
	}
	if got := e.episodes(t, s.ID); !strings.Contains(got, "0/2@") {
		t.Errorf("episodes = %s, want the two specials", got)
	}
	if !e.request(t, s.ID).MetaCheckedAt.IsZero() {
		t.Error("the pass marked the metadata as read: only the specials were meant")
	}
}

// A show with no specials on TMDB is marked (an empty season 0) and not asked
// for again at the next start; and the page has no row for it.
func TestStartPassMarksAShowWithoutSpecials(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	s := e.show(t, 7, true, store.StateRequested, 1)
	e.tmdb.seasons[1] = season(2, day0(-60))
	if err := e.sc.ReadMissingSpecials(ctx); err != nil {
		t.Fatal(err)
	}
	if e.tmdb.showCalls != 1 || e.tmdb.seasonCalls != 0 {
		t.Fatalf("calls: show %d, season %d, want 1 and 0", e.tmdb.showCalls, e.tmdb.seasonCalls)
	}
	seasons, err := e.st.Seasons(ctx, s.ID)
	if err != nil || len(seasons) != 1 || seasons[0].Season != 0 {
		t.Fatalf("seasons = %+v, %v, want only the empty season 0", seasons, err)
	}
	if got := e.episodes(t, s.ID); strings.Contains(got, "0/") {
		t.Errorf("episodes = %s", got)
	}
	// The next start: a new scheduler, the same database.
	e.sc = e.newScheduler()
	if err := e.sc.ReadMissingSpecials(ctx); err != nil {
		t.Fatal(err)
	}
	if e.tmdb.calls != 1 {
		t.Errorf("TMDB called %d times in all, want 1: the show is marked", e.tmdb.calls)
	}
	// If TMDB lists them later, the refresh of a request that is not
	// completed reads them as usual.
	e.tmdb.seasons[0] = season(1, day0(-400))
	e.tick(t)
	if got := e.episodes(t, s.ID); !strings.Contains(got, "0/1@") {
		t.Errorf("episodes = %s, want the special once TMDB lists it", got)
	}
}

// The refresh of the metadata does not mark: its seasons stay as they were.
func TestRefreshDoesNotMarkSpecials(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	s := e.show(t, 7, true, store.StateRequested, 1)
	e.tmdb.seasons[1] = season(2, day0(-60))
	e.tick(t)
	seasons, _ := e.st.Seasons(ctx, s.ID)
	if len(seasons) != 1 || seasons[0].Season != 1 {
		t.Errorf("seasons = %+v, want only season 1", seasons)
	}
}

// lockProbe is a TMDB that notes whether the scheduler's lock (the one of a
// round) is held while it is asked.
type lockProbe struct {
	*fakeTMDB
	sc   *Scheduler
	held bool
}

func (p *lockProbe) Show(c context.Context, id int) (tmdb.Show, error) {
	if p.sc.mu.TryLock() {
		p.sc.mu.Unlock()
	} else {
		p.held = true
	}
	return p.fakeTMDB.Show(c, id)
}

func (p *lockProbe) Season(c context.Context, id, n int) (tmdb.Season, error) {
	if p.sc.mu.TryLock() {
		p.sc.mu.Unlock()
	} else {
		p.held = true
	}
	return p.fakeTMDB.Season(c, id, n)
}

// No lock is held while TMDB is asked.
func TestStartPassHoldsNoLock(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.show(t, 7, true, store.StateRequested, 1)
	e.tmdb.seasons[0] = season(2, day0(-400))
	p := &lockProbe{fakeTMDB: e.tmdb, sc: e.sc}
	e.sc.TMDB = p
	if err := e.sc.ReadMissingSpecials(ctx); err != nil {
		t.Fatal(err)
	}
	if e.tmdb.calls != 2 {
		t.Fatalf("calls = %d, want the show and its season 0", e.tmdb.calls)
	}
	if p.held {
		t.Error("TMDB was asked with the lock of the scheduler held")
	}
}

// A failing TMDB is logged, asked once per request in the pass, and the
// specials are read at the next start.
func TestStartPassFailureIsNotRetriedInALoop(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	s := e.show(t, 7, true, store.StateRequested, 1)
	e.show(t, 8, true, store.StateRequested, 1)
	e.tmdb.err = errors.New("tmdb down")
	if err := e.sc.ReadMissingSpecials(ctx); err != nil {
		t.Fatal(err)
	}
	if e.tmdb.calls != 2 {
		t.Errorf("calls = %d, want one for each request", e.tmdb.calls)
	}
	if seasons, _ := e.st.Seasons(ctx, s.ID); len(seasons) != 0 {
		t.Errorf("seasons = %+v after a failure", seasons)
	}
	e.tmdb.err = nil
	e.tmdb.seasons[0] = season(1, day0(-400))
	if err := e.sc.ReadMissingSpecials(ctx); err != nil {
		t.Fatal(err)
	}
	if got := e.episodes(t, s.ID); !strings.Contains(got, "0/1@") {
		t.Errorf("episodes = %s, want the special at the next start", got)
	}
}
