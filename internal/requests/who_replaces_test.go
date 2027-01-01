package requests

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/store"
)

// Who takes the place of whom (message 585): a download that nobody chose
// replaces only what its saved replacement names.

// A part of a season is complete while the automatic replacement of an episode
// it does not have is on its way: it gives its episodes, and the replacement
// takes the place of the old one (review 571, 1.1).
func TestPartCompleteWhileAnUpgradeIsOnItsWay(t *testing.T) {
	t.Parallel()
	for _, ext := range []string{".mkv", ".mp4"} {
		for _, second := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, with an episode of the part in the library %v", ext, second), func(t *testing.T) {
				w := newNamedWorld(t, 6, 6)
				old := w.thereAs(t, 5, 5, "720p", "O", "torrent")
				if second {
					w.thereAs(t, 2, 2, "720p", "S", "torrent")
				}
				w.season(t, ".Parte.1", "1080p", "P", 1, 3)
				w.search(t)
				w.known(t, true)
				w.check(t)
				w.put(t, "Serie.Finta.S01E05.1080p.WEB-DL.x264.ITA-U", []namedFile{{"Serie.Finta.S01E05" + ext, []int{5}, 1}}, false)
				res, err := w.svc.UpgradeItem(ctx, w.req.ID, 1, 5)
				if err != nil || res.Status != UpgradeSent {
					t.Fatalf("%+v %v", res, err)
				}
				w.known(t, true)
				w.check(t)
				if got := w.groups(t); got != "P U" {
					t.Fatalf("sent %q", got)
				}
				arrives := func(group string) {
					g := w.grabOf(t, group)
					files := map[string]string{}
					for _, f := range w.files[g.InfoHash] {
						files[g.Title+"/"+f.name] = f.truth()
					}
					w.complete(t, g.InfoHash, files)
					for range 3 {
						w.check(t)
					}
				}
				arrives("P")
				p, o := w.grabOf(t, "P"), w.grabNow(t, old.ID)
				t.Logf("P complete: P %s %q; O %s %q; %s", p.State, p.Note, o.State, o.Note, w.owners(t))
				if !inTheLibrary(p) {
					t.Errorf("the part is %s %q, want imported", p.State, p.Note)
				}
				if o.State != store.GrabReplaced {
					t.Errorf("the old one is %s %q, want it to wait for U", o.State, o.Note)
				}
				arrives("U")
				u, o := w.grabOf(t, "U"), w.grabNow(t, old.ID)
				t.Logf("U complete: U %s %q; O %s %q; %s; items %v", u.State, u.Note, o.State, o.Note, w.owners(t), w.itemsNow(t))
				if u.State != store.GrabImported || o.State != store.GrabReplaced {
					t.Errorf("the replacement is %s %q, the old one %s", u.State, u.Note, o.State)
				}
				if dup := w.doubles(t); len(dup) > 0 {
					t.Errorf("twice in the library: %v", dup)
				}
				if why := w.upgradeAsks(t); why != "" {
					t.Errorf("an automatic replacement asks: %s", why)
				}
			})
		}
	}
}

// The other way round: the replacement is complete first (1.1 bis).
func TestAnUpgradeCompleteWhileAPartIsOnItsWay(t *testing.T) {
	t.Parallel()
	for _, part := range []bool{false, true} {
		for _, ext := range []string{".mkv", ".mp4"} {
			t.Run(fmt.Sprintf("a part on its way %v, %s", part, ext), func(t *testing.T) {
				w := newNamedWorld(t, 6, 6)
				old := w.thereAs(t, 5, 5, "720p", "O", "torrent")
				if part {
					w.season(t, ".Parte.1", "1080p", "P", 1, 3)
					w.search(t)
					w.known(t, true)
					w.check(t)
				}
				w.put(t, "Serie.Finta.S01E05.1080p.WEB-DL.x264.ITA-U", []namedFile{{"Serie.Finta.S01E05" + ext, []int{5}, 1}}, false)
				if res, err := w.svc.UpgradeItem(ctx, w.req.ID, 1, 5); err != nil || res.Status != UpgradeSent {
					t.Fatalf("%+v %v", res, err)
				}
				w.known(t, true)
				w.check(t)
				w.ends(t, "U")
				u := w.grabOf(t, "U")
				if u.State != store.GrabImported || w.grabNow(t, old.ID).State != store.GrabReplaced {
					t.Errorf("the replacement is %s %q, the old one %s", u.State, u.Note, w.grabNow(t, old.ID).State)
				}
				if dup := w.doubles(t); len(dup) > 0 {
					t.Errorf("twice in the library: %v in %s", dup, w.owners(t))
				}
			})
		}
	}
}

