package requests

import (
	"context"
	"errors"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/store"
)

// failedSwap adopts over the imported film with a foreign file at the dest of
// the new subtitle, completes the new torrent, and lets a round fail the
// swap. It returns the env, the old grab, the new grab, the library dests
// (video, .it.srt, .en.srt) and the foreign file (the .it.srt).
func failedSwap(t *testing.T) (*swapEnv, store.Grab, store.Grab, []string) {
	t.Helper()
	w, old, dests := importedFilm(t)
	ctx := context.Background()
	// The old grab owns the video and the English subtitle only; the .it.srt
	// is a file of nobody's, where the new subtitle would go.
	if err := w.dropImports(old.ID); err != nil {
		t.Fatal(err)
	}
	w.oldFile(t, old, dests[0], "OLD-VIDEO", 0, 0)
	w.oldFile(t, old, dests[2], "OLD-EN", 0, 0)
	write(t, dests[1], "NOBODYS")
	newName := "Rosa.1986.NEW"
	plan, err := w.adoptPlan(t, newName, nil)
	if err != nil {
		t.Fatal(err)
	}
	res, err := w.svc.Adopt(ctx, plan)
	if err != nil {
		t.Fatal(err)
	}
	w.complete(t, hashOf(newName), map[string]string{"Rosa.1986.NEW/rosa.1986.mkv": "NEW-VIDEO", "Rosa.1986.NEW/ita.srt": "NEW-SUB"})
	w.check(t)
	if g := w.grabNow(t, res.Grab.ID); g.State != store.GrabImportFailed {
		t.Fatalf("new grab = %+v, want import_failed", g)
	}
	return w, old, res.Grab, dests
}

