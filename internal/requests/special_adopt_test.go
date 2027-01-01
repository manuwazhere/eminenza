package requests

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/store"
)

// A torrent named S00E05 or S00E01E02 is adopted by hand as the specials it
// says: the target is read from the name, the grab is (0, first episode), the
// items (0, N) are sent and nothing else changes (no season item, no (0, 0),
// no schedule row of the show touched).
func TestAdoptSpecialByName(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name string
		eps  []int
	}{
		{"Serie.Finta.S00E05.ITA.1080p.WEB-DL.x264-GRP", []int{5}},
		{"Serie.Finta.S00E01E02.ITA.1080p.WEB-DL.x264-GRP", []int{1, 2}},
		{"Serie.Finta.S00E04-E06.ITA.1080p.WEB-DL.x264-GRP", []int{4, 5, 6}},
	} {
		t.Run(c.name, func(t *testing.T) {
			ctx := context.Background()
			e := specialShow(t)
			// A row of the schedule of an episode of season 1 stays as it is.
			if err := e.st.SaveSchedule(ctx, store.Schedule{RequestID: e.show.ID, Season: 1, Episode: 3, State: store.ScheduleActive, AnchorAt: e.now, NextAt: e.now}); err != nil {
				t.Fatal(err)
			}
			before := itemKeys(t, e.st, e.show.ID)
			h := e.ours(c.name, 0.3)
			plan, err := e.svc.PlanAdopt(ctx, AdoptRequest{RequestID: e.show.ID, Hash: h})
			if err != nil {
				t.Fatal(err)
			}
			tg := *plan.Target
			if !tg.IsSpecial() || tg.Season != 0 || !slices.Equal(tg.Episodes, c.eps) || tg.Movie() || tg.Pack() {
				t.Fatalf("target = %+v", tg)
			}
			if !strings.Contains(tg.String(), "speciale") || !strings.Contains(plan.Title, "S00E") {
				t.Errorf("target %q, title %q", tg, plan.Title)
			}
			for _, w := range plan.Warnings {
				if strings.Contains(w, "il nome del torrent") {
					t.Errorf("warning %q: the name says what the target says", w)
				}
			}
			if !slices.Equal(itemKeys(t, e.st, e.show.ID), before) {
				t.Fatal("the plan changed the items")
			}
			res, err := e.svc.Adopt(ctx, plan)
			if err != nil {
				t.Fatal(err)
			}
			if g := res.Grab; g.Season != 0 || g.Episode != c.eps[0] || g.Method != MethodAdopted || !slices.Equal(GrabEpisodes(g), c.eps) {
				t.Errorf("grab = %+v", g)
			}
			want := slices.Clone(before)
			for _, ep := range c.eps {
				want = append(want, [2]int{0, ep})
				if got := stateOf(t, e.st, e.show.ID, 0, ep); got != store.StateSent {
					t.Errorf("item (0,%d) = %q, want sent", ep, got)
				}
			}
			slices.SortFunc(want, func(a, b [2]int) int { return a[0]*1000 + a[1] - b[0]*1000 - b[1] })
			if got := itemKeys(t, e.st, e.show.ID); !slices.Equal(got, want) {
				t.Errorf("items = %v, want %v", got, want)
			}
			for _, n := range []int{1, 2} {
				if got := stateOf(t, e.st, e.show.ID, n, 0); got != store.StateRequested {
					t.Errorf("season %d = %q", n, got)
				}
			}
			sc, _ := e.st.Schedules(ctx, e.show.ID)
			if len(sc) != 1 || sc[0].Season != 1 || sc[0].Episode != 3 {
				t.Errorf("schedule = %+v, want the row of the episode untouched and none for a special", sc)
			}
			if r := mustRequest(t, e.st, e.show.ID); !r.CompletedAt.IsZero() {
				t.Error("completed_at set by a special")
			}
		})
	}
}