// A replacement is undone while a larger release of 720p, sent for the missing
// episodes, is on its way: that one gives only those (1.1, the second story).
func TestUpgradeUndoneWhileALargerOneIsOnItsWay(t *testing.T) {
	t.Parallel()
	for _, ext := range []string{".mkv", ".mp4"} {
		for _, undone := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, a replacement undone meanwhile %v", ext, undone), func(t *testing.T) {
				w := newNamedWorld(t, 6, 6)
				four := w.thereAs(t, 4, 4, "1080p", "F", "torrent")
				old := w.thereAs(t, 5, 6, "720p", "O", "torrent")
				if undone {
					w.put(t, "Serie.Finta.S01E05-E06.1080p.WEB-DL.x264.ITA-U", []namedFile{{"Uno.mkv", []int{5}, 1}, {"Due.mkv", []int{6}, 1}, {"Tre.mkv", nil, 1}}, true)
					if res, err := w.svc.UpgradeItem(ctx, w.req.ID, 1, 5); err != nil || res.Status != UpgradeSent {
						t.Fatalf("%+v %v", res, err)
					}
				}
				var files []namedFile
				for e := 1; e <= 6; e++ {
					files = append(files, namedFile{fmt.Sprintf("Serie.Finta.S01E%02d%s", e, ext), []int{e}, 1})
				}
				w.put(t, "Serie.Finta.S01.720p.WEB-DL.x264.ITA-P", files, false)
				w.search(t)
				if got := w.groups(t); !strings.HasSuffix(got, "P") {
					t.Fatalf("sent %q", got)
				}
				for range 3 {
					w.known(t, true)
					w.check(t)
				}
				p := w.grabOf(t, "P")
				fs := map[string]string{}
				for _, f := range w.files[p.InfoHash] {
					fs[p.Title+"/"+f.name] = f.truth()
				}
				w.complete(t, p.InfoHash, fs)
				for range 3 {
					w.check(t)
				}
				grabs, _ := w.st.Grabs(ctx, w.req.ID)
				for _, g := range grabs {
					t.Logf("%d %s %s %q", g.ID, g.Title, g.State, g.Note)
				}
				p = w.grabOf(t, "P")
				want := fmt.Sprintf("01:%d 02:%d 03:%d 04:%d 05:%d 06:%d", p.ID, p.ID, p.ID, four.ID, old.ID, old.ID)
				if got := w.owners(t); got != want {
					t.Errorf("library %q, want %q", got, want)
				}
				if p.State != store.GrabPartial {
					t.Errorf("the larger one is %s %q, want partial", p.State, p.Note)
				}
			})
		}
	}
}

