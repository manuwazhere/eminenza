package requests

import (
	"errors"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/tmdb"
)

// specialsEnv is a show with season 1 asked for and season 0 saved (episodes
// 4 and 5, the fifth called «Il Natale»), as the metadata of S1 leaves it.
func specialsEnv(t *testing.T) (*env, store.Request) {
	t.Helper()
	e := newEnv(t)
	e.tmdb.seasons[1] = season(1, 3, "2025-01-01")
	e.tmdb.seasons[0] = tmdb.Season{Number: 0, Name: "Speciali", Episodes: []tmdb.Episode{
		{Number: 4, Name: "", Runtime: 50},
		{Number: 5, Name: "Il Natale", Runtime: 50},
	}}
	r := e.showRequest(t, 1)
	eps := []store.Episode{{RequestID: r.ID, Season: 0, Episode: 4}, {RequestID: r.ID, Season: 0, Episode: 5}}
	if err := e.st.ReplaceSeason(ctx, r.ID, 0, time.Time{}, eps, today); err != nil {
		t.Fatal(err)
	}
	return e, r
}

func (e *env) queriesSnapshot() []indexer.Query {
	e.ix.mu.Lock()
	defer e.ix.mu.Unlock()
	return append([]indexer.Query(nil), e.ix.queries...)
}

// ResearchItem has no season 0: a special is searched by hand in «Cerca
// torrent», never from the search again of the list (S2 is gone).
func TestResearchItemSeasonZeroCases(t *testing.T) {
	t.Parallel()
	e, r := specialsEnv(t)
	e.ix.search = func(q indexer.Query) []indexer.Release { return nil }
	for _, c := range []struct{ season, episode int }{{0, 0}, {0, 99}, {-1, 1}, {-1, 0}} {
		if _, err := e.svc.ResearchItem(ctx, r.ID, c.season, c.episode); !errors.Is(err, ErrNoSuchItem) {
			t.Errorf("(%d,%d): err = %v, want ErrNoSuchItem", c.season, c.episode, err)
		}
	}
	if len(e.queriesSnapshot()) != 0 {
		t.Errorf("a refused entry was searched: %+v", e.queriesSnapshot())
	}
	if _, err := e.svc.ResearchItem(ctx, r.ID, 0, 5); !errors.Is(err, ErrNoSuchItem) {
		t.Errorf("(0,5) of a show with the special saved: err = %v, want ErrNoSuchItem", err)
	}
	if len(e.queriesSnapshot()) != 0 {
		t.Errorf("a special was searched: %+v", e.queriesSnapshot())
	}

	m := e.movieRequest(t)
	if _, err := e.svc.ResearchItem(ctx, m.ID, 0, 5); !errors.Is(err, ErrNoSuchItem) {
		t.Errorf("a movie (0,5): err = %v", err)
	}
}

// «Cerca ora» on the whole request and the search of an item never search a
// special, and ProcessItem has no such item.
func TestProcessNeverSearchesASpecial(t *testing.T) {
	t.Parallel()
	e, r := specialsEnv(t)
	e.ix.search = func(q indexer.Query) []indexer.Release { return nil }
	if err := e.st.SetItem(ctx, r.ID, 0, 5, store.StateRequested, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Process(ctx, r.ID, false); err != nil {
		t.Fatal(err)
	}
	for _, q := range e.queriesSnapshot() {
		if q.Season == 0 {
			t.Errorf("Process searched a special: %+v", q)
		}
	}
	if _, err := e.svc.ProcessItem(ctx, r.ID, 0, 5, false); !errors.Is(err, ErrNoSuchItem) {
		t.Errorf("ProcessItem(0,5): err = %v, want ErrNoSuchItem", err)
	}
}
