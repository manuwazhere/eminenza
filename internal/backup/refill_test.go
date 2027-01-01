package backup

import (
	"context"
	"errors"
	"testing"

	"github.com/manuwazhere/eminenza/internal/config"
	"github.com/manuwazhere/eminenza/internal/store"
)

// What was being downloaded again when the copy was made is not asked by who
// restores it.
func TestARestoreForgetsTheMissingFilesAsked(t *testing.T) {
	e := install(t)
	must(t, e.Store.SetSetting(t.Context(), config.RefillMark, "{}"))
	must(t, e.Make(t.Context()))
	data, _ := e.prepared(t, nil)
	_, err := Apply(data, quiet)
	must(t, err)
	st, err := store.OpenExisting(store.DBPath(data))
	must(t, err)
	defer st.Close()
	v, err := st.Settings(t.Context())
	must(t, err)
	if _, there := v[config.RefillMark]; there || v[config.RestoredMark] == "" {
		t.Errorf("%v", v)
	}
}

// «Riprendi» with something else: both or neither, and alone it forgets what a
// start that ended halfway had asked.
func TestResumeWithTheMissingFiles(t *testing.T) {
	e, ctx := install(t), t.Context()
	must(t, e.Store.SetSetting(ctx, config.RestoredMark, "x"))
	w, err := e.Waits(ctx)
	must(t, err)
	asked := 0
	also := func(ctx context.Context) error { asked++; return e.Store.SetSetting(ctx, config.RefillMark, "{}") }
	waits := func() (waiting, refill bool) {
		v, err := e.Store.Settings(ctx)
		must(t, err)
		return v[config.RestoredMark] != "", v[config.RefillMark] != ""
	}
	if err := e.ResumeAnd(ctx, w.Missing+1, also); !errors.Is(err, ErrPlanChanged) || asked != 0 {
		t.Errorf("%v, asked %d", err, asked)
	}
	no := errors.New("no")
	if err := e.ResumeAnd(ctx, w.Missing, func(context.Context) error { return no }); !errors.Is(err, no) {
		t.Errorf("%v", err)
	}
	if waiting, _ := waits(); !waiting {
		t.Error("it goes on after an error")
	}
	must(t, also(ctx)) // and the program ended there
	must(t, e.Resume(ctx, w.Missing))
	if waiting, refill := waits(); waiting || refill {
		t.Errorf("alone: waits %v, asked %v", waiting, refill)
	}
	must(t, e.Store.SetSetting(ctx, config.RestoredMark, "x"))
	must(t, e.ResumeAnd(ctx, w.Missing, also))
	if waiting, refill := waits(); waiting || !refill {
		t.Errorf("together: waits %v, asked %v", waiting, refill)
	}
}
