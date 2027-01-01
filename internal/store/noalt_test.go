package store

import (
	"context"
	"testing"
)

// grabs.no_alt_searches (migration 021, D42) is written by SetNoAltSearches
// only: UpdateGrab does not touch it, a database reopened keeps it, and a
// held pack is followed by the monitor while a partial one is not.
func TestNoAltSearchesCountAndTheStatesOfD42(t *testing.T) {
	ctx := context.Background()
	s := open(t)
	r, _, err := s.AddRequest(ctx, Request{Kind: "tv", TMDBID: 9, Title: "Serie"}, []Item{{Season: 1}})
	if err != nil {
		t.Fatal(err)
	}
	g, err := s.AddGrab(ctx, Grab{RequestID: r.ID, Season: 1, ReleaseID: "pack", InfoHash: "aa", Title: "Serie.S01", Method: "torrent"})
	if err != nil {
		t.Fatal(err)
	}
	if g.NoAltSearches != 0 {
		t.Fatalf("a new grab counts %d", g.NoAltSearches)
	}
	if err := s.SetNoAltSearches(ctx, g.ID, 2); err != nil {
		t.Fatal(err)
	}
	g.NoAltSearches, g.Note = 0, "bloccato"
	if err := s.UpdateGrab(ctx, g); err != nil {
		t.Fatal(err)
	}
	gs, err := s.Grabs(ctx, r.ID)
	if err != nil || len(gs) != 1 || gs[0].NoAltSearches != 2 || gs[0].Note != "bloccato" {
		t.Fatalf("grabs = %+v, %v: UpdateGrab must leave the count alone", gs, err)
	}
	for state, active := range map[GrabState]bool{GrabHeld: true, GrabPartial: false} {
		g.State = state
		if err := s.UpdateGrab(ctx, g); err != nil {
			t.Fatal(err)
		}
		all, err := s.ActiveGrabs(ctx)
		if err != nil || (len(all) == 1) != active {
			t.Errorf("state %s: active grabs = %+v, %v; want active %v", state, all, err, active)
		}
		if state.Active() != active {
			t.Errorf("state %s: Active() = %v", state, state.Active())
		}
	}
}
