package requests

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/download/downloadtest"
	"github.com/manuwazhere/eminenza/internal/scoring"
	"github.com/manuwazhere/eminenza/internal/store"
)

// The grabs of the automatic replacement (MethodUpgrade, D48): the method
// reaches the grab, three guards of the monitor, the closing of one left open.

func eventsOf(t *testing.T, st *store.Store, requestID int64) []store.Event {
	t.Helper()
	ev, err := st.Events(ctx, requestID)
	if err != nil {
		t.Fatal(err)
	}
	return ev
}

func hasEvent(evs []store.Event, kind, text string) bool {
	return slices.ContainsFunc(evs, func(e store.Event) bool { return e.Kind == kind && strings.Contains(e.Message, text) })
}

// --- the method reaches the grab ---

// A release chosen with the method upgrade makes a grab of that method, with
// the event of the automatic replacement; without it everything is as before.
func TestChooseMethodReachesTheGrab(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		method, wantMethod, wantEvent, wantText string
	}{
		{"", MethodManual, EventChosen, "release scelta a mano"},
		{MethodManual, MethodManual, EventChosen, "release scelta a mano"},
		{MethodUpgrade, MethodUpgrade, EventUpgradeSent, "release scelta dalla sostituzione automatica"},
	} {
		t.Run("method "+c.method, func(t *testing.T) {
			e, fg, _ := chooseEnv(t)
			plan, err := e.svc.PlanChoose(ctx, ChooseRequest{RequestID: e.movie.ID, ReleaseID: fg.ReleaseID, Method: c.method})
			if err != nil {
				t.Fatal(err)
			}
			res, err := e.svc.Adopt(ctx, plan)
			if err != nil {
				t.Fatal(err)
			}
			if res.Grab.Method != c.wantMethod {
				t.Errorf("method = %q, want %q", res.Grab.Method, c.wantMethod)
			}
			evs := eventsOf(t, e.st, e.movie.ID)
			if len(evs) != 1 || !hasEvent(evs, c.wantEvent, c.wantText) {
				t.Errorf("events = %+v, want one %s with %q", evs, c.wantEvent, c.wantText)
			}
		})
	}
}

// The old grab replaced by an upgrade says «sostituzione automatica», not
// «scelto a mano»; by a choice by hand it says what it always said.
func TestReplacedNoteOfAnUpgrade(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		method, wantNote, notNote, wantEvent string
	}{
		{"", "sostituito a mano da un torrent scelto a mano: Rosa.1986.NEW", "automatica", "sostituito a mano: Rosa.1986.OLD"},
		{MethodUpgrade, "sostituito da un torrent scelto dalla sostituzione automatica: Rosa.1986.NEW", "a mano", "sostituito dalla sostituzione automatica: Rosa.1986.OLD"},
	} {
		t.Run("method "+c.method, func(t *testing.T) {
			w, old, _ := importedFilm(t)
			plan, err := w.svc.PlanAdopt(ctx, AdoptRequest{RequestID: w.req.ID, Hash: w.partial("Rosa.1986.NEW"), Replace: true,
				Chosen: &Chosen{ReleaseID: "rel-new", Indexer: "fake", Score: 50, Method: c.method}})
			if err != nil {
				t.Fatal(err)
			}
			res, err := w.svc.Adopt(ctx, plan)
			if err != nil {
				t.Fatal(err)
			}
			wantMethod := cmpOr(c.method, MethodManual)
			if res.Grab.Method != wantMethod {
				t.Errorf("method = %q, want %q", res.Grab.Method, wantMethod)
			}
			o := w.grabNow(t, old.ID)
			if !strings.Contains(o.Note, c.wantNote) || strings.Contains(o.Note, c.notNote) {
				t.Errorf("note of the old grab = %q, want %q and no %q", o.Note, c.wantNote, c.notNote)
			}
			if !hasEvent(eventsOf(t, w.st, w.req.ID), EventReplaced, c.wantEvent) {
				t.Errorf("events = %+v, want %q", eventsOf(t, w.st, w.req.ID), c.wantEvent)
			}
		})
	}
}

func cmpOr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// --- the guards of the monitor ---

