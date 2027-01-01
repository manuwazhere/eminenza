package requests

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/store"
)

// D55: «Annulla sostituzione», CancelReplacement and its plan.

// cancelNow plans the cancel of grabID and confirms it.
func cancelNow(t *testing.T, svc *Service, requestID, grabID int64) (CancelPlan, CancelResult) {
	t.Helper()
	plan, err := svc.PlanCancel(ctx, requestID, grabID)
	if err != nil {
		t.Fatalf("PlanCancel: %v", err)
	}
	res, err := svc.CancelReplacement(ctx, requestID, grabID, plan)
	if err != nil {
		t.Fatalf("CancelReplacement: %v", err)
	}
	return plan, res
}

// cancelEvents counts the events of a kind of a request.
func cancelEvents(t *testing.T, st *store.Store, requestID int64, kind string) int {
	t.Helper()
	n := 0
	for _, e := range eventsOf(t, st, requestID) {
		if e.Kind == kind {
			n++
		}
	}
	return n
}

// The whole way, by hand: a release chosen over a film in the library is
// cancelled while it downloads. Its torrent goes with its files, its release
// is discarded, the library replacement saved for it is forgotten, the old
// grab is imported again with its torrent and its files untouched, and the
// event says it. A second cancel finds nothing to cancel.
func TestCancelADownloadingReplacementOverTheLibrary(t *testing.T) {
	t.Parallel()
	w, old, dests := importedFilm(t)
	plan, err := w.adoptPlan(t, "Rosa.1986.NEW", nil)
	if err != nil {
		t.Fatal(err)
	}
	ares, err := w.svc.Adopt(ctx, plan)
	if err != nil {
		t.Fatal(err)
	}
	u := ares.Grab
	if saved, _ := w.st.Replacements(ctx, u.ID); len(saved[old.ID]) == 0 {
		t.Fatalf("saved replacements = %v, want the old grab", saved)
	}
	before := w.snap(t)

	cp, res := cancelNow(t, w.svc, w.req.ID, u.ID)
	if cp.Moved || cp.Grab.ID != u.ID || len(cp.Olds) != 1 || cp.Olds[0].Grab.ID != old.ID || cp.Olds[0].How != CancelOldImported ||
		cp.Torrent != CancelTorrentRemove || !cp.Files {
		t.Fatalf("plan = %+v", cp)
	}
	g := w.grabNow(t, u.ID)
	if g.State != store.GrabReplaced || g.Note != replaceCancelledNote+": torrent tolto con i file" || !IsReplacementNote(g.Note) {
		t.Errorf("cancelled grab = %s %q", g.State, g.Note)
	}
	if want := []string{u.InfoHash + " true"}; !slices.Equal(w.qbt.deletes, want) {
		t.Errorf("deletes = %v, want %v", w.qbt.deletes, want)
	}
	o := w.grabNow(t, old.ID)
	if o.State != store.GrabImported || o.RemovePending || o.Note != replaceUndoneNote {
		t.Errorf("old grab = %+v, want imported again", o)
	}
	if len(res.Restored) != 1 || res.Restored[0].ID != old.ID || len(res.NotRestored) != 0 {
		t.Errorf("result = %+v", res)
	}
	if saved, _ := w.st.Replacements(ctx, u.ID); len(saved) != 0 {
		t.Errorf("saved replacements = %v, want none", saved)
	}
	disc, _ := w.st.Discarded(ctx, w.req.ID)
	if !disc[u.ReleaseID] || !disc[u.InfoHash] {
		t.Errorf("discarded = %v, want the release and its hash", disc)
	}
	if !hasEvent(eventsOf(t, w.st, w.req.ID), EventReplaceCancelled, g.Note+": "+u.Title) {
		t.Errorf("events = %+v", eventsOf(t, w.st, w.req.ID))
	}
	if !w.has(old.InfoHash) || !before.sameLibrary(w.snap(t)) {
		t.Error("the old torrent or the library was touched")
	}
	for _, d := range dests {
		if _, err := readFile(d); err != nil {
			t.Errorf("file of the library gone: %v", err)
		}
	}
	if _, err := w.svc.PlanCancel(ctx, w.req.ID, u.ID); !errors.Is(err, ErrCancelNothing) || !IsUserError(err) {
		t.Errorf("second cancel: %v, want ErrCancelNothing", err)
	}
}

