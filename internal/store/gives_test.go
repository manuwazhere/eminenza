package store

import (
	"context"
	"fmt"
	"testing"
)

// grabs.gives (migration 033) is written by SetGrabGives alone, and a text that
// is not a list of episodes is as if they were not known.
func TestGrabGives(t *testing.T) {
	ctx := context.Background()
	s := open(t)
	r, _, err := s.AddRequest(ctx, Request{Kind: "tv", TMDBID: 1, Title: "Serie"}, []Item{{Season: 1}})
	if err != nil {
		t.Fatal(err)
	}
	g, err := s.AddGrab(ctx, Grab{RequestID: r.ID, Season: 1, ReleaseID: "x", Title: "Serie S01"})
	if err != nil {
		t.Fatal(err)
	}
	now := func() Grab {
		t.Helper()
		got, err := s.Grab(ctx, g.ID)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	if got := now(); got.Gives != nil {
		t.Errorf("a new grab gives %v", got.Gives)
	}
	if err := s.SetGrabGives(ctx, g.ID, []int{7, 2, 1, 3, 3}); err != nil {
		t.Fatal(err)
	}
	g.Note = "nota"
	if err := s.UpdateGrab(ctx, g); err != nil { // of before
		t.Fatal(err)
	}
	if got := now(); fmt.Sprint(got.Gives) != "[1 2 3 7]" || got.Note != "nota" {
		t.Errorf("gives %v, note %q", got.Gives, got.Note)
	}
	for _, text := range []string{"1-", "a", "3-1", "0", "1,,2", "1-999999999"} {
		if _, err := s.db.Exec(`UPDATE grabs SET gives = ? WHERE id = ?`, text, g.ID); err != nil {
			t.Fatal(err)
		}
		if got := now(); got.Gives != nil {
			t.Errorf("%q gives %v, want none", text, got.Gives)
		}
	}
	if err := s.SetGrabGives(ctx, g.ID, []int{1, 2}); err != nil {
		t.Fatal(err)
	}
	if err := s.SetGrabEpisode(ctx, g.ID, 0); err != nil {
		t.Fatal(err)
	}
	if got := now(); got.Gives != nil {
		t.Errorf("another item: gives %v, want it read again", got.Gives)
	}
}
