package requests

import (
	"errors"
	"slices"
	"testing"

	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/tmdb"
)

// A pack of two seasons of which only the first is asked, imported by the titles:
// the season 2, whose names say everything, is asked for later and comes from the
// torrent that is still there (finding R6). A matching saved before is the same: it
// has no row of the season 2.
func otherSeasonAsked(t *testing.T, order ...int) *namedWorld {
	t.Helper()
	w := newNamedWorld(t, 3, 3)
	w.tmdbTitled(t, true)
	files := []namedFile{numbered(1, 2), numbered(2, 1), numbered(3, 3)}
	for i, real := range order {
		title := []string{"Vecchi.rancori", "Cenere", "Doppio.gioco"}[real-1]
		files = append(files, namedFile{"Serie.Finta.S02E0" + string(rune('1'+i)) + "." + title + ".mkv", []int{real}, 1})
	}
	plan, err := w.adoptPlan(t, "Serie.Finta.S01-S02.1080p.WEB-DL.x264.ITA-H", &AdoptTarget{Season: 1})
	if err != nil {
		t.Fatal(err)
	}
	w.files[plan.InfoHash] = files
	if _, err := w.svc.Adopt(ctx, plan); err != nil {
		t.Fatal(err)
	}
	w.arrive(t)
	if g := w.grabOf(t, "H"); !OutsideSeasons(g.Note) {
		t.Fatalf("setup: %s, %q", g.State, g.Note)
	}
	retry, err := w.svc.PlanFailed(ctx, w.req.ID, w.grabOf(t, "H").ID, FailedRetry) // «Importa solo la stagione 1»
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("the plan of «Importa solo la stagione 1»: %q", retry.Problem)
	if _, err := w.svc.DoFailed(ctx, retry); err != nil {
		t.Fatal(err)
	}
	w.check(t)
	if g := w.grabOf(t, "H"); !TitlesApart(g.Note) {
		t.Fatalf("setup: %s, %q", g.State, g.Note)
	}
	p, err := w.svc.PlanFailed(ctx, w.req.ID, w.grabOf(t, "H").ID, FailedTitles)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Match.Unknown) > 0 || !slices.Equal(p.Match.ByName, []int{2}) || len(p.Match.Plan.Best.Rows) != 6 {
		t.Errorf("the plan by the titles: unknown %q, by name %v, %d rows", p.Match.Unknown, p.Match.ByName, len(p.Match.Plan.Best.Rows))
	}
	if _, err := w.svc.DoFailed(ctx, p); err != nil {
		t.Fatal(err)
	}
	w.check(t)
	w.all(t, "1-3")
	w.right(t)

	// The season 2 is asked for: TMDB has it, and its titles are read.
	f := w.svc.TMDB.(*groupsTMDB)
	sd := tmdb.Season{Number: 2}
	var eps []store.Episode
	titles := map[int][2]string{}
	for i, title := range []string{"Vecchi rancori", "Cenere", "Doppio gioco"} {
		air := w.now.AddDate(0, 0, -30)
		sd.Episodes = append(sd.Episodes, tmdb.Episode{Number: i + 1, Name: title, AirDate: air, Runtime: 50})
		eps = append(eps, store.Episode{Season: 2, Episode: i + 1, AirDate: air, Runtime: 50, Title: title})
		titles[i+1] = [2]string{title, ""}
	}
	f.seasons[2], f.show.Seasons = sd, append(f.show.Seasons, tmdb.SeasonSummary{Number: 2, EpisodeCount: 3})
	if err := w.st.Tx(ctx, func(tx *store.Store) error { return tx.AddItems(ctx, w.req.ID, []store.Item{{Season: 2}}) }); err != nil {
		t.Fatal(err)
	}
	if err := w.st.ReplaceSeason(ctx, w.req.ID, 2, eps[0].AirDate, eps, w.now); err != nil {
		t.Fatal(err)
	}
	if err := w.st.SetTitles(ctx, w.req.ID, 2, titles); err != nil {
		t.Fatal(err)
	}
	if _, err := w.svc.Process(ctx, w.req.ID, false); err != nil && !errors.Is(err, ErrAlreadySent) {
		t.Fatal(err)
	}
	w.check(t)
	w.check(t)
	return w
}

func TestTheOtherSeasonOfAPackImportedByTheTitles(t *testing.T) {
	t.Parallel()
	w := otherSeasonAsked(t, 1, 2, 3)
	if got := episodeRanges(w.shown(t, 2)); got != "1-3" {
		for _, g := range w.ofSeason(t, 2) {
			t.Errorf("the season 2 has %q: %s %s, %q", got, g.Method, g.State, g.Note)
		}
	}
	w.right(t)
}

// Its titles are read then: when it is in another order too, the person is asked,
// and nothing enters by the number alone.
func TestTheOtherSeasonInAnotherOrderToo(t *testing.T) {
	t.Parallel()
	w := otherSeasonAsked(t, 2, 1, 3)
	grabs := w.ofSeason(t, 2)
	if got := w.shown(t, 2); len(got) != 0 || len(grabs) != 1 || !TitlesApart(grabs[0].Note) {
		t.Errorf("the season 2 has %v, downloads %+v", got, grabs)
	}
}

func (w *namedWorld) ofSeason(t *testing.T, season int) []store.Grab {
	t.Helper()
	grabs, err := w.st.Grabs(ctx, w.req.ID)
	if err != nil {
		t.Fatal(err)
	}
	return slices.DeleteFunc(grabs, func(g store.Grab) bool { return g.Season != season })
}
