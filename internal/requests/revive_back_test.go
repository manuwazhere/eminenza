package requests

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/download/downloadtest"
	"github.com/manuwazhere/eminenza/internal/store"
)

// D54: «Usa questa» on a replaced release whose replacer is already in the
// library: the revived grab (the lower id) replaces the replacer (the higher
// id) by a swap, as D36 does the other way round.

// backEnv is a film of two releases: A, the first, replaced by hand and
// discarded (its torrent still in the client, partial, with the mark of
// removal), and B, which replaced it and is in the library (imported, its
// torrent complete, its video and subtitle with rows).
type backEnv struct {
	*swapEnv
	a, b  store.Grab
	dests []string
}

func newBackEnv(t *testing.T) *backEnv {
	t.Helper()
	ctx := context.Background()
	w := newSwapEnv(t, false)
	w.downloads()
	if err := w.st.DeleteGrab(ctx, w.monitorEnv.grab.ID); err != nil { // the blocked grab of the env covers the film too
		t.Fatal(err)
	}
	be := &backEnv{swapEnv: w}
	be.a = w.grab(t, 0, 0, "Rosa.1986.A", store.GrabReplaced)
	w.partial(be.a.Title)
	if err := w.st.SetRemovePending(ctx, be.a.ID, true); err != nil {
		t.Fatal(err)
	}
	if err := discardGrab(ctx, w.st, be.a, "test"); err != nil {
		t.Fatal(err)
	}
	be.b = w.grab(t, 0, 0, "Rosa.1986.B", store.GrabImported)
	w.torrent(t, be.b, map[string]string{"Rosa.1986.B/b.mkv": "B-VIDEO"})
	d := filepath.Join(movieDir(w), "Il nome della rosa (1986)")
	be.dests = []string{d + ".mkv", d + ".it.srt"}
	w.oldFile(t, be.b, be.dests[0], "B-VIDEO", 0, 0)
	w.oldFile(t, be.b, be.dests[1], "B-SUB", 0, 0)
	return be
}

