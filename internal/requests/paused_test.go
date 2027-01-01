package requests

import (
	"context"
	"testing"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/download/downloadtest"
	"github.com/manuwazhere/eminenza/internal/store"
)

// A torrent complete and paused (qBittorrent stoppedUP or pausedUP; the
// embedded engine paused, or with its seeding over at the maximum ratio) is
// complete for the monitor: imported as usual, and not a download in
// progress.
func TestCheckPausedCompleteIsImported(t *testing.T) {
	t.Parallel()
	for _, state := range []string{"stoppedUP", "pausedUP"} {
		t.Run(state, func(t *testing.T) {
			e := newMonitorEnv(t)
			withLibrary(t, e, map[string]int{"Rosa/rosa.1986.mkv": 100})
			tell(e.torrent(e.grab.InfoHash), state)
			rep := e.check(t)
			if g := rep.Checks[0].Grab; g.State != store.GrabImported {
				t.Errorf("grab = %+v, want imported", g)
			}
			if Active(rep) {
				t.Error("a torrent complete and paused counts as a download in progress")
			}
		})
	}
}

// The request of a torrent complete and paused is deleted as any other:
// the torrent is removed, with its files inside the folder of the downloads.
func TestDeletePausedComplete(t *testing.T) {
	t.Parallel()
	e := newDeleteEnv(t, downloadtest.Ours(download.Torrent{Hash: hash('a'), Name: "Film", State: download.StatePaused, Progress: 1, ContentPath: savePath + "/Film"}))
	id := e.request(t, 1, hash('a'))
	ctx := context.Background()
	plan, err := e.d.Plan(ctx, id, DeleteAll)
	if err != nil {
		t.Fatal(err)
	}
	if tp := planFor(t, plan, hash('a')); !tp.Remove || !tp.DeleteFiles {
		t.Fatalf("plan = %+v, want removed with its files", tp)
	}
	if _, err := e.d.Execute(ctx, plan); err != nil {
		t.Fatal(err)
	}
	if len(e.qbt.deletes) != 1 || e.qbt.deletes[0] != hash('a')+" true" || e.exists(t, id) {
		t.Errorf("deletes = %v, request still there %t", e.qbt.deletes, e.exists(t, id))
	}
}
