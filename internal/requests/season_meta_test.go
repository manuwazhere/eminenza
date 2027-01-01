package requests

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/store"
)

// savedEpisodes are the episodes saved for a season of a request.
func (e *env) savedEpisodes(t *testing.T, id int64, season int) []int {
	t.Helper()
	eps, err := e.st.Episodes(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	var out []int
	for _, ep := range eps {
		if ep.Season == season {
			out = append(out, ep.Episode)
		}
	}
	return out
}

// episodeItems are the items of the episodes of a season, as "n:state".
func (e *env) episodeItems(t *testing.T, id int64, season int) []string {
	t.Helper()
	items, err := e.st.Items(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, it := range items {
		if it.Season == season && it.Episode > 0 {
			out = append(out, string(rune('0'+it.Episode))+":"+string(it.State))
		}
	}
	return out
}

// A season added to a request that was there, and
// completed, has its episodes read at once: the table of the seasons
// shows "di N" right away. Before, a completed request never read them
// (refreshShow stopped before the seasons), and the table said 0.
func TestAddedSeasonReadsItsEpisodesAtOnce(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.tmdb.seasons[1] = season(1, 3, "2025-01-01")
	e.tmdb.seasons[2] = season(2, 8, "2025-06-01")
	r := e.showRequest(t, 1)
	if got := e.savedEpisodes(t, r.ID, 1); got != nil {
		t.Fatalf("a new request saved episodes %v: its first reading is the scheduler's", got)
	}
	if err := e.st.SetCompleted(ctx, r.ID, time.Now()); err != nil {
		t.Fatal(err)
	}
	again, created, err := e.svc.Create(ctx, "tv", 7, []int{2})
	if err != nil || created || again.ID != r.ID {
		t.Fatalf("Create = %+v, %v, %v", again, created, err)
	}
	if got := e.savedEpisodes(t, r.ID, 2); !slices.Equal(got, []int{1, 2, 3, 4, 5, 6, 7, 8}) {
		t.Errorf("episodes of the added season = %v, want 1-8", got)
	}
	if got := e.savedEpisodes(t, r.ID, 1); got != nil {
		t.Errorf("season 1 = %v: only the added one is read", got)
	}

}

// The season cannot be read from TMDB: it is added all the same, with no
// episodes saved, and read later (refreshShow, readUnsaved).
func TestAddedSeasonNotReadable(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.tmdb.seasons[1] = season(1, 3, "2025-01-01")
	r := e.showRequest(t, 1)
	if _, _, err := e.svc.Create(ctx, "tv", 7, []int{2}); err != nil { // TMDB lists season 2 but does not give it
		t.Fatalf("Create: %v", err)
	}
	if it := e.item(t, r.ID, 2, 0); it.Season != 2 || it.State != store.StateRequested {
		t.Errorf("season 2 = %+v, want it added", it)
	}
	if got := e.savedEpisodes(t, r.ID, 2); got != nil {
		t.Errorf("episodes of season 2 = %v", got)
	}
}

// The episodes not found before a pack of their season do not stay so
// under it: the request is not "Non trovato" for episodes a pack covers
// already. Those sent stay.
func TestPackDropsTheEpisodesNotFound(t *testing.T) {
	t.Parallel()
	setup := func(t *testing.T) (*env, store.Request) {
		e := newEnv(t)
		e.tmdb.seasons[1] = season(1, 4, "2025-01-01")
		r := e.showRequest(t, 1)
		for n := 1; n <= 4; n++ {
			if err := e.st.SetItem(ctx, r.ID, 1, n, store.StateNotFound, "nessuna release accettata"); err != nil {
				t.Fatal(err)
			}
		}
		return e, r
	}
	t.Run("sent by a search", func(t *testing.T) {
		e, r := setup(t)
		e.ix.search = showIndexer([]indexer.Release{pack("ITA.1080p.WEB-DL.x264-GRP", gibs(16))}, nil)
		res, err := e.svc.ProcessItem(ctx, r.ID, 1, 0, false)
		if err != nil || res.Status != ItemSent {
			t.Fatalf("%+v, %v", res, err)
		}
		if got := e.episodeItems(t, r.ID, 1); got != nil {
			t.Errorf("episode items = %v, want none under the pack", got)
		}
	})
	t.Run("adopted, an episode sent before stays", func(t *testing.T) {
		e, r := setup(t)
		e.st.SetItem(ctx, r.ID, 1, 2, store.StateSent, "")
		err := e.st.Tx(ctx, func(tx *store.Store) error {
			return markAdopted(ctx, tx, r, AdoptTarget{Season: 1}, 4, "torrent adottato a mano")
		})
		if err != nil {
			t.Fatal(err)
		}
		if got := e.episodeItems(t, r.ID, 1); !slices.Equal(got, []string{"2:sent"}) {
			t.Errorf("episode items = %v, want only the one sent", got)
		}
		if it := e.item(t, r.ID, 1, 0); it.State != store.StateSent {
			t.Errorf("season = %+v", it)
		}
	})
	t.Run("a dry run drops nothing", func(t *testing.T) {
		e, r := setup(t)
		e.ix.search = showIndexer([]indexer.Release{pack("ITA.1080p.WEB-DL.x264-GRP", gibs(16))}, nil)
		if _, err := e.svc.ProcessItem(ctx, r.ID, 1, 0, true); err != nil && !errors.Is(err, ErrItemCovered) {
			t.Fatal(err)
		}
		if got := e.episodeItems(t, r.ID, 1); len(got) != 4 {
			t.Errorf("episode items = %v after a dry run", got)
		}
	})
}
