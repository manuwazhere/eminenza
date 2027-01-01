package requests

import (
	"context"
	"reflect"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/store"
)

// listHook is the downloader of a test whose List runs a hook once, after
// the torrents were read and before the monitor takes the lock of their
// request: what another action (an adoption, a revival, the cancel of a
// replacement) does in that window.
type listHook struct {
	Torrents
	hook func()
}

func (l *listHook) List(ctx context.Context) ([]download.Torrent, error) {
	ts, err := l.Torrents.List(ctx)
	if h := l.hook; h != nil {
		l.hook = nil
		h()
	}
	return ts, err
}

// TestCheckSkipsAGrabChangedAfterItWasRead: a grab changed by someone else
// between the reading of the round and the lock of its request is left as
// that action left it: the monitor neither writes over it nor acts on the
// list of torrents read before. The next round sees it again.
func TestCheckSkipsAGrabChangedAfterItWasRead(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name   string
		change func(t *testing.T, e *monitorEnv)
		state  store.GrabState
		note   string
	}{
		{
			// Replaced and its torrent removed: the list still shows the
			// torrent complete.
			name: "closed",
			change: func(t *testing.T, e *monitorEnv) {
				if err := e.st.SetGrabState(context.Background(), e.grab.ID, store.GrabReplaced); err != nil {
					t.Fatal(err)
				}
				e.qbt.Entries = nil
			},
			state: store.GrabReplaced,
		},
		{
			// Still followed, but its row is not the one read: the list
			// may be older than the change.
			name: "changed",
			change: func(t *testing.T, e *monitorEnv) {
				g := e.grabs(t)[0]
				g.State, g.Note = store.GrabMissing, "cambiato da un'altra azione"
				if err := e.st.UpdateGrab(context.Background(), g); err != nil {
					t.Fatal(err)
				}
			},
			state: store.GrabMissing,
			note:  "cambiato da un'altra azione",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := newMonitorEnv(t, alt720)
			tr := e.torrent(e.grab.InfoHash)
			tr.Progress, tr.State = 1, download.StateActive
			e.now = e.now.Add(48 * time.Hour)
			events := e.events(t)
			e.svc.Torrents = &listHook{Torrents: e.svc.Torrents, hook: func() { tc.change(t, e) }}

			rep := e.check(t)
			if len(rep.Checks) != 0 {
				t.Errorf("checks = %+v, want none", rep.Checks)
			}
			g := e.grabs(t)[0]
			if g.State != tc.state || g.Note != tc.note {
				t.Errorf("grab = %s %q, want %s %q", g.State, g.Note, tc.state, tc.note)
			}
			if got := e.events(t); got != events {
				t.Errorf("events = %q, want %q", got, events)
			}
			e.untouched(t)
		})
	}
}

// TestSameGrabRowKnowsEveryFieldOfAGrab is a guard: sameGrabRow compares the
// fields of store.Grab one by one, so a field added to the struct and left
// out of the comparison would make the monitor trust a stale reading.
func TestSameGrabRowKnowsEveryFieldOfAGrab(t *testing.T) {
	t.Parallel()
	const compared = 26
	if n := reflect.TypeOf(store.Grab{}).NumField(); n != compared {
		t.Fatalf("store.Grab has %d fields, sameGrabRow compares %d: update sameGrabRow (monitor.go) to compare the new fields, then update this number", n, compared)
	}
}
