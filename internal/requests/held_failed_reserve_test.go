package requests

import (
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/store"
)

// C4-B 2: a complete pack worse than some episode gives the episodes the
// library lacks. An episode whose import failed is not in the library, and
// the pack is its only other copy: the pack stays held, with a note, and
// nothing is imported, removed or changed.
func TestHeldWorseKeepsTheReserveOfAFailedEpisode(t *testing.T) {
	t.Parallel()
	h := newWorseHeldEnv(t, "it")
	e1 := h.imported(t, 1, ep1080(1), "torrent")
	e3 := h.addGrab(t, 3, ep720(3), store.GrabImportFailed, "torrent", 1<<30)
	h.completeAll(t)

	c := h.packCheck(t)
	if c.Grab.State != store.GrabHeld || !strings.Contains(c.Grab.Note, "la puntata 3 non è stata importata") || !heldNoteIsWait(c.Grab.Note) {
		t.Fatalf("pack = %s %q, want held with the note of the reserve", c.Grab.State, c.Grab.Note)
	}
	if h.deleted(h.pack.InfoHash) != "" {
		t.Error("the pack torrent went: its episode has no other copy")
	}
	if got := h.importsOf(t, h.pack); len(got) != 0 {
		t.Errorf("imports of the pack = %v, want none", got)
	}
	if h.discarded(t)[h.pack.ReleaseID] {
		t.Error("the release of the pack was discarded")
	}
	if got := h.state(t, e3); got != store.GrabImportFailed {
		t.Errorf("failed episode = %s, want it untouched", got)
	}
	if got := h.state(t, e1); got != store.GrabImported || h.removePending(t, e1) {
		t.Errorf("episode 1 = %s: must be untouched", got)
	}
	// Later rounds leave it as it is.
	before := h.everything(t)
	h.check(t)
	h.check(t)
	if now := h.everything(t); now != before {
		t.Errorf("a later round changed things:\n%s\nbefore:\n%s", now, before)
	}

	// The grab that failed goes (cancelled by hand): the next round decides as
	// always: the pack gives the episodes the library lacks and goes.
	e3.State, e3.Note = store.GrabReplaced, "tolto a mano"
	if err := h.st.UpdateGrab(ctx, e3); err != nil {
		t.Fatal(err)
	}
	if got := h.packCheck(t).Grab.State; got != store.GrabPartial {
		t.Fatalf("pack after the failed grab went = %s, want partial", got)
	}
	if got, want := h.importsOf(t, h.pack), []string{"2", "3"}; strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("imports of the pack = %v, want %v", got, want)
	}
}

// An import of another season with the same episode number is no import of
// this one: the imports are those of the whole request.
func TestHeldWorseFailedEpisodeIgnoresAnotherSeasonsImport(t *testing.T) {
	t.Parallel()
	h := newWorseHeldEnv(t, "it")
	h.imported(t, 1, ep1080(1), "torrent")
	h.addGrab(t, 3, ep720(3), store.GrabImportFailed, "torrent", 1<<30)
	other, err := h.st.AddGrab(ctx, store.Grab{RequestID: h.req.ID, Season: 2, Episode: 3, ReleaseID: "Serie.Finta.S02E03", InfoHash: hashOf("Serie.Finta.S02E03"),
		Title: "Serie.Finta.S02E03.1080p.WEB-DL.x264.ITA-GRP", Method: "torrent", State: store.GrabImported, Quality: "WEBDL-1080p", Size: 1 << 30})
	if err != nil {
		t.Fatal(err)
	}
	if err := h.st.AddImport(ctx, store.Import{RequestID: h.req.ID, GrabID: other.ID, Season: 2, Episode: 3, Source: "/downloads/s2e3",
		Dest: "/library/Serie Finta/Season 02/s02e03.mkv", Method: "hardlink", Size: 1 << 30}); err != nil {
		t.Fatal(err)
	}
	h.completeAll(t)
	if c := h.packCheck(t); c.Grab.State != store.GrabHeld || !heldNoteIsWait(c.Grab.Note) {
		t.Fatalf("pack = %s %q, want held: episode 3 of season 1 is not in the library", c.Grab.State, c.Grab.Note)
	}
	if h.deleted(h.pack.InfoHash) != "" {
		t.Error("the pack torrent went")
	}
}

// The import of the failed episode succeeds later: the next round decides as
// always, importing from the pack only what the library still lacks.
func TestHeldWorseKeptForAFailedEpisodeDecidesWhenItImports(t *testing.T) {
	t.Parallel()
	h := newWorseHeldEnv(t, "it")
	h.imported(t, 1, ep1080(1), "torrent")
	e3 := h.addGrab(t, 3, ep720(3), store.GrabImportFailed, "torrent", 1<<30)
	h.completeAll(t)
	if got := h.packCheck(t).Grab.State; got != store.GrabHeld {
		t.Fatalf("pack = %s, want held", got)
	}
	e3.State, e3.Note = store.GrabImported, ""
	if err := h.st.UpdateGrab(ctx, e3); err != nil {
		t.Fatal(err)
	}
	if err := h.st.AddImport(ctx, store.Import{RequestID: h.req.ID, GrabID: e3.ID, Season: 1, Episode: 3, Source: "/downloads/e3",
		Dest: "/library/Serie Finta/Season 01/e03.mkv", Method: "hardlink", Size: 1 << 30}); err != nil {
		t.Fatal(err)
	}
	if got := h.packCheck(t).Grab.State; got != store.GrabPartial {
		t.Fatalf("pack = %s, want partial", got)
	}
	if got, want := h.importsOf(t, h.pack), []string{"2"}; strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("imports of the pack = %v, want only the episode the library lacks %v", got, want)
	}
}

// The part of C4-B 2 that stays as it is: a pack that is missing, with old
// episodes waiting for it, is not counted or discarded; the old episodes say
// once that the download is gone, and the choice can be cancelled.
func TestWaitedMissingPackSaysItOnceAndCanBeCancelled(t *testing.T) {
	t.Parallel()
	e, olds := waitedPackEnv(t, waitedYes, MethodManual, store.GrabMissing)
	e.refresh(t)
	e.svc.finishReplacements(ctx)
	e.svc.finishReplacements(ctx)
	n := 0
	for _, ev := range eventsOf(t, e.st, e.req.ID) {
		if ev.Kind == EventReplaceWaiting {
			n++
		}
	}
	if n != len(olds) {
		t.Errorf("%d events of a waiting replacement for %d old episodes: want one each, however many rounds", n, len(olds))
	}
	for _, o := range olds {
		if got := e.oldNow(t, o).Note; got != replaceWaitingNote {
			t.Errorf("old %s note = %q", o.Title, got)
		}
	}
	if g := e.packGrab(t); g.State != store.GrabMissing || g.NoAltSearches != 0 {
		t.Errorf("pack = %s count %d", g.State, g.NoAltSearches)
	}
	if _, err := e.svc.PlanCancel(ctx, e.req.ID, e.packGrab(t).ID); err != nil {
		t.Errorf("the choice of the missing pack cannot be cancelled: %v", err)
	}
}
