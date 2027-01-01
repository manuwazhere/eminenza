package requests

import (
	"context"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/store"
)

// A magnet left is sent again after a restart, and the service is killed before
// the torrent reaches the client: ten minutes later its row is replaced again,
// not gone, and that it was left still counts (message 624, 3).
func TestASendCutOfOneReplacedKeepsItsRow(t *testing.T) {
	t.Parallel()
	w := newNamedWorld(t, 6, 6)
	w.unread(t, "U", 6, true)
	w.round(t, true)
	w.check(t)
	u := w.grabOf(t, "U")
	if u.State != store.GrabReplaced || w.has(u.InfoHash) || w.magnetLeft(t, u.InfoHash) != 1 {
		t.Fatalf("setup: %s, there %v", u.State, w.has(u.InfoHash))
	}
	// One search only: the next would find the row and send it again.
	send := func() {
		t.Helper()
		w.serve(func(ctx context.Context) error {
			_, err := w.svc.ProcessItem(ctx, w.req.ID, 1, 0, false)
			return err
		})
	}
	w.now = w.now.Add(time.Hour)
	f := w.falling(t, true, false)
	f.only, f.left = "client add", 1
	send()
	if len(f.at) != 1 || w.grabOf(t, "U").State != store.GrabReserved {
		t.Fatalf("setup: fell at %v, %s", f.at, w.grabOf(t, "U").State)
	}
	w.now = w.now.Add(reservedGrace + time.Minute)
	w.check(t)
	g, ok := w.named(t, "U")
	if !ok || g.ID != u.ID || g.State != store.GrabReplaced || g.Note != sendCutNote {
		t.Errorf("after the send cut: there %v, %s, %q", ok, g.State, g.Note)
	}
	if n := w.magnetLeft(t, u.InfoHash); n != 1 {
		t.Errorf("left %d times, want 1", n)
	}
	// A new one, never sent before, leaves nothing.
	w.season(t, "", "1080p", "N", 1, 6)
	w.now = w.now.Add(time.Hour)
	f.left = 1
	send()
	w.now = w.now.Add(reservedGrace + time.Minute)
	w.check(t)
	if g, ok := w.named(t, "N"); ok || len(f.at) != 2 {
		t.Errorf("a new one cut: %s, %q; fell at %v", g.State, g.Note, f.at)
	}
}