// upgradeMonitorEnv is the monitor env whose grab has the given method.
func upgradeMonitorEnv(t *testing.T, method string, alternatives ...string) *monitorEnv {
	t.Helper()
	e := newMonitorEnv(t, alternatives...)
	if err := e.st.DeleteGrab(ctx, e.grab.ID); err != nil {
		t.Fatal(err)
	}
	b := e.found[0]
	g, err := e.st.AddGrab(ctx, store.Grab{RequestID: e.req.ID, ReleaseID: b.ID(), InfoHash: b.InfoHash, Title: b.Title, Method: method})
	if err != nil {
		t.Fatal(err)
	}
	e.grab = g
	e.check(t) // starts the stall clock
	return e
}

// (a) A torrent in conflict: an upgrade stays, blocked, as an adopted one:
// the torrent is not removed, the grab is not deleted, the item is not put
// back to chosen, the scheduler is not told of a send that failed. The others
// are as before.
func TestConflictOfAnUpgradeStays(t *testing.T) {
	t.Parallel()
	t.Run("upgrade", func(t *testing.T) {
		e := upgradeMonitorEnv(t, MethodUpgrade, alt720)
		e.svc.Torrents = conflictTorrents{e.svc.Torrents, e.grab.InfoHash}
		failed := 0
		e.svc.SendFailed = func(context.Context, int64, int, []int, string) { failed++ }
		g := e.check(t).Checks[0].Grab
		if g.State != store.GrabStalled || !strings.Contains(g.Note, conflictNote) || !strings.Contains(g.Note, upgradeNoAltWhy) {
			t.Errorf("grab = %s %q, want blocked with the reason and no alternative", g.State, g.Note)
		}
		noneDiscarded(t, e.st, e.req.ID)
		e.untouched(t)
		if gs := e.grabs(t); len(gs) != 1 || gs[0].ID != e.grab.ID {
			t.Errorf("grabs = %+v, want the grab still there", gs)
		}
		if items, _ := e.st.Items(ctx, e.req.ID); len(items) != 1 || items[0].State != store.StateSent {
			t.Errorf("items = %+v, want the item still sent", items)
		}
		if failed != 0 {
			t.Errorf("SendFailed called %d times, want none", failed)
		}
	})
	t.Run("manual, as before", func(t *testing.T) {
		e := upgradeMonitorEnv(t, MethodManual)
		e.svc.Torrents = conflictTorrents{e.svc.Torrents, e.grab.InfoHash}
		failed := 0
		e.svc.SendFailed = func(context.Context, int64, int, []int, string) { failed++ }
		e.check(t)
		if want := e.grab.InfoHash + " false"; len(e.qbt.deletes) != 1 || e.qbt.deletes[0] != want {
			t.Errorf("deletes = %v, want the torrent removed without its files", e.qbt.deletes)
		}
		if gs := e.grabs(t); len(gs) != 0 {
			t.Errorf("grabs = %+v, want none", gs)
		}
		if failed != 1 {
			t.Errorf("SendFailed called %d times, want 1", failed)
		}
	})
	t.Run("adopted, as before", func(t *testing.T) {
		e := upgradeMonitorEnv(t, MethodAdopted)
		e.svc.Torrents = conflictTorrents{e.svc.Torrents, e.grab.InfoHash}
		g := e.check(t).Checks[0].Grab
		if g.State != store.GrabStalled || !strings.Contains(g.Note, "adottato a mano") {
			t.Errorf("grab = %s %q", g.State, g.Note)
		}
		e.untouched(t)
	})
}

// (b) A blocked upgrade looks for no alternative even if the last search has
// one; a manual one is replaced by it, an adopted one never.
func TestBlockedUpgradeLooksForNoAlternative(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		method   string
		replaced bool
		note     string
	}{
		{MethodUpgrade, false, upgradeNoAltWhy},
		{MethodManual, true, ""},
		{MethodAdopted, false, "adottato a mano"},
	} {
		t.Run(c.method, func(t *testing.T) {
			e := upgradeMonitorEnv(t, c.method, alt720)
			e.now = e.now.Add(7 * time.Hour)
			ck := e.check(t).Checks[0]
			if c.replaced {
				if ck.Replacement == nil || ck.Grab.State != store.GrabReplaced {
					t.Fatalf("check = %+v, want replaced by the alternative", ck)
				}
				return
			}
			if ck.Replacement != nil || ck.Grab.State != store.GrabStalled || !strings.Contains(ck.Grab.Note, "bloccato: ") || !strings.Contains(ck.Grab.Note, c.note) {
				t.Errorf("check = %+v (%q), want blocked with %q", ck, ck.Grab.Note, c.note)
			}
			e.untouched(t)
		})
	}
}

