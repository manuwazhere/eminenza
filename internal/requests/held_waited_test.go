package requests

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/scoring"
	"github.com/manuwazhere/eminenza/internal/store"
)

// The pack chosen by hand over episodes already in the library (D36, C4-C):
// the old episodes are replaced with remove_pending and wait for its import.

// waitedKind says how the old episodes stand toward the new pack.
type waitedKind int

const (
	waitedYes       waitedKind = iota // replaced, remove_pending, imports rows: they wait
	waitedNotMarked                   // replaced and with rows, but no remove_pending
	waitedNoRows                      // replaced, remove_pending, no imports rows
	waitedImported                    // plain imported episodes (no replacement under way)
)

// waitedPackEnv is the env of the blocked pack of held_test.go with two old
// episodes (older ids than the pack) in the state kind says, and the pack
// grabbed again as a newer grab of the given method and state; its torrent is
// in the client unless the state is missing.
func waitedPackEnv(t *testing.T, kind waitedKind, method string, state store.GrabState) (*monitorEnv, []store.Grab) {
	t.Helper()
	ctx := context.Background()
	e := newPackEnv(t)
	var olds []store.Grab
	for i := 1; i <= 2; i++ {
		title := ep720(i)
		g, err := e.st.AddGrab(ctx, store.Grab{RequestID: e.req.ID, Season: 1, Episode: i, ReleaseID: title, InfoHash: hashOf(title), Title: title,
			Method: "torrent", State: store.GrabImported, Quality: "WEBDL-720p", Size: 1 << 30})
		if err != nil {
			t.Fatal(err)
		}
		if kind != waitedNoRows {
			if err := e.st.AddImport(ctx, store.Import{RequestID: e.req.ID, GrabID: g.ID, Season: 1, Episode: i, Source: "/downloads/" + title,
				Dest: "/library/" + title + ".mkv", Method: "hardlink", Size: 1 << 30}); err != nil {
				t.Fatal(err)
			}
		}
		if kind == waitedYes || kind == waitedNoRows {
			if err := e.st.SetGrabState(ctx, g.ID, store.GrabReplaced); err != nil {
				t.Fatal(err)
			}
			if err := e.st.SetRemovePending(ctx, g.ID, true); err != nil {
				t.Fatal(err)
			}
		}
		if kind == waitedNotMarked {
			if err := e.st.SetGrabState(ctx, g.ID, store.GrabReplaced); err != nil {
				t.Fatal(err)
			}
		}
		olds = append(olds, g)
	}
	// The pack again, newer than the episodes.
	if err := e.st.DeleteGrab(ctx, e.grab.ID); err != nil {
		t.Fatal(err)
	}
	g, err := e.st.AddGrab(ctx, store.Grab{RequestID: e.req.ID, Season: 1, ReleaseID: e.grab.ReleaseID, InfoHash: e.grab.InfoHash, Title: packName,
		Method: method, State: state, Quality: "WEBDL-1080p", Size: 6 * gib})
	if err != nil {
		t.Fatal(err)
	}
	// The new grab has been without progress for STALL_HOURS.
	g.Progress, g.ProgressAt = 0.3, e.now
	if err := e.st.UpdateGrab(ctx, g); err != nil {
		t.Fatal(err)
	}
	e.grab = g
	e.now = e.now.Add(7 * time.Hour)
	if state == store.GrabMissing {
		e.qbt.Entries = nil
	}
	return e, olds
}

func (e *monitorEnv) oldNow(t *testing.T, g store.Grab) store.Grab {
	t.Helper()
	for _, n := range e.grabs(t) {
		if n.ID == g.ID {
			return n
		}
	}
	t.Fatalf("grab %d is gone", g.ID)
	return store.Grab{}
}

// A blocked pack that old episodes wait for is not held at the third search:
// it stays blocked, the count where it was, and a round of
// finishReplacements leaves the episodes waiting (no replace_undone).
func TestWaitedPackIsNeverHeld(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e, olds := waitedPackEnv(t, waitedYes, MethodManual, store.GrabStalled)
	if err := e.st.SetNoAltSearches(ctx, e.grab.ID, 1); err != nil {
		t.Fatal(err)
	}
	for n := 1; n <= 4; n++ {
		res := e.refresh(t)
		if res.Held || res.Failed || res.Alternatives != 0 || res.NoAltSearches != 1 {
			t.Fatalf("search %d: result = %+v, want not held and the count still 1", n, res)
		}
		if g := e.packGrab(t); g.State != store.GrabStalled || g.NoAltSearches != 1 {
			t.Fatalf("search %d: pack = %s, count %d, want blocked and 1", n, g.State, g.NoAltSearches)
		}
		e.svc.finishReplacements(ctx)
		for _, o := range olds {
			if got := e.oldNow(t, o); got.State != store.GrabReplaced || !got.RemovePending {
				t.Fatalf("search %d: old episode %s = %s, pending %v, want replaced and waiting", n, o.Title, got.State, got.RemovePending)
			}
		}
	}
	if got := e.seasonItem(t); got != store.StateSent {
		t.Errorf("season item = %s, want sent", got)
	}
	if strings.Contains(e.events(t), EventHeld) || strings.Contains(e.events(t), EventReplaceUndone) {
		t.Errorf("events = %s", e.events(t))
	}
	for _, o := range olds {
		if got := e.oldNow(t, o); got.Note == replaceUndoneNote {
			t.Errorf("old episode %s has the note of an undone replacement", o.Title)
		}
	}
	e.untouched(t)
}

