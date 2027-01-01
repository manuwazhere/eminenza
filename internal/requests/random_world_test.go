package requests

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/download/downloadtest"
	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/store"
)

// Weeks of a season at random (message 540): releases that come out, alone,
// larger or of the whole season, some that lack what they name, some as
// magnets, some in one file; downloads that complete, block or disappear;
// episodes chosen by hand. After every step no episode leaves the library, no
// release is sent twice and no episode of the library changes hands when it was
// chosen by hand; at the end, with a site that does not change, the rounds
// stop sending, and nothing is missing that the site has alone.
func TestARandomSeasonKeepsTheRules(t *testing.T) {
	t.Parallel()
	seeds := 25 // 1500 on December 23, 2026: none broke a rule
	if testing.Short() {
		seeds = 10
	}
	for seed := range seeds {
		t.Run(fmt.Sprint(seed), func(t *testing.T) { randomSeason(t, uint64(seed)) })
	}
}

func randomSeason(t *testing.T, seed uint64) {
	rnd := rand.New(rand.NewPCG(seed, 540))
	const n = 6
	w := newWorld(t, n, 1+rnd.IntN(n))
	qualities := []string{"720p", "720p", "1080p", "1080p", "2160p"}
	var told []string
	step := func(format string, args ...any) { told = append(told, fmt.Sprintf(format, args...)) }
	hand := map[int]int64{} // episodes in the library chosen by hand, and by whom
	have := []int{}
	group := 0
	offer := func() {
		aired := len(w.aired(t))
		group++
		g, q := fmt.Sprint("G", group), qualities[rnd.IntN(len(qualities))]
		first := 1 + rnd.IntN(aired)
		last := first
		switch rnd.IntN(4) {
		case 0:
			if aired == n {
				first, last = 0, 0
			}
		case 1, 2:
			last = first + rnd.IntN(aired-first+1)
		}
		spans := []string(nil)
		lo, hi := first, last
		if first == 0 {
			lo, hi = 1, n
		}
		switch k := rnd.IntN(8); {
		case k == 0 && hi > lo: // it lacks its last episode
			spans = each(lo, hi-1)
		case k == 1 && hi > lo && first > 0: // one file
			spans = []string{span(lo, hi)}
		}
		r := w.offer(t, first, last, q, g, spans...)
		if rnd.IntN(5) == 0 {
			w.ix.payloads[r.Title] = indexer.Payload{Magnet: "magnet:?xt=urn:btih:" + r.InfoHash}
		}
		step("offer %s %v", r.Title, spans)
	}
	check := func() {
		t.Helper()
		now := w.shown(t, 1)
		for _, e := range have {
			if !slices.Contains(now, e) {
				t.Fatalf("episode %d left the library\n%s", e, strings.Join(told, "\n"))
			}
		}
		have = now
		sent := slices.Clone(w.qbt.added)
		slices.Sort(sent)
		if len(slices.Compact(sent)) != len(w.qbt.added) {
			t.Fatalf("a release was sent twice: %s\n%s", w.sent(t), strings.Join(told, "\n"))
		}
		owners := " " + w.owners(t)
		for e, id := range hand {
			if !strings.Contains(owners, fmt.Sprintf(" %02d:%d", e, id)) {
				t.Fatalf("episode %d, chosen by hand (%d), was replaced: %s\n%s", e, id, owners, strings.Join(told, "\n"))
			}
		}
	}
	onTheWay := func() []store.Grab {
		grabs, _ := w.st.Grabs(ctx, w.req.ID)
		return slices.DeleteFunc(grabs, func(g store.Grab) bool { return g.State != store.GrabDownloading })
	}
	refresh := func() {
		grabs, _ := w.st.Grabs(ctx, w.req.ID)
		for _, g := range grabs {
			if BlockedSearchable(g) {
				if _, err := w.svc.RefreshBlocked(ctx, w.req.ID, g.ID); err != nil && !strings.Contains(err.Error(), "blocked") {
					t.Fatal(err)
				}
			}
		}
	}
	for range 14 {
		switch k := rnd.IntN(10); {
		case k < 4:
			offer()
		case k == 4:
			w.now = w.now.AddDate(0, 0, 7)
			step("a week")
		case k == 5: // one blocks
			if g := onTheWay(); len(g) > 0 {
				x := g[rnd.IntN(len(g))]
				step("blocked %s", x.Title)
				w.stalls(t, x.Title)
			}
		case k == 6: // one disappears
			if g := onTheWay(); len(g) > 0 {
				x := g[rnd.IntN(len(g))]
				step("gone %s", x.Title)
				w.qbt.Entries = slices.DeleteFunc(w.qbt.Entries, func(q downloadtest.Entry) bool { return q.Hash == x.InfoHash })
				w.check(t)
				w.check(t)
			}
		case k == 7: // one by hand, of an episode nobody has
			for _, e := range w.aired(t) {
				grabs, _ := w.st.Grabs(ctx, w.req.ID)
				imports, _ := w.st.Imports(ctx, w.req.ID)
				if len(coveringGrabs(grabs, imports, targetOf(true, 1, []int{e}), "")) == 0 {
					group++
					step("by hand %d", e)
					hand[e] = w.thereAs(t, e, e, "720p", fmt.Sprint("H", group), MethodManual).ID
					break
				}
			}
		default:
			step("arrive")
			w.finish(t)
		}
		w.search(t)
		w.check(t)
		check()
	}
	// The site stands still: everything arrives, the blocked ones are searched.
	step("the site stands still")
	for range 12 {
		w.now = w.now.Add(25 * time.Hour)
		refresh()
		w.search(t)
		w.finish(t)
		check()
	}
	before := w.sent(t)
	for range 4 {
		w.now = w.now.Add(25 * time.Hour)
		refresh()
		w.search(t)
		w.finish(t)
		check()
	}
	if got := w.sent(t); got != before {
		t.Errorf("still sending: %q, was %q\n%s", got, before, strings.Join(told, "\n"))
	}
	discarded, _ := w.st.Discarded(ctx, w.req.ID)
	for _, e := range w.aired(t) {
		grabs, _ := w.st.Grabs(ctx, w.req.ID)
		imports, _ := w.st.Imports(ctx, w.req.ID)
		if slices.Contains(have, e) || slices.ContainsFunc(coveringGrabs(grabs, imports, targetOf(true, 1, []int{e}), ""), func(g store.Grab) bool {
			// Waits for a person, as always; or blocked, and searched by
			// another episode of it, the one it was sent for (a known limit).
			return g.State == store.GrabMissing || g.State == store.GrabImportFailed || g.State == store.GrabStalled && g.Episode != e
		}) {
			continue
		}
		for _, r := range w.site {
			if !discarded[r.ID()] && strings.Contains(r.Title, "S01"+span(e, e)+".") && !slices.Contains(w.qbt.added, r.InfoHash) {
				var state []string
				for _, g := range grabs {
					state = append(state, fmt.Sprintf("%s %s %q", g.Title, g.State, g.Note))
				}
				t.Errorf("episode %d is missing and %s is on the site\nitems %v\n%s\n%s", e, r.Title, w.states(t), strings.Join(state, "\n"), strings.Join(told, "\n"))
				break
			}
		}
	}
	w.noJournal(t, "at the end")
	w.noLeftovers(t, "at the end")
}