// A new grab whose torrent is gone (missing): nothing to remove; the old one,
// waiting with the note of a missing replacement, is imported again.
func TestCancelAMissingReplacementFreesTheOldOne(t *testing.T) {
	t.Parallel()
	u := newUpgradeScenario(t, MethodAdopted, store.GrabMissing, false)
	u.svc.finishReplacement(ctx, u.grabNow(t, u.old.ID))
	if n := u.grabNow(t, u.old.ID).Note; n != replaceWaitingNote {
		t.Fatalf("old note = %q, want the waiting note", n)
	}
	cp, _ := cancelNow(t, u.svc, u.req.ID, u.up.ID)
	if cp.Torrent != CancelTorrentNone {
		t.Errorf("torrent = %s, want none", cp.Torrent)
	}
	if g := u.grabNow(t, u.up.ID); g.State != store.GrabReplaced || g.Note != replaceCancelledNote+": il torrent non c'è più" {
		t.Errorf("cancelled grab = %s %q", g.State, g.Note)
	}
	if o := u.grabNow(t, u.old.ID); o.State != store.GrabImported || o.RemovePending || o.Note != replaceUndoneNote {
		t.Errorf("old grab = %+v, want imported again", o)
	}
	if len(u.qbt.deletes) != 0 {
		t.Errorf("deletes = %v", u.qbt.deletes)
	}
}

// A new grab whose swap failed (import_failed): the old one is back already;
// the cancel takes the torrent of the new one away and forgets its saved
// replacement.
func TestCancelAnImportFailedReplacementTakesItsTorrent(t *testing.T) {
	t.Parallel()
	w, old, dests := importedFilm(t)
	u := w.grab(t, 0, 0, "Rosa.1986.NEW", store.GrabImportFailed)
	w.partial(u.Title)
	if err := w.st.SaveReplacement(ctx, w.req.ID, u.ID, old.ID, dests); err != nil {
		t.Fatal(err)
	}
	cp, _ := cancelNow(t, w.svc, w.req.ID, u.ID)
	if len(cp.Olds) != 1 || cp.Olds[0].How != CancelOldBack {
		t.Errorf("olds = %+v, want the old one back already", cp.Olds)
	}
	if want := []string{u.InfoHash + " true"}; !slices.Equal(w.qbt.deletes, want) {
		t.Errorf("deletes = %v, want %v", w.qbt.deletes, want)
	}
	if saved, _ := w.st.Replacements(ctx, u.ID); len(saved) != 0 {
		t.Errorf("saved replacements = %v, want none", saved)
	}
	if o := w.grabNow(t, old.ID); o.State != store.GrabImported {
		t.Errorf("old grab = %+v", o)
	}
	if g := w.grabNow(t, u.ID); g.State != store.GrabReplaced {
		t.Errorf("cancelled grab = %+v", g)
	}
}

// An old grab not in the library whose torrent waits, stopped, in the client
// (D38): it goes back to downloading with its mark off, in the transaction of
// the cancel, and its torrent is started again.
func TestCancelTakesUpTheOldTorrentStillInTheClient(t *testing.T) {
	t.Parallel()
	re := newReviveEnv(t, true, true)
	cp, res := cancelNow(t, re.svc, re.movie.ID, re.n.ID)
	if len(cp.Olds) != 1 || cp.Olds[0].Grab.ID != re.r.ID || cp.Olds[0].How != CancelOldInClient || !cp.Olds[0].Paused {
		t.Fatalf("olds = %+v", cp.Olds)
	}
	r := re.grab(t, re.r.ID)
	if r.State != store.GrabDownloading || r.RemovePending || r.Note != cancelBackNote || r.ProgressAt.Unix() != re.now.Unix() {
		t.Errorf("old grab = %+v, want it downloading again", r)
	}
	if len(re.resumed) != 1 {
		t.Errorf("resumed = %v, want the old torrent", re.resumed)
	}
	if want := []string{re.nHash + " true"}; !slices.Equal(re.qbt.deletes, want) {
		t.Errorf("deletes = %v, want %v", re.qbt.deletes, want)
	}
	if n := re.grab(t, re.n.ID); n.State != store.GrabReplaced {
		t.Errorf("cancelled grab = %+v", n)
	}
	if len(res.Restored) != 1 || res.Restored[0].ID != re.r.ID {
		t.Errorf("result = %+v", res)
	}
}

// failingResumer cannot start a torrent again.
type failingResumer struct{ Torrents }

func (failingResumer) Resume(context.Context, string) error {
	return errors.New("disk full")
}