// What is not a special is refused: the name of a pack of specials, a name
// with episodes but no season, one that only says «Speciali»; the same by
// hand with no episodes; an episode the saved season 0 does not have; a
// target that does not say it is a special; a movie.
func TestAdoptSpecialRefusals(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e := specialShow(t)
	plan := func(name string, tg *AdoptTarget) error {
		t.Helper()
		_, err := e.svc.PlanAdopt(ctx, AdoptRequest{RequestID: e.show.ID, Hash: e.ours(name, 0.1), Target: tg})
		return err
	}
	for _, name := range []string{
		"Serie.Finta.S00.ITA.1080p.WEB-DL.x264-GRP",
		"Serie.Finta.Speciali.ITA.1080p.WEB-DL.x264-GRP",
		"Serie.Finta.Specials.1080p.WEB-DL.x264-GRP",
		"Serie.Finta.E05.ITA.1080p.WEB-DL.x264-GRP",
		"Serie.Finta.Ep.05.ITA.1080p.WEB-DL.x264-GRP",
		"Serie.Finta.ITA.1080p.WEB-DL.x264-GRP",
	} {
		if err := plan(name, nil); !errors.Is(err, ErrAdoptTarget) || !IsUserError(err) {
			t.Errorf("%s: err = %v, want ErrAdoptTarget", name, err)
		}
	}
	pack := &AdoptTarget{Season: 0, Kind: TargetSpecial}
	if err := plan("Serie.Finta.S00E05.ITA.1080p-AAA", pack); !errors.Is(err, ErrAdoptSpecialPack) || !errors.Is(err, ErrAdoptBadTarget) || !IsUserError(err) ||
		!strings.Contains(err.Error(), "una per una") {
		t.Errorf("pack of specials: err = %v", err)
	}
	if err := plan("Serie.Finta.S00E05.ITA.1080p-BBB", &AdoptTarget{}); !errors.Is(err, ErrAdoptSpecialPack) {
		t.Errorf("season 0 with nothing: err = %v", err)
	}
	if err := plan("Serie.Finta.S00E05.ITA.1080p-CCC", &AdoptTarget{Season: 0, Episodes: []int{5}}); !errors.Is(err, ErrAdoptBadTarget) {
		t.Errorf("season 0 with episodes but no marker: err = %v: a special says so itself", err)
	}
	if err := plan("Serie.Finta.S00E05.ITA.1080p-DDD", &AdoptTarget{Season: 1, Episodes: []int{5}, Kind: TargetSpecial}); !errors.Is(err, ErrAdoptBadTarget) {
		t.Errorf("special of season 1: err = %v", err)
	}
	if err := plan("Serie.Finta.S00E99.ITA.1080p-EEE", nil); !errors.Is(err, ErrAdoptBadTarget) || !strings.Contains(err.Error(), "99") {
		t.Errorf("special not in the saved season 0: err = %v", err)
	}
	if err := plan("Serie.Finta.S00E01.ITA.1080p-FFF", &AdoptTarget{Episodes: []int{1, 99}, Kind: TargetSpecial}); !errors.Is(err, ErrAdoptBadTarget) {
		t.Errorf("a list with an episode not saved: err = %v", err)
	}
	if err := plan("Serie.Finta.S00E01.ITA.1080p-GGG", &AdoptTarget{Episodes: []int{0}, Kind: TargetSpecial}); !errors.Is(err, ErrAdoptBadTarget) {
		t.Errorf("episode 0: err = %v", err)
	}

	// A show whose season 0 was never saved has no special to link.
	other := newAdoptEnv(t)
	_, err := other.svc.PlanAdopt(ctx, AdoptRequest{RequestID: other.show.ID, Hash: other.ours("Serie.Finta.S00E05.ITA.1080p-HHH", 0.1)})
	if !errors.Is(err, ErrAdoptBadTarget) {
		t.Errorf("season 0 not saved: err = %v", err)
	}
	// A title with no request has none either.
	_, err = e.svc.PlanAdoptForTitle(ctx, AdoptTitleRequest{Title: TitleRef{Kind: "tv", TMDBID: 99, Seasons: []int{1}}, Hash: e.ours("Serie.Finta.S00E05.ITA.1080p-III", 0.1),
		Target: &AdoptTarget{Episodes: []int{5}, Kind: TargetSpecial}})
	if err == nil {
		t.Error("a special for a title with no request was planned")
	}

	// A movie takes no special target, nor does the name S00E05 make one.
	if _, err := e.svc.PlanAdopt(ctx, AdoptRequest{RequestID: e.movie.ID, Hash: e.ours("Il.Nome.Della.Rosa.S00E05.1986.ITA-JJJ", 0.1),
		Target: &AdoptTarget{Episodes: []int{5}, Kind: TargetSpecial}}); !errors.Is(err, ErrAdoptBadTarget) {
		t.Errorf("movie with a special target: err = %v", err)
	}
	plan2, err := e.svc.PlanAdopt(ctx, AdoptRequest{RequestID: e.movie.ID, Hash: e.ours("Il.Nome.Della.Rosa.S00E05.1986.ITA-KKK", 0.1)})
	if err != nil {
		t.Fatal(err)
	}
	if tg := *plan2.Target; tg.IsSpecial() || !tg.Movie() {
		t.Errorf("the name of a movie made the target %+v", tg)
	}
	if got := itemKeys(t, e.st, e.show.ID); slices.Contains(got, [2]int{0, 0}) || slices.Contains(got, [2]int{0, 5}) {
		t.Errorf("a refused plan left items: %v", got)
	}
}