// Without a replacement that waits for it, the same pack is held at the third
// search, as before.
func TestPackNotWaitedIsHeldAtTheThirdSearch(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name string
		kind waitedKind
	}{
		{"old episodes imported, nothing replaced", waitedImported},
		{"replaced without the mark", waitedNotMarked},
		{"replaced and marked, without rows in the library", waitedNoRows},
	} {
		t.Run(c.name, func(t *testing.T) {
			e, _ := waitedPackEnv(t, c.kind, MethodManual, store.GrabStalled)
			for n := 1; n <= 2; n++ {
				if res := e.refresh(t); res.Held || res.NoAltSearches != n {
					t.Fatalf("search %d: %+v", n, res)
				}
			}
			if res := e.refresh(t); !res.Held {
				t.Fatalf("third search: %+v, want held", res)
			}
			if g := e.packGrab(t); g.State != store.GrabHeld {
				t.Errorf("pack = %s, want held", g.State)
			}
		})
	}
	t.Run("an old episode that is not in this season", func(t *testing.T) {
		e, olds := waitedPackEnv(t, waitedYes, MethodManual, store.GrabStalled)
		// Another season's episode waits for nothing here.
		for _, o := range olds {
			db := e.st
			o.Season = 2
			if err := db.UpdateGrab(context.Background(), o); err != nil {
				t.Fatal(err)
			}
		}
		e.refresh(t)
		e.refresh(t)
		if res := e.refresh(t); !res.Held {
			t.Fatalf("third search: %+v, want held", res)
		}
	})
}

// An alternative found for a waited pack replaces it as always.
func TestWaitedPackIsReplacedByAnAlternative(t *testing.T) {
	t.Parallel()
	e, olds := waitedPackEnv(t, waitedYes, MethodManual, store.GrabStalled)
	e.withAlternative()
	res := e.refresh(t)
	if res.Alternatives != 1 || res.Check == nil || res.Check.Replacement == nil {
		t.Fatalf("result = %+v, check %+v, want the pack replaced by the alternative", res, res.Check)
	}
	if g := e.packGrab(t); g.State != store.GrabReplaced {
		t.Errorf("pack = %s, want replaced", g.State)
	}
	for _, o := range olds {
		if got := e.oldNow(t, o); got.State != store.GrabReplaced || !got.RemovePending {
			t.Errorf("old episode %s = %s, pending %v: it waits for the new pack", o.Title, got.State, got.RemovePending)
		}
	}
}

// A waited pack gone from the client is neither counted nor discarded: the
// old episodes keep waiting, told that the new download is gone. Unwaited, it
// is discarded at the third search (the control).
func TestWaitedMissingPackIsNeitherCountedNorDiscarded(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e, olds := waitedPackEnv(t, waitedYes, MethodManual, store.GrabMissing)
	for n := 1; n <= 4; n++ {
		res := e.refresh(t)
		if !res.Gone || res.Discarded || !res.Waiting || res.NoAltSearches != 0 {
			t.Fatalf("search %d: result = %+v", n, res)
		}
		if g := e.packGrab(t); g.State != store.GrabMissing || g.NoAltSearches != 0 {
			t.Fatalf("search %d: pack = %s, count %d", n, g.State, g.NoAltSearches)
		}
	}
	if d, _ := e.st.Discarded(ctx, e.req.ID); d[e.grab.ReleaseID] {
		t.Error("the release of the pack was discarded")
	}
	if got := e.seasonItem(t); got != store.StateSent {
		t.Errorf("season item = %s, want sent", got)
	}
	e.svc.finishReplacements(ctx)
	for _, o := range olds {
		got := e.oldNow(t, o)
		if got.State != store.GrabReplaced || !got.RemovePending || got.Note != replaceWaitingNote {
			t.Errorf("old episode %s = %s, pending %v, note %q, want waiting with the note of the missing download", o.Title, got.State, got.RemovePending, got.Note)
		}
	}
	e.untouched(t)

	c, _ := waitedPackEnv(t, waitedImported, MethodManual, store.GrabMissing)
	c.refresh(t)
	c.refresh(t)
	if res := c.refresh(t); !res.Discarded || res.Waiting {
		t.Errorf("control, third search: %+v, want discarded", res)
	}
}

