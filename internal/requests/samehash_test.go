package requests

import (
	"context"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/store"
)

// guidEnv is the monitor env whose blocked grab came from a release with no
// info hash (only a .torrent): its ReleaseID is "guid:x", its hash H was read
// from the file. The last search has the same torrent from another indexer,
// with the hash this time: ReleaseID H.
func guidEnv(t *testing.T, alternatives ...string) *monitorEnv {
	t.Helper()
	e := newMonitorEnv(t, alternatives...)
	ctx := context.Background()
	if err := e.st.DeleteGrab(ctx, e.grab.ID); err != nil {
		t.Fatal(err)
	}
	g, err := e.st.AddGrab(ctx, store.Grab{RequestID: e.req.ID, ReleaseID: "guid:x", InfoHash: e.found[0].InfoHash, Title: blockedName, Method: "torrent"})
	if err != nil {
		t.Fatal(err)
	}
	e.grab = g
	e.check(t) // starts the stall clock
	return e
}

// The same torrent, found again with its hash, is not an alternative to
// itself: the blocked torrent is not removed to be added back from scratch.
func TestCheckSameTorrentByHashIsNoAlternative(t *testing.T) {
	t.Parallel()
	e := guidEnv(t)
	e.now = e.now.Add(7 * time.Hour)
	rep := e.check(t)
	if g := rep.Checks[0].Grab; g.State != store.GrabStalled || rep.Checks[0].Replacement != nil {
		t.Errorf("check = %+v", rep.Checks[0])
	}
	e.untouched(t)
}

// A replaced release is discarded by every hash it is known by, so the same
// torrent coming back from another indexer is never proposed again.
func TestDiscardedByHashToo(t *testing.T) {
	t.Parallel()
	e := guidEnv(t, alt720)
	e.now = e.now.Add(7 * time.Hour)
	if c := e.check(t).Checks[0]; c.Replacement == nil {
		t.Fatalf("not replaced: %+v", c)
	}
	d, err := e.st.Discarded(context.Background(), e.req.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !d["guid:x"] || !d[e.found[0].InfoHash] {
		t.Errorf("discarded = %v, want the guid and the hash", d)
	}
}
