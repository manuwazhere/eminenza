package requests_test

import (
	"context"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/store"
)

// The replacement sent by the search every indexer answered is blocked: the row of
// the library is still there to close it and go on with the other release. The
// control is one sent with an indexer still silent.
func TestABlockedReplacementOfAMarkedTitleIsClosed(t *testing.T) {
	t.Parallel()
	for _, silent := range []bool{true, false} { // true is the control
		r := inLibrary(t, "1080p", 2, true)
		r.Silent(silent)
		dead := r.Finds(t, 1, "2160p", "DEAD", 20, false)
		r.Forward(time.Hour)
		tick(t, r)
		var id int64
		for _, g := range must(r.Store().GrabsOfMethod(context.Background(), requests.MethodUpgrade)) {
			if g.ReleaseID == dead.ID() {
				id = g.ID
			}
		}
		if id == 0 {
			t.Fatal("setup: not sent")
		}
		if err := r.Store().SetGrabState(context.Background(), id, store.GrabStalled); err != nil {
			t.Fatal(err)
		}
		r.Finds(t, 1, "2160p", "GOOD", 30, false)
		for range 24 * 10 { // ten days, the monitor does not see the torrent move
			r.Forward(time.Hour)
			tick(t, r)
		}
		for _, g := range must(r.Store().GrabsOfMethod(context.Background(), requests.MethodUpgrade)) {
			if g.ID == id && g.State == store.GrabStalled {
				t.Errorf("silent %v: ten days later the blocked replacement is still there (%s), %d rows, sent %q", silent, g.State, len(r.Rows(t)), r.Sent(t))
			}
		}
	}
}