// A pack sent for the missing episodes is blocked: it is held after three
// searches also when a replacement was undone meanwhile (1.10).
func TestABlockedPackIsHeldAlsoAfterAReplacementUndone(t *testing.T) {
	t.Parallel()
	for _, undone := range []bool{false, true} {
		t.Run(fmt.Sprintf("a replacement undone meanwhile %v", undone), func(t *testing.T) {
			w := newNamedWorld(t, 6, 6)
			old := w.thereAs(t, 5, 5, "720p", "O", "torrent")
			if undone {
				w.put(t, "Serie.Finta.S01E05.1080p.WEB-DL.x264.ITA-U", []namedFile{{"Serie.Finta.S01E01.mkv", []int{1}, 1}, {"Serie.Finta.S01E02.mkv", []int{2}, 1}}, true)
				if res, err := w.svc.UpgradeItem(ctx, w.req.ID, 1, 5); err != nil || res.Status != UpgradeSent {
					t.Fatalf("%+v %v", res, err)
				}
			}
			w.season(t, "", "1080p", "P", 1, 6)
			w.search(t)
			if got := w.groups(t); !strings.HasSuffix(got, "P") {
				t.Fatalf("sent %q", got)
			}
			for range 3 {
				w.known(t, true)
				w.check(t)
			}
			p := w.grabOf(t, "P")
			t.Logf("P %s; O %s %q", p.State, w.grabNow(t, old.ID).State, w.grabNow(t, old.ID).Note)
			for _, e := range []int{1, 2, 3, 4, 6} { // alone, once the pack is on its way
				w.season(t, fmt.Sprintf("E%02d", e), "1080p", fmt.Sprintf("S%d", e), e, e)
			}
			for i := range w.qbt.Entries {
				if w.qbt.Entries[i].Hash == p.InfoHash {
					w.qbt.Entries[i].State, w.qbt.Entries[i].Availability = download.StateStalled, 0.2
				}
			}
			for range 12 { // twelve days
				w.now = w.now.Add(25 * time.Hour)
				w.check(t)
				if g := w.grabNow(t, p.ID); BlockedSearchable(g) {
					if _, err := w.svc.RefreshBlocked(ctx, w.req.ID, g.ID); err != nil {
						t.Fatal(err)
					}
				}
				w.check(t)
				w.search(t)
			}
			p = w.grabNow(t, p.ID)
			o := w.grabNow(t, old.ID)
			t.Logf("after twelve days: P %s, searches counted %d; O %s %q; sent %q; items %v", p.State, p.NoAltSearches, o.State, o.Note, w.groups(t), w.itemsNow(t))
			if p.State != store.GrabHeld {
				t.Errorf("the blocked pack is %s after twelve days and as many searches, want held", p.State)
			}
			if got := w.groups(t); !strings.Contains(got, "S1") {
				t.Errorf("sent %q: nobody searched the missing episodes", got)
			}
		})
	}
}

// The torrent of a replaced download goes, whatever a held magnet with no
// metadata may have (1.13).
func TestTheOldTorrentGoesBesideAHeldMagnet(t *testing.T) {
	t.Parallel()
	for _, magnet := range []bool{false, true} {
		t.Run(fmt.Sprintf("a held magnet %v", magnet), func(t *testing.T) {
			w := newNamedWorld(t, 6, 6)
			old := w.thereAs(t, 2, 2, "720p", "O", "torrent")
			if magnet {
				var files []namedFile
				for e := 1; e <= 6; e++ {
					files = append(files, namedFile{fmt.Sprintf("Serie.Finta.S01E%02d.mkv", e), []int{e}, 1})
				}
				w.put(t, "Serie.Finta.S01.1080p.WEB-DL.x264.ITA-P", files, true)
				w.search(t)
				w.check(t)
				w.blocks(t, "P")
				w.days(t, 8)
				if p := w.grabOf(t, "P"); p.State != store.GrabHeld {
					t.Fatalf("setup: %s", p.State)
				}
			}
			w.season(t, "E02", "1080p", "U", 2, 2)
			if res, err := w.svc.UpgradeItem(ctx, w.req.ID, 1, 2); err != nil || res.Status != UpgradeSent {
				t.Fatalf("%+v %v", res, err)
			}
			w.known(t, false)
			w.check(t)
			w.ends(t, "U")
			if u := w.grabOf(t, "U"); u.State != store.GrabImported {
				t.Fatalf("the new one is %s %q", u.State, u.Note)
			}
			w.days(t, 14)
			if o := w.grabNow(t, old.ID); w.has(old.InfoHash) || o.RemovePending {
				t.Errorf("fourteen days after its replacement was imported the old torrent is in the client %v, to go %v: %q", w.has(old.InfoHash), o.RemovePending, o.Note)
			}
		})
	}
}

