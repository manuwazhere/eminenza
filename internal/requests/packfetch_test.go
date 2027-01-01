package requests

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/store"
)

// notFetchedSeason is a season over whose two accepted packs come from an
// indexer that does not give the file (MagnetoDue
// through Prowlarr), and whose episodes would be found one by one.
func notFetchedSeason(t *testing.T) (*resendEnv, []indexer.Release) {
	t.Helper()
	e := &resendEnv{env: newEnv(t), clock: time.Now()}
	e.svc.Now = func() time.Time { return e.clock }
	e.svc.SendMaxAge = 6 * time.Hour
	e.tmdb.seasons[1] = season(1, 3, "2025-01-01")
	packs := []indexer.Release{pack("ITA.1080p.WEB-DL.x264-AAA", gibs(12)), pack("ITA.1080p.WEB-DL.x265-BBB", gibs(8))}
	for i := range packs {
		packs[i].Indexer = "MagnetoDue"
	}
	eps := map[int][]indexer.Release{}
	for n := 1; n <= 3; n++ {
		eps[n] = []indexer.Release{goodEpisode(n)}
	}
	e.ix.search = showIndexer(packs, eps)
	e.ix.failTitle = map[string]bool{packs[0].Title: true, packs[1].Title: true}
	e.req = e.showRequest(t, 1)
	return e, packs
}

// The packs of a season found and not fetched: the season waits for them,
// tried again at the time the scheduler says, and no episode is searched.
// Before, the episodes were searched at once (8 searches, 12 minutes, on
// 24 November) and the search said «Nessuna release trovata».
func TestSeasonWaitsForItsPacksNotFetched(t *testing.T) {
	t.Parallel()
	e, _ := notFetchedSeason(t)
	retryAt := e.clock.Add(10 * time.Minute)
	var told []string
	e.svc.PackNotFetched = func(_ context.Context, id int64, season int, note string) (time.Time, bool) {
		told = append(told, note)
		return retryAt, true
	}
	res, err := e.svc.Process(ctx, e.req.ID, false)
	if err != nil {
		t.Fatal(err)
	}
	if e.searches() != 1 {
		t.Errorf("searches = %d, want the pack only", e.searches())
	}
	want := "2 pacchetti trovati, ma MagnetoDue non ha dato il file del torrent"
	if len(told) != 1 || told[0] != want {
		t.Errorf("told the scheduler %q, want %q", told, want)
	}
	o := res.Outcomes[0]
	if o.NotFetched != 2 || len(o.From) != 1 || o.From[0] != "MagnetoDue" || !o.RetryAt.Equal(retryAt) || o.State != store.StateChosen {
		t.Errorf("outcome = %+v", o)
	}
	if it := e.item(t, e.req.ID, 1, 0); it.State != store.StateChosen || it.Note != want+": riprovo alle "+retryAt.Local().Format("15:04") {
		t.Errorf("season = %+v", it)
	}
	if gs := grabsOf(t, e.env, e.req.ID); len(gs) != 0 {
		t.Errorf("grabs = %+v", gs)
	}
}

// The tries are over (or there is no scheduler): the episodes are
// searched, as before.
func TestSeasonSearchesTheEpisodesWhenThePackTriesAreOver(t *testing.T) {
	t.Parallel()
	for name, hook := range map[string]func(context.Context, int64, int, string) (time.Time, bool){
		"tries over":   func(context.Context, int64, int, string) (time.Time, bool) { return time.Time{}, false },
		"no scheduler": nil,
	} {
		t.Run(name, func(t *testing.T) {
			e, _ := notFetchedSeason(t)
			e.svc.PackNotFetched = hook
			res, err := e.svc.Process(ctx, e.req.ID, false)
			if err != nil {
				t.Fatal(err)
			}
			if e.searches() != 4 {
				t.Errorf("searches = %d, want the pack and the 3 episodes", e.searches())
			}
			if o := res.Outcomes[0]; o.NotFetched != 0 || len(o.Picks) != 3 {
				t.Errorf("outcome = %+v", o)
			}
		})
	}
}