// (c) A grab of an upgrade is not searchable as a blocked one: neither
// blocked nor a pack whose torrent is gone; so it is never counted, never
// held. The others are as before.
func TestBlockedSearchableLeavesUpgrades(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		method string
		state  store.GrabState
		season int
		want   bool
	}{
		{"torrent", store.GrabStalled, 0, true},
		{MethodManual, store.GrabStalled, 0, true},
		{MethodAdopted, store.GrabStalled, 0, false},
		{MethodUpgrade, store.GrabStalled, 0, false},
		{"torrent", store.GrabMissing, 1, true},
		{MethodUpgrade, store.GrabMissing, 1, false},
	} {
		g := store.Grab{Method: c.method, State: c.state, Season: c.season}
		if got := BlockedSearchable(g); got != c.want {
			t.Errorf("BlockedSearchable(%s %s season %d) = %v, want %v", c.method, c.state, c.season, got, c.want)
		}
	}
	e := upgradeMonitorEnv(t, MethodUpgrade, alt720)
	e.now = e.now.Add(7 * time.Hour)
	e.check(t)
	if _, err := e.svc.RefreshBlocked(ctx, e.req.ID, e.grab.ID); !errors.Is(err, ErrNotBlocked) {
		t.Errorf("RefreshBlocked of a blocked upgrade = %v, want ErrNotBlocked", err)
	}
}

// held_complete.go: a grab of an upgrade is automatic for the comparison of a
// held pack, on either side.
func TestUpgradeCountsAsAutomaticInThePackComparison(t *testing.T) {
	t.Parallel()
	p, err := scoring.Load("", 1)
	if err != nil {
		t.Fatal(err)
	}
	req := store.Request{OriginalLanguage: "en", Runtime: 50}
	eps := []store.Episode{{Season: 1, Episode: 1, Runtime: 50}, {Season: 1, Episode: 2, Runtime: 50}, {Season: 1, Episode: 3, Runtime: 50}}
	target := seasonTarget(p, req, eps, 1)
	const ep2160 = "Serie.Finta.S01E01.2160p.WEB-DL.x264.ITA-GRP"
	pack := func(m string) store.Grab { return store.Grab{Title: heldPack, Size: 3 << 30, Method: m} }
	ep := func(title, m string) store.Grab { return store.Grab{Title: title, Size: 1 << 30, Method: m} }
	for _, c := range []struct {
		name       string
		pack, o    store.Grab
		worse      bool
		whyHasHand bool
	}{
		{"an upgrade episode is compared, not preferred", pack("torrent"), ep(ep720(1), MethodUpgrade), false, false},
		{"a manual episode is preferred", pack("torrent"), ep(ep720(1), MethodManual), true, true},
		{"a better upgrade episode wins by the profile", pack("torrent"), ep(ep2160, MethodUpgrade), true, false},
		{"an upgrade pack is worse than a better episode", pack(MethodUpgrade), ep(ep2160, "torrent"), true, false},
		{"a manual pack is never worse", pack(MethodManual), ep(ep2160, "torrent"), false, false},
		{"an upgrade pack is worse than a manual episode", pack(MethodUpgrade), ep(ep720(1), MethodManual), true, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			worse, why := packWorseThan(p, target, c.pack, c.o)
			if worse != c.worse || strings.Contains(why, "scelta a mano") != c.whyHasHand {
				t.Errorf("worse = %v (%q), want %v (hand %v)", worse, why, c.worse, c.whyHasHand)
			}
		})
	}
}

// --- the closing of an upgrade left open ---

// upgradeScenario is an imported film replaced by an upgrade grab that stays
// open: the old grab waits for the import of the new one, with its mark.
type upgradeScenario struct {
	*swapEnv
	old, up store.Grab
	dests   []string
	title   string
}