// The same beside the blocked magnet of another episode (1.13 bis).
func TestTheOldTorrentGoesBesideABlockedMagnetOfAnotherEpisode(t *testing.T) {
	t.Parallel()
	for _, magnet := range []bool{false, true} {
		t.Run(fmt.Sprintf("a blocked magnet of E05 %v", magnet), func(t *testing.T) {
			w := newNamedWorld(t, 6, 6)
			w.season(t, ".Parte.1", "720p", "O", 1, 3)
			w.search(t)
			w.known(t, true)
			w.check(t)
			w.ends(t, "O")
			old := w.grabOf(t, "O")
			if old.State != store.GrabPartial {
				t.Fatalf("setup: O is %s %q", old.State, old.Note)
			}
			if magnet {
				w.put(t, "Serie.Finta.S01E05.1080p.WEB-DL.x264.ITA-M", episodeFiles(5), true)
				w.search(t)
				w.check(t)
				w.blocks(t, "M")
				w.days(t, 2)
				if m := w.grabOf(t, "M"); m.State != store.GrabStalled {
					t.Fatalf("setup: M is %s", m.State)
				}
			}
			w.season(t, "E01-E03", "1080p", "U", 1, 3)
			e, ok, err := LibraryEpisode(ctx, w.st, old)
			if err != nil || !ok {
				t.Fatal(ok, err)
			}
			if res, err := w.svc.UpgradeItem(ctx, w.req.ID, 1, e); err != nil || res.Status != UpgradeSent {
				t.Fatalf("%+v %v", res, err)
			}
			w.known(t, false)
			w.check(t)
			w.ends(t, "U")
			if u := w.grabOf(t, "U"); !inTheLibrary(u) {
				t.Fatalf("the new one is %s %q", u.State, u.Note)
			}
			w.days(t, 10)
			if o := w.grabNow(t, old.ID); w.has(old.InfoHash) || o.RemovePending {
				t.Errorf("ten days after its replacement was imported the old torrent is in the client %v, to go %v: %q", w.has(old.InfoHash), o.RemovePending, o.Note)
			}
		})
	}
}

