package requests

import (
	"fmt"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/store"
)

// muteMagnet is a magnet of the site whose metadata do not come.
func (w *namedWorld) muteMagnet(t *testing.T, tag, group string, eps ...int) {
	t.Helper()
	w.mute[w.put(t, "Serie.Finta.S01"+tag+".1080p.WEB-DL.x264.ITA-"+group, episodeFiles(eps...), true).InfoHash] = true
}

// goes checks that the torrent of a download has gone, with the reason that made
// it go in its note, whatever the magnets of the season say.
func (w *namedWorld) goes(t *testing.T, g store.Grab, note string) {
	t.Helper()
	if g.State != store.GrabReplaced || g.RemovePending || w.has(g.InfoHash) {
		t.Errorf("%s is %s, to go %v, in the client %v; want gone\n%s", g.Title, g.State, g.RemovePending, w.has(g.InfoHash), w.told(t))
	}
	if !strings.HasPrefix(g.Note, note) || !strings.Contains(g.Note, " tolto") {
		t.Errorf("note of %s = %q, want %q and that it is gone", g.Title, g.Note, note)
	}
}

// A download that nobody takes the place of (one of no use, an automatic
// replacement undone, a magnet left for its files) goes at once: a magnet of
// the season that never says its files has nothing to do with it (message 587, 2).
func TestATorrentNobodyReplacesDoesNotWaitForAMagnet(t *testing.T) {
	t.Parallel()
	for _, magnet := range []bool{false, true} {
		t.Run(fmt.Sprintf("a magnet that says nothing %v/of no use", magnet), func(t *testing.T) {
			w := newNamedWorld(t, 6, 6)
			w.season(t, ".Parte.1", "1080p", "P", 1, 3)
			if magnet {
				w.muteMagnet(t, ".Parte.2", "M", 4, 5, 6)
			}
			w.round(t, true)
			w.round(t, true)
			if got := w.groups(t); magnet && got != "P M" {
				t.Fatalf("setup: sent %q", got)
			}
			for e := 1; e <= 3; e++ {
				w.inLibraryByHand(t, e)
			}
			w.completes(t, "P")
			w.check(t)
			w.check(t)
			w.goes(t, w.grabOf(t, "P"), largerUselessNote)
		})
		t.Run(fmt.Sprintf("a magnet that says nothing %v/a replacement undone", magnet), func(t *testing.T) {
			u := newUndoWorld(t, 1, 2)
			u.put(t, fmt.Sprintf(undoTitle, "E01-E02", "U"), []namedFile{{plainTitles[0] + ".mkv", []int{1}, 1}, {plainTitles[1] + ".mkv", []int{2}, 1}}, true)
			if res := u.up(t); res.Status != UpgradeSent {
				t.Fatalf("setup: %s %q\n%s", res.Status, res.Note, u.told(t))
			}
			if magnet {
				u.muteMagnet(t, "", "M", 1, 2, 3, 4, 5, 6)
				u.search(t)
				if got := u.groups(t); got != "U M" {
					t.Fatalf("setup: sent %q\n%s", got, u.told(t))
				}
			}
			u.known(t, true)
			u.check(t)
			u.check(t)
			u.goes(t, u.of(t, "U"), upgradeUndonePrefix)
			if o := u.grabNow(t, u.old.ID); !inTheLibrary(o) || o.RemovePending {
				t.Errorf("the old one is %s, to go %v", o.State, o.RemovePending)
			}
		})
		t.Run(fmt.Sprintf("a magnet that says nothing %v/a magnet left", magnet), func(t *testing.T) {
			w := newNamedWorld(t, 6, 6)
			var files []namedFile
			for e := 1; e <= 3; e++ {
				files = append(files, namedFile{episodeTitles[e+10] + ".mkv", []int{e}, 1})
			}
			if magnet {
				w.muteMagnet(t, "E04-E06", "M", 4, 5, 6)
				w.round(t, true)
			}
			w.put(t, "Serie.Finta.S01.Parte.1.1080p.WEB-DL.x264.ITA-L", files, true)
			for e := 1; e <= 3; e++ {
				w.season(t, fmt.Sprintf("E%02d", e), "720p", "S", e, e)
			}
			w.round(t, true)
			w.check(t)
			w.check(t)
			if got := w.groups(t); magnet && !strings.Contains(got, "M") {
				t.Fatalf("setup: sent %q", got)
			}
			w.goes(t, w.grabOf(t, "L"), magnetLeftNote)
		})
	}
}

// Beside a magnet that says its files later, and has the very same place: it
// is there, and its files come from the network again.
func TestTheMagnetThatHadTheFilesOfTheOneGoneIsImported(t *testing.T) {
	t.Parallel()
	w := newNamedWorld(t, 6, 6)
	w.season(t, ".Parte.1", "1080p", "P", 1, 3)
	w.muteMagnet(t, ".Parte.2", "M", 4, 5, 6)
	w.round(t, true)
	w.round(t, true)
	for e := 1; e <= 3; e++ {
		w.inLibraryByHand(t, e)
	}
	w.completes(t, "P")
	w.check(t)
	w.check(t)
	w.goes(t, w.grabOf(t, "P"), largerUselessNote)
	clear(w.mute)
	w.arrive(t)
	w.all(t, "1-6")
	if m := w.grabOf(t, "M"); !inTheLibrary(m) {
		t.Errorf("the magnet is %s %q", m.State, m.Note)
	}
}

// A download replaced by several ones says so when its torrent goes, not that it
// was cut halfway.
func TestTheNoteOfOneReplacedByAGroup(t *testing.T) {
	t.Parallel()
	for note, want := range map[string]string{
		groupDoneNote:    "sostituito (dopo l'import del torrent nuovo): ",
		blockedRangeNote: blockedRangeNote + ": ",
	} {
		e := newAdoptEnv(t)
		old, _ := cutReplacement(t, e)
		old.Note = note
		if err := e.st.UpdateGrab(ctx, old); err != nil {
			t.Fatal(err)
		}
		if _, err := e.svc.Check(ctx, false); err != nil {
			t.Fatal(err)
		}
		gs, err := e.st.Grabs(ctx, e.movie.ID)
		if err != nil {
			t.Fatal(err)
		}
		for _, g := range gs {
			if g.ID == old.ID && (g.RemovePending || !strings.HasPrefix(g.Note, want)) {
				t.Errorf("%q becomes %q, to go %v; want %q", note, g.Note, g.RemovePending, want)
			}
		}
	}
}