// newUpgradeScenario makes it; with torrent the upgrade has a torrent in the client.
func newUpgradeScenario(t *testing.T, method string, state store.GrabState, torrent bool) *upgradeScenario {
	t.Helper()
	w, old, dests := importedFilm(t)
	w.replaced(t, old)
	const title = "Rosa.1986.UPG"
	up, err := w.st.AddGrab(ctx, store.Grab{RequestID: w.req.ID, ReleaseID: "rel-" + title, InfoHash: hashOf(title), Title: title, Method: method, State: state, Quality: "WEBDL-720p"})
	if err != nil {
		t.Fatal(err)
	}
	w.sentFor(t, up)
	if torrent {
		w.partial(title)
	}
	return &upgradeScenario{swapEnv: w, old: old, up: up, dests: dests, title: title}
}

func (u *upgradeScenario) libraryIntact(t *testing.T, before libSnap) {
	t.Helper()
	after := u.snap(t)
	if !before.sameLibrary(after) {
		t.Errorf("the library changed:\nbefore\n%s\nafter\n%s", before, after)
	}
	for _, d := range u.dests {
		if _, err := readFile(d); err != nil {
			t.Errorf("file of the library gone: %v", err)
		}
	}
}

// A grab of an upgrade left open (blocked, held, torrent gone) is closed:
// replaced, its release discarded, its torrent removed as the one decision
// says, the old grab imported again, the library untouched.
func TestCloseUpgrade(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name    string
		state   store.GrabState
		torrent bool
		note    string
		deleted bool
	}{
		{"blocked", store.GrabStalled, true, upgradeClosedNote + ": torrent tolto con i file", true},
		{"held", store.GrabHeld, true, upgradeClosedNote + ": torrent tolto con i file", true},
		{"missing", store.GrabMissing, false, upgradeClosedGoneNote, false},
		{"blocked, torrent already gone", store.GrabStalled, false, upgradeClosedGoneNote, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			u := newUpgradeScenario(t, MethodUpgrade, c.state, c.torrent)
			before := u.snap(t)
			closed, err := u.svc.CloseUpgrade(ctx, u.req.ID, u.up.ID)
			if err != nil || !closed {
				t.Fatalf("CloseUpgrade = %v, %v, want closed", closed, err)
			}
			g := u.grabNow(t, u.up.ID)
			if g.State != store.GrabReplaced || g.Note != c.note {
				t.Errorf("grab = %s %q, want replaced %q", g.State, g.Note, c.note)
			}
			disc, _ := u.st.Discarded(ctx, u.req.ID)
			if !disc[u.up.ReleaseID] || !disc[u.up.InfoHash] {
				t.Errorf("discarded = %v, want the release and its hash", disc)
			}
			wantDel := []string(nil)
			if c.deleted {
				wantDel = []string{u.up.InfoHash + " true"}
			}
			if !slices.Equal(u.qbt.deletes, wantDel) {
				t.Errorf("deletes = %v, want %v", u.qbt.deletes, wantDel)
			}
			o := u.grabNow(t, u.old.ID)
			if o.State != store.GrabImported || o.Note != replaceUndoneNote || o.RemovePending {
				t.Errorf("old grab = %s %q pending %v, want imported again", o.State, o.Note, o.RemovePending)
			}
			if !u.has(u.old.InfoHash) {
				t.Errorf("the torrent of the old grab was touched")
			}
			if !hasEvent(eventsOf(t, u.st, u.req.ID), EventUpgradeClosed, c.note+": "+u.title) {
				t.Errorf("events = %+v, want %s", eventsOf(t, u.st, u.req.ID), EventUpgradeClosed)
			}
			u.libraryIntact(t, before)
			// Closed once: again, nothing.
			if again, err := u.svc.CloseUpgrade(ctx, u.req.ID, u.up.ID); err != nil || again {
				t.Errorf("second CloseUpgrade = %v, %v, want nothing", again, err)
			}
		})
	}
}

