package requests

import (
	"slices"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/schedule"
	"github.com/manuwazhere/eminenza/internal/store"
)

// WaitWorld is an env with a clock, for the tests with the real scheduler
// (package requests_test: the scheduler imports this one).
type WaitWorld struct {
	e       *env
	Svc     *Service
	Store   *store.Store
	TMDB    Metadata
	Clock   time.Time
	Request store.Request
	packs   []indexer.Release
	eps     map[int][]indexer.Release
}

// WaitBands are the bands of the tests: the values of default.
var WaitBands = schedule.Policy{Delay: 12 * time.Hour, Fast: 6 * time.Hour, FastFor: 72 * time.Hour, DailyFor: 14 * 24 * time.Hour, Retry: 30 * time.Minute}

// NewWaitWorld has a request for a film, or for season 1 (3 episodes, over).
func NewWaitWorld(t *testing.T, show bool, quality int) *WaitWorld {
	t.Helper()
	e := newEnv(t)
	w := &WaitWorld{e: e, Svc: e.svc, Store: e.st, TMDB: e.tmdb, Clock: today, eps: map[int][]indexer.Release{}}
	now := func() time.Time { return w.Clock }
	e.svc.Now = now
	e.st.SetClock(now)
	e.svc.Bands = func(string) schedule.Policy { return WaitBands }
	e.tmdb.seasons[1] = season(1, 3, "2025-01-01")
	if show {
		w.Request = e.showRequest(t, 1)
		saveEpisodes(t, e, w.Request.ID)
	} else {
		w.Request = e.movieRequest(t)
	}
	if quality != 0 {
		if err := e.st.SetQuality(ctx, w.Request.ID, quality); err != nil {
			t.Fatal(err)
		}
	}
	e.ix.search = func(q indexer.Query) []indexer.Release {
		if !show || q.Episode == 0 {
			return w.packs
		}
		return w.eps[q.Episode]
	}
	return w
}

// Finds are the releases of the film, or of the season (episode 0), or of an episode.
func (w *WaitWorld) Finds(episode int, title string, gb float64) {
	r := rel(title, gibs(gb), 10)
	if episode == 0 {
		w.packs = append(w.packs, r)
	} else {
		w.eps[episode] = append(w.eps[episode], r)
	}
}

// Silent makes the second indexer answer, or not.
func (w *WaitWorld) Silent(silent bool) {
	w.e.ix.mu.Lock()
	defer w.e.ix.mu.Unlock()
	w.e.ix.statuses = []indexer.Status{{Indexer: "fake", Planned: 1, Done: 1}, {Indexer: "MagnetoDue", Planned: 1, Done: 1}}
	if silent {
		w.e.ix.statuses[1] = indexer.Status{Indexer: "MagnetoDue", Planned: 1, Timeout: time.Minute}
	}
}

// Taken are the titles of the grabs, in order.
func (w *WaitWorld) Taken(t *testing.T) []string {
	t.Helper()
	var out []string
	for _, g := range grabsOf(t, w.e, w.Request.ID) {
		out = append(out, g.Title)
	}
	slices.Sort(out)
	return out
}

// Note is the note of an item.
func (w *WaitWorld) Note(t *testing.T, season, episode int) string {
	return w.e.item(t, w.Request.ID, season, episode).Note
}