func (w *swapEnv) saved(t *testing.T, newGrab int64) map[int64][]string {
	t.Helper()
	m, err := w.st.Replacements(context.Background(), newGrab)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

// The confirmed replacement is saved by Adopt and survives the failed swap
// and the rounds after it; a retry after the obstacle is gone redoes the
// swap, and the saved rows go with its success.
func TestRetryOfAFailedSwapRedoesTheSwap(t *testing.T) {
	t.Parallel()
	w, old, ng, dests := failedSwap(t)
	ctx := context.Background()
	want := map[int64][]string{old.ID: {dests[2], dests[0]}}
	slices.Sort(want[old.ID])
	for i := 0; i < 2; i++ {
		if got := w.saved(t, ng.ID); !slices.Equal(got[old.ID], want[old.ID]) || len(got) != 1 {
			t.Fatalf("round %d: saved = %v, want %v (it must survive the failed swap)", i, got, want)
		}
		w.check(t)
	}
	if g := w.grabNow(t, old.ID); g.State != store.GrabImported || g.RemovePending {
		t.Fatalf("old grab after the failure = %+v", g)
	}
	// The person removes the foreign file and retries.
	if err := os.Remove(dests[1]); err != nil {
		t.Fatal(err)
	}
	n, err := w.svc.RetryImports(ctx, w.req.ID)
	if err != nil || n != 1 {
		t.Fatalf("RetryImports = %d, %v", n, err)
	}
	if g := w.grabNow(t, ng.ID); g.State != store.GrabCompleted {
		t.Fatalf("new grab = %+v, want completed", g)
	}
	if g := w.grabNow(t, old.ID); g.State != store.GrabReplaced || !g.RemovePending {
		t.Fatalf("old grab = %+v, want replaced with the mark", g)
	}
	if len(w.saved(t, ng.ID)) != 1 {
		t.Fatalf("saved rows gone before the swap")
	}
	w.check(t)
	if g := w.grabNow(t, ng.ID); g.State != store.GrabImported {
		t.Fatalf("new grab = %+v, want imported", g)
	}
	for i, p := range dests[:2] {
		if b, _ := readFile(p); b != []string{"NEW-VIDEO", "NEW-SUB"}[i] {
			t.Errorf("%s = %q, want the new file", p, b)
		}
	}
	if _, err := readFile(dests[2]); err == nil {
		t.Errorf("the old English subtitle is still there")
	}
	if got := w.saved(t, ng.ID); len(got) != 0 {
		t.Errorf("saved rows after the success: %v", got)
	}
	w.noLeftovers(t, "after the retried swap")
	w.noJournal(t, "after the retried swap")
	w.check(t)
	if g := w.grabNow(t, old.ID); g.State != store.GrabReplaced || g.RemovePending {
		t.Errorf("old grab = %+v, want replaced, mark off", g)
	}
	if want := old.InfoHash + " true"; !slices.Equal(w.qbt.deletes, []string{want}) {
		t.Errorf("deletes = %v, want %s", w.qbt.deletes, want)
	}
}

// What was confirmed is not valid any more: nothing is touched but the note
// and the event of the new grab, which stays import_failed.
func TestRetryOfAFailedSwapWhenTheConfirmedListChanged(t *testing.T) {
	t.Parallel()
	changes := map[string]func(t *testing.T, w *swapEnv, old store.Grab, dests []string){
		"a row more": func(t *testing.T, w *swapEnv, old store.Grab, dests []string) {
			w.oldFile(t, old, dests[0]+".extra.srt", "X", 0, 0)
		},
		"a row less": func(t *testing.T, w *swapEnv, old store.Grab, dests []string) {
			if err := w.dropImports(old.ID); err != nil {
				t.Fatal(err)
			}
			w.oldFile(t, old, dests[0], "OLD-VIDEO", 0, 0)
		},
		"the old grab is not imported any more": func(t *testing.T, w *swapEnv, old store.Grab, dests []string) {
			if err := w.st.SetGrabState(context.Background(), old.ID, store.GrabMissing); err != nil {
				t.Fatal(err)
			}
		},
	}
	for name, change := range changes {
		t.Run(name, func(t *testing.T) {
			w, old, ng, dests := failedSwap(t)
			ctx := context.Background()
			if err := os.Remove(dests[1]); err != nil {
				t.Fatal(err)
			}
			change(t, w, old, dests)
			beforeOld := w.grabNow(t, old.ID)
			before := w.snap(t)
			evBefore := w.events(t)
			n, err := w.svc.RetryImports(ctx, w.req.ID)
			if !errors.Is(err, ErrReplacementChanged) || n != 0 {
				t.Fatalf("RetryImports = %d, %v, want ErrReplacementChanged", n, err)
			}
			if !strings.Contains(err.Error(), "scegli di nuovo «Usa questa»") {
				t.Errorf("err = %q", err)
			}
			after := w.snap(t)
			if !before.sameLibrary(after) {
				t.Errorf("library or rows changed:\nbefore\n%safter\n%s", before, after)
			}
			if got := w.grabNow(t, old.ID); !reflect.DeepEqual(got, beforeOld) {
				t.Errorf("old grab changed: %+v -> %+v", beforeOld, got)
			}
			g := w.grabNow(t, ng.ID)
			if g.State != store.GrabImportFailed || g.Note != replacementChangedNote {
				t.Errorf("new grab = %+v, want import_failed with the note", g)
			}
			if got := w.saved(t, ng.ID); len(got) != 0 {
				t.Errorf("saved rows left: %v", got)
			}
			if ev := w.events(t); ev != evBefore+","+EventReplaceInvalid {
				t.Errorf("events = %s, want %s then %s", ev, evBefore, EventReplaceInvalid)
			}
			// A round later changes nothing: the grab is not imported.
			w.check(t)
			if g := w.grabNow(t, ng.ID); g.State != store.GrabImportFailed {
				t.Errorf("new grab = %+v", g)
			}
			if !before.sameLibrary(w.snap(t)) {
				t.Errorf("a later round changed the library")
			}
			if len(w.qbt.deletes) != 0 {
				t.Errorf("deletes = %v", w.qbt.deletes)
			}
		})
	}
}

// The saved list is the guard, not a new search: the retry refuses a swap the
// person never confirmed even when the grabs now look replaceable.
func TestRetryRefusesWhenNoSavedRowMatchesTheOldGrabs(t *testing.T) {
	t.Parallel()
	w, old, ng, dests := failedSwap(t)
	ctx := context.Background()
	if err := os.Remove(dests[1]); err != nil {
		t.Fatal(err)
	}
	// A saved row for a grab that is not the one the swap would replace.
	if err := w.st.DeleteReplacements(ctx, ng.ID); err != nil {
		t.Fatal(err)
	}
	if err := w.st.SaveReplacement(ctx, w.req.ID, ng.ID, old.ID+100, []string{dests[0]}); err != nil {
		t.Fatal(err)
	}
	if _, err := w.svc.RetryImports(ctx, w.req.ID); !errors.Is(err, ErrReplacementChanged) {
		t.Fatalf("err = %v, want ErrReplacementChanged", err)
	}
	if g := w.grabNow(t, old.ID); g.State != store.GrabImported || g.RemovePending {
		t.Errorf("old grab = %+v", g)
	}
}

// An import_failed grab with no saved replacement is retried as before.
func TestRetryOfAPlainFailedImportKeepsTheOldBehaviour(t *testing.T) {
	t.Parallel()
	w := newSwapEnv(t, false)
	ctx := context.Background()
	g := w.grab(t, 0, 0, "Rosa.1986.PLAIN", store.GrabImportFailed)
	n, err := w.svc.RetryImports(ctx, w.req.ID)
	if err != nil || n != 1 {
		t.Fatalf("RetryImports = %d, %v", n, err)
	}
	if got := w.grabNow(t, g.ID); got.State != store.GrabCompleted || got.Note != "import da riprovare" {
		t.Errorf("grab = %+v", got)
	}
	if _, err := w.svc.RetryImports(ctx, w.req.ID); err == nil || errors.Is(err, ErrReplacementChanged) {
		t.Errorf("err = %v, want the plain «nessun import» error", err)
	}
}

// A new grab that is missing: the old one keeps waiting, with a note and an
// event written once, its torrent kept; the usual note comes back when the
// new grab is downloading again.
func TestOldImportedGrabWaitsWithANoteWhenTheNewOneIsMissing(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	w, old, _ := importedFilm(t)
	w.replaced(t, old)
	ng := w.grab(t, 0, 0, "Rosa.1986.NEW", store.GrabMissing)
	waitEvents := func() (n int) {
		evs, err := w.st.Events(ctx, w.req.ID)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range evs {
			if e.Kind == EventReplaceWaiting {
				n++
				if e.GrabID != old.ID || !strings.Contains(e.Message, "sostituzione in attesa: il download nuovo non è più nel client; toglilo o riprovalo") {
					t.Errorf("event = %+v", e)
				}
			}
		}
		return n
	}
	for i := 0; i < 4; i++ {
		w.svc.finishReplacement(ctx, w.grabNow(t, old.ID))
		got := w.grabNow(t, old.ID)
		if got.State != store.GrabReplaced || !got.RemovePending || got.Note != replaceWaitingNote {
			t.Fatalf("round %d: old grab = %+v", i, got)
		}
		if len(w.qbt.deletes) != 0 || !w.has(old.InfoHash) {
			t.Fatalf("round %d: deletes = %v: the old torrent must stay", i, w.qbt.deletes)
		}
		if n := waitEvents(); n != 1 {
			t.Fatalf("round %d: %d events of %s, want 1", i, n, EventReplaceWaiting)
		}
	}
	// The new grab leaves missing: the usual waiting.
	if err := w.st.SetGrabState(ctx, ng.ID, store.GrabDownloading); err != nil {
		t.Fatal(err)
	}
	w.svc.finishReplacement(ctx, w.grabNow(t, old.ID))
	got := w.grabNow(t, old.ID)
	if got.State != store.GrabReplaced || !got.RemovePending || got.Note == replaceWaitingNote || !strings.Contains(got.Note, "finché il torrent nuovo non è importato") {
		t.Errorf("old grab = %+v, want the usual waiting note", got)
	}
	if waitEvents() != 1 {
		t.Errorf("events = %s", w.events(t))
	}
}
