package requests

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/download/downloadtest"
	"github.com/manuwazhere/eminenza/internal/store"
)

// An episode in the library waits for two downloads chosen by hand: a pack linked
// by hand and, after it, a double episode. The pack comes first and has not that
// episode, or its import fails: the old one still waits for the other, and nothing
// of it goes before (message 601, 3; the story of the seed 1381, cut short).
func TestAnOldOneThatAnotherStillReplaces(t *testing.T) {
	t.Parallel()
	for _, pack := range []struct {
		name  string
		state store.GrabState
	}{
		{"the pack lacks the episode", store.GrabPartial},
		{"the import of the pack fails", store.GrabImportFailed},
	} {
		for _, then := range []string{"arrives", "fails", "vanishes", "vanishes and is cancelled", "is cancelled"} {
			t.Run(pack.name+", the other "+then, func(t *testing.T) {
				t.Parallel()
				w := newNamedWorld(t, 3, 3)
				old := w.thereAs(t, 1, 1, "720p", "O", "torrent")
				if olds, ok := w.linked(t, "Serie.Finta.S01.1080p.WEB-DL.x264.ITA-L", namedWithExt(".mkv", 3)); !ok || len(olds) != 1 || olds[0].Grab.ID != old.ID {
					t.Fatalf("setup: the pack replaces %+v (%v)", olds, ok)
				}
				w.known(t, true) // its files are known: only the episode 3
				w.check(t)
				files := namedWithExt(".mp4", 1, 2)
				season := filepath.Join(w.im.TVDir, "Serie Finta (2025) [tmdbid-8]", "Season 01")
				if then == "fails" { // a file that nobody imported is in its way
					write(t, filepath.Join(season, "Serie Finta (2025) - S01E02.mp4"), "of someone else")
				}
				plan := w.takeHand(t, w.put(t, "Serie.Finta.S01E01E02.1080p.BluRay.x264.ITA-H", files, true), 1, 2)
				if !slices.ContainsFunc(plan.Replaces, func(r ReplacePlan) bool { return r.Grab.ID == old.ID }) {
					t.Fatalf("setup: the double replaces %+v", plan.Replaces)
				}
				if pack.state == store.GrabImportFailed { // the same for it
					write(t, filepath.Join(season, "Serie Finta (2025) - S01E03.mkv"), "of someone else")
				}
				there := fmt.Sprintf("01:%d", old.ID)

				w.known(t, true)
				w.ends(t, "L")
				if l := w.grabOf(t, "L"); l.State != pack.state {
					t.Fatalf("setup: the pack is %s %q", l.State, l.Note)
				}
				h, o := w.sentAs(t, w.site[len(w.site)-1]), w.grabNow(t, old.ID)
				if o.State != store.GrabReplaced || !o.RemovePending || !w.has(o.InfoHash) || !strings.Contains(w.owners(t), there) {
					t.Errorf("after the pack the old one is %s %q, to go %v; the library is %s", o.State, o.Note, o.RemovePending, w.owners(t))
				}

				back := then != "arrives"
				if strings.HasPrefix(then, "vanishes") {
					w.qbt.Entries = slices.DeleteFunc(w.qbt.Entries, func(x downloadtest.Entry) bool { return x.Hash == h.InfoHash })
					w.days(t, 1)
					if o := w.grabNow(t, old.ID); !strings.Contains(w.owners(t), there) || !w.has(o.InfoHash) {
						t.Errorf("the other is gone and so is the old one: %s, %s", o.State, w.owners(t))
					}
				}
				if then == "fails" {
					defer func() {
						if g := w.grabNow(t, h.ID); g.State != store.GrabImportFailed {
							t.Errorf("setup: the other is %s %q", g.State, g.Note)
						}
					}()
				}
				switch {
				case then == "arrives" || then == "fails":
					w.lands(t, h)
				case strings.HasSuffix(then, "cancelled"):
					cp, err := w.svc.PlanCancel(ctx, w.req.ID, h.ID)
					if err != nil {
						t.Fatal(err)
					}
					if _, err := w.svc.CancelReplacement(ctx, w.req.ID, h.ID, cp); err != nil {
						t.Fatal(err)
					}
				default:
					return // it still waits, as with no pack: «Annulla scelta» is the way out
				}
				for range 3 {
					w.check(t)
				}
				o = w.grabNow(t, old.ID)
				if back {
					if o.State != store.GrabImported || o.RemovePending || !w.has(o.InfoHash) || !strings.Contains(w.owners(t), there) {
						t.Errorf("at the end the old one is %s %q, to go %v; the library is %s\n%s", o.State, o.Note, o.RemovePending, w.owners(t), w.told(t))
					}
				} else if o.State != store.GrabReplaced || o.RemovePending || w.has(o.InfoHash) || strings.Contains(w.owners(t), there) {
					t.Errorf("at the end the old one is %s %q, to go %v; the library is %s\n%s", o.State, o.Note, o.RemovePending, w.owners(t), w.told(t))
				}
				if d := w.doubles(t); len(d) > 0 {
					t.Errorf("two files of the episodes %v: %s\n%s", d, w.owners(t), w.told(t))
				}
				w.noJournal(t, "at the end")
				w.noLeftovers(t, "at the end")
			})
		}
	}
}
