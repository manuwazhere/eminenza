package requests

import (
	"context"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/store"
)

// askEverySeason adds seasons 2-4 to the request of a DuckTales env: the
// pack has nothing outside it.
func askEverySeason(t *testing.T, e *monitorEnv) {
	t.Helper()
	ctx := context.Background()
	if err := e.st.Tx(ctx, func(tx *store.Store) error {
		return tx.AddItems(ctx, e.req.ID, []store.Item{{Season: 2}, {Season: 3}, {Season: 4}})
	}); err != nil {
		t.Fatal(err)
	}
}

// A request of season 1 only, a pack in absolute numbering whose automatic
// matching puts episodes in seasons 2-4: the round does not
// apply it (K4a). The import stays failed, saying so, and stays so at the
// next round; «Importa la stagione 1» still imports season 1 alone.
func TestAbsoluteAutoMatchOutsideTheRequestWaits(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e, _, _ := newDuckMatchEnv(t, nil)
	g := e.check(t).Checks[0].Grab
	for range 2 {
		e.svc.MatchPending(ctx)
		x := e.grabs(t)[0]
		if x.State != store.GrabImportFailed || !OutsideSeasons(x.Note) ||
			x.Note != "import non riuscito: il torrent ha anche le stagioni 2, 3 e 4, che non sono nella richiesta: apri «Risolvi…» per prenderle o per importare solo la stagione 1" {
			t.Fatalf("grab after the round = %+v", x)
		}
		if _, how := e.duckMap(t); how != "" {
			t.Fatalf("map saved on its own: %q", how)
		}
	}
	plan, err := e.svc.PlanFailed(ctx, e.req.ID, g.ID, FailedMatch)
	if err != nil {
		t.Fatal(err)
	}
	if plan.Problem != "" || !plan.Match.Plan.Auto {
		t.Fatalf("plan = %+v", plan)
	}
	if _, err := e.svc.DoFailed(ctx, plan); err != nil {
		t.Fatal(err)
	}
	if x := e.check(t).Checks[0].Grab; x.State != store.GrabImported || !strings.Contains(x.Note, "65 file importati") {
		t.Fatalf("grab = %+v", x)
	}
}

// A pack named for several seasons with SxxEyy files, on a request of
// season 1 only: today's import took season 1 and left the rest; now it
// stops before placing anything (K4a), and «Riprova l'import» from
// «Risolvi…» takes season 1 alone, with no stop.
func TestImportOfANamedPackStopsForSeasonsOutside(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e := newPackEnvNamed(t, "Serie Finta S01-S02 1080p WEB-DL ITA")
	withLibrary(t, e, map[string]int{
		"Serie Finta S01-S02/Serie Finta S01E01.mkv": 100,
		"Serie Finta S01-S02/Serie Finta S01E02.mkv": 100,
		"Serie Finta S01-S02/Serie Finta S01E03.mkv": 100,
		"Serie Finta S01-S02/Serie Finta S02E01.mkv": 100,
	})
	g := e.check(t).Checks[0].Grab
	if g.State != store.GrabImportFailed || g.Note != "import non riuscito: il torrent ha anche la stagione 2, che non è nella richiesta: apri «Risolvi…» per prenderle o per importare solo la stagione 1" {
		t.Fatalf("grab = %+v", g)
	}
	if imps, err := e.st.Imports(ctx, e.req.ID); err != nil || len(imps) != 0 {
		t.Fatalf("imports = %+v, %v", imps, err)
	}
	plan, err := e.svc.PlanFailed(ctx, e.req.ID, g.ID, FailedRetry)
	if err != nil {
		t.Fatal(err)
	}
	if plan.Problem != "" || len(plan.Files) != 3 {
		t.Fatalf("plan = %+v", plan)
	}
	if _, err := e.svc.DoFailed(ctx, plan); err != nil {
		t.Fatal(err)
	}
	if x := e.check(t).Checks[0].Grab; x.State != store.GrabImported || !strings.Contains(x.Note, "3 file importati") {
		t.Fatalf("grab = %+v", x)
	}
}

// With season 2 in the request the import of season 1 goes as before.
func TestImportOfANamedPackWithEverySeasonAsked(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e := newPackEnvNamed(t, "Serie Finta S01-S02 1080p WEB-DL ITA")
	if err := e.st.Tx(ctx, func(tx *store.Store) error { return tx.AddItems(ctx, e.req.ID, []store.Item{{Season: 2}}) }); err != nil {
		t.Fatal(err)
	}
	// One episode a season: the pack has all of it.
	seasons := e.svc.TMDB.(*fakeTMDB).seasons
	one := seasons[1]
	one.Episodes = one.Episodes[:1]
	seasons[1] = one
	if err := e.st.ReplaceSeason(ctx, e.req.ID, 1, one.Episodes[0].AirDate, []store.Episode{{Season: 1, Episode: 1, AirDate: one.Episodes[0].AirDate}}, e.now); err != nil {
		t.Fatal(err)
	}
	withLibrary(t, e, map[string]int{
		"Serie Finta S01-S02/Serie Finta S01E01.mkv": 100,
		"Serie Finta S01-S02/Serie Finta S02E01.mkv": 100,
	})
	if x := e.check(t).Checks[0].Grab; x.State != store.GrabImported || !strings.Contains(x.Note, "1 file importati") && !strings.Contains(x.Note, "1 file importato") {
		t.Fatalf("grab = %+v", x)
	}
}
