package requests

import (
	"fmt"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/store"
)

// noHash makes the site give the releases of these groups with no info hash,
// as the indexers that do not tell it: their ID is "guid:...".
func (w *namedWorld) noHash(groups ...string) {
	search := w.ix.search
	w.ix.search = func(q indexer.Query) []indexer.Release {
		out := search(q)
		for i, r := range out {
			for _, g := range groups {
				if strings.HasSuffix(r.Title, "-"+g) {
					out[i].InfoHash = ""
				}
			}
		}
		return out
	}
}

// Finding 2.1 of review 571: a pack with numbers TMDB does not say, of an indexer that does not tell the
// info hash: it leaves the place to the other pack, as one with the hash.
func TestUnmatchedNumbersWithNoHashLeaveThePlace(t *testing.T) {
	t.Parallel()
	for _, magnet := range []bool{false, true} {
		for _, hidden := range []bool{false, true} {
			for _, ended := range []bool{false, true} {
				t.Run(fmt.Sprintf("magnet %v, no hash %v, complete at once %v", magnet, hidden, ended), func(t *testing.T) {
					t.Parallel()
					w := newNamedWorld(t, 6, 6)
					w.titled(6)
					w.numbered(t, "N", 1, 6, true, magnet)
					w.season(t, "", "720p", "P", 1, 6)
					if hidden {
						w.noHash("N")
					}
					for i := range 4 {
						w.round(t, true)
						if ended && i == 0 {
							w.ends(t, "N") // set aside for its files (message 614), whoever told the hash
							w.check(t)
						}
						w.svc.MatchPending(ctx)
						w.check(t)
						w.check(t)
					}
					n := w.grabOf(t, "N")
					if n.SetAside != ended || (n.State == store.GrabReplaced) == ended {
						t.Errorf("N is %s, set aside %v: %q", n.State, n.SetAside, n.Note)
					}
					if got := w.groups(t); got != "N P" {
						t.Errorf("sent %q, want %q; N is %s (%s) %q, id %s; items %v", got, "N P", n.State, n.Method, n.Note, n.ReleaseID, w.states(t))
					}
				})
			}
		}
	}
}
