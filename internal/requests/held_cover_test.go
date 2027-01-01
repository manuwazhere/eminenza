package requests

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/store"
)

func heldGrab(season int, state store.GrabState) store.Grab {
	return store.Grab{ID: 1, Season: season, State: state, ReleaseID: "pack", Title: "Serie.Finta.S01.ITA"}
}

func partialImports(grab int64, season int, episodes ...int) []store.Import {
	var out []store.Import
	for _, e := range episodes {
		out = append(out, store.Import{GrabID: grab, Season: season, Episode: e, Dest: fmt.Sprintf("/series/Serie/Season %02d/Serie - S%02dE%02d.mkv", season, season, e)})
	}
	return out
}

// A held pack covers the pack of its season and no episode of it; a partial
// one only the episodes of its imports, never the pack (D42).
func TestHeldAndPartialPacksCover(t *testing.T) {
	t.Parallel()
	held, partial := heldGrab(1, store.GrabHeld), heldGrab(1, store.GrabPartial)
	imports := partialImports(partial.ID, 1, 1, 2)
	otherSeason := partialImports(partial.ID, 2, 3) // an import of another season is no cover for this one
	for _, c := range []struct {
		name    string
		g       store.Grab
		imports []store.Import
		tg      AdoptTarget
		want    bool
	}{
		{"held, the pack", held, nil, AdoptTarget{Season: 1}, true},
		{"held, an episode", held, nil, AdoptTarget{Season: 1, Episodes: []int{2}}, false},
		{"held, episodes", held, nil, AdoptTarget{Season: 1, Episodes: []int{2, 3}}, false},
		{"held, another season", held, nil, AdoptTarget{Season: 2}, false},
		{"partial, an episode it imported", partial, imports, AdoptTarget{Season: 1, Episodes: []int{2}}, true},
		{"partial, overlapping episodes", partial, imports, AdoptTarget{Season: 1, Episodes: []int{2, 3}}, true},
		{"partial, an episode it did not import", partial, imports, AdoptTarget{Season: 1, Episodes: []int{3}}, false},
		{"partial, the pack", partial, imports, AdoptTarget{Season: 1}, false},
		{"partial, no imports", partial, nil, AdoptTarget{Season: 1, Episodes: []int{1}}, false},
		{"partial, an import of another season", partial, otherSeason, AdoptTarget{Season: 1, Episodes: []int{3}}, false},
		{"an active pack still covers an episode", heldGrab(1, store.GrabStalled), nil, AdoptTarget{Season: 1, Episodes: []int{2}}, true},
	} {
		got := len(coveringGrabs([]store.Grab{c.g}, c.imports, c.tg, "")) == 1
		if got != c.want {
			t.Errorf("%s: covers = %v, want %v", c.name, got, c.want)
		}
	}
	if !store.GrabHeld.Active() || store.GrabPartial.Active() {
		t.Errorf("held active = %v, partial active = %v; want true and false", store.GrabHeld.Active(), store.GrabPartial.Active())
	}
}

// With a held pack an episode is sent (no ErrItemCovered), a pack is not;
// with a partial one the episodes of its imports are covered and the others
// are not.
func TestReserveGrabOverHeldAndPartialPacks(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e := newAdoptEnv(t)
	pack, err := e.st.AddGrab(ctx, store.Grab{RequestID: e.show.ID, Season: 1, ReleaseID: "pack", InfoHash: hash('a'), Title: showPack, Method: "torrent", State: store.GrabHeld})
	if err != nil {
		t.Fatal(err)
	}
	reserve := func(episode int) error {
		g := store.Grab{RequestID: e.show.ID, Season: 1, Episode: episode, ReleaseID: fmt.Sprint("r", episode), InfoHash: hash(byte('0' + episode)), Title: fmt.Sprintf("Serie.Finta.S01E%02d.ITA", episode), Method: "torrent"}
		tg := AdoptTarget{Season: 1}
		if episode > 0 {
			tg.Episodes = []int{episode}
		}
		_, err := e.svc.reserveGrab(ctx, g, tg)
		return err
	}
	if err := reserve(3); err != nil {
		t.Errorf("an episode over a held pack: %v", err)
	}
	if err := reserve(0); !errors.Is(err, ErrItemCovered) {
		t.Errorf("a pack over a held pack: %v, want ErrItemCovered", err)
	}

	pack.State = store.GrabPartial
	if err := e.st.UpdateGrab(ctx, pack); err != nil {
		t.Fatal(err)
	}
	im := partialImports(pack.ID, 1, 1)[0]
	im.RequestID = e.show.ID
	if err := e.st.AddImport(ctx, im); err != nil {
		t.Fatal(err)
	}
	if err := reserve(1); !errors.Is(err, ErrItemCovered) {
		t.Errorf("an episode the partial pack imported: %v, want ErrItemCovered", err)
	}
	if err := reserve(2); err != nil {
		t.Errorf("an episode the partial pack did not import: %v", err)
	}
}

