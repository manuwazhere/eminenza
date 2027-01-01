package requests_test

import (
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/requests"
)

// A title marked 2160p, in the library in 1080p. The search every indexer answered
// sends a 2160p whose files turn out to lack an episode (a magnet: known only once
// it is on its way), and it is undone. The mark of what is in the library stays
// until then, so the other 2160p pack is taken. A .torrent is the control.
func TestAnUndoneReplacementLeavesTheTitleSearched(t *testing.T) {
	t.Parallel()
	for _, magnet := range []bool{false, true} {
		r := requests.NewRetryWorld(t)
		r.Silent(true)
		r.Finds(t, 1, "1080p", "A", 2, false)
		tick(t, r)
		r.Lands(t)
		r.Finds(t, 2, "1080p", "A", 2, false)
		r.Finds(t, 3, "1080p", "A", 2, false)
		for h := 1; r.Library(t) != "1A 2A 3A" && h < 24; h++ {
			r.Forward(time.Hour)
			r.Silent(h < 6) // all answer the search of the episodes 2 and 3, six hours later
			tick(t, r)
			r.Lands(t)
		}
		is(t, r, "setup", "1A 2A 3A")
		if n := len(r.Rows(t)); n != 1 {
			t.Fatalf("setup: %d rows searched again, want the one of the episode 1", n)
		}
		r.Finds(t, 0, "2160p", "P", 40, magnet, 2) // without the episode 2
		r.Finds(t, 0, "2160p", "Q", 60, false)
		for range 24 * 5 {
			r.Forward(time.Hour)
			tick(t, r)
			r.Lands(t)
		}
		if got := r.Library(t); got != "1Q 2Q 3Q" {
			t.Errorf("magnet %v: after 5 days the library is %q (sent %q, %d rows), want the good pack 1Q 2Q 3Q", magnet, got, r.Sent(t), len(r.Rows(t)))
		}
	}
}
