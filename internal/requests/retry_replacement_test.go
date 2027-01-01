package requests

import (
	"errors"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/store"
)

// A replacement by hand whose import failed for the disk, now mended: the plan of
// «Riprova l'import» says what the retry does (finding R7).
func TestThePlanOfTheRetryOfAReplacement(t *testing.T) {
	t.Parallel()
	w := newNamedWorld(t, 3, 3)
	w.thereAs(t, 1, 3, "720p", "A", "torrent")
	plan, err := w.adoptPlan(t, "Serie.Finta.S01.1080p.ITA-H", nil)
	if err != nil {
		t.Fatal(err)
	}
	for e := 1; e <= 3; e++ {
		w.files[plan.InfoHash] = append(w.files[plan.InfoHash], untitledFile(e, e))
	}
	if _, err := w.svc.Adopt(ctx, plan); err != nil {
		t.Fatal(err)
	}
	w.im.Link = func(string, string) error { return errors.New("no space left on device") }
	w.arrive(t)
	w.im.Link = nil
	g := w.grabOf(t, "H")
	if g.State != store.GrabImportFailed {
		t.Fatalf("setup: %s %q", g.State, g.Note)
	}
	p, err := w.svc.PlanFailed(ctx, w.req.ID, g.ID, FailedRetry)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.svc.DoFailed(ctx, p); err != nil {
		t.Fatal(err)
	}
	w.check(t)
	w.check(t)
	if g = w.grabOf(t, "H"); p.Problem != "" || len(p.Files) != 3 || g.State != store.GrabImported {
		t.Errorf("the plan has %d files and says %q, and it is %s, %q", len(p.Files), p.Problem, g.State, g.Note)
	}
	w.all(t, "1-3")
	w.right(t)
}

// A file that is not of the download replaced is still in the way, and one that
// lost what it was to replace says so.
func TestThePlanOfTheRetryOfAReplacementThatCannotBe(t *testing.T) {
	t.Parallel()
	world := func(t *testing.T) (*namedWorld, store.Grab) {
		w := newNamedWorld(t, 3, 3)
		w.thereAs(t, 1, 2, "720p", "A", "torrent")
		plan, err := w.adoptPlan(t, "Serie.Finta.S01.1080p.ITA-H", nil)
		if err != nil {
			t.Fatal(err)
		}
		for e := 1; e <= 3; e++ {
			w.files[plan.InfoHash] = append(w.files[plan.InfoHash], untitledFile(e, e))
		}
		if _, err := w.svc.Adopt(ctx, plan); err != nil {
			t.Fatal(err)
		}
		w.im.Link = func(string, string) error { return errors.New("no space left on device") }
		w.arrive(t)
		w.im.Link = nil
		return w, w.grabOf(t, "H")
	}
	t.Run("a file of nobody", func(t *testing.T) {
		t.Parallel()
		w, g := world(t)
		p, err := w.svc.PlanFailed(ctx, w.req.ID, g.ID, FailedRetry)
		if err != nil || p.Problem != "" || len(p.Files) != 3 {
			t.Fatalf("setup: %v, %q, %d files", err, p.Problem, len(p.Files))
		}
		i := slices.IndexFunc(p.Files, func(f FailedFile) bool { return strings.Contains(f.Dest, "S01E03") })
		if err := os.WriteFile(p.Files[i].Dest, []byte("of the person"), 0o644); err != nil {
			t.Fatal(err)
		}
		if p, err = w.svc.PlanFailed(ctx, w.req.ID, g.ID, FailedRetry); err != nil || !strings.Contains(p.Problem, "non viene sovrascritto") {
			t.Errorf("the plan says %q, %v", p.Problem, err)
		}
	})
	t.Run("the replaced has changed", func(t *testing.T) {
		t.Parallel()
		w, g := world(t)
		w.exec(t, "DELETE FROM imports WHERE grab_id <> ? AND episode = 1", g.ID)
		if p, err := w.svc.PlanFailed(ctx, w.req.ID, g.ID, FailedRetry); err != nil || p.Problem != replacementChangedNote {
			t.Errorf("the plan says %q, %v", p.Problem, err)
		}
	})
}
