package store

import (
	"context"
	"errors"
	"testing"
	"time"
)

// ResendGrab gives a replaced grab the identity of the torrent sent again, on
// the same row, with the first check not made (checked_at 0) and the mark of
// removal off; a grab that is not replaced, or of another release, is not touched.
func TestResendGrab(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	r, _, _ := s.AddRequest(ctx, movie(), []Item{{}})
	g, err := s.AddGrab(ctx, Grab{RequestID: r.ID, ReleaseID: "rel", InfoHash: "aa", Title: "old", Indexer: "old", Size: 1, Score: 1, Quality: "720p", Method: "torrent"})
	if err != nil {
		t.Fatal(err)
	}
	fresh := Grab{ID: g.ID, RequestID: r.ID, ReleaseID: "rel", InfoHash: "bb", ExtraHashes: []string{"cc"}, Title: "new", Indexer: "new", Size: 2, Score: 100, Quality: "1080p",
		Method: "manual", Season: 0, Episode: 0}
	if _, err := s.ResendGrab(ctx, fresh); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a grab that is not replaced: %v, want ErrNotFound", err)
	}

	g.State, g.Note, g.Progress, g.ProgressAt = GrabReplaced, "sostituito", .7, time.Now().Add(-72*time.Hour)
	if err := s.UpdateGrab(ctx, g); err != nil { // sets checked_at
		t.Fatal(err)
	}
	if err := s.SetRemovePending(ctx, g.ID, true); err != nil {
		t.Fatal(err)
	}
	other := fresh
	other.ReleaseID = "another"
	if _, err := s.ResendGrab(ctx, other); !errors.Is(err, ErrNotFound) {
		t.Fatalf("another release: %v, want ErrNotFound", err)
	}
	got, err := s.ResendGrab(ctx, fresh)
	if err != nil {
		t.Fatal(err)
	}
	gs, _ := s.Grabs(ctx, r.ID)
	if len(gs) != 1 {
		t.Fatalf("grabs = %+v, want the same row", gs)
	}
	row := gs[0]
	if row.ID != g.ID || row.InfoHash != "bb" || len(row.ExtraHashes) != 1 || row.ExtraHashes[0] != "cc" || row.Title != "new" || row.Indexer != "new" || row.Size != 2 ||
		row.Score != 100 || row.Quality != "1080p" || row.Method != "manual" || row.State != GrabDownloading || row.Progress != 0 || row.Note != "" ||
		row.RemovePending || !row.CheckedAt.IsZero() || !row.ProgressAt.Equal(row.SentAt) || !row.SentAt.After(g.SentAt) || !row.SentAt.Equal(got.SentAt) || row.ReleaseID != "rel" {
		t.Errorf("row = %+v", row)
	}
	if got.State != GrabDownloading || !got.CheckedAt.IsZero() || got.RemovePending {
		t.Errorf("returned = %+v", got)
	}
}