// A torrent taken up again that does not start: the cancel is done all the
// same, and the note of the old grab says to start it from Download.
func TestCancelWithAnOldTorrentThatDoesNotStart(t *testing.T) {
	t.Parallel()
	re := newReviveEnv(t, true, true)
	re.svc.Torrents = failingResumer{Torrents: re.svc.Torrents}
	cancelNow(t, re.svc, re.movie.ID, re.n.ID)
	r := re.grab(t, re.r.ID)
	if r.State != store.GrabDownloading || r.RemovePending || !strings.Contains(r.Note, "riavvialo dalla pagina Download") {
		t.Errorf("old grab = %+v", r)
	}
	if n := re.grab(t, re.n.ID); n.State != store.GrabReplaced {
		t.Errorf("cancelled grab = %+v", n)
	}
}

// The old one replaced by hand and gone (not in the library, its torrent no
// longer in the client): the cancel is refused, nothing changes (decision 1).
func TestCancelRefusedWhenTheOldOneIsGone(t *testing.T) {
	t.Parallel()
	re := newReviveEnv(t, false, true)
	_, err := re.svc.PlanCancel(ctx, re.movie.ID, re.n.ID)
	if !errors.Is(err, ErrCancelOldGone) || !IsUserError(err) || !strings.Contains(err.Error(), "scegli un'altra release, che sostituisce questa") {
		t.Fatalf("err = %v, want ErrCancelOldGone", err)
	}
	// The same with the mark still on (the monitor has not cleared it yet).
	if err := re.st.SetRemovePending(ctx, re.r.ID, true); err != nil {
		t.Fatal(err)
	}
	if _, err := re.svc.PlanCancel(ctx, re.movie.ID, re.n.ID); !errors.Is(err, ErrCancelOldGone) {
		t.Fatalf("with the mark: err = %v, want ErrCancelOldGone", err)
	}
	if n := re.grab(t, re.n.ID); n.State != store.GrabDownloading || len(re.qbt.deletes) != 0 {
		t.Errorf("the plan changed something: %+v, deletes %v", n, re.qbt.deletes)
	}
}

// The old torrent retiring (seeding to the minimum before it goes): refused.
func TestCancelRefusedWhenTheOldTorrentIsRetiring(t *testing.T) {
	t.Parallel()
	re := newReviveEnv(t, false, true)
	if err := re.st.SetRemovePending(ctx, re.r.ID, true); err != nil {
		t.Fatal(err)
	}
	h := strings.Repeat("a", 40)
	re.qbt.Entries = append(re.qbt.Entries, otherCategoryTorrent(h))
	re.svc.Torrents = retiringService{Torrents: re.svc.Torrents, hash: h}
	if _, err := re.svc.PlanCancel(ctx, re.movie.ID, re.n.ID); !errors.Is(err, ErrCancelRetiring) || !IsUserError(err) {
		t.Fatalf("err = %v, want ErrCancelRetiring", err)
	}
}

// A pack that replaced the episodes in the library (D42): every one of them
// is imported again.
func TestCancelAPackBringsBackEveryEpisode(t *testing.T) {
	t.Parallel()
	w := newSwapEnv(t, true)
	w.downloads()
	var eps []store.Grab
	for e := 1; e <= 2; e++ {
		g := w.grab(t, 1, e, fmt.Sprintf("Serie.Finta.S01E0%d.ITA", e), store.GrabImported)
		w.oldFile(t, g, filepath.Join(w.im.TVDir, "Serie Finta", "Season 01", fmt.Sprintf("Serie Finta S01E0%d.mkv", e)), "EP", 1, e)
		w.replaced(t, g)
		eps = append(eps, g)
	}
	pack := w.grab(t, 1, 0, "Serie.Finta.S01.ITA", store.GrabDownloading)
	w.partial(pack.Title)
	cp, res := cancelNow(t, w.svc, w.req.ID, pack.ID)
	if len(cp.Olds) != 2 || len(res.Restored) != 2 {
		t.Fatalf("olds = %+v, result = %+v", cp.Olds, res)
	}
	for _, e := range eps {
		if g := w.grabNow(t, e.ID); g.State != store.GrabImported || g.RemovePending {
			t.Errorf("episode = %+v, want imported again", g)
		}
	}
	if g := w.grabNow(t, pack.ID); g.State != store.GrabReplaced {
		t.Errorf("pack = %+v", g)
	}
}