// A choice by hand over an episode of the library is blocked, and an alternative
// goes in its place: what that is to replace is saved with it, before its torrent
// is sent, and holds when the app stops there. The other extension: imported
// beside the old one it would be twice.
func TestTheAlternativeInheritsWhatItReplaces(t *testing.T) {
	t.Parallel()
	for _, stopped := range []bool{false, true} {
		t.Run(fmt.Sprintf("stopped while it is sent %v", stopped), func(t *testing.T) {
			w := newNamedWorld(t, 6, 6)
			old := w.thereAs(t, 5, 5, "720p", "O", "torrent")
			rel := w.put(t, "Serie.Finta.S01E05.1080p.WEB-DL.x264.ITA-H", episodeFiles(5), false)
			if err := w.st.ReplaceFound(ctx, w.req.ID, 1, 5, []store.FoundRelease{{ReleaseID: rel.ID(), Status: store.FoundAccepted, Title: rel.Title,
				InfoHash: rel.InfoHash, DownloadURL: rel.DownloadURL, Size: rel.Size, Score: 100, Quality: "WEBDL-1080p"}}); err != nil {
				t.Fatal(err)
			}
			if _, _, ok := w.chosen(t, rand.New(rand.NewPCG(1, 1)), 5); !ok {
				t.Fatal("not chosen")
			}
			h := w.grabOf(t, "H")
			w.known(t, true)
			w.check(t)
			w.put(t, "Serie.Finta.S01E05.1080p.WEB-DL.x264.ITA-A", []namedFile{{"Serie.Finta.S01E05.mp4", []int{5}, 1}}, false)
			w.blocks(t, "H")
			run, stop := context.WithCancel(ctx)
			defer stop()
			seen := false
			w.qbt.beforeAdd = func() {
				seen = true
				a := w.grabOf(t, "A")
				if rows, err := w.st.Replacements(ctx, a.ID); err != nil || len(rows[old.ID]) != 1 {
					t.Errorf("the alternative is sent with %v saved (%v), want the file of the old one", rows, err)
				}
				if rows, _ := w.st.Replacements(ctx, h.ID); len(rows) > 0 {
					t.Errorf("the blocked one still has %v", rows)
				}
				if stopped {
					stop()
				}
			}
			for range 4 {
				w.now = w.now.Add(25 * time.Hour)
				w.svc.Check(run, false)
				if g := w.grabNow(t, h.ID); !seen && BlockedSearchable(g) {
					if _, err := w.svc.RefreshBlocked(run, w.req.ID, g.ID); err != nil && !stopped {
						t.Fatal(err)
					}
				}
				if seen {
					break
				}
			}
			if !seen {
				t.Fatalf("setup: no alternative was sent\n%s", w.told(t))
			}
			w.qbt.beforeAdd = nil
			for range 2 {
				w.check(t)
			}
			w.known(t, false)
			w.check(t)
			w.ends(t, "A")
			a := w.grabOf(t, "A")
			if want := fmt.Sprintf("05:%d", a.ID); w.owners(t) != want || a.State != store.GrabImported {
				t.Errorf("library %q, want %q\n%s", w.owners(t), want, w.told(t))
			}
		})
	}
}

// What a choice was to replace is forgotten when another takes its place: a row
// left behind would be a right to replace.
func TestAChoiceReplacedForgetsWhatItWasToReplace(t *testing.T) {
	t.Parallel()
	w := newNamedWorld(t, 6, 6)
	old := w.thereAs(t, 5, 5, "720p", "O", "torrent")
	for _, name := range []string{"H1", "H2"} {
		if _, ok := w.linked(t, "Serie.Finta.S01E05.1080p.WEB-DL.x264.ITA-"+name, episodeFiles(5)); !ok {
			t.Fatal("not linked")
		}
	}
	if rows, err := w.st.Replacements(ctx, w.grabOf(t, "H1").ID); err != nil || len(rows) > 0 {
		t.Errorf("the first choice, replaced, still has %v (%v)", rows, err)
	}
	w.known(t, false)
	w.check(t)
	w.ends(t, "H2")
	if g := w.grabNow(t, old.ID); g.State != store.GrabReplaced || w.owners(t) != fmt.Sprintf("05:%d", w.grabOf(t, "H2").ID) {
		t.Errorf("the second does not take the place of the old one:\n%s", w.told(t))
	}
}

// An automatic replacement not imported, with nothing saved any more, is not
// tried again beside what is there.
func TestAReplacementWithNothingSavedIsNotRetried(t *testing.T) {
	t.Parallel()
	w := newNamedWorld(t, 6, 6)
	w.thereAs(t, 5, 5, "720p", "O", "torrent")
	title := "Serie.Finta.S01E05.1080p.WEB-DL.x264.ITA-U"
	u, err := w.st.AddGrab(ctx, store.Grab{RequestID: w.req.ID, Season: 1, Episode: 5, ReleaseID: title, InfoHash: hashOf(title), Title: title, Method: MethodUpgrade, State: store.GrabImportFailed})
	if err != nil {
		t.Fatal(err)
	}
	if n, err := w.svc.RetryImports(ctx, w.req.ID); n != 0 || !errors.Is(err, ErrReplacementChanged) {
		t.Errorf("RetryImports = %d, %v, want ErrReplacementChanged", n, err)
	}
	if g := w.grabNow(t, u.ID); g.State != store.GrabImportFailed || g.Note != replacementChangedNote {
		t.Errorf("the replacement is %s %q", g.State, g.Note)
	}
}
