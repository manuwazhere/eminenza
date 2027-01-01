package requests

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/store"
)

// nudeDuck is a request of season 1 only, the DuckTales pack linked by
// hand with the bare name of its torrent as the title of the grab, its
// import failed and the round passed.
func nudeDuck(t *testing.T, rename map[string]string, every bool) (*monitorEnv, store.Grab) {
	t.Helper()
	ctx := context.Background()
	e, ft, _ := newDuckMatchEnvNamed(t, "DuckTales", rename)
	for i, sn := range ft.show.Seasons {
		ft.show.Seasons[i].EpisodeCount = len(ft.seasons[sn.Number].Episodes)
	}
	if every {
		askEverySeason(t, e)
	}
	e.check(t)
	e.svc.MatchPending(ctx)
	return e, e.grabs(t)[0]
}

// The bare name, files 001-100 matched on their own in S1-S4: «Prendi la
// serie completa» is there, with seasons 2-4 to add and the matching in the
// plan (one click), and its confirmation imports the 100 files (K4b).
func TestSeriesFromTheMatchingOfABareName(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e, g := nudeDuck(t, nil, false)
	if !OutsideSeasons(g.Note) {
		t.Fatalf("grab = %+v", g)
	}
	ch, err := e.svc.ChoicesFailed(ctx, e.req.ID, g.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(ch.Choices, func(c FailedChoice) bool { return c.Action == FailedSeries && c.Unavailable == "" }) {
		t.Fatalf("choices = %+v", ch.Choices)
	}
	sp := ch.Series.Series
	if sp.Range() != "S01-S04" || !sp.Matched() || !slices.Equal(ch.Scope.Outside, []int{2, 3, 4}) {
		t.Fatalf("series = %+v, scope %+v", sp, ch.Scope)
	}
	plan, err := e.svc.PlanFailed(ctx, e.req.ID, g.ID, FailedSeries)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.DoFailed(ctx, plan); err != nil {
		t.Fatal(err)
	}
	e.check(t)
	files := map[int]string{1: "65 file importati", 2: "10 file importati", 3: "18 file importati", 4: "7 file importati"}
	gs := e.grabs(t)
	if len(gs) != 4 {
		t.Fatalf("grabs = %+v", gs)
	}
	for _, x := range gs {
		if x.State != store.GrabImported || !strings.Contains(x.Note, files[x.Season]) {
			t.Errorf("grab of season %d = %+v", x.Season, x)
		}
	}
}

// A matching to check (a title differs): the whole series is there, without
// the matching in its plan (no one click).
func TestSeriesFromAMatchingToCheck(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e, g := nudeDuck(t, map[string]string{"DVD1/DuckTales 013 - Il mistero del fantasma.mp4": "DVD1/DuckTales 013 - Tutt'altra storia.mp4"}, false)
	ch, err := e.svc.ChoicesFailed(ctx, e.req.ID, g.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(ch.Choices, func(c FailedChoice) bool { return c.Action == FailedSeries && c.Unavailable == "" }) {
		t.Fatalf("choices = %+v", ch.Choices)
	}
	if sp := ch.Series.Series; sp.Range() != "S01-S04" || sp.Matched() {
		t.Fatalf("series = %+v", sp)
	}
}

// Every season of the files in the request: no whole series to take.
func TestNoSeriesWhenTheMatchingStaysInTheRequest(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e, _, _ := newDuckMatchEnvNamed(t, "DuckTales", nil)
	askEverySeason(t, e)
	g := e.check(t).Checks[0].Grab
	ch, err := e.svc.ChoicesFailed(ctx, e.req.ID, g.ID)
	if err != nil {
		t.Fatal(err)
	}
	if slices.ContainsFunc(ch.Choices, func(c FailedChoice) bool { return c.Action == FailedSeries }) || ch.Series != nil {
		t.Fatalf("choices = %+v, series %+v", ch.Choices, ch.Series)
	}
}
