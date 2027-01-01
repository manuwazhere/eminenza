package requests

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/store"
)

// A replaced download that waits for another keeps its files in the library: the
// plan of a choice by hand, a held pack that arrives and the alternative of a
// blocked choice all count it as there (message 589, 1; findings 1.2, 1.4, 1.17).

// planHand is the plan of «Usa questa» on r for the episodes eps, over what is there.
func (w *namedWorld) planHand(t *testing.T, r indexer.Release, eps ...int) (AdoptPlan, error) {
	t.Helper()
	k := eps[0]
	if err := w.st.ReplaceFound(ctx, w.req.ID, 1, k, []store.FoundRelease{{ReleaseID: r.ID(), InfoHash: r.InfoHash, Title: r.Title, Size: r.Size, Quality: "WEBDL-1080p", Status: store.FoundAccepted}}); err != nil {
		t.Fatal(err)
	}
	return w.svc.PlanChoose(ctx, ChooseRequest{RequestID: w.req.ID, Season: 1, Episode: k, ReleaseID: r.ID(), Replace: true, Override: true, Target: &AdoptTarget{Season: 1, Episodes: eps}})
}

// takeHand is planHand confirmed.
func (w *namedWorld) takeHand(t *testing.T, r indexer.Release, eps ...int) AdoptPlan {
	t.Helper()
	plan, err := w.planHand(t, r, eps...)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.svc.Adopt(ctx, plan); err != nil {
		t.Fatal(err)
	}
	return plan
}

// sentAs is the download of r: that of a magnet has no title of its own yet.
func (w *namedWorld) sentAs(t *testing.T, r indexer.Release) store.Grab {
	t.Helper()
	grabs, _ := w.st.Grabs(ctx, w.req.ID)
	i := slices.IndexFunc(grabs, func(g store.Grab) bool { return g.InfoHash == r.InfoHash })
	if i < 0 {
		t.Fatalf("%s was not sent", r.Title)
	}
	return grabs[i]
}

// upgraded sends the automatic replacement of the episode e.
func (w *namedWorld) upgraded(t *testing.T, e int) {
	t.Helper()
	if res, err := w.svc.UpgradeItem(ctx, w.req.ID, 1, e); err != nil || res.Status != UpgradeSent {
		t.Fatalf("no replacement of episode %d: %+v %v", e, res, err)
	}
}

// replacements are the old downloads saved as to replace, for any of the request.
func (w *namedWorld) replacements(t *testing.T) (n int) {
	t.Helper()
	grabs, _ := w.st.Grabs(ctx, w.req.ID)
	for _, g := range grabs {
		saved, err := w.st.Replacements(ctx, g.ID)
		if err != nil {
			t.Fatal(err)
		}
		n += len(saved)
	}
	return n
}

// library checks who has each episode, one file each: owners[i] has the i+1.
func (w *namedWorld) library(t *testing.T, owners ...store.Grab) {
	t.Helper()
	var want []string
	for i, g := range owners {
		want = append(want, fmt.Sprintf("%02d:%d", i+1, g.ID))
	}
	if got := w.owners(t); got != strings.Join(want, " ") {
		t.Errorf("library %q, want %q\n%s", got, strings.Join(want, " "), w.told(t))
	}
}

var bothExt = []string{".mkv", ".mp4"} // the name the library has, and another

func namedWithExt(ext string, eps ...int) (out []namedFile) {
	for _, e := range eps {
		out = append(out, namedFile{fmt.Sprintf("Serie.Finta.S01E%02d%s", e, ext), []int{e}, 1})
	}
	return out
}

// One episode of a pack chosen by hand is refused with a replacement of the pack
// on its way, automatic or by hand, as with none.
func TestAnEpisodeByHandOverAPackThatWaitsIsRefused(t *testing.T) {
	t.Parallel()
	for _, auto := range []bool{true, false} {
		t.Run(fmt.Sprintf("automatic %v", auto), func(t *testing.T) {
			w := newNamedWorld(t, 3, 3)
			old := w.thereAs(t, 1, 3, "720p", "O", "torrent")
			h := w.put(t, "Serie.Finta.S01E01.2160p.WEB-DL.x264.ITA-H", namedWithExt(".mp4", 1), false)
			if _, err := w.planHand(t, h, 1); !errors.Is(err, ErrAdoptImported) {
				t.Fatalf("with nothing on its way: %v", err)
			}
			if auto {
				w.season(t, "", "1080p", "X", 1, 3)
				k, _, _ := LibraryEpisode(ctx, w.st, old)
				w.upgraded(t, k)
			} else if plan, err := w.adoptPlan(t, "Serie.Finta.S01.1080p.ITA-X", nil); err != nil {
				t.Fatal(err)
			} else if _, err := w.svc.Adopt(ctx, plan); err != nil {
				t.Fatal(err)
			}
			if o := w.grabNow(t, old.ID); o.State != store.GrabReplaced {
				t.Fatalf("setup: the old one is %s", o.State)
			}
			if _, err := w.planHand(t, h, 1); !errors.Is(err, ErrAdoptImported) {
				t.Errorf("with a replacement on its way: %v, want the refusal there is without", err)
			}
		})
	}
}