// A partial grab, and any state or method that is not one of the three, are
// left exactly as they are, their torrent too.
func TestCloseUpgradeLeavesTheOthers(t *testing.T) {
	t.Parallel()
	var cases []struct {
		method string
		state  store.GrabState
	}
	for _, s := range []store.GrabState{store.GrabPartial, store.GrabReserved, store.GrabDownloading, store.GrabCompleted, store.GrabImported, store.GrabReplaced, store.GrabImportFailed} {
		cases = append(cases, struct {
			method string
			state  store.GrabState
		}{MethodUpgrade, s})
	}
	for _, m := range []string{MethodManual, MethodAdopted, "torrent"} {
		for _, s := range []store.GrabState{store.GrabStalled, store.GrabHeld, store.GrabMissing} {
			cases = append(cases, struct {
				method string
				state  store.GrabState
			}{m, s})
		}
	}
	for _, c := range cases {
		t.Run(c.method+" "+string(c.state), func(t *testing.T) {
			u := newUpgradeScenario(t, c.method, c.state, true)
			before, snap := u.grabNow(t, u.up.ID), u.snap(t)
			closed, err := u.svc.CloseUpgrade(ctx, u.req.ID, u.up.ID)
			if err != nil || closed {
				t.Fatalf("CloseUpgrade = %v, %v, want nothing", closed, err)
			}
			if after := u.grabNow(t, u.up.ID); after.State != before.State || after.Note != before.Note || after.Method != before.Method {
				t.Errorf("grab = %+v, want %+v", after, before)
			}
			if len(u.qbt.deletes) != 0 || !u.has(u.up.InfoHash) {
				t.Errorf("deletes = %v: the torrent must stay", u.qbt.deletes)
			}
			if o := u.grabNow(t, u.old.ID); o.State != store.GrabReplaced || !o.RemovePending {
				t.Errorf("old grab = %+v, want it still waiting", o)
			}
			if disc, _ := u.st.Discarded(ctx, u.req.ID); len(disc) != 0 {
				t.Errorf("discarded = %v, want none", disc)
			}
			if !snap.sameLibrary(u.snap(t)) {
				t.Errorf("the library changed")
			}
			if len(eventsOf(t, u.st, u.req.ID)) != 0 {
				t.Errorf("events = %+v, want none", eventsOf(t, u.st, u.req.ID))
			}
		})
	}
}

