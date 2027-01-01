package requests

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/library"
	"github.com/manuwazhere/eminenza/internal/store"
)

// An imported grab is replaced by a swap import, which only a library can
// do: with none set (MOVIES_DIR and TV_DIR empty) nothing would import the
// new download and the old grab would wait for it for ever, so the plan is
// refused. A grab that is not imported is replaced as always.
func TestReplaceImportedNeedsALibrary(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	setup := func(t *testing.T, imported bool, lib *library.Importer) (*adoptEnv, string) {
		t.Helper()
		e := newAdoptEnv(t)
		e.svc.Library = lib
		old := e.ours(movieName, 0.4)
		g, err := e.st.AddGrab(ctx, store.Grab{RequestID: e.movie.ID, ReleaseID: old, InfoHash: old, Title: movieName, Method: "torrent"})
		if err != nil {
			t.Fatal(err)
		}
		e.st.SetItem(ctx, e.movie.ID, 0, 0, store.StateSent, "")
		if imported {
			g.State = store.GrabImported
			e.st.UpdateGrab(ctx, g)
			if err := e.st.AddImport(ctx, store.Import{RequestID: e.movie.ID, GrabID: g.ID, Source: "/downloads/x", Dest: "/lib/movies/Rosa/Rosa.mkv", Method: "hardlink", Size: 1}); err != nil {
				t.Fatal(err)
			}
		}
		return e, e.ours("Il.Nome.Della.Rosa.1986.720p.BluRay.x264.ITA-ALTRO", 0.2)
	}

	t.Run("imported, no library: refused", func(t *testing.T) {
		e, hash := setup(t, true, nil)
		_, err := e.svc.PlanAdopt(ctx, AdoptRequest{RequestID: e.movie.ID, Hash: hash, Replace: true})
		if !errors.Is(err, ErrAdoptImported) || !errors.Is(err, ErrAdoptNoLibrary) || !IsUserError(err) {
			t.Fatalf("err = %v, want ErrAdoptImported with ErrAdoptNoLibrary", err)
		}
		if !strings.Contains(err.Error(), movieName) {
			t.Errorf("err = %v, want the title of the grab", err)
		}
		e.untouched(t)
	})
	t.Run("imported, a library: planned as before", func(t *testing.T) {
		e, hash := setup(t, true, &library.Importer{MoviesDir: "/lib/movies"})
		plan, err := e.svc.PlanAdopt(ctx, AdoptRequest{RequestID: e.movie.ID, Hash: hash, Replace: true})
		if err != nil || len(plan.Replaces) != 1 || !plan.Replaces[0].Imported {
			t.Fatalf("plan = %+v, %v, want the imported grab replaced", plan.Replaces, err)
		}
	})
	t.Run("not imported, no library: replaced as before", func(t *testing.T) {
		e, hash := setup(t, false, nil)
		plan, err := e.svc.PlanAdopt(ctx, AdoptRequest{RequestID: e.movie.ID, Hash: hash, Replace: true})
		if err != nil || len(plan.Replaces) != 1 || plan.Replaces[0].Imported {
			t.Fatalf("plan = %+v, %v, want the grab replaced", plan.Replaces, err)
		}
	})
}