// The same episode chosen by hand while its replacement is on its way: the plan
// names the old one and the replacement, once each, and one file stays. Cancelled,
// the old one is in the library as before and the replacement does not start again.
func TestTheSameEpisodeByHandWhileItsReplacementIsOnItsWay(t *testing.T) {
	t.Parallel()
	for _, ext := range bothExt {
		for _, magnet := range []bool{false, true} {
			for _, cancel := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s, a magnet %v, cancelled %v", ext, magnet, cancel), func(t *testing.T) {
					w := newNamedWorld(t, 2, 2)
					old := w.thereAs(t, 1, 1, "720p", "O", "torrent")
					other := w.thereAs(t, 2, 2, "1080p", "Z", "torrent")
					rx := w.put(t, "Serie.Finta.S01E01.1080p.WEB-DL.x264.ITA-X", namedWithExt(ext, 1), magnet)
					w.upgraded(t, 1)
					plan := w.takeHand(t, w.put(t, "Serie.Finta.S01E01.1080p.BluRay.x264.ITA-H", namedWithExt(ext, 1), false), 1)
					x := w.sentAs(t, rx)
					var ids []int64
					for _, rp := range plan.Replaces {
						ids = append(ids, rp.Grab.ID)
						if rp.Imported != (rp.Grab.ID == old.ID) {
							t.Errorf("the plan says %s in the library: %v", rp.Grab.Title, rp.Imported)
						}
					}
					slices.Sort(ids)
					if want := []int64{old.ID, x.ID}; !slices.Equal(ids, want) {
						t.Errorf("the plan replaces %v, want %v", ids, want)
					}
					gone := []int64{old.ID, x.ID}
					if cancel {
						h := w.grabOf(t, "H")
						gone = []int64{x.ID, h.ID}
						cp, err := w.svc.PlanCancel(ctx, w.req.ID, h.ID)
						if err != nil {
							t.Fatal(err)
						}
						if _, err := w.svc.CancelReplacement(ctx, w.req.ID, h.ID, cp); err != nil {
							t.Fatal(err)
						}
						for range 3 {
							w.known(t, true)
							w.check(t)
						}
						if o := w.grabNow(t, old.ID); o.State != store.GrabImported || o.RemovePending || !w.has(o.InfoHash) {
							t.Errorf("the old one is %s, to go %v", o.State, o.RemovePending)
						}
						if n := w.replacements(t); n != 0 {
							t.Errorf("%d replacements left", n)
						}
						w.library(t, old, other)
					} else {
						w.known(t, true)
						w.ends(t, "H")
						w.library(t, w.grabOf(t, "H"), other)
					}
					for _, id := range gone {
						if g := w.grabNow(t, id); g.State != store.GrabReplaced || g.RemovePending || w.has(g.InfoHash) {
							t.Errorf("%s is %s %q, to go %v, in the client %v; want gone", g.Title, g.State, g.Note, g.RemovePending, w.has(g.InfoHash))
						}
					}
				})
			}
		}
	}
}

// heldPack is a pack of the season held (three searches with no alternative).
func (w *namedWorld) heldPack(t *testing.T, group, quality, ext string, eps ...int) store.Grab {
	t.Helper()
	r := w.put(t, "Serie.Finta.S01."+quality+".WEB-DL.x264.ITA-"+group, namedWithExt(ext, eps...), false)
	g, err := w.st.AddGrab(ctx, store.Grab{RequestID: w.req.ID, Season: 1, ReleaseID: r.ID(), InfoHash: r.InfoHash, Title: r.Title, Method: "torrent", Quality: "WEBDL-" + quality, Size: r.Size})
	if err != nil {
		t.Fatal(err)
	}
	g.State = store.GrabHeld
	if err := w.st.UpdateGrab(ctx, g); err != nil {
		t.Fatal(err)
	}
	w.partial(r.Title)
	w.qbt.Entries[len(w.qbt.Entries)-1].Hash = g.InfoHash
	return g
}