// A torrent that another request uses stays: the grab is closed, the torrent
// and its files are not touched.
func TestCloseUpgradeKeepsATorrentOfAnotherRequest(t *testing.T) {
	t.Parallel()
	u := newUpgradeScenario(t, MethodUpgrade, store.GrabStalled, true)
	other, _, err := u.st.AddRequest(ctx, store.Request{Kind: "movie", TMDBID: 999, Title: "Altro", Year: 2000}, []store.Item{{}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := u.st.AddGrab(ctx, store.Grab{RequestID: other.ID, ReleaseID: "rel-other", InfoHash: u.up.InfoHash, Title: u.title, Method: "torrent", State: store.GrabDownloading}); err != nil {
		t.Skipf("the store does not allow the same hash on two requests: %v", err)
	}
	closed, err := u.svc.CloseUpgrade(ctx, u.req.ID, u.up.ID)
	if err != nil || !closed {
		t.Fatalf("CloseUpgrade = %v, %v", closed, err)
	}
	if g := u.grabNow(t, u.up.ID); g.State != store.GrabReplaced || g.Note != upgradeClosedSharedNo {
		t.Errorf("grab = %s %q", g.State, g.Note)
	}
	if len(u.qbt.deletes) != 0 || !u.has(u.up.InfoHash) {
		t.Errorf("deletes = %v, want the torrent kept", u.qbt.deletes)
	}
}

// A complete torrent below the minimum ratio of the engine seeds on (the one
// decision): never removed by force, and the grab is closed.
func TestCloseUpgradeLeavesACompleteTorrentToSeed(t *testing.T) {
	t.Parallel()
	u := newUpgradeScenario(t, MethodUpgrade, store.GrabStalled, true)
	u.complete(t, u.up.InfoHash, map[string]string{u.title + "/x.mkv": "X"})
	sr := &retiringTorrents{Torrents: u.svc.Torrents}
	u.svc.Torrents = sr
	closed, err := u.svc.CloseUpgrade(ctx, u.req.ID, u.up.ID)
	if err != nil || !closed {
		t.Fatalf("CloseUpgrade = %v, %v", closed, err)
	}
	if !slices.Equal(sr.retired, []string{u.up.InfoHash}) || len(u.qbt.deletes) != 0 {
		t.Errorf("retired = %v, deletes = %v, want it retired, not removed", sr.retired, u.qbt.deletes)
	}
	if g := u.grabNow(t, u.up.ID); g.State != store.GrabReplaced || !strings.Contains(g.Note, "seminare fino al minimo") {
		t.Errorf("grab = %s %q", g.State, g.Note)
	}
}

// Files outside the folder of the downloads are never removed (filesVerdict):
// the torrent goes, the grab is closed, the note says why.
func TestCloseUpgradeKeepsFilesOutsideTheDownloads(t *testing.T) {
	t.Parallel()
	u := newUpgradeScenario(t, MethodUpgrade, store.GrabStalled, false)
	u.downloads()
	h := u.up.InfoHash
	u.qbt.Entries = append(u.qbt.Entries, downloadtest.Ours(download.Torrent{Hash: h, Name: u.title, State: download.StateActive, Progress: 0.4,
		SavePath: u.im.MoviesDir, ContentPath: filepath.Join(u.im.MoviesDir, u.title)}))
	closed, err := u.svc.CloseUpgrade(ctx, u.req.ID, u.up.ID)
	if err != nil || !closed {
		t.Fatalf("CloseUpgrade = %v, %v", closed, err)
	}
	if want := h + " false"; !slices.Equal(u.qbt.deletes, []string{want}) {
		t.Errorf("deletes = %v, want the torrent without its files", u.qbt.deletes)
	}
	if g := u.grabNow(t, u.up.ID); !strings.Contains(g.Note, "file tenuti ("+keptOutside+")") {
		t.Errorf("note = %q", g.Note)
	}
}

// A torrent being checked is not touched: ErrTorrentChecking, the grab stays.
func TestCloseUpgradeWaitsForTheCheck(t *testing.T) {
	t.Parallel()
	u := newUpgradeScenario(t, MethodUpgrade, store.GrabStalled, true)
	u.svc.Torrents = newCheckingEngine(u.svc.Torrents, true, u.up.InfoHash)
	closed, err := u.svc.CloseUpgrade(ctx, u.req.ID, u.up.ID)
	if closed || !errors.Is(err, ErrTorrentChecking) {
		t.Fatalf("CloseUpgrade = %v, %v, want ErrTorrentChecking", closed, err)
	}
	if g := u.grabNow(t, u.up.ID); g.State != store.GrabStalled || len(u.qbt.deletes) != 0 {
		t.Errorf("grab = %s, deletes = %v, want nothing changed", g.State, u.qbt.deletes)
	}
}

// A request that is busy (its lock taken) is skipped: nothing changes, and
// the next call, with the lock free, closes the grab.
func TestCloseUpgradeSkipsABusyRequest(t *testing.T) {
	t.Parallel()
	u := newUpgradeScenario(t, MethodUpgrade, store.GrabStalled, true)
	unlock, ok := u.st.RequestLocks().TryLock(u.req.ID)
	if !ok {
		t.Fatal("the lock is not free")
	}
	closed, err := u.svc.CloseUpgrade(ctx, u.req.ID, u.up.ID)
	if closed || err != nil {
		t.Fatalf("CloseUpgrade on a busy request = %v, %v, want false, nil", closed, err)
	}
	if g := u.grabNow(t, u.up.ID); g.State != store.GrabStalled || len(u.qbt.deletes) != 0 {
		t.Errorf("grab = %s, deletes = %v, want nothing changed", g.State, u.qbt.deletes)
	}
	unlock()
	if closed, err := u.svc.CloseUpgrade(ctx, u.req.ID, u.up.ID); err != nil || !closed {
		t.Fatalf("CloseUpgrade after the lock is free = %v, %v, want closed", closed, err)
	}
	if g := u.grabNow(t, u.up.ID); g.State != store.GrabReplaced {
		t.Errorf("grab = %s, want replaced", g.State)
	}
}
