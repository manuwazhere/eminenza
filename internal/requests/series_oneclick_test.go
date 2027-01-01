package requests

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/store"
)

// duckSeriesEnvRenamed is duckSeriesEnv with files renamed (rename as in
// newDuckMatchEnv).
func duckSeriesEnvRenamed(t *testing.T, rename map[string]string) (*monitorEnv, *groupsTMDB, store.Grab) {
	t.Helper()
	e, ft, _ := newDuckMatchEnv(t, rename)
	for i, sn := range ft.show.Seasons {
		ft.show.Seasons[i].EpisodeCount = len(ft.seasons[sn.Number].Episodes)
	}
	g := e.check(t).Checks[0].Grab
	if g.State != store.GrabImportFailed {
		t.Fatalf("grab = %+v", g)
	}
	return e, ft, g
}

// «Prendi la serie completa» on the failed import of a pack in absolute
// numbering whose matching is automatic saves the matching in the same
// confirmation (message 403, step 4): the next check of the downloads
// imports every season, with no failed import in between and no round of
// the matching.
func TestSeriesTakenWithItsMatchingInOneClick(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e, _, g := duckSeriesEnvRenamed(t, nil)
	plan, err := e.svc.PlanFailed(ctx, e.req.ID, g.ID, FailedSeries)
	if err != nil {
		t.Fatal(err)
	}
	if plan.Problem != "" || plan.Match == nil || plan.Series == nil || !plan.Series.Matched() || plan.Match.Files != 100 {
		t.Fatalf("plan = %+v", plan)
	}
	if _, how := e.duckMap(t); how != "" {
		t.Fatalf("map saved by the plan: %q", how)
	}
	if _, err := e.svc.DoFailed(ctx, plan); err != nil {
		t.Fatal(err)
	}
	if rows, how := e.duckMap(t); how != store.MapAuto || len(rows) != 100 {
		t.Fatalf("map after the confirmation: how %q, %d rows", how, len(rows))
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
	evs, err := e.st.Events(ctx, e.req.ID)
	if err != nil {
		t.Fatal(err)
	}
	count := map[string]int{}
	for _, ev := range evs {
		count[ev.Kind]++
	}
	if count[EventAbsoluteMatched] != 1 || count[EventSeriesTaken] != 1 || count[EventCompleted] != 1 {
		t.Errorf("events = %v", count)
	}
}

// A matching that is not automatic (a title differs) is not in the plan of
// the whole series: the confirmation does what it did before, and the
// matching comes after, from «Risolvi…».
func TestSeriesTakenWithAMatchingToCheckAsBefore(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e, _, g := duckSeriesEnvRenamed(t, map[string]string{"DVD1/DuckTales 013 - Il mistero del fantasma.mp4": "DVD1/DuckTales 013 - Tutt'altra storia.mp4"})
	plan, err := e.svc.PlanFailed(ctx, e.req.ID, g.ID, FailedSeries)
	if err != nil {
		t.Fatal(err)
	}
	if plan.Problem != "" || plan.Match != nil || plan.Series == nil || plan.Series.Matched() || !plan.Series.Absolute {
		t.Fatalf("plan = %+v", plan)
	}
	if _, err := e.svc.DoFailed(ctx, plan); err != nil {
		t.Fatal(err)
	}
	if _, how := e.duckMap(t); how != "" {
		t.Fatalf("map saved: %q", how)
	}
	e.check(t)
	for _, x := range e.grabs(t) {
		if x.State != store.GrabImportFailed || !awaitsMatching(x.Note) {
			t.Errorf("grab of season %d = %+v", x.Season, x)
		}
	}
}

// The matching of the plan changes before the confirmation (a title on
// TMDB): nothing is done, no season added, no matching saved.
func TestSeriesTakenMatchingChangedMeanwhile(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e, ft, g := duckSeriesEnvRenamed(t, nil)
	plan, err := e.svc.PlanFailed(ctx, e.req.ID, g.ID, FailedSeries)
	if err != nil {
		t.Fatal(err)
	}
	if plan.Match == nil {
		t.Fatalf("plan = %+v", plan)
	}
	ft.seasons[1].Episodes[12].Name = "Tutt'altra storia"
	if _, err := e.svc.DoFailed(ctx, plan); !errors.Is(err, ErrFailedChanged) {
		t.Fatalf("err = %v, want ErrFailedChanged", err)
	}
	if _, how := e.duckMap(t); how != "" {
		t.Errorf("map saved: %q", how)
	}
	if gs := e.grabs(t); len(gs) != 1 || gs[0].State != store.GrabImportFailed {
		t.Errorf("grabs = %+v", gs)
	}
	for n := 2; n <= 4; n++ {
		if _, err := itemOf(e.st, e.req.ID, n, 0); err == nil {
			t.Errorf("season %d added", n)
		}
	}
}