// A held pack that completes while an episode of the library waits for its
// replacement: a pack not worse takes the place of all; a worse one gives only the
// episodes that are missing, and that episode goes on waiting.
func TestAHeldPackSeesTheEpisodeThatWaitsForItsReplacement(t *testing.T) {
	t.Parallel()
	for _, ext := range bothExt {
		for _, worse := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, worse %v", ext, worse), func(t *testing.T) {
				w := newNamedWorld(t, 3, 3)
				pack, there := "1080p", "720p"
				if worse {
					pack, there = "480p", "720p"
				}
				p := w.heldPack(t, "P", pack, ext, 1, 2, 3)
				one := w.thereAs(t, 1, 1, there, "A", "torrent")
				two := w.thereAs(t, 2, 2, there, "B", "torrent")
				w.season(t, "E01", "1080p", "U", 1, 1)
				w.upgraded(t, 1)
				before := w.grabNow(t, one.ID)
				if before.State != store.GrabReplaced || !before.RemovePending {
					t.Fatalf("setup: the old one is %s", before.State)
				}
				w.ends(t, "P")
				p, u := w.grabNow(t, p.ID), w.grabOf(t, "U")
				if !worse {
					if p.State != store.GrabImported || u.State != store.GrabReplaced {
						t.Errorf("P is %s %q, U %s", p.State, p.Note, u.State)
					}
					w.library(t, p, p, p)
					return
				}
				if o := w.grabNow(t, one.ID); p.State != store.GrabPartial || o.State != before.State || o.Note != before.Note || !o.RemovePending || !u.State.Active() {
					t.Errorf("P is %s %q; the old one %s %q, to go %v; U %s: want it to go on waiting", p.State, p.Note, o.State, o.Note, o.RemovePending, u.State)
				}
				w.library(t, one, two, p)
				w.ends(t, "U")
				w.library(t, u, two, p)
			})
		}
	}
}

// The alternative sent in the place of a blocked choice by hand looks at the
// downloads the choice did not have, too: those better than it stay, those it was
// to replace go if it has all of theirs, and otherwise go back to the library.
func TestTheAlternativeOfABlockedChoiceLooksAtTheOthers(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name          string
		over          bool   // O, the E01 of the library, is what the choice replaces
		quality       string // of the alternative; X, the E05 of another download, is of 1080p
		alt           []int  // the episodes the alternative has
		xGoes, oStays bool
	}{
		{"nothing replaced", false, "1080p", []int{1, 2, 3, 4, 5}, true, false},
		{"it has all", true, "1080p", []int{1, 2, 3, 4, 5}, true, false},
		{"worse than the other", true, "720p", []int{1, 2, 3, 4, 5}, false, false},
		{"nothing of the old one", true, "1080p", []int{2, 3, 4, 5}, true, true},
	} {
		for _, ext := range bothExt {
			t.Run(c.name+ext, func(t *testing.T) {
				w := newNamedWorld(t, 5, 5)
				var o store.Grab
				if c.over {
					o = w.thereAs(t, 1, 1, "720p", "O", "torrent")
				}
				var x store.Grab
				if c.xGoes {
					x = w.thereAs(t, 5, 5, "1080p", "X", "torrent")
				}
				h := w.put(t, "Serie.Finta.S01E01-E04.1080p.WEB-DL.x264.ENG-H", episodeFiles(1, 2, 3, 4), true)
				w.takeHand(t, h, 1, 2, 3, 4)
				for i := range w.qbt.Entries { // no seeds
					if w.qbt.Entries[i].Hash == h.InfoHash {
						w.qbt.Entries[i].State, w.qbt.Entries[i].Availability = download.StateStalled, 0.2
					}
				}
				alt := w.put(t, "Serie.Finta.S01."+c.quality+".WEB-DL.x264.ITA-A", namedWithExt(ext, c.alt...), c.oStays) // known before, it would not be sent
				w.mute[alt.InfoHash] = true                                                                               // its files are read when it ends
				w.days(t, 5)
				if !w.sentGroup(t, "A") {
					t.Fatalf("setup: no alternative: sent %q\n%s", w.groups(t), w.told(t))
				}
				if !c.xGoes { // there before, a worse one would not be sent
					x = w.thereAs(t, 5, 5, "1080p", "X", "torrent")
				}
				w.ends(t, "A")
				a := w.grabOf(t, "A")
				if !inTheLibrary(a) {
					t.Errorf("the alternative is %s %q", a.State, a.Note)
				}
				owners := []store.Grab{a, a, a, a, a}
				if c.oStays {
					owners[0] = o
				}
				if !c.xGoes {
					owners[4] = x
				}
				w.library(t, owners...)
				if c.over {
					if g := w.grabNow(t, o.ID); inTheLibrary(g) != c.oStays || g.RemovePending || w.has(g.InfoHash) != c.oStays {
						t.Errorf("the old one is %s %q, to go %v, in the client %v", g.State, g.Note, g.RemovePending, w.has(g.InfoHash))
					}
				}
				if g := w.grabNow(t, x.ID); inTheLibrary(g) == c.xGoes || g.RemovePending {
					t.Errorf("the other one is %s %q, to go %v", g.State, g.Note, g.RemovePending)
				}
			})
		}
	}
}
