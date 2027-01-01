package requests

import (
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/store"
)

// restart closes the service and opens another on the same database, as a new
// process does, with the clock moved on by off. The store dates its checks
// with the clock of the test from here on.
func (e *monitorEnv) restart(t *testing.T, off time.Duration) {
	t.Helper()
	e.now = e.now.Add(off)
	st, err := store.Open(e.path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	st.SetClock(func() time.Time { return e.now })
	e.st = st
	e.svc = &Service{Store: st, Indexer: e.svc.Indexer, Torrents: e.svc.Torrents, StallAfter: e.svc.StallAfter, SavePath: e.svc.SavePath,
		Now: func() time.Time { return e.now }, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
}

// rounds looks at the downloads every 5 minutes for d.
func (e *monitorEnv) rounds(t *testing.T, d time.Duration) {
	t.Helper()
	for end := e.now.Add(d); e.now.Before(end); {
		e.now = e.now.Add(5 * time.Minute)
		e.check(t)
	}
}

// A download in error (the disk of the downloads not there) is no stall
// however long it waits: when the error goes, the stall clock starts from
// there, for a torrent and for a magnet (outcome 530, 3).
func TestADownloadBackFromAnErrorIsNotBlockedAtOnce(t *testing.T) {
	t.Parallel()
	for _, back := range []string{"stalledDL", "metaDL"} {
		t.Run(back, func(t *testing.T) {
			t.Parallel()
			e := newMonitorEnv(t, alt720)
			tr := e.torrent(e.grab.InfoHash)
			tell(tr, "missingFiles")
			start := e.now
			for _, h := range []int{1, 5, 10} {
				e.now = start.Add(time.Duration(h) * time.Hour)
				e.check(t)
			}
			tell(tr, back)
			left := e.now
			e.now = left.Add(3 * time.Minute)
			if g := e.check(t).Checks[0].Grab; g.State != store.GrabDownloading || g.Note != "" {
				t.Fatalf("3 minutes after the error went: %s %q, want downloading", g.State, g.Note)
			}
			e.untouched(t)
			e.now = left.Add(6*time.Hour + time.Minute)
			if g := e.check(t).Checks[0].Grab; g.State != store.GrabReplaced {
				t.Errorf("6h after the error went, still without progress: %s, want replaced", g.State)
			}
		})
	}
}

// The time in which the app was off is no stall (message 531, 1): 3 minutes
// after a start that follows 10 hours off nothing is replaced, and what the
// download had waited before counts, with what it waits after.
func TestTheTimeOffIsNoStall(t *testing.T) {
	t.Parallel()
	for _, back := range []string{"stalledDL", "metaDL"} {
		t.Run(back, func(t *testing.T) {
			t.Parallel()
			e := newMonitorEnv(t, alt720)
			tell(e.torrent(e.grab.InfoHash), back)
			e.restart(t, 0)
			e.rounds(t, 2*time.Hour)

			e.restart(t, 10*time.Hour)
			for range 2 {
				if g := e.check(t).Checks[0].Grab; g.State != store.GrabDownloading {
					t.Fatalf("after 10h off: %s %q, want downloading", g.State, g.Note)
				}
				e.now = e.now.Add(3 * time.Minute)
			}
			e.untouched(t)

			// 2 hours before and 4 after make STALL_HOURS: not before.
			e.rounds(t, 3*time.Hour+30*time.Minute)
			if g := e.grabs(t)[0]; g.State != store.GrabDownloading {
				t.Fatalf("5h40 without progress, the time off left out: %s %q", g.State, g.Note)
			}
			e.rounds(t, 40*time.Minute)
			if g := e.grabs(t)[0]; g.State != store.GrabReplaced {
				t.Errorf("over 6h without progress, the time off left out: %s %q, want replaced", g.State, g.Note)
			}
		})
	}
}

// One sent and never looked at before the app went off: the same.
func TestTheTimeOffIsNoStallForAGrabNeverLookedAt(t *testing.T) {
	t.Parallel()
	e := newMonitorEnv(t, alt720)
	if err := e.st.DeleteGrab(t.Context(), e.grab.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.st.AddGrab(t.Context(), store.Grab{RequestID: e.req.ID, ReleaseID: e.grab.ReleaseID, InfoHash: e.grab.InfoHash, Title: e.grab.Title, Method: "torrent"}); err != nil {
		t.Fatal(err)
	}
	tr := e.torrent(e.grab.InfoHash)
	tr.State, tr.Progress = download.StateMeta, 0
	e.restart(t, 10*time.Hour)
	if g := e.check(t).Checks[0].Grab; g.State != store.GrabDownloading {
		t.Fatalf("after 10h off: %s %q, want downloading", g.State, g.Note)
	}
	e.untouched(t)
}

// Neither the rounds nor the restarts of a deploy move the clock: a download
// without progress for STALL_HOURS is replaced at that time.
func TestRoundsAndQuickRestartsDoNotMoveTheStallClock(t *testing.T) {
	t.Parallel()
	e := newMonitorEnv(t, alt720)
	start := e.now
	e.restart(t, 0)
	for range 10 { // 5h50
		e.rounds(t, 30*time.Minute)
		e.restart(t, 5*time.Minute)
	}
	for e.grabs(t)[0].State == store.GrabDownloading && e.now.Sub(start) < 8*time.Hour {
		e.rounds(t, 5*time.Minute)
	}
	if g, after := e.grabs(t)[0], e.now.Sub(start); g.State != store.GrabReplaced || after > 6*time.Hour+10*time.Minute {
		t.Errorf("%s after %s, want replaced just after 6h", g.State, after)
	}
}

// One blocked before the app went off, with no alternative, stays blocked.
func TestABlockedDownloadStaysBlockedAfterTheTimeOff(t *testing.T) {
	t.Parallel()
	e := newMonitorEnv(t)
	e.restart(t, 0)
	e.rounds(t, 6*time.Hour+10*time.Minute)
	if g := e.grabs(t)[0]; g.State != store.GrabStalled {
		t.Fatalf("before: %s", g.State)
	}
	events := e.events(t)
	e.restart(t, 10*time.Hour)
	if g := e.check(t).Checks[0].Grab; g.State != store.GrabStalled {
		t.Errorf("after 10h off: %s %q, want still blocked", g.State, g.Note)
	}
	if now := e.events(t); now != events {
		t.Errorf("events %q, were %q: nothing to tell", now, events)
	}
}

// The time in which the downloader could not be read, or in which the torrent
// was not there, is no stall either (message 531, part 3, 0): what the download
// had waited before counts, with what it waits after.
func TestTheTimeNotSeenIsNoStall(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name string
		away func(t *testing.T, e *monitorEnv)
	}{
		{"downloader not readable", func(t *testing.T, e *monitorEnv) {
			readable := e.svc.Torrents
			e.svc.Torrents = unreadable{Torrents: readable}
			for range 120 { // 10h
				e.now = e.now.Add(5 * time.Minute)
				if _, err := e.svc.Check(t.Context(), false); err == nil {
					t.Fatal("Check with the client unreadable: no error")
				}
			}
			e.svc.Torrents = readable
		}},
		{"torrent gone", func(t *testing.T, e *monitorEnv) {
			there := e.qbt.Entries
			e.qbt.Entries = nil
			e.rounds(t, 10*time.Hour)
			if g := e.grabs(t)[0]; g.State != store.GrabMissing {
				t.Fatalf("torrent gone: %s, want missing", g.State)
			}
			e.qbt.Entries = there
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			e := newMonitorEnv(t, alt720)
			e.restart(t, 0)
			e.rounds(t, 2*time.Hour)
			c.away(t, e)
			e.rounds(t, 3*time.Hour+30*time.Minute)
			if g := e.grabs(t)[0]; g.State != store.GrabDownloading {
				t.Fatalf("5h30 of a stall seen: %s %q, want downloading", g.State, g.Note)
			}
			e.untouched(t)
			e.rounds(t, 50*time.Minute)
			if g := e.grabs(t)[0]; g.State != store.GrabReplaced {
				t.Errorf("over 6h of a stall seen: %s %q, want replaced", g.State, g.Note)
			}
		})
	}
}
