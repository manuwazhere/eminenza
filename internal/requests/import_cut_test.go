package requests

import (
	"errors"
	"fmt"
	"os"
	"testing"

	"github.com/manuwazhere/eminenza/internal/library"
	"github.com/manuwazhere/eminenza/internal/store"
)

// The service falls at every point of the round that imports a pack, with links
// and with copies, stopped and killed: at the end everything is in the library,
// with a row for each file, and nothing is left behind (message 624, 1).
func TestAnImportCutAtEveryPoint(t *testing.T) {
	t.Parallel()
	for _, copies := range []bool{false, true} {
		for _, kill := range []bool{false, true} {
			t.Run(fmt.Sprintf("copies %v, killed %v", copies, kill), func(t *testing.T) {
				t.Parallel()
				for at, fell := 1, true; fell; at++ {
					w := newNamedWorld(t, 3, 3)
					w.season(t, "", "1080p", "P", 1, 3)
					w.round(t, true)
					f := w.falling(t, kill, copies)
					w.completes(t, "P")
					f.left = at
					w.check(t)
					fell, f.left = len(f.at) > 0, 0
					for range 3 {
						w.check(t)
					}
					when := "never fell"
					if fell {
						when = f.at[0] + fmt.Sprintf(" (point %d)", at)
					} else if at < 6 {
						t.Fatalf("only %d points: the round did not import", at-1)
					}
					g := w.grabOf(t, "P")
					if g.State != store.GrabImported {
						t.Errorf("%s: %s, %q", when, g.State, g.Note)
					}
					if in := fmt.Sprint(w.shown(t, 1)); in != "[1 2 3]" {
						t.Errorf("%s: in the library %s", when, in)
					}
					ims, err := w.st.Imports(ctx, w.req.ID)
					if err != nil || len(ims) != 3 {
						t.Errorf("%s: %d rows, %v", when, len(ims), err)
					}
					w.noLeftovers(t, when)
					w.noJournal(t, when)
				}
			})
		}
	}
}

// A file of another download is never taken for one's own, not even with the
// same bytes: the one of the two that goes would take the file with it.
func TestACopyOfAnotherDownloadIsNotOnesOwn(t *testing.T) {
	t.Parallel()
	w := newSwapEnv(t, true)
	a, b := w.grab(t, 1, 1, "A", store.GrabImported), w.grab(t, 1, 1, "B", store.GrabCompleted)
	src, dst := w.root+"/downloads/b.mkv", w.root+"/series/Serie Finta/e.mkv"
	write(t, src, "same bytes")
	write(t, dst, "same bytes")
	it := library.Item{Source: src, Dest: dst, Season: 1, Episodes: []int{1}}
	for _, c := range []struct {
		owner store.Grab
		want  string
	}{{a, ""}, {b, "existing"}} {
		method, err := w.svc.place(ctx, b, []store.Import{{GrabID: c.owner.ID, Dest: dst}}, it)
		if method != c.want || (c.want == "") != errors.Is(err, library.ErrExists) {
			t.Errorf("the row is of %s: %q, %v", c.owner.Title, method, err)
		}
	}
}

// «Importa così com'è» and «Riprova l'import» of a copy interrupted: the plan does
// not say that the file of the copy is another one.
func TestThePlanOfAnImportCutInACopy(t *testing.T) {
	t.Parallel()
	w := newSwapEnv(t, true)
	src, dst := w.root+"/downloads/b.mkv", w.root+"/series/Serie Finta/e.mkv"
	write(t, src, "same bytes")
	for content, problem := range map[string]bool{"same bytes": false, "other": true} {
		os.RemoveAll(w.root + "/series")
		write(t, dst, content)
		var plan FailedPlan
		w.svc.failedFiles(&plan, []library.Item{{Source: src, Dest: dst, Season: 1, Episodes: []int{1}}})
		if (plan.Problem != "") != problem {
			t.Errorf("%q there: problem %q", content, plan.Problem)
		}
	}
}
