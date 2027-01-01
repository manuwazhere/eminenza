package requests

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/svcerr"
)

// unreadable is a client whose readings fail: with an error at once
// (qBittorrent down), or only when the context ends, as the embedded engine
// answers when a reading of its stays blocked (internal/embedded, reads.go).
type unreadable struct {
	Torrents
	block bool
}

func (u unreadable) fail(ctx context.Context, op string) error {
	if u.block {
		<-ctx.Done()
		return svcerr.New("motore torrent", svcerr.Unreachable, fmt.Errorf("%s: the engine did not answer in time: %w", op, ctx.Err()))
	}
	return svcerr.New("qBittorrent", svcerr.Unreachable, fmt.Errorf("%s: connection refused", op))
}

func (u unreadable) List(ctx context.Context) ([]download.Torrent, error) {
	return nil, u.fail(ctx, "list torrents")
}

func (u unreadable) Get(ctx context.Context, _ string) (download.Torrent, error) {
	return download.Torrent{}, u.fail(ctx, "get torrent")
}

// monitorState is what a check could change: the grabs, the items, the
// discarded releases, the events, and the torrents of the client.
type monitorState struct {
	grabs     []store.Grab
	items     []store.Item
	discarded map[string]bool
	events    string
	torrents  string
}

func (e *monitorEnv) state(t *testing.T) monitorState {
	t.Helper()
	ctx := context.Background()
	items, err := e.st.Items(ctx, e.req.ID)
	if err != nil {
		t.Fatal(err)
	}
	discarded, err := e.st.Discarded(ctx, e.req.ID)
	if err != nil {
		t.Fatal(err)
	}
	return monitorState{grabs: e.grabs(t), items: items, discarded: discarded, events: e.events(t), torrents: fmt.Sprintf("%+v", e.qbt.Entries)}
}

// A check whose reading of the client fails, at once or at the end of its
// context, decides nothing: the client is unreachable, so no torrent is
// called gone, stalled or to replace. The grabs, the items, the discarded
// releases, the events and the torrents stay as they were, and the check
// tells the error. With the same state and the client readable again, the
// check acts: the test would see a decision taken by mistake.
func TestCheckDecidesNothingWhenTheClientCannotBeRead(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name  string
		setup func(e *monitorEnv)
		acted func(t *testing.T, e *monitorEnv, rep CheckReport)
	}{
		{
			name:  "stalled with an alternative",
			setup: func(e *monitorEnv) { e.now = e.now.Add(7 * time.Hour) },
			acted: func(t *testing.T, e *monitorEnv, rep CheckReport) {
				// The days in which it could not be read are no stall
				// (message 531, part 3, 0): STALL_HOURS of a stall seen are.
				if g := rep.Checks[0].Grab; g.State != store.GrabDownloading {
					t.Errorf("first check with the client readable = %s, want downloading", g.State)
				}
				e.untouched(t)
				e.now = e.now.Add(6*time.Hour + time.Minute)
				if g := e.check(t).Checks[0].Grab; g.State != store.GrabReplaced {
					t.Errorf("after STALL_HOURS with the client readable = %s, want replaced", g.State)
				}
			},
		},
		{
			name:  "gone from the client",
			setup: func(e *monitorEnv) { e.qbt.Entries = nil; e.now = e.now.Add(48 * time.Hour) },
			acted: func(t *testing.T, e *monitorEnv, rep CheckReport) {
				if g := rep.Checks[0].Grab; g.State != store.GrabMissing {
					t.Errorf("check with the client readable = %s, want missing", g.State)
				}
			},
		},
	} {
		for _, block := range []bool{false, true} {
			name := c.name + map[bool]string{false: ", error", true: ", timeout"}[block]
			t.Run(name, func(t *testing.T) {
				e := newMonitorEnv(t, alt720)
				c.setup(e)
				before := e.state(t)
				readable := e.svc.Torrents
				e.svc.Torrents = unreadable{Torrents: readable, block: block}

				for round := 0; round < 3; round++ {
					ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
					rep, err := e.svc.Check(ctx, false)
					cancel()
					var se *svcerr.Error
					if !errors.As(err, &se) || se.Kind != svcerr.Unreachable {
						t.Fatalf("Check with the client unreadable = %+v, %v; want the error of an unreachable client", rep, err)
					}
					if block && !errors.Is(err, context.DeadlineExceeded) {
						t.Errorf("Check with a reading blocked = %v, want past the deadline", err)
					}
					if len(rep.Checks) != 0 || len(rep.Orphans) != 0 {
						t.Errorf("report with the client unreadable = %+v, want empty", rep)
					}
					e.now = e.now.Add(24 * time.Hour)
				}
				e.untouched(t)
				if after := e.state(t); !reflect.DeepEqual(after, before) {
					t.Errorf("after the checks with the client unreadable:\n%+v\nwant as before:\n%+v", after, before)
				}

				e.svc.Torrents = readable
				c.acted(t, e, e.check(t))
			})
		}
	}
}
