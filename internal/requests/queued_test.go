package requests

import (
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/store"
)

// A download waiting in the queue (qBittorrent queuedDL) is never a stall,
// however long it waits past STALL_HOURS with a low availability: nothing
// is replaced or removed, its grab is «in coda», and it is not a download
// in progress for the monitor's pace. Out of the queue, its stall clock
// starts from there: a stall only STALL_HOURS after it left the queue.
func TestCheckQueuedIsNeverAStall(t *testing.T) {
	t.Parallel()
	e := newMonitorEnv(t, alt720)
	tr := e.torrent(e.grab.InfoHash)
	tr.State, tr.Availability = download.StateQueued, 0
	start := e.now
	for _, after := range []time.Duration{7 * time.Hour, 48 * time.Hour, 30 * 24 * time.Hour} {
		e.now = start.Add(after)
		rep := e.check(t)
		if g := rep.Checks[0].Grab; g.State != store.GrabDownloading || g.Note != QueuedNote {
			t.Fatalf("after %s: grab %s %q, want downloading, %q", after, g.State, g.Note, QueuedNote)
		}
		if Active(rep) {
			t.Errorf("after %s: a queued download counts as one in progress", after)
		}
	}
	e.untouched(t)

	// Out of the queue, stalled at once: not blocked before STALL_HOURS.
	left := e.now
	tr.State = download.StateStalled
	e.now = left.Add(5 * time.Hour)
	if g := e.check(t).Checks[0].Grab; g.State != store.GrabDownloading || g.Note != "" {
		t.Errorf("5h out of the queue: grab %s %q, want downloading without a note", g.State, g.Note)
	}
	e.untouched(t)
	e.now = left.Add(6*time.Hour + time.Minute)
	if g := e.check(t).Checks[0].Grab; g.State == store.GrabDownloading {
		t.Error("still downloading 6h after it left the queue without progress")
	}
}
