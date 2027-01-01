package requests

import (
	"fmt"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/store"
)

// Finding 1.16: a blocked release of two episodes, of which one has come another
// way. The other, alone on the site, is to be taken after three searches,
// whichever of the two it is.
func TestABlockedRangeGivesWayForItsLastEpisodeToo(t *testing.T) {
	for _, missing := range []int{4, 5} {
		t.Run(fmt.Sprintf("of E04-E05 the episode %d is missing", missing), func(t *testing.T) {
			w := newNamedWorld(t, 6, 6)
			w.put(t, "Serie.Finta.S01E04-E05.1080p.WEB-DL.x264.ITA-M", episodeFiles(4, 5), true)
			w.search(t)
			w.check(t)
			if !w.sentGroup(t, "M") {
				t.Fatalf("setup: sent %q", w.groups(t))
			}
			w.blocks(t, "M")
			for e := 1; e <= 6; e++ { // the others come alone, and one with an episode of M
				if e != 4 && e != 5 && !(missing == 5 && e == 3) && !(missing == 4 && e == 6) {
					w.season(t, fmt.Sprintf("E%02d", e), "1080p", fmt.Sprintf("S%d", e), e, e)
				}
			}
			if missing == 5 {
				w.season(t, "E03-E04", "1080p", "R", 3, 4)
			} else {
				w.season(t, "E05-E06", "1080p", "R", 5, 6)
			}
			w.search(t)
			w.known(t, false)
			w.check(t)
			grabs, _ := w.st.Grabs(ctx, w.req.ID)
			for _, g := range grabs {
				if g.State == store.GrabDownloading && !strings.HasSuffix(g.Title, "-M") && !strings.HasPrefix(g.Title, "Serie Finta") {
					w.ends(t, g.Title[strings.LastIndex(g.Title, "-")+1:])
				}
			}
			t.Logf("before: library %s, items %v", w.owners(t), w.itemsNow(t))
			w.season(t, fmt.Sprintf("E%02d", missing), "1080p", "LAST", missing, missing)
			w.days(t, 20)
			if !w.sentGroup(t, "LAST") {
				var m store.Grab
				grabs, _ := w.st.Grabs(ctx, w.req.ID)
				m = grabs[0]
				t.Errorf("twenty days after, the episode %d, alone on the site, was never taken; M is %s, searches counted %d: %q", missing, m.State, m.NoAltSearches, m.Note)
			}
		})
	}
}