// The scheduler tries the pack again from the saved list: only the files of
// the saved packs are fetched, no search. Still not fetched: one more try
// for the scheduler to count; fetched: sent.
func TestPackTriedAgainFromTheSavedList(t *testing.T) {
	t.Parallel()
	setup := func(t *testing.T) (*resendEnv, []indexer.Release) {
		e, packs := notFetchedSeason(t)
		e.svc.PackNotFetched = func(context.Context, int64, int, string) (time.Time, bool) {
			return e.clock.Add(10 * time.Minute), true
		}
		if _, err := e.svc.Process(ctx, e.req.ID, false); err != nil {
			t.Fatal(err)
		}
		// The scheduler has read the season: the retry takes it from there.
		var eps []store.Episode
		for _, x := range e.tmdb.seasons[1].Episodes {
			eps = append(eps, store.Episode{RequestID: e.req.ID, Season: 1, Episode: x.Number, AirDate: x.AirDate, Runtime: x.Runtime})
		}
		if err := e.st.ReplaceSeason(ctx, e.req.ID, 1, day("2025-01-01"), eps, e.clock); err != nil {
			t.Fatal(err)
		}
		e.sync(t, 1, 0)
		e.setRow(t, 1, 0, ResultNotFetched)
		e.ix.mu.Lock()
		e.ix.queries = nil
		e.ix.mu.Unlock()
		e.advance(10 * time.Minute)
		return e, packs
	}
	t.Run("still not fetched", func(t *testing.T) {
		e, _ := setup(t)
		res, err := e.svc.ProcessItem(ctx, e.req.ID, 1, 0, false)
		if err != nil || res.Status != ItemChosen || !errors.Is(res.Err, ErrNotFetched) || res.Note != "2 pacchetti trovati, ma MagnetoDue non ha dato il file del torrent" {
			t.Fatalf("%+v, %v", res, err)
		}
		if e.searches() != 0 {
			t.Errorf("searches = %d, want none", e.searches())
		}
	})
	t.Run("fetched now", func(t *testing.T) {
		e, packs := setup(t)
		delete(e.ix.failTitle, packs[1].Title)
		res, err := e.svc.ProcessItem(ctx, e.req.ID, 1, 0, false)
		if err != nil || res.Status != ItemSent || res.Pick == nil || res.Pick.Release.Title != packs[1].Title {
			t.Fatalf("%+v, %v", res, err)
		}
		if e.searches() != 0 {
			t.Errorf("searches = %d, want none", e.searches())
		}
		if it := e.item(t, e.req.ID, 1, 0); it.State != store.StateSent {
			t.Errorf("season = %+v", it)
		}
	})
	t.Run("the packs gone from the list: a search", func(t *testing.T) {
		e, _ := setup(t)
		found, err := e.st.Found(ctx, e.req.ID, 1, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range found {
			if err := e.st.Discard(ctx, e.req.ID, f.ReleaseID, f.Title, "test"); err != nil {
				t.Fatal(err)
			}
		}
		e.svc.ProcessItem(ctx, e.req.ID, 1, 0, false)
		if e.searches() != 1 {
			t.Errorf("searches = %d, want one", e.searches())
		}
	})
}

// The note of a lookup whose accepted releases were not fetched says so,
// not «nessuna release accettata» (review of 21 November,
// note 6).
func TestNoPickNoteNotFetched(t *testing.T) {
	t.Parallel()
	l := lookup{tries: sendTries{notFetched: 2, from: []string{"MagnetoDue", "Alfa"}}}
	want := "2 release accettate ma non scaricabili (MagnetoDue e Alfa non hanno dato il file): si riprova alla prossima ricerca"
	if got := noPickNote(l); got != want {
		t.Errorf("note = %q\nwant %q", got, want)
	}
	if got := noPickNote(lookup{tries: sendTries{notFetched: 1, more: true}}); !strings.HasPrefix(got, "1 release accettata ma non scaricabile (l'indexer") || !strings.HasSuffix(got, "e si provano le successive") {
		t.Errorf("note = %q", got)
	}
}