// A replaced release brought back over the one in the library (D54, the
// saved replacement names the newer grab) is cancelled: the newer one is
// imported again and the one brought back goes.
func TestCancelARevivalOverTheLibraryBringsBackTheReplacer(t *testing.T) {
	t.Parallel()
	be := newBackEnv(t)
	be.revive(t)
	if b := be.grabNow(t, be.b.ID); b.State != store.GrabReplaced || !b.RemovePending {
		t.Fatalf("B = %+v, want it waiting for A", b)
	}
	cp, _ := cancelNow(t, be.svc, be.req.ID, be.a.ID)
	if len(cp.Olds) != 1 || cp.Olds[0].Grab.ID != be.b.ID || cp.Olds[0].How != CancelOldImported {
		t.Fatalf("olds = %+v", cp.Olds)
	}
	if b := be.grabNow(t, be.b.ID); b.State != store.GrabImported || b.RemovePending {
		t.Errorf("B = %+v, want imported again", b)
	}
	if a := be.grabNow(t, be.a.ID); a.State != store.GrabReplaced || !strings.HasPrefix(a.Note, replaceCancelledNote) {
		t.Errorf("A = %+v", a)
	}
	if saved, _ := be.st.Replacements(ctx, be.a.ID); len(saved) != 0 {
		t.Errorf("saved replacements of A = %v", saved)
	}
	if !be.has(be.b.InfoHash) || slices.Contains(be.qbt.deletes, be.b.InfoHash+" true") {
		t.Errorf("deletes = %v: B's torrent must stay", be.qbt.deletes)
	}
}