// revive plans «Usa questa» on A with the replacement and confirms it.
func (be *backEnv) revive(t *testing.T) AdoptResult {
	t.Helper()
	plan, err := be.svc.PlanAdopt(context.Background(), AdoptRequest{RequestID: be.req.ID, Revive: be.a.ID, Replace: true})
	if err != nil {
		t.Fatal(err)
	}
	res, err := be.svc.Adopt(context.Background(), plan)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

// The whole way: the plan replaces B in the library, A is taken up again,
// and when its torrent is complete the monitor imports it by a swap (B's
// files go, A's come), then takes B's torrent away as for any replacement.
func TestReviveBackwardsSwapEndToEnd(t *testing.T) {
	t.Parallel()
	be := newBackEnv(t)
	ctx := context.Background()
	plan, err := be.svc.PlanAdopt(ctx, AdoptRequest{RequestID: be.req.ID, Revive: be.a.ID, Replace: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Replaces) != 1 || plan.Replaces[0].Grab.ID != be.b.ID || !plan.Replaces[0].Imported || len(plan.Replaces[0].LibraryFiles) != 2 {
		t.Fatalf("replaces = %+v, want B in the library with its two files", plan.Replaces)
	}
	if _, err := be.svc.Adopt(ctx, plan); err != nil {
		t.Fatal(err)
	}
	if a := be.grabNow(t, be.a.ID); a.State != store.GrabDownloading || a.RemovePending {
		t.Fatalf("A = %+v, want it back to downloading", a)
	}
	if b := be.grabNow(t, be.b.ID); b.State != store.GrabReplaced || !b.RemovePending || !strings.Contains(b.Note, keptInLibraryNote) {
		t.Fatalf("B = %+v, want it replaced and waiting in the library", b)
	}
	if saved, err := be.st.Replacements(ctx, be.a.ID); err != nil || len(saved[be.b.ID]) != 2 {
		t.Fatalf("saved = %v, %v: want the replacement of B by A", saved, err)
	}
	// While A downloads, the rounds change nothing: B waits, and is not undone.
	for range 2 {
		be.check(t)
	}
	if b := be.grabNow(t, be.b.ID); b.State != store.GrabReplaced || !b.RemovePending || b.Note == replaceUndoneNote {
		t.Fatalf("B after the rounds = %+v, want it still waiting", b)
	}
	if len(be.qbt.deletes) != 0 {
		t.Fatalf("deletes = %v while A downloads", be.qbt.deletes)
	}
	if got, _ := readFile(be.dests[0]); got != "B-VIDEO" {
		t.Fatalf("library video = %q, want B's until A is imported", got)
	}

	// A completes: the swap imports it over B.
	be.complete(t, be.a.InfoHash, map[string]string{"Rosa.1986.A/a.mkv": "A-VIDEO"})
	be.check(t)
	if a := be.grabNow(t, be.a.ID); a.State != store.GrabImported {
		t.Fatalf("A = %+v, want it imported by the swap", a)
	}
	if got, _ := readFile(be.dests[0]); got != "A-VIDEO" {
		t.Errorf("library video = %q, want A's", got)
	}
	if _, err := readFile(be.dests[1]); err == nil {
		t.Errorf("B's subtitle is still in the library")
	}
	b := be.grabNow(t, be.b.ID)
	if b.State != store.GrabReplaced || b.RemovePending {
		t.Errorf("B = %+v, want it replaced with the mark off", b)
	}
	if !slices.ContainsFunc(be.qbt.deletes, func(d string) bool { return strings.HasPrefix(d, be.b.InfoHash+" ") }) {
		t.Errorf("deletes = %v, want B's torrent removed after the import", be.qbt.deletes)
	}
	be.noJournal(t, "after the swap")
}

// The swap in reverse fails (here A's import fails): B is imported again with
// the note, its files and torrent kept, A is import_failed.
func TestReviveBackwardsFailedSwapRestoresTheReplacer(t *testing.T) {
	t.Parallel()
	be := newBackEnv(t)
	be.revive(t)
	// A holds a file outside any folder the swap may use: it fails its import.
	be.complete(t, be.a.InfoHash, map[string]string{"Rosa.1986.A/a.mkv": "A-VIDEO"})
	outside := filepath.Join(be.root, "elsewhere", "precious.mkv")
	be.oldFile(t, be.b, outside, "PRECIOUS", 0, 0) // a row of B outside the library: the swap refuses
	be.check(t)
	if a := be.grabNow(t, be.a.ID); a.State != store.GrabImportFailed || a.Note != swapUndoneNote {
		t.Fatalf("A = %+v, want import_failed with the note of a swap not done", a)
	}
	b := be.grabNow(t, be.b.ID)
	if b.State != store.GrabImported || b.RemovePending || b.Note != replaceUndoneNote {
		t.Fatalf("B = %+v, want it imported again", b)
	}
	if got, _ := readFile(be.dests[0]); got != "B-VIDEO" {
		t.Errorf("library video = %q, want B's, untouched", got)
	}
	if len(be.qbt.deletes) != 0 || !be.has(be.b.InfoHash) {
		t.Errorf("deletes = %v: B's torrent must stay", be.qbt.deletes)
	}
}

// If A is import_failed (or no longer a target) while B waits, the monitor
// undoes the replacement by itself (oldImportedState, replacementTarget with
// the replacement saved for A): B is imported again, its torrent and files kept.
func TestReviveBackwardsReplacerWaitingIsRestoredWhenTheNewOneFails(t *testing.T) {
	t.Parallel()
	be := newBackEnv(t)
	be.revive(t)
	if err := be.st.SetGrabState(context.Background(), be.a.ID, store.GrabImportFailed); err != nil {
		t.Fatal(err)
	}
	be.check(t)
	b := be.grabNow(t, be.b.ID)
	if b.State != store.GrabImported || b.RemovePending || b.Note != replaceUndoneNote {
		t.Fatalf("B = %+v, want it imported again with the note of the undone replacement", b)
	}
	if len(be.qbt.deletes) != 0 || !be.has(be.b.InfoHash) {
		t.Errorf("deletes = %v: B's torrent must stay", be.qbt.deletes)
	}
}

// replacementTarget and oldGrabsIn with the ids inverted: only when the
// replacement saved for the lower one names exactly the higher one; with the
// ids in the usual order nothing changes.
func TestReplacementTargetAndOldGrabsWithInvertedIds(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	w := newSwapEnv(t, false)
	if err := w.st.DeleteGrab(ctx, w.monitorEnv.grab.ID); err != nil {
		t.Fatal(err)
	}
	a := w.grab(t, 0, 0, "Rosa.1986.A", store.GrabDownloading)
	b := w.grab(t, 0, 0, "Rosa.1986.B", store.GrabReplaced)
	c := w.grab(t, 0, 0, "Rosa.1986.C", store.GrabReplaced)
	w.oldFile(t, b, filepath.Join(movieDir(w), "b.mkv"), "B", 0, 0)
	w.oldFile(t, c, filepath.Join(movieDir(w), "c.mkv"), "C", 0, 0)

	target := func(old, n store.Grab) bool {
		got, err := w.svc.replacementTarget(ctx, old, n)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	// Usual order: newer, not replaced, matching.
	if !target(a, b0(b, store.GrabDownloading)) || target(a, b) {
		t.Error("usual order: a newer grab that is not replaced is a target, a replaced one is not")
	}
	// Inverted, nothing saved: the older grab never is a target.
	if target(b, a) || target(c, a) {
		t.Error("inverted ids without a saved replacement: not a target")
	}
	if got, err := w.svc.oldGrabsIn(ctx, a, store.GrabReplaced); err != nil || len(got) != 0 {
		t.Errorf("old grabs of the lower one with nothing saved = %+v, %v, want none", got, err)
	}
	// Saved for A: it names B only.
	if err := w.st.SaveReplacement(ctx, w.req.ID, a.ID, b.ID, []string{filepath.Join(movieDir(w), "b.mkv")}); err != nil {
		t.Fatal(err)
	}
	if !target(b, a) || target(c, a) {
		t.Error("inverted ids with the replacement saved for B: a target of B, not of C")
	}
	got, err := w.svc.oldGrabsIn(ctx, a, store.GrabReplaced)
	if err != nil || len(got) != 1 || got[0].ID != b.ID {
		t.Errorf("old grabs of the lower one = %+v, %v, want only B", got, err)
	}
}

// b0 is the grab in another state.
func b0(g store.Grab, st store.GrabState) store.Grab { g.State = st; return g }

// A -> B -> C, then «Usa questa» on A: the plan replaces C (the one in the
// library), the event says so, B stays replaced and the swap goes through.
func TestReviveBackwardsAcrossAChain(t *testing.T) {
	t.Parallel()
	be := newBackEnv(t)
	ctx := context.Background()
	// B was replaced by C in turn (its files gone from the library, torrent gone):
	// C is the one in the library now.
	if err := be.dropImports(be.b.ID); err != nil {
		t.Fatal(err)
	}
	be.qbt.Entries = slices.DeleteFunc(be.qbt.Entries, func(tr downloadtest.Entry) bool { return tr.Hash == be.b.InfoHash })
	if err := be.st.SetGrabState(ctx, be.b.ID, store.GrabReplaced); err != nil {
		t.Fatal(err)
	}
	c := be.grab(t, 0, 0, "Rosa.1986.C", store.GrabImported)
	be.torrent(t, c, map[string]string{"Rosa.1986.C/c.mkv": "C-VIDEO"})
	be.oldFile(t, c, be.dests[0], "C-VIDEO", 0, 0)
	be.oldFile(t, c, be.dests[1], "C-SUB", 0, 0)

	plan, err := be.svc.PlanAdopt(ctx, AdoptRequest{RequestID: be.req.ID, Revive: be.a.ID, Replace: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Replaces) != 1 || plan.Replaces[0].Grab.ID != c.ID {
		t.Fatalf("replaces = %+v, want only C", plan.Replaces)
	}
	if _, err := be.svc.Adopt(ctx, plan); err != nil {
		t.Fatal(err)
	}
	if saved, _ := be.st.Replacements(ctx, be.a.ID); len(saved) != 1 || len(saved[c.ID]) != 2 {
		t.Errorf("saved = %v, want A replaces C", saved)
	}
	evs, _ := be.st.Events(ctx, be.req.ID)
	var replacedOn, revivedOn []int64
	for _, e := range evs {
		t.Logf("event %s on grab %d: %s", e.Kind, e.GrabID, e.Message)
		switch e.Kind {
		case EventReplaced:
			replacedOn = append(replacedOn, e.GrabID)
			if e.GrabID == c.ID && !strings.Contains(e.Message, c.Title) {
				t.Errorf("event of C = %q, want C's title", e.Message)
			}
		case EventRevived:
			revivedOn = append(revivedOn, e.GrabID)
		}
	}
	if !slices.Equal(replacedOn, []int64{c.ID}) || !slices.Equal(revivedOn, []int64{be.a.ID}) {
		t.Errorf("«replaced» on %v, «revived» on %v: want C replaced (not B) and A revived", replacedOn, revivedOn)
	}
	be.complete(t, be.a.InfoHash, map[string]string{"Rosa.1986.A/a.mkv": "A-VIDEO"})
	be.check(t)
	if a := be.grabNow(t, be.a.ID); a.State != store.GrabImported {
		t.Fatalf("A = %+v, want it imported by the swap", a)
	}
	if got, _ := readFile(be.dests[0]); got != "A-VIDEO" {
		t.Errorf("library video = %q, want A's", got)
	}
	if b := be.grabNow(t, be.b.ID); b.State != store.GrabReplaced {
		t.Errorf("B = %+v, want it still replaced", b)
	}
	if cn := be.grabNow(t, c.ID); cn.State != store.GrabReplaced || cn.RemovePending {
		t.Errorf("C = %+v, want it replaced with the mark off", cn)
	}
}

// The refusals of a swap in reverse (D54) name the releases and say what to
// do; nothing is changed (reviveState only reads).
func TestReviveBackwardsRefusals(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	const packTitle = "Serie.Finta.S01.ITA"
	for _, c := range []struct {
		name  string
		build func(t *testing.T, e *adoptEnv, a store.Grab)
		want  error
		text  []string
	}{
		{"an episode against the pack in the library", func(t *testing.T, e *adoptEnv, a store.Grab) {
			e.addGrab(t, 1, 0, "z", packTitle, store.GrabImported)
		}, ErrRevivePack, []string{"«Serie.Finta.S01E02.ITA» copre meno di «" + packTitle + "»", "è il pacchetto di tutta la stagione", "elimina la stagione, rifai la ricerca e scegli un'altra release"}},
		{"a two-episode grab in the library", func(t *testing.T, e *adoptEnv, a store.Grab) {
			e.addGrab(t, 1, 1, "z", "Serie.Finta.S01E01E02.ITA", store.GrabImported)
		}, ErrRevivePack, []string{"«Serie.Finta.S01E02.ITA» copre meno di «Serie.Finta.S01E01E02.ITA»", "ha anche altre puntate"}},
		{"a partial pack", func(t *testing.T, e *adoptEnv, a store.Grab) {
			p := e.addGrab(t, 1, 0, "z", packTitle, store.GrabPartial)
			if err := e.st.AddImport(ctx, store.Import{RequestID: e.show.ID, GrabID: p.ID, Season: 1, Episode: 2, Source: "/downloads/x", Dest: "/lib/Serie.Finta.S01E02.mkv", Method: "hardlink", Size: 1}); err != nil {
				t.Fatal(err)
			}
		}, ErrReviveMixed, []string{"«" + packTitle + "» è in libreria solo in parte", "decidi prima su quella dalla pagina della richiesta"}},
		{"files of its own in the library too", func(t *testing.T, e *adoptEnv, a store.Grab) {
			e.addGrab(t, 1, 2, "z", "Serie.Finta.S01E02.2160p.ITA", store.GrabImported)
			if err := e.st.AddImport(ctx, store.Import{RequestID: e.show.ID, GrabID: a.ID, Season: 1, Episode: 2, Source: "/downloads/x", Dest: "/lib/Serie.Finta.S01E02.mkv", Method: "hardlink", Size: 1}); err != nil {
				t.Fatal(err)
			}
		}, ErrReviveMixed, []string{"«Serie.Finta.S01E02.ITA» ha già dei file suoi in libreria e anche «Serie.Finta.S01E02.2160p.ITA» è in libreria", "decidi prima su una delle due"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newAdoptEnv(t)
			a := e.addGrab(t, 1, 2, "b", "Serie.Finta.S01E02.ITA", store.GrabReplaced)
			c.build(t, e, a)
			_, err := e.svc.reviveState(ctx, e.show.ID, a.ID)
			if !errors.Is(err, c.want) || !IsUserError(err) {
				t.Fatalf("err = %v, want %v (a user error)", err, c.want)
			}
			for _, s := range c.text {
				if !strings.Contains(err.Error(), s) {
					t.Errorf("message %q lacks %q", err.Error(), s)
				}
			}
		})
	}
}

// addGrab adds a grab of the series of the env.
func (e *adoptEnv) addGrab(t *testing.T, season, episode int, release, title string, state store.GrabState) store.Grab {
	t.Helper()
	g, err := e.st.AddGrab(context.Background(), store.Grab{RequestID: e.show.ID, Season: season, Episode: episode, ReleaseID: release + title, InfoHash: hashOf(title), Title: title, Method: "torrent", State: state})
	if err != nil {
		t.Fatal(err)
	}
	return g
}

// A replacement of the item already waits (the replaced B is still in the
// library, with its mark, waiting for U): «Usa questa» on A is refused with
// ErrReviveWaiting, which names both. When U is closed (the automatic
// replacement left open, its torrent gone: CloseUpgrade) B is imported again
// and A can be planned over it.
func TestReviveBackwardsRefusedWhileAReplacementWaits(t *testing.T) {
	t.Parallel()
	be := newBackEnv(t)
	ctx := context.Background()
	be.replaced(t, be.b) // B: replaced, mark on, rows still there
	u, err := be.st.AddGrab(ctx, store.Grab{RequestID: be.req.ID, ReleaseID: "u", InfoHash: hashOf("Rosa.1986.U"), Title: "Rosa.1986.U", Method: MethodUpgrade, State: store.GrabMissing})
	if err != nil {
		t.Fatal(err)
	}
	be.sentFor(t, u)
	for _, how := range []string{"in the client", "gone"} {
		if how == "gone" {
			be.qbt.Entries = slices.DeleteFunc(be.qbt.Entries, func(tr downloadtest.Entry) bool { return tr.Hash == be.a.InfoHash })
		}
		_, err := be.svc.reviveState(ctx, be.req.ID, be.a.ID)
		if !errors.Is(err, ErrReviveWaiting) || !IsUserError(err) {
			t.Fatalf("A %s: err = %v, want ErrReviveWaiting", how, err)
		}
		for _, s := range []string{"«Rosa.1986.B» aspetta l'import di «Rosa.1986.U»", "annulla prima la scelta di «Rosa.1986.U»"} {
			if !strings.Contains(err.Error(), s) {
				t.Errorf("message %q lacks %q", err.Error(), s)
			}
		}
	}
	// U left open is closed by the round of the library: the item is free.
	closed, err := be.svc.CloseUpgrade(ctx, be.req.ID, u.ID)
	if err != nil || !closed {
		t.Fatalf("CloseUpgrade = %v, %v", closed, err)
	}
	if b := be.grabNow(t, be.b.ID); b.State != store.GrabImported || b.RemovePending {
		t.Fatalf("B = %+v, want it imported again once U is closed", b)
	}
	if _, err := be.svc.reviveState(ctx, be.req.ID, be.a.ID); err != nil {
		t.Errorf("after the closing: %v, want A to be revivable", err)
	}
}

// What the person gets when the new torrent of a replacement goes (the
// «annulla» question of message 250): the new grab is read as missing, the
// old one in the library WAITS (note «toglilo o riprovalo»), nothing is
// undone by itself, its torrent and files stay. Only a new grab that fails
// its import, or that is replaced, undoes it (oldRestored).
func TestReplacementWaitsWhenTheNewTorrentVanishes(t *testing.T) {
	t.Parallel()
	w, old, dests := importedFilm(t)
	ctx := context.Background()
	newName := "Rosa.1986.NEW"
	plan, err := w.adoptPlan(t, newName, nil)
	if err != nil {
		t.Fatal(err)
	}
	res, err := w.svc.Adopt(ctx, plan)
	if err != nil {
		t.Fatal(err)
	}
	// The new torrent disappears from the client (the Download page does not
	// remove a torrent of a request: it points to «Elimina la richiesta»).
	w.qbt.Entries = slices.DeleteFunc(w.qbt.Entries, func(tr downloadtest.Entry) bool { return tr.Hash == hashOf(newName) })
	for range 3 {
		w.check(t)
	}
	if n := w.grabNow(t, res.Grab.ID); n.State != store.GrabMissing {
		t.Fatalf("new grab = %+v, want missing", n)
	}
	o := w.grabNow(t, old.ID)
	if o.State != store.GrabReplaced || !o.RemovePending || o.Note != replaceWaitingNote {
		t.Fatalf("old grab = %+v, want it waiting with the note of a missing replacement, not restored", o)
	}
	if b, _ := readFile(dests[0]); b != "OLD-VIDEO" || len(w.qbt.deletes) != 0 || !w.has(old.InfoHash) {
		t.Errorf("library video %q, deletes %v: want everything intact", b, w.qbt.deletes)
	}
	// The new grab is replaced (what a closing or a revival of another does): the old one is restored.
	if err := w.st.SetGrabState(ctx, res.Grab.ID, store.GrabReplaced); err != nil {
		t.Fatal(err)
	}
	w.check(t)
	if o := w.grabNow(t, old.ID); o.State != store.GrabImported || o.RemovePending || o.Note != replaceUndoneNote {
		t.Errorf("old grab = %+v, want imported again", o)
	}
}

// The way back that works (D36 forward, nothing new here): X in the library
// was replaced by N, whose torrent then vanished (N is missing); «Usa questa»
// on X (still replaced, with its torrent in the client) brings X back to
// imported, replaces N, and nothing of X's library is touched.
func TestReviveTheOldOneInTheLibraryWhenTheNewOneIsGone(t *testing.T) {
	t.Parallel()
	w, old, dests := importedFilm(t)
	ctx := context.Background()
	newName := "Rosa.1986.NEW"
	plan, err := w.adoptPlan(t, newName, nil)
	if err != nil {
		t.Fatal(err)
	}
	res, err := w.svc.Adopt(ctx, plan)
	if err != nil {
		t.Fatal(err)
	}
	w.qbt.Entries = slices.DeleteFunc(w.qbt.Entries, func(tr downloadtest.Entry) bool { return tr.Hash == hashOf(newName) })
	for range 2 {
		w.check(t)
	}
	rplan, err := w.svc.PlanAdopt(ctx, AdoptRequest{RequestID: w.req.ID, Revive: old.ID, Replace: true})
	if err != nil {
		t.Fatalf("the old release cannot be brought back: %v", err)
	}
	if _, err := w.svc.Adopt(ctx, rplan); err != nil {
		t.Fatal(err)
	}
	if o := w.grabNow(t, old.ID); o.State != store.GrabImported || o.RemovePending {
		t.Errorf("old grab = %+v, want it imported again", o)
	}
	if n := w.grabNow(t, res.Grab.ID); n.State != store.GrabReplaced {
		t.Errorf("new grab = %+v, want it replaced", n)
	}
	if b, _ := readFile(dests[0]); b != "OLD-VIDEO" || len(w.qbt.deletes) != 0 || !w.has(old.InfoHash) {
		t.Errorf("library video %q, deletes %v: want everything of the old one intact", b, w.qbt.deletes)
	}
}

// The three texts of ErrReviveWaiting, by what the waiting replacement is,
// each an invitation to cancel the choice of the new one (D55): the automatic
// one (D48) also says it ends by itself, one made by hand says it waits, and
// says so when its new download is gone from the client.
func TestReviveWaitingTextsByKindOfReplacement(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name   string
		method string
		state  store.GrabState
		want   string
		not    string
	}{
		{"automatic", MethodUpgrade, store.GrabMissing,
			"«Rosa.1986.B» aspetta l'import di «Rosa.1986.U» (sostituzione automatica): annulla prima la scelta di «Rosa.1986.U», oppure aspetta che sia importata o scartata", ""},
		{"by hand, still among the downloads", MethodAdopted, store.GrabDownloading,
			"«Rosa.1986.B» aspetta l'import di «Rosa.1986.U»: annulla prima la scelta di «Rosa.1986.U», altrimenti la sostituzione resta in attesa finché non è importata", "riprova"},
		{"by hand, gone from the downloads", MethodAdopted, store.GrabMissing,
			"«Rosa.1986.B» aspetta l'import di «Rosa.1986.U», che non è più fra i download: annulla prima la scelta di «Rosa.1986.U»", "riprova"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			be := newBackEnv(t)
			ctx := context.Background()
			be.replaced(t, be.b)
			u, err := be.st.AddGrab(ctx, store.Grab{RequestID: be.req.ID, ReleaseID: "u", InfoHash: hashOf("Rosa.1986.U"), Title: "Rosa.1986.U", Method: c.method, State: c.state})
			if err != nil {
				t.Fatal(err)
			}
			be.sentFor(t, u)
			_, err = be.svc.reviveState(ctx, be.req.ID, be.a.ID)
			if !errors.Is(err, ErrReviveWaiting) || !IsUserError(err) {
				t.Fatalf("err = %v, want ErrReviveWaiting", err)
			}
			if got := strings.TrimPrefix(err.Error(), ErrReviveWaiting.Error()+": "); got != c.want {
				t.Errorf("message = %q, want %q", got, c.want)
			}
			if c.not != "" && strings.Contains(err.Error(), c.not) {
				t.Errorf("message %q must not contain %q", err.Error(), c.not)
			}
		})
	}
}

// failedBackEnv brings A back, makes its swap fail, and returns the env with
// B restored (the state TestReviveBackwardsFailedSwapRestoresTheReplacer checks).
func failedBackEnv(t *testing.T) *backEnv {
	t.Helper()
	be := newBackEnv(t)
	be.revive(t)
	be.complete(t, be.a.InfoHash, map[string]string{"Rosa.1986.A/a.mkv": "A-VIDEO"})
	be.oldFile(t, be.b, filepath.Join(be.root, "elsewhere", "precious.mkv"), "PRECIOUS", 0, 0)
	be.check(t)
	if a := be.grabNow(t, be.a.ID); a.State != store.GrabImportFailed {
		t.Fatalf("A = %+v, want import_failed", a)
	}
	return be
}

// A swap in reverse that failed leaves nothing saved for A: the restored B is
// not replaced by it any more (the replacement of A over B is forgotten).
func TestReviveBackwardsFailedSwapForgetsTheReplacement(t *testing.T) {
	t.Parallel()
	be := failedBackEnv(t)
	ctx := context.Background()
	if saved, err := be.st.Replacements(ctx, be.a.ID); err != nil || len(saved) != 0 {
		t.Errorf("Replacements(A) = %v, %v: want none after the failed swap", saved, err)
	}
	if target, err := be.svc.replacementTarget(ctx, be.grabNow(t, be.b.ID), be.grabNow(t, be.a.ID)); err != nil || target {
		t.Errorf("replacementTarget(B, A) = %v, %v: want false, A is no longer what B waits for", target, err)
	}
}

// After the failure, B replaced in the usual way by a later C is not restored
// by mistake because of A, and keeps waiting for C.
func TestReviveBackwardsAfterFailureBIsReplacedForwardByC(t *testing.T) {
	t.Parallel()
	be := failedBackEnv(t)
	ctx := context.Background()
	be.replaced(t, be.b) // B replaced again, mark on, waits in the library
	c, err := be.st.AddGrab(ctx, store.Grab{RequestID: be.req.ID, ReleaseID: "c", InfoHash: hashOf("Rosa.1986.C"), Title: "Rosa.1986.C", Method: MethodAdopted, State: store.GrabDownloading})
	if err != nil {
		t.Fatal(err)
	}
	if target, err := be.svc.replacementTarget(ctx, be.grabNow(t, be.b.ID), be.grabNow(t, be.a.ID)); err != nil || target {
		t.Fatalf("replacementTarget(B, A) = %v, %v: want false", target, err)
	}
	if got := be.svc.oldImportedState(ctx, be.grabNow(t, be.b.ID), be.svc.log()); got != oldWaitsForImport {
		t.Fatalf("oldImportedState(B) = %v, want it to wait for C", got)
	}
	// C goes missing: B still waits (A, failed, does not count); only C
	// failing or replaced restores B, and then by C alone.
	if err := be.st.SetGrabState(ctx, c.ID, store.GrabMissing); err != nil {
		t.Fatal(err)
	}
	if got := be.svc.oldImportedState(ctx, be.grabNow(t, be.b.ID), be.svc.log()); got != oldWaitsForImport {
		t.Fatalf("with C missing: oldImportedState(B) = %v, want it to wait", got)
	}
	if b := be.grabNow(t, be.b.ID); b.State != store.GrabReplaced || !b.RemovePending {
		t.Fatalf("B = %+v, want it still waiting", b)
	}
}

// The same when the replacement is undone by the monitor (oldRestored: A
// import_failed while B waits): nothing stays saved for A.
func TestReviveBackwardsRestoredReplacerForgetsTheReplacement(t *testing.T) {
	t.Parallel()
	be := newBackEnv(t)
	ctx := context.Background()
	be.revive(t)
	if err := be.st.SetGrabState(ctx, be.a.ID, store.GrabImportFailed); err != nil {
		t.Fatal(err)
	}
	be.check(t)
	if b := be.grabNow(t, be.b.ID); b.State != store.GrabImported || b.Note != replaceUndoneNote {
		t.Fatalf("B = %+v, want it imported again", b)
	}
	if saved, err := be.st.Replacements(ctx, be.a.ID); err != nil || len(saved) != 0 {
		t.Errorf("Replacements(A) = %v, %v: want none", saved, err)
	}
}