// A special adopted twice: the second torrent finds the item covered, and
// replaces the first only when asked. A special never covers the movie
// entry nor another special.
func TestAdoptSpecialCoveredAndReplaced(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e := specialShow(t)
	first := e.ours("Serie.Finta.S00E05.ITA.1080p.WEB-DL.x264-AAA", 0.2)
	if _, err := e.adopt(t, AdoptRequest{RequestID: e.show.ID, Hash: first}); err != nil {
		t.Fatal(err)
	}
	second := e.ours("Serie.Finta.S00E05.ITA.720p.WEB-DL.x264-BBB", 0.2)
	if _, err := e.svc.PlanAdopt(ctx, AdoptRequest{RequestID: e.show.ID, Hash: second}); !errors.Is(err, ErrAdoptCovered) {
		t.Fatalf("err = %v, want ErrAdoptCovered", err)
	}
	// Another special is free.
	other := e.ours("Serie.Finta.S00E06.ITA.720p.WEB-DL.x264-CCC", 0.2)
	if _, err := e.adopt(t, AdoptRequest{RequestID: e.show.ID, Hash: other}); err != nil {
		t.Fatalf("another special: %v", err)
	}
	// So is an episode of season 1 with the same number.
	ep := e.ours("Serie.Finta.S01E05.ITA.720p.WEB-DL.x264-DDD", 0.2)
	if _, err := e.adopt(t, AdoptRequest{RequestID: e.show.ID, Hash: ep}); err != nil {
		t.Fatalf("episode 5 of season 1: %v", err)
	}
	// Replace on request.
	res, err := e.adopt(t, AdoptRequest{RequestID: e.show.ID, Hash: second, Replace: true})
	if err != nil {
		t.Fatal(err)
	}
	if res.Grab.Season != 0 || res.Grab.Episode != 5 {
		t.Errorf("grab = %+v", res.Grab)
	}
	n := 0
	for _, g := range grabsOf2(t, e.st, e.show.ID) {
		if g.State == store.GrabReplaced {
			n++
			if g.InfoHash != first {
				t.Errorf("replaced %+v, want the first torrent", g)
			}
		}
	}
	if n != 1 {
		t.Errorf("%d grabs replaced, want 1", n)
	}
}

