package scheduler

import (
	"fmt"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/store"
)

// Finding 2.6 of review 571: two packs of a season on their way at once, and both
// block. The same search of the season counts for each of them.
func TestTwoBlockedPacksOfASeasonAreCountedByTheSameSearch(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name   string
		byHand bool // the first was chosen by hand over what is in the library
	}{{"both sent by the searches", false}, {"the first chosen by hand over an episode of the library", true}} {
		t.Run(c.name, func(t *testing.T) {
			w := newWorldSim(t, 6, 6, true)
			if c.byHand {
				w.offer("Serie.Finta.S01E01.1080p.WEB-DL.x264.ITA-S", namedSim(1, 1))
				w.pass(3)
				w.arrive()
				// Over the size limit: it is never taken by itself.
				files := namedSim(1, 3)
				for i := range files {
					files[i].gib = 20
				}
				a := w.offer("Serie.Finta.S01.1080p.WEB-DL.x264.ITA-A", files)
				a.dead = true
				w.hours(7)
				plan, err := w.svc.PlanChoose(ctx, requests.ChooseRequest{RequestID: w.req.ID, Season: 1, ReleaseID: a.hash, Replace: true})
				if err != nil {
					t.Fatal(err)
				}
				if _, err := w.svc.Adopt(ctx, plan); err != nil {
					t.Fatal(err)
				}
			} else {
				w.offer("Serie.Finta.S01.Parte.1.1080p.WEB-DL.x264.ITA-A", namedSim(1, 3)).dead = true
			}
			w.offer("Serie.Finta.S01.Parte.2.1080p.WEB-DL.x264.ITA-B", namedSim(4, 6)).dead = true
			w.hours(7)
			a, b := w.grab("A"), w.grab("B")
			if len(a.Gives) != 3 || len(b.Gives) != 3 {
				t.Fatalf("setup: %s%s", w.groups(), w.dump())
			}
			// The episodes of the second are on the site, each on its own.
			for e := 4; e <= 6; e++ {
				w.offer(fmt.Sprintf("Serie.Finta.S01E%02d.1080p.WEB-DL.x264.ITA-S", e), namedSim(e, e))
			}
			done := func() bool {
				st := w.states()
				return w.grab("B").State != store.GrabStalled && st[4] == store.StateSent
			}
			days, before := 0, len(w.searches)
			packs := 0 // the searches of the season, not of an episode
			for ; days < 40 && !done(); days++ {
				w.hours(24)
				n := 0
				for _, q := range w.searches[before:] {
					if strings.HasSuffix(q, "E00") {
						n++
					}
				}
				before, packs = len(w.searches), packs+n
				if n > 1 {
					t.Errorf("day %d: %d searches of the season, one is enough for both", days, n)
				}
			}
			// Three searches, one a day, hold a blocked pack (D42); a day more for the first.
			if days > 5 {
				t.Errorf("after %d days: A is %s, B is %s (%s), sent %q%s", days, w.grab("A").State, w.grab("B").State, w.grab("B").Note, w.groups(), w.dump())
			}
			if packs < 3 {
				t.Errorf("held after %d searches of the season", packs)
			}
			if c.byHand && (w.grab("A").State != store.GrabStalled || w.grab("A").NoAltSearches != 0) {
				t.Errorf("the choice by hand, waited for by the library, is %s with %d searches", w.grab("A").State, w.grab("A").NoAltSearches)
			}
		})
	}
}

// Two blocked releases that begin with the same episode, of which one has an
// episode more: that one is searched, and is due by its own search.
func TestTwoBlockedRangesWithTheSameFirstEpisodeAreBothSearched(t *testing.T) {
	t.Parallel()
	e := blockedEnv(t)
	r, _, err := e.st.AddRequest(ctx, store.Request{Kind: "tv", TMDBID: 9, Title: "Serie"}, []store.Item{{Season: 1, Episode: 1}, {Season: 1, Episode: 2}, {Season: 1, Episode: 3}})
	if err != nil {
		t.Fatal(err)
	}
	for i, title := range []string{"Serie.S01E01-E02.1080p.ITA-M", "Serie.S01E01-E03.1080p.ITA-L"} {
		g, err := e.st.AddGrab(ctx, store.Grab{RequestID: r.ID, Season: 1, Episode: 1, ReleaseID: title, InfoHash: strings.Repeat(fmt.Sprint(i+1), 40), Title: title, Method: "magnet"})
		if err != nil {
			t.Fatal(err)
		}
		g.State = store.GrabStalled
		if err := e.st.UpdateGrab(ctx, g); err != nil {
			t.Fatal(err)
		}
	}
	if err := e.st.ReplaceFound(ctx, r.ID, 1, 1, []store.FoundRelease{{ReleaseID: "x", Status: store.FoundAccepted, Title: "Serie"}}); err != nil {
		t.Fatal(err)
	}
	rows, err := e.sc.blocked(ctx, e.clock, map[int64]store.Request{r.ID: r})
	if err != nil || len(rows) != 2 {
		t.Fatalf("%d blocked downloads to search, want both: %+v %v", len(rows), rows, err)
	}
	if rows[0].Due || !rows[1].Due {
		t.Errorf("only the first episode was searched: due %v and %v, want only the second", rows[0].Due, rows[1].Due)
	}
}
