package requests

import (
	"context"
	"testing"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/store"
)

// checkFailedTorrents shows the torrent with that hash as the embedded
// engine shows one whose judgement left pieces of unknown completion: in
// error, "check failed".
type checkFailedTorrents struct {
	Torrents
	hash string
}

func (v checkFailedTorrents) List(ctx context.Context) ([]download.Torrent, error) {
	ts, err := v.Torrents.List(ctx)
	for i := range ts {
		if ts[i].Has(v.hash) {
			ts[i].State, ts[i].Detail, ts[i].Progress = download.StateError, "check failed", 0
		}
	}
	return ts, err
}

// A torrent whose check failed is a fault of ours, not of its release
// (message 063): as for "write failed", the monitor waits with a note; it
// discards nothing, replaces nothing and removes nothing, even with an
// alternative there.
func TestCheckFailedIsNotTheReleasesFault(t *testing.T) {
	t.Parallel()
	e := newMonitorEnv(t, alt720)
	e.svc.Torrents = checkFailedTorrents{Torrents: e.svc.Torrents, hash: e.grab.InfoHash}
	for round := range 2 {
		g := e.check(t).Checks[0].Grab
		if want := "file mancanti o errore del client (check failed)"; g.State != store.GrabDownloading || g.Note != want {
			t.Errorf("round %d: grab = %s %q, want downloading %q", round, g.State, g.Note, want)
		}
	}
	if len(e.qbt.deletes) != 0 || len(e.qbt.added) != 0 {
		t.Errorf("deletes %v, added %v; want none", e.qbt.deletes, e.qbt.added)
	}
	if d, _ := e.st.Discarded(context.Background(), e.req.ID); len(d) != 0 {
		t.Errorf("discarded = %v, want none", d)
	}
}
