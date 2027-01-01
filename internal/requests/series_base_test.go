package requests

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/manuwazhere/eminenza/internal/store"
)

// «Prendi la serie completa» on a failed import that was to take the place of
// what is in the library: it still does, as it was confirmed, and nothing stays
// twice (message 562, 3). When that is not so any more, it says it and asks.
func TestSeriesFromAFailedReplacement(t *testing.T) {
	t.Parallel()
	for _, changed := range []bool{false, true} {
		e, _, tv, g := duckSeriesEnv(t)
		season := g.Season
		_, olds := oldDownload(t, e, "DuckTales.S01.ITA.DVDRip", store.GrabImported, season)
		// The failed one came after it.
		if err := e.st.DeleteGrab(ctx, g.ID); err != nil {
			t.Fatal(err)
		}
		g, err := e.st.AddGrab(ctx, g)
		if err != nil {
			t.Fatal(err)
		}
		dir := filepath.Join(tv, "Serie Finta (2026) [tmdbid-300]", "Season 01")
		lib := filepath.Join(dir, "Serie Finta (2026) - S01E01.avi")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(lib, []byte("vecchio"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := e.st.AddImport(ctx, store.Import{RequestID: e.req.ID, GrabID: olds[0].ID, Season: season, Episode: 1, Source: "/downloads/x/e01.avi", Dest: lib, Method: "hardlink", Size: 7}); err != nil {
			t.Fatal(err)
		}
		confirmed := []string{lib}
		if changed {
			confirmed = []string{lib + ".other"}
		}
		if err := e.st.SaveReplacement(ctx, e.req.ID, g.ID, olds[0].ID, confirmed); err != nil {
			t.Fatal(err)
		}
		plan := seriesPlanOf(t, e, g)
		if plan.Problem != "" {
			t.Fatalf("problem %q", plan.Problem)
		}
		res, err := e.svc.DoFailed(ctx, plan)
		if err != nil {
			t.Fatal(err)
		}
		for range 3 {
			e.check(t)
			e.svc.MatchPending(ctx)
		}
		e.check(t)
		base, old := grabByID(t, e, g.ID), grabByID(t, e, olds[0].ID)
		_, there := os.Stat(lib)
		if changed {
			if base.State != store.GrabImportFailed || base.Note != replacementChangedNote || old.State != store.GrabImported || there != nil {
				t.Errorf("changed: it is %s %q, the old one %s, its file %v", base.State, base.Note, old.State, there)
			}
			if !slices.Contains(res.Lines, "la stagione 1 non si importa: "+replacementChangedNote) {
				t.Errorf("changed: the lines are %q", res.Lines)
			}
			continue
		}
		if base.State != store.GrabImported || old.State != store.GrabReplaced || !errors.Is(there, os.ErrNotExist) {
			t.Errorf("it is %s %q, the old one %s, its file %v", base.State, base.Note, old.State, there)
		}
		for n := 2; n <= 4; n++ {
			if s := packGrabOf(t, e, g, n); s.State != store.GrabImported {
				t.Errorf("season %d is %s %q", n, s.State, s.Note)
			}
		}
	}
}
