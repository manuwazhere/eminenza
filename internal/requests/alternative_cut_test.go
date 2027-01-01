package requests

import (
	"fmt"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/store"
)

// The service falls while the alternative of a blocked pack is sent: the episodes
// it had are searched again or held by the alternative, never sent with nobody
// that has them (message 626, 2: the seeds 139, 193 and 277).
func TestAnAlternativeCutLeavesNoEpisodeBehind(t *testing.T) {
	t.Parallel()
	for _, kill := range []bool{true, false} {
		for _, only := range []string{"client add", ""} {
			for k := 1; ; k++ {
				w := newNamedWorld(t, 3, 3)
				w.season(t, "", "1080p", "A", 1, 3)
				w.due(t)
				a := w.grabOf(t, "A")
				if a = w.stalls(t, a.Title); a.State != store.GrabStalled {
					t.Fatalf("setup: %s", a.State)
				}
				w.season(t, "", "1080p", "B", 1, 3)
				f := w.falling(t, kill, false)
				w.qbt.clock = func() time.Time { return w.now.Add(2 * time.Second) }
				f.only, f.left = only, k
				w.blockedRound(t)
				if len(f.at) == 0 {
					break
				}
				after := fmt.Sprint(f.at)
				f.settled(t)
				items := w.states(t)
				for e := 1; e <= 3; e++ {
					if !w.waited(t, e) && (items[0] == store.StateSent || items[e] == store.StateSent) {
						t.Errorf("%s (point %d): the episode %d is sent with nobody: %v; net %q", after, k, e, items, w.netCaught(t))
					}
				}
				// Killed between the end of the blocked one and the row of its
				// alternative only the net finds them, still (outcome 627).
				if net := w.netCaught(t); net != "" && only != "" {
					t.Errorf("%s (point %d): only the net found it: %s", after, k, net)
				}
				if only != "" {
					break
				}
			}
		}
	}
}