// The movie adopted by hand is as before: target without marker, grab and
// item (0, 0), and the name S00E05 does not make a special of it.
func TestAdoptMovieIsUnchanged(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e := newAdoptEnv(t)
	h := e.ours("Il.Nome.Della.Rosa.1986.1080p.BluRay.x264.ITA-GRP", 0.2)
	plan, err := e.svc.PlanAdopt(ctx, AdoptRequest{RequestID: e.movie.ID, Hash: h})
	if err != nil {
		t.Fatal(err)
	}
	if tg := *plan.Target; tg.IsSpecial() || !tg.Movie() || tg.String() != "film" || tg.AdoptFlags() != "" || tg.Season != 0 || len(tg.Episodes) != 0 {
		t.Errorf("target = %+v", tg)
	}
	res, err := e.svc.Adopt(ctx, plan)
	if err != nil {
		t.Fatal(err)
	}
	if res.Grab.Season != 0 || res.Grab.Episode != 0 || stateOf(t, e.st, e.movie.ID, 0, 0) != store.StateSent {
		t.Errorf("grab %+v, item %q", res.Grab, stateOf(t, e.st, e.movie.ID, 0, 0))
	}
	if got := itemKeys(t, e.st, e.movie.ID); !slices.Equal(got, [][2]int{{0, 0}}) {
		t.Errorf("items = %v", got)
	}
	// A show adopted by season and by episodes, as before.
	ep := e.ours("Serie.Finta.S01E02.ITA.1080p.WEB-DL.x264-GRP", 0.2)
	if r, err := e.adopt(t, AdoptRequest{RequestID: e.show.ID, Hash: ep}); err != nil || r.Grab.Season != 1 || r.Grab.Episode != 2 {
		t.Fatalf("episode: %+v, %v", r.Grab, err)
	}
	if got := stateOf(t, e.st, e.show.ID, 1, 0); got != store.StatePartial {
		t.Errorf("season 1 = %q, want partial", got)
	}
}

// Season 0 of a show has no season-level state: adopting specials never
// writes (0, 0), never makes a season partial, and the request does not wait
// for a special to be done.
func TestSpecialsNeverMakeSeasonZeroState(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e := specialShow(t)
	for _, name := range []string{
		"Serie.Finta.S00E01.ITA.1080p-AAA", "Serie.Finta.S00E02E03.ITA.1080p-BBB", "Serie.Finta.S00E04-E06.ITA.1080p-CCC",
	} {
		if _, err := e.adopt(t, AdoptRequest{RequestID: e.show.ID, Hash: e.ours(name, 0.2)}); err != nil {
			t.Fatal(name, err)
		}
	}
	items, _ := e.st.Items(ctx, e.show.ID)
	for _, it := range items {
		if it.Season == 0 && it.Episode == 0 {
			t.Errorf("season-level item of season 0: %+v", it)
		}
		if it.Season == 0 && it.State != store.StateSent {
			t.Errorf("special %+v not sent", it)
		}
	}
	// All the specials are sent and season 1 is not: the request is not done,
	// and nothing about season 1 moved.
	if got := stateOf(t, e.st, e.show.ID, 1, 0); got != store.StateRequested {
		t.Errorf("season 1 = %q", got)
	}
	if done, err := Done(ctx, e.st, mustRequest(t, e.st, e.show.ID)); err != nil || done {
		t.Errorf("Done = %v, %v", done, err)
	}
}

// The suggestion for an orphan torrent named S00E05 is a special, and the
// flags to adopt it say season 0 with the episodes.
func TestOrphanSuggestionOfASpecial(t *testing.T) {
	t.Parallel()
	sg := AdoptTarget{Episodes: []int{5}, Kind: TargetSpecial}
	if got := sg.AdoptFlags(); got != "-season 0 -episodes 5" {
		t.Errorf("flags = %q", got)
	}
	if got := (AdoptTarget{}).AdoptFlags(); got != "" {
		t.Errorf("movie flags = %q", got)
	}
}
