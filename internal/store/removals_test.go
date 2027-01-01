package store

import (
	"context"
	"errors"
	"testing"
	"time"
)

// The mark of a removal of the engine is kept on the row and read back; a
// save of the torrents does not take it away; a row not kept is ErrNotFound.
func TestMarkEngineTorrentRemoving(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	if err := s.AddEngineTorrent(ctx, EngineTorrent{Hash: "aa", Role: "manual", AddedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if err := s.MarkEngineTorrentRemoving(ctx, "aa", 2); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveEngineTorrents(ctx, []EngineTorrent{{Hash: "aa", Role: "manual"}}, EngineMoved{}); err != nil {
		t.Fatal(err)
	}
	if ts, _ := s.EngineTorrents(ctx); len(ts) != 1 || ts[0].Removing != 2 {
		t.Errorf("rows = %+v, want removing 2", ts)
	}
	if err := s.MarkEngineTorrentRemoving(ctx, "bb", 1); !errors.Is(err, ErrNotFound) {
		t.Errorf("mark of a row not kept = %v, want ErrNotFound", err)
	}
	if err := s.MarkEngineTorrentRemoving(ctx, "aa", 3); err == nil {
		t.Error("mode 3 taken")
	}
}

// The mark of a grab whose old torrent has still to go: set, listed,
// cleared; UpdateGrab with a copy read before never changes it.
func TestRemovePendingGrabs(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	r, _, _ := s.AddRequest(ctx, movie(), []Item{{}})
	g, err := s.AddGrab(ctx, Grab{RequestID: r.ID, ReleaseID: "x", InfoHash: "aa", Title: "t", Method: "torrent"})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetRemovePending(ctx, g.ID, true); err != nil {
		t.Fatal(err)
	}
	g.Note = "a copy read before the mark"
	if err := s.UpdateGrab(ctx, g); err != nil {
		t.Fatal(err)
	}
	if gs, _ := s.RemovePendingGrabs(ctx); len(gs) != 1 || gs[0].ID != g.ID || !gs[0].RemovePending {
		t.Fatalf("pending = %+v, want the grab", gs)
	}
	if err := s.SetRemovePending(ctx, g.ID, false); err != nil {
		t.Fatal(err)
	}
	if gs, _ := s.RemovePendingGrabs(ctx); len(gs) != 0 {
		t.Errorf("pending = %+v, want none", gs)
	}
}

// The role of a torrent saved alone; a row not kept is ErrNotFound.
func TestSetEngineTorrentRole(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	if err := s.AddEngineTorrent(ctx, EngineTorrent{Hash: "aa", Role: "manual", AddedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if err := s.SetEngineTorrentRole(ctx, "aa", "managed"); err != nil {
		t.Fatal(err)
	}
	if ts, _ := s.EngineTorrents(ctx); len(ts) != 1 || ts[0].Role != "managed" {
		t.Errorf("rows = %+v", ts)
	}
	if err := s.SetEngineTorrentRole(ctx, "bb", "managed"); !errors.Is(err, ErrNotFound) {
		t.Errorf("a row not kept = %v, want ErrNotFound", err)
	}
	if err := s.SetEngineTorrentRole(ctx, "aa", "other"); err == nil {
		t.Error("a role the table refuses taken")
	}
}