// heldPackEnv adopts the pack of season 1 and makes it held.
func heldPackEnv(t *testing.T) (*adoptEnv, store.Grab) {
	t.Helper()
	e := newAdoptEnv(t)
	res := e.mustAdopt(t, AdoptRequest{RequestID: e.show.ID, Hash: e.ours(showPack, 0.4)})
	g := res.Grab
	g.State, g.Note = store.GrabHeld, heldNote
	if err := e.st.UpdateGrab(context.Background(), g); err != nil {
		t.Fatal(err)
	}
	return e, g
}

// -replace of an episode adopted by hand does not see the held pack (it is
// not planned for removal and its torrent stays); a pack chosen by hand with
// -replace replaces it, as it replaces any other pack.
func TestReplaceNeverTouchesAHeldPackForEpisodes(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	ep := AdoptTarget{Season: 1, Episodes: []int{3}}

	e, held := heldPackEnv(t)
	plan, err := e.svc.PlanAdopt(ctx, AdoptRequest{RequestID: e.show.ID, Hash: e.ours(showEp3, 0.1), Target: &ep, Replace: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Replaces) != 0 {
		t.Errorf("replaces = %+v, want none: the held pack is not an episode's", plan.Replaces)
	}
	if _, err := e.svc.Adopt(ctx, plan); err != nil {
		t.Fatal(err)
	}
	gs, _ := e.st.Grabs(ctx, e.show.ID)
	if len(gs) != 2 || gs[0].ID != held.ID || gs[0].State != store.GrabHeld || gs[0].RemovePending {
		t.Errorf("grabs = %+v, want the held pack untouched", gs)
	}
	if len(e.qbt.deletes) != 0 {
		t.Errorf("deletes = %v, want none", e.qbt.deletes)
	}

	// An episode without -replace: not covered either.
	e, _ = heldPackEnv(t)
	if _, err := e.svc.PlanAdopt(ctx, AdoptRequest{RequestID: e.show.ID, Hash: e.ours(showEp3, 0.1), Target: &ep}); err != nil {
		t.Errorf("an episode over a held pack: %v", err)
	}

	// A pack: covered, and with -replace it replaces the held one.
	e, held = heldPackEnv(t)
	other := "Serie.Finta.S01.720p.WEB-DL.ITA.x264-ALTRO"
	if _, err := e.svc.PlanAdopt(ctx, AdoptRequest{RequestID: e.show.ID, Hash: e.ours(other, 0.1)}); !errors.Is(err, ErrAdoptCovered) {
		t.Errorf("a pack over a held pack: %v, want ErrAdoptCovered", err)
	}
	plan, err = e.svc.PlanAdopt(ctx, AdoptRequest{RequestID: e.show.ID, Hash: e.ours(other, 0.1), Replace: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Replaces) != 1 || plan.Replaces[0].Grab.ID != held.ID || !plan.Replaces[0].Remove {
		t.Fatalf("replaces = %+v, want the held pack removed", plan.Replaces)
	}
	if _, err := e.svc.Adopt(ctx, plan); err != nil {
		t.Fatal(err)
	}
	gs, _ = e.st.Grabs(ctx, e.show.ID)
	if gs[0].State != store.GrabReplaced {
		t.Errorf("the held pack is %s, want replaced", gs[0].State)
	}
}

// A held or partial pack older than the grab that was replaced is not a
// replacement for it: the fallback of replacementPath never takes it up. One
// that came after is still the place of the files.
func TestReplacementPathNeverFallsBackOnAHeldOrPartialPack(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	for _, state := range []store.GrabState{store.GrabHeld, store.GrabPartial, store.GrabStalled} {
		t.Run(string(state), func(t *testing.T) {
			e := newAdoptEnv(t)
			add := func(name string, episode int, st store.GrabState) store.Grab {
				h := e.ours(name, 0.5)
				g, err := e.st.AddGrab(ctx, store.Grab{RequestID: e.show.ID, Season: 1, Episode: episode, ReleaseID: h, InfoHash: h, Title: name, Method: "manual", State: st})
				if err != nil {
					t.Fatal(err)
				}
				return g
			}
			pack := add(showPack, 0, state)
			g := add(showEp3, 3, store.GrabReplaced)
			path, st := e.svc.replacementPath(ctx, g)
			if state == store.GrabStalled {
				if st != replacementKnown || path != savePath+"/"+pack.Title {
					t.Errorf("path %q, %v: an older active pack is the fallback", path, st)
				}
				return
			}
			if st != replacementGone || path != "" {
				t.Errorf("path %q, %v: want no replacement, the older %s pack is not one", path, st, state)
			}
			// One that came after counts as always.
			later := add("Serie.Finta.S01.720p.WEB-DL.ITA.x264-ALTRO", 0, state)
			path, st = e.svc.replacementPath(ctx, g)
			if st != replacementKnown || path != savePath+"/"+later.Title {
				t.Errorf("path %q, %v: want the %s pack that came after", path, st, state)
			}
		})
	}
}

// doneShow is a show not followed, season 1 of three episodes aired long
// ago, with the metadata read: its backlog is the three episodes.
func doneShow(t *testing.T, st *store.Store) store.Request {
	t.Helper()
	ctx := context.Background()
	r, _, err := st.AddRequest(ctx, store.Request{Kind: "tv", TMDBID: 7, Title: "Serie Finta", Year: 2020}, []store.Item{{Season: 1}})
	if err != nil {
		t.Fatal(err)
	}
	air := time.Date(2020, 3, 1, 0, 0, 0, 0, time.UTC)
	var eps []store.Episode
	for i := 1; i <= 3; i++ {
		eps = append(eps, store.Episode{RequestID: r.ID, Season: 1, Episode: i, AirDate: air.AddDate(0, 0, 7*i)})
	}
	if err := st.ReplaceSeason(ctx, r.ID, 1, air, eps, today); err != nil {
		t.Fatal(err)
	}
	if err := st.SetMeta(ctx, r.ID, "Ended", time.Time{}, today); err != nil {
		t.Fatal(err)
	}
	if err := st.SetItem(ctx, r.ID, 1, 0, store.StateChosen, ""); err != nil {
		t.Fatal(err)
	}
	r, err = st.Request(ctx, r.ID)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// A held pack does not settle its season for Done; a stalled one does. A
// partial pack counts only through the episodes of its imports.
func TestDoneCountsAHeldPackForNothingAndAPartialOnlyByItsImports(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	pack := func(t *testing.T, st *store.Store, r store.Request, state store.GrabState) store.Grab {
		g, err := st.AddGrab(ctx, store.Grab{RequestID: r.ID, Season: 1, ReleaseID: "pack", InfoHash: hash('a'), Title: showPack, Method: "torrent", State: state})
		if err != nil {
			t.Fatal(err)
		}
		return g
	}
	sent := func(t *testing.T, st *store.Store, r store.Request, eps ...int) {
		for _, e := range eps {
			if err := st.SetItem(ctx, r.ID, 1, e, store.StateSent, ""); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, c := range []struct {
		name  string
		state store.GrabState
		sent  []int // episodes sent (in download or imported)
		imp   []int // episodes the pack imported (a partial one)
		want  bool
	}{
		{"a stalled pack is the season", store.GrabStalled, nil, nil, true},
		{"a held pack is not", store.GrabHeld, nil, nil, false},
		{"a held pack with the episodes sent", store.GrabHeld, []int{1, 2, 3}, nil, true},
		{"a partial pack is not the season", store.GrabPartial, nil, nil, false},
		{"a partial pack and an episode in download", store.GrabPartial, []int{2}, []int{1}, false},
		{"a partial pack's imports count", store.GrabPartial, []int{3}, []int{1, 2}, true},
		{"the imports of a partial pack alone are not enough", store.GrabPartial, []int{3}, []int{1}, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t)
			r := doneShow(t, e.st)
			g := pack(t, e.st, r, c.state)
			sent(t, e.st, r, c.sent...)
			for _, im := range partialImports(g.ID, 1, c.imp...) {
				im.RequestID = r.ID
				if err := e.st.AddImport(ctx, im); err != nil {
					t.Fatal(err)
				}
			}
			got, err := Done(ctx, e.st, r)
			if err != nil || got != c.want {
				t.Errorf("Done = %v, %v; want %v", got, err, c.want)
			}
		})
	}
}

// A partial pack (D42) is imported: with the other downloads imported the
// request is finished; a held one still waits.
func TestAllImportedCountsAPartialPackNotAHeldOne(t *testing.T) {
	t.Parallel()
	imported := store.Grab{State: store.GrabImported}
	for _, c := range []struct {
		state store.GrabState
		want  bool
	}{{store.GrabPartial, true}, {store.GrabHeld, false}} {
		if got := AllImported([]store.Grab{imported, {State: c.state}}); got != c.want {
			t.Errorf("AllImported with a %s pack = %v, want %v", c.state, got, c.want)
		}
	}
}