// A torrent that another request uses stays: the grab is cancelled all the same.
func TestCancelKeepsATorrentOfAnotherRequest(t *testing.T) {
	t.Parallel()
	u := newUpgradeScenario(t, MethodAdopted, store.GrabDownloading, true)
	other, _, err := u.st.AddRequest(ctx, store.Request{Kind: "movie", TMDBID: 999, Title: "Altro", Year: 2000}, []store.Item{{}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := u.st.AddGrab(ctx, store.Grab{RequestID: other.ID, ReleaseID: "rel-other", InfoHash: u.up.InfoHash, Title: u.title, Method: "torrent", State: store.GrabDownloading}); err != nil {
		t.Skipf("the store does not allow the same hash on two requests: %v", err)
	}
	cp, _ := cancelNow(t, u.svc, u.req.ID, u.up.ID)
	if cp.Torrent != CancelTorrentShared {
		t.Errorf("torrent = %s, want shared", cp.Torrent)
	}
	if g := u.grabNow(t, u.up.ID); g.State != store.GrabReplaced || g.Note != replaceCancelledNote+sharedSuffix {
		t.Errorf("grab = %s %q", g.State, g.Note)
	}
	if len(u.qbt.deletes) != 0 || !u.has(u.up.InfoHash) {
		t.Errorf("deletes = %v, want the torrent kept", u.qbt.deletes)
	}
	if o := u.grabNow(t, u.old.ID); o.State != store.GrabImported {
		t.Errorf("old grab = %+v", o)
	}
}

// What is refused, with nothing changed: a swap under way, a partial or an
// imported new grab, one being sent, and a grab that replaces nothing.
func TestCancelRefusals(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name  string
		state store.GrabState
		swap  bool
		want  error
	}{
		{"swap under way", store.GrabCompleted, true, ErrCancelSwap},
		{"partial", store.GrabPartial, false, ErrCancelPartial},
		{"imported", store.GrabImported, false, ErrCancelImported},
		{"being sent", store.GrabReserved, false, ErrCancelSending},
	} {
		t.Run(c.name, func(t *testing.T) {
			u := newUpgradeScenario(t, MethodAdopted, c.state, true)
			if c.swap {
				if _, err := u.st.BeginSwap(ctx, u.req.ID, u.up.ID, nil, nil); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := u.svc.PlanCancel(ctx, u.req.ID, u.up.ID); !errors.Is(err, c.want) || !IsUserError(err) {
				t.Fatalf("err = %v, want %v", err, c.want)
			}
			if g := u.grabNow(t, u.up.ID); g.State != c.state || len(u.qbt.deletes) != 0 {
				t.Errorf("grab = %+v, deletes = %v: nothing may change", g, u.qbt.deletes)
			}
			if o := u.grabNow(t, u.old.ID); o.State != store.GrabReplaced || !o.RemovePending {
				t.Errorf("old grab = %+v", o)
			}
		})
	}
	t.Run("replaces nothing", func(t *testing.T) {
		e := newMonitorEnv(t)
		if _, err := e.svc.PlanCancel(ctx, e.req.ID, e.grab.ID); !errors.Is(err, ErrCancelNothing) || !IsUserError(err) {
			t.Fatalf("err = %v, want ErrCancelNothing", err)
		}
	})
	t.Run("no such grab", func(t *testing.T) {
		e := newMonitorEnv(t)
		if _, err := e.svc.PlanCancel(ctx, e.req.ID, e.grab.ID+100); err == nil || !IsUserError(err) {
			t.Fatalf("err = %v, want a user error", err)
		}
	})
}

// The plan changed between the plan and its confirmation: nothing is done.
func TestCancelChangedSinceThePlan(t *testing.T) {
	t.Parallel()
	u := newUpgradeScenario(t, MethodAdopted, store.GrabDownloading, true)
	plan, err := u.svc.PlanCancel(ctx, u.req.ID, u.up.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := u.st.SetGrabState(ctx, u.up.ID, store.GrabStalled); err != nil {
		t.Fatal(err)
	}
	if _, err := u.svc.CancelReplacement(ctx, u.req.ID, u.up.ID, plan); !errors.Is(err, ErrCancelChanged) || !IsUserError(err) {
		t.Fatalf("err = %v, want ErrCancelChanged", err)
	}
	if g := u.grabNow(t, u.up.ID); g.State != store.GrabStalled || len(u.qbt.deletes) != 0 {
		t.Errorf("grab = %+v, deletes = %v: nothing may change", g, u.qbt.deletes)
	}
	if o := u.grabNow(t, u.old.ID); o.State != store.GrabReplaced || !o.RemovePending {
		t.Errorf("old grab = %+v", o)
	}
	if disc, _ := u.st.Discarded(ctx, u.req.ID); len(disc) != 0 || len(eventsOf(t, u.st, u.req.ID)) != 0 {
		t.Errorf("discarded %v, events %+v", disc, eventsOf(t, u.st, u.req.ID))
	}
	// The plan made again goes.
	cancelNow(t, u.svc, u.req.ID, u.up.ID)
	if o := u.grabNow(t, u.old.ID); o.State != store.GrabImported {
		t.Errorf("old grab = %+v", o)
	}
}

// movedScenario: a film in the library replaced by hand by G, which the
// monitor replaced since with an alternative C (blocked, no imports: G's
// torrent removed by the monitor).
func movedScenario(t *testing.T) (*swapEnv, store.Grab, store.Grab, store.Grab) {
	t.Helper()
	w, old, dests := importedFilm(t)
	w.replaced(t, old)
	g := w.grab(t, 0, 0, "Rosa.1986.G", store.GrabReplaced)
	if err := w.st.SaveReplacement(ctx, w.req.ID, g.ID, old.ID, dests); err != nil {
		t.Fatal(err)
	}
	c := w.grab(t, 0, 0, "Rosa.1986.C", store.GrabDownloading)
	w.partial(c.Title)
	return w, old, g, c
}

// The monitor replaced the grab asked for: the plan acts on the grab that
// holds the item now, and says so; the saved replacement of both goes.
func TestCancelActsOnTheCurrentGrabOfTheItem(t *testing.T) {
	t.Parallel()
	w, old, g, c := movedScenario(t)
	cp, _ := cancelNow(t, w.svc, w.req.ID, g.ID)
	if !cp.Moved || cp.Chosen.ID != g.ID || cp.Grab.ID != c.ID || len(cp.Olds) != 1 || cp.Olds[0].Grab.ID != old.ID {
		t.Fatalf("plan = %+v", cp)
	}
	if x := w.grabNow(t, c.ID); x.State != store.GrabReplaced {
		t.Errorf("C = %+v", x)
	}
	if o := w.grabNow(t, old.ID); o.State != store.GrabImported {
		t.Errorf("old grab = %+v", o)
	}
	for _, id := range []int64{g.ID, c.ID} {
		if saved, _ := w.st.Replacements(ctx, id); len(saved) != 0 {
			t.Errorf("saved replacements of %d = %v", id, saved)
		}
	}
}

// The grab that holds the item changes between the plan and its
// confirmation (the monitor replaced it again): ErrCancelChanged, nothing done.
func TestCancelChangedWhenTheCurrentGrabChanges(t *testing.T) {
	t.Parallel()
	w, old, g, c := movedScenario(t)
	plan, err := w.svc.PlanCancel(ctx, w.req.ID, g.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := w.st.SetGrabState(ctx, c.ID, store.GrabReplaced); err != nil {
		t.Fatal(err)
	}
	d := w.grab(t, 0, 0, "Rosa.1986.D", store.GrabDownloading)
	w.partial(d.Title)
	if _, err := w.svc.CancelReplacement(ctx, w.req.ID, g.ID, plan); !errors.Is(err, ErrCancelChanged) {
		t.Fatalf("err = %v, want ErrCancelChanged", err)
	}
	if x := w.grabNow(t, d.ID); x.State != store.GrabDownloading || len(w.qbt.deletes) != 0 {
		t.Errorf("D = %+v, deletes = %v", x, w.qbt.deletes)
	}
	if o := w.grabNow(t, old.ID); o.State != store.GrabReplaced || !o.RemovePending {
		t.Errorf("old grab = %+v", o)
	}
}

// busyRemover refuses the removal as the engine does while files in the
// same place are being removed.
type busyRemover struct{ Torrents }

func (busyRemover) Delete(_ context.Context, hash string, _ bool) error {
	return fmt.Errorf("remove torrent %s: %w", hash, download.ErrBusy)
}

// The downloader refuses the removal (ErrBusy) or the torrent is being
// checked (ErrTorrentChecking): nothing changes, the person tries again;
// never a release discarded.
func TestCancelBusyOrCheckingChangesNothing(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name string
		wrap func(Torrents, string) Torrents
		want error
	}{
		{"busy", func(tr Torrents, _ string) Torrents { return busyRemover{tr} }, ErrCancelBusy},
		{"checking", func(tr Torrents, h string) Torrents { return newCheckingEngine(tr, false, h) }, ErrTorrentChecking},
	} {
		t.Run(c.name, func(t *testing.T) {
			u := newUpgradeScenario(t, MethodAdopted, store.GrabDownloading, true)
			plan, err := u.svc.PlanCancel(ctx, u.req.ID, u.up.ID)
			if err != nil {
				t.Fatal(err)
			}
			u.svc.Torrents = c.wrap(u.svc.Torrents, u.up.InfoHash)
			if _, err := u.svc.CancelReplacement(ctx, u.req.ID, u.up.ID, plan); !errors.Is(err, c.want) || !IsUserError(err) {
				t.Fatalf("err = %v, want %v", err, c.want)
			}
			if g := u.grabNow(t, u.up.ID); g.State != store.GrabDownloading || len(u.qbt.deletes) != 0 {
				t.Errorf("grab = %+v, deletes %v", g, u.qbt.deletes)
			}
			if o := u.grabNow(t, u.old.ID); o.State != store.GrabReplaced || !o.RemovePending {
				t.Errorf("old grab = %+v", o)
			}
			if disc, _ := u.st.Discarded(ctx, u.req.ID); len(disc) != 0 {
				t.Errorf("discarded = %v", disc)
			}
			if c.name == "checking" {
				if _, err := u.svc.PlanCancel(ctx, u.req.ID, u.up.ID); !errors.Is(err, ErrTorrentChecking) {
					t.Errorf("plan while checking: %v", err)
				}
			}
		})
	}
}

// The cancel waits for the lock of the request (Lock, not TryLock): while
// another holds it nothing happens, then the cancel is done.
func TestCancelWaitsForTheLockOfTheRequest(t *testing.T) {
	t.Parallel()
	u := newUpgradeScenario(t, MethodAdopted, store.GrabDownloading, true)
	plan, err := u.svc.PlanCancel(ctx, u.req.ID, u.up.ID)
	if err != nil {
		t.Fatal(err)
	}
	unlock, ok := u.st.RequestLocks().TryLock(u.req.ID)
	if !ok {
		t.Fatal("the lock is not free")
	}
	done := make(chan error, 1)
	go func() {
		_, err := u.svc.CancelReplacement(ctx, u.req.ID, u.up.ID, plan)
		done <- err
	}()
	select {
	case err := <-done:
		unlock()
		t.Fatalf("the cancel did not wait for the lock: %v", err)
	case <-time.After(200 * time.Millisecond):
	}
	if g := u.grabNow(t, u.up.ID); g.State != store.GrabDownloading {
		t.Errorf("grab = %+v while the lock is held", g)
	}
	unlock()
	if err := <-done; err != nil {
		t.Fatalf("cancel after the lock: %v", err)
	}
	if g := u.grabNow(t, u.up.ID); g.State != store.GrabReplaced {
		t.Errorf("grab = %+v, want replaced", g)
	}
}

// D48: a replacement of the automatic kind cancelled by hand. The same
// release is never taken again (its grab replaced, its release discarded),
// and the library row of the item starts again from now: the next search an
// interval away, not at the next round.
func TestCancelAnAutomaticReplacementPostponesTheItem(t *testing.T) {
	t.Parallel()
	uw := newUpgradeWorld(t)
	t0 := time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC)
	uw.now = t0
	uw.offer(rel(upNew1080, 4*gib, 10), rel(upNew1080b, 4*gib, 10))
	if res := uw.upgrade(t); res.Status != UpgradeSent || res.Release != upNew1080 {
		t.Fatalf("upgrade = %+v", res)
	}
	var up store.Grab
	for _, g := range uw.grabsOf(t) {
		if g.Method == MethodUpgrade {
			up = g
		}
	}
	// The row the round made again after the send: its last search the
	// import of the old grab, long past, due at once.
	past := t0.Add(-30 * 24 * time.Hour)
	if err := uw.st.SaveSchedule(ctx, store.Schedule{RequestID: uw.req.ID, AnchorAt: past, LastAt: past, NextAt: past.Add(7 * 24 * time.Hour),
		State: store.ScheduleActive, Kind: store.ScheduleLibrary}); err != nil {
		t.Fatal(err)
	}
	uw.now = t0.Add(time.Hour)
	cancelNow(t, uw.svc, uw.req.ID, up.ID)
	if o := uw.grabNow(t, uw.old.ID); o.State != store.GrabImported {
		t.Fatalf("old grab = %+v", o)
	}
	row, err := uw.st.Schedule(ctx, uw.req.ID, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if row.Kind != store.ScheduleLibrary || row.LastAt.Unix() != uw.now.Unix() || row.NextAt.Unix() != uw.now.Add(7*24*time.Hour).Unix() {
		t.Errorf("row = %+v, want last = now and next an interval after", row)
	}
	res, err := uw.svc.UpgradeItem(ctx, uw.req.ID, 0, 0)
	if err != nil || res.Status != UpgradeSent || res.Release != upNew1080b {
		t.Fatalf("after the cancel: %+v, %v, want the other release", res, err)
	}
}

// With no row (the round has not made it again yet), the cancel makes one,
// from now; a row of another kind at the key is left alone; and a grab by
// hand never touches the rows.
func TestPostponeLibraryRow(t *testing.T) {
	t.Parallel()
	e := newMonitorEnv(t)
	now := time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC)
	if err := PostponeLibraryRow(ctx, e.st, e.req.ID, 0, 0, now); err != nil {
		t.Fatal(err)
	}
	row, err := e.st.Schedule(ctx, e.req.ID, 0, 0)
	if err != nil || row.Kind != store.ScheduleLibrary || row.LastAt.Unix() != now.Unix() || !row.NextAt.After(now) {
		t.Fatalf("row = %+v, %v", row, err)
	}
	item := store.Schedule{RequestID: e.req.ID, Season: 1, AnchorAt: now, NextAt: now, State: store.ScheduleActive, Kind: store.ScheduleItem}
	if err := e.st.SaveSchedule(ctx, item); err != nil {
		t.Fatal(err)
	}
	if err := PostponeLibraryRow(ctx, e.st, e.req.ID, 1, 0, now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if got, _ := e.st.Schedule(ctx, e.req.ID, 1, 0); got.Kind != store.ScheduleItem || !got.LastAt.IsZero() {
		t.Errorf("item row = %+v, want it untouched", got)
	}

	u := newUpgradeScenario(t, MethodAdopted, store.GrabDownloading, true)
	cancelNow(t, u.svc, u.req.ID, u.up.ID)
	if _, err := u.st.Schedule(ctx, u.req.ID, 0, 0); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("a cancel by hand made a row: %v", err)
	}
}

// The note of a missing replacement written before D55 is still known: the
// panel shows it, it is not written again (no second event), and the usual
// waiting note comes back over it; the new text is known too.
func TestTheWaitingNoteBeforeD55IsStillKnown(t *testing.T) {
	t.Parallel()
	for _, n := range []string{replaceWaitingNoteLegacy, replaceWaitingNote} {
		if !IsReplacementNote(n) || isNormalReplacementNote(n) {
			t.Errorf("note %q: replacement %v, normal %v", n, IsReplacementNote(n), isNormalReplacementNote(n))
		}
	}
	if !IsReplacementNote(replaceCancelledNote+": torrent tolto con i file") || !IsReplacementNote(cancelBackNote) {
		t.Error("the notes of a cancel are not replacement notes")
	}
	u := newUpgradeScenario(t, MethodAdopted, store.GrabMissing, false)
	o := u.grabNow(t, u.old.ID)
	o.Note = replaceWaitingNoteLegacy
	if err := u.st.UpdateGrab(ctx, o); err != nil {
		t.Fatal(err)
	}
	u.svc.finishReplacement(ctx, u.grabNow(t, u.old.ID))
	if got := u.grabNow(t, u.old.ID); got.Note != replaceWaitingNoteLegacy {
		t.Errorf("old note = %q, want the note before D55 left as it is", got.Note)
	}
	if n := cancelEvents(t, u.st, u.req.ID, EventReplaceWaiting); n != 0 {
		t.Errorf("%d events of %s, want none", n, EventReplaceWaiting)
	}
	if err := u.st.SetGrabState(ctx, u.up.ID, store.GrabDownloading); err != nil {
		t.Fatal(err)
	}
	u.partial(u.title)
	u.svc.finishReplacement(ctx, u.grabNow(t, u.old.ID))
	if got := u.grabNow(t, u.old.ID); got.Note != keptInLibraryNote {
		t.Errorf("old note = %q, want the usual waiting note", got.Note)
	}
}

// A destination taken by another file says so in Italian in the note.
func TestImportFailedNoteOfADestinationTaken(t *testing.T) {
	t.Parallel()
	e := newMonitorEnv(t)
	im, _ := withLibrary(t, e, map[string]int{"Rosa/rosa.1986.mkv": 100})
	dest := filepath.Join(im.MoviesDir, "Il nome della rosa (1986) [tmdbid-192]", "Il nome della rosa (1986).mkv")
	write(t, dest, "someone else's")
	g := e.check(t).Checks[0].Grab
	if g.State != store.GrabImportFailed || !strings.Contains(g.Note, "import non riuscito: nella destinazione c'è già un altro file") ||
		!strings.Contains(g.Note, dest) || strings.Contains(g.Note, "a different file") {
		t.Errorf("note = %q", g.Note)
	}
}

// D54 in reverse whose swap failed: the replacer B is back in the library and
// swapFailed forgot the saved replacement of A. The cancel of A still works:
// B, back already, stays imported; A's torrent goes, A is replaced, its
// release discarded.
func TestCancelARevivalWhoseSwapFailed(t *testing.T) {
	t.Parallel()
	be := failedBackEnv(t)
	if saved, _ := be.st.Replacements(ctx, be.a.ID); len(saved) != 0 {
		t.Fatalf("saved replacements of A = %v, want none (swapFailed)", saved)
	}
	if b := be.grabNow(t, be.b.ID); b.State != store.GrabImported {
		t.Fatalf("B = %+v, want it back", b)
	}
	cp, _ := cancelNow(t, be.svc, be.req.ID, be.a.ID)
	if len(cp.Olds) != 1 || cp.Olds[0].Grab.ID != be.b.ID || cp.Olds[0].How != CancelOldBack || cp.Torrent != CancelTorrentRemove {
		t.Fatalf("plan = %+v", cp)
	}
	if a := be.grabNow(t, be.a.ID); a.State != store.GrabReplaced || !strings.HasPrefix(a.Note, replaceCancelledNote) {
		t.Errorf("A = %+v", a)
	}
	if b := be.grabNow(t, be.b.ID); b.State != store.GrabImported {
		t.Errorf("B = %+v", b)
	}
	if !slices.ContainsFunc(be.qbt.deletes, func(d string) bool { return strings.HasPrefix(d, be.a.InfoHash+" ") }) || !be.has(be.b.InfoHash) {
		t.Errorf("deletes = %v, want A's torrent only", be.qbt.deletes)
	}
	if disc, _ := be.st.Discarded(ctx, be.req.ID); !disc[be.a.InfoHash] {
		t.Errorf("discarded = %v", disc)
	}
	if cancelEvents(t, be.st, be.req.ID, EventReplaceCancelled) != 1 {
		t.Errorf("events = %+v", eventsOf(t, be.st, be.req.ID))
	}
}