// The comparison of a held pack chosen by hand: it is never worse, not even
// than grabs chosen by hand; an automatic pack still is.
func TestPackWorseThanAHandChosenPack(t *testing.T) {
	t.Parallel()
	p, err := scoring.Load("", 1)
	if err != nil {
		t.Fatal(err)
	}
	req := store.Request{OriginalLanguage: "en", Runtime: 50}
	eps := []store.Episode{{Season: 1, Episode: 1, Runtime: 50}, {Season: 1, Episode: 2, Runtime: 50}, {Season: 1, Episode: 3, Runtime: 50}}
	target := seasonTarget(p, req, eps, 1)
	good := store.Grab{Title: heldPack, Size: 3 << 30}
	rejected := store.Grab{Title: "Serie.Finta.S01.1080p.WEB-DL.x264-GRP", Size: 3 << 30} // no ITA: rejected today
	over := store.Grab{Title: heldPack, Size: 30 << 30}                                   // over the size limit
	for _, c := range []struct {
		name  string
		pack  store.Grab
		o     store.Grab
		worse bool
	}{
		{"manual pack, a better automatic episode", withMethod(good, MethodManual), store.Grab{Title: ep1080(1), Size: 1 << 30}, false},
		{"manual pack rejected today, an automatic episode", withMethod(rejected, MethodManual), store.Grab{Title: ep720(1), Size: 1 << 30}, false},
		{"manual pack over the limit, an automatic episode", withMethod(over, MethodManual), store.Grab{Title: epSame(1), Size: 1 << 30}, false},
		{"manual pack, an episode chosen by hand", withMethod(good, MethodManual), store.Grab{Title: ep720(1), Size: 1 << 30, Method: MethodManual}, false},
		{"manual pack, an adopted episode", withMethod(good, MethodManual), store.Grab{Title: ep720(1), Size: 1 << 30, Method: MethodAdopted}, false},
		{"adopted pack, an episode chosen by hand", withMethod(rejected, MethodAdopted), store.Grab{Title: ep720(1), Size: 1 << 30, Method: MethodManual}, false},
		{"automatic pack, an episode chosen by hand", good, store.Grab{Title: ep720(1), Size: 1 << 30, Method: MethodManual}, true},
		{"automatic pack, an adopted episode", good, store.Grab{Title: ep720(1), Size: 1 << 30, Method: MethodAdopted}, true},
		{"automatic pack, a better automatic episode", good, store.Grab{Title: ep1080(1), Size: 1 << 30}, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			if worse, why := packWorseThan(p, target, c.pack, c.o); worse != c.worse {
				t.Errorf("worse = %v (%s), want %v", worse, why, c.worse)
			}
		})
	}
}

func withMethod(g store.Grab, m string) store.Grab {
	g.Method = m
	return g
}

// A held pack chosen by hand that completes swaps the whole season, whatever
// the episodes are, chosen by hand or better by the profile (D36).
func TestHeldCompleteHandChosenPackSwapsTheSeason(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name       string
		pack, ep   string
		epTitle    string
		wantPack   store.GrabState
		wantOldNow store.GrabState
	}{
		{"manual pack, automatic episode the profile prefers", MethodManual, "torrent", ep1080(1), store.GrabImported, store.GrabReplaced},
		{"manual pack, manual episode", MethodManual, MethodManual, ep720(1), store.GrabImported, store.GrabReplaced},
		{"adopted pack, adopted episode", MethodAdopted, MethodAdopted, ep720(1), store.GrabImported, store.GrabReplaced},
		{"automatic pack, manual episode: the episode stays", "torrent", MethodManual, ep720(1), store.GrabPartial, store.GrabImported},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := newHeldEnv(t, "it", c.pack)
			e1 := h.imported(t, 1, c.epTitle, c.ep)
			h.completeAll(t)
			if got := h.packCheck(t).Grab.State; got != c.wantPack {
				t.Fatalf("pack = %s, want %s", got, c.wantPack)
			}
			if got := h.state(t, e1); got != c.wantOldNow {
				t.Errorf("episode = %s, want %s", got, c.wantOldNow)
			}
			if c.wantPack == store.GrabImported && len(h.importsOf(t, h.pack)) != 3 {
				t.Errorf("imports of the pack = %v, want the whole season", h.importsOf(t, h.pack))
			}
		})
	}
}
