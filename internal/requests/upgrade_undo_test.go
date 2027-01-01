package requests

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/store"
)

// An automatic replacement never leaves a question (message 562, 2): one whose
// files do not say their episodes is not sent, and one found out later is undone
// by itself. In every case what was there is still there, the same.

// undoWorld is a season in the library at 720p, all in one download, with what
// it looks like before anything is sent.
type undoWorld struct {
	*namedWorld
	old    store.Grab
	lib    libSnap
	items  map[string]string
	status string
}

func newUndoWorld(t *testing.T, first, last int) *undoWorld {
	t.Helper()
	w := newNamedWorld(t, 6, 6)
	w.titled(6)
	titles := map[int][2]string{}
	for i, name := range plainTitles {
		titles[i+1] = [2]string{name, ""}
	}
	if err := w.st.SetTitles(ctx, w.req.ID, 1, titles); err != nil {
		t.Fatal(err)
	}
	u := &undoWorld{namedWorld: w}
	u.old = w.thereAs(t, first, last, "720p", "A", "torrent")
	state := store.StateSent
	if last-first < 5 {
		state = store.StatePartial
	}
	if err := w.st.SetItem(ctx, w.req.ID, 1, 0, state, ""); err != nil {
		t.Fatal(err)
	}
	u.lib, u.items = w.snap(t), w.itemsNow(t)
	return u
}

// itemsNow are the items of the request, with their state and note.
func (w *namedWorld) itemsNow(t *testing.T) map[string]string {
	t.Helper()
	items, err := w.st.Items(ctx, w.req.ID)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, it := range items {
		note := it.Note
		if strings.HasSuffix(note, "episodi inviati") {
			note = "" // counted again
		}
		out[fmt.Sprintf("%d/%d", it.Season, it.Episode)] = string(it.State) + " " + note
	}
	return out
}

// of is the download of a group: that of a magnet has a title of its own.
func (u *undoWorld) of(t *testing.T, group string) store.Grab {
	t.Helper()
	grabs, _ := u.st.Grabs(ctx, u.req.ID)
	for _, r := range u.site {
		for _, g := range grabs {
			if g.InfoHash == r.InfoHash && strings.HasSuffix(r.Title, "-"+group) {
				return g
			}
		}
	}
	t.Fatalf("no download of %s", group)
	return store.Grab{}
}

func (u *undoWorld) up(t *testing.T) UpgradeResult {
	t.Helper()
	e, ok, err := LibraryEpisode(ctx, u.st, u.grabNow(t, u.old.ID))
	if err != nil || !ok {
		t.Fatalf("item of the library: %v, %v", ok, err)
	}
	res, err := u.svc.UpgradeItem(ctx, u.req.ID, 1, e)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

// asBefore checks that nothing of what was there has changed and that nothing
// waits for a person, and that the releases of groups are gone.
func (u *undoWorld) asBefore(t *testing.T, groups ...string) {
	t.Helper()
	if now := u.snap(t); !now.sameLibrary(u.lib) {
		t.Errorf("the library changed:\n%s\nit was\n%s", now, u.lib)
	}
	if o := u.grabNow(t, u.old.ID); o.State != store.GrabImported || o.RemovePending || !u.has(o.InfoHash) {
		t.Errorf("the old one is %s, pending %v, in the client %v", o.State, o.RemovePending, u.has(o.InfoHash))
	}
	if now := u.itemsNow(t); fmt.Sprint(now) != fmt.Sprint(u.items) {
		t.Errorf("items %v, they were %v", now, u.items)
	}
	grabs, _ := u.st.Grabs(ctx, u.req.ID)
	for _, g := range grabs {
		if g.ID == u.old.ID {
			continue
		}
		if g.State != store.GrabReplaced || g.RemovePending || u.has(g.InfoHash) {
			t.Errorf("%s is %s %q, pending %v, in the client %v; want gone", g.Title, g.State, g.Note, g.RemovePending, u.has(g.InfoHash))
		}
	}
	for _, group := range groups {
		u.of(t, group)
	}
	rows, _ := u.st.Schedules(ctx, u.req.ID)
	for _, r := range rows {
		if r.LastResult == ResultLibraryReplacing {
			t.Errorf("the row still says %q", r.LastNote)
		}
	}
	u.noJournal(t, "after")
}

// notAgain searches again, two days after and after a restart: the releases sent
// before are not sent again by themselves.
func (u *undoWorld) notAgain(t *testing.T) {
	t.Helper()
	sent := u.groups(t)
	for range 2 {
		u.now = u.now.Add(48 * time.Hour)
		u.restarted()
		if res := u.up(t); res.Status != UpgradeNone || u.groups(t) != sent {
			t.Errorf("searched again: %s %q, sent %q, was %q", res.Status, res.Note, u.groups(t), sent)
		}
	}
	u.asBefore(t)
}

// rounds are some rounds of the scheduler and of the monitor.
func (u *undoWorld) rounds(t *testing.T) {
	t.Helper()
	for range 3 {
		u.known(t, true)
		u.svc.MatchPending(ctx)
		u.check(t)
		u.check(t)
	}
}

// justArrived completes a download that no round has seen on its way: the
// monitor finds it complete.
func (u *undoWorld) justArrived(t *testing.T, group string) {
	t.Helper()
	g := u.of(t, group)
	folder, files := u.folderOf(g), map[string]string{}
	for _, f := range u.files[g.InfoHash] {
		files[folder+"/"+f.name] = f.truth()
	}
	u.completeAt(t, g.InfoHash, folder, files)
}

const undoTitle = "Serie.Finta.S01%s.1080p.WEB-DL.x264.ITA-%s"

// badFiles are the ways the files of a pack of the season do not say which
// episodes they are.
var badFiles = []struct {
	name  string
	files func() []namedFile
	// matched: only TMDB says that they do not
	matched bool
}{
	{"names that say nothing", func() (out []namedFile) {
		for e := 1; e <= 6; e++ {
			out = append(out, namedFile{plainTitles[e-1] + ".mkv", []int{e}, 1})
		}
		return out
	}, false},
	{"one of them says nothing", func() (out []namedFile) {
		for e := 1; e <= 5; e++ {
			out = append(out, namedFile{fmt.Sprintf("Serie.Finta.S01E%02d.mkv", e), []int{e}, 1})
		}
		return append(out, namedFile{plainTitles[5] + ".mkv", []int{6}, 1})
	}, false},
	{"two for the same episode", func() (out []namedFile) {
		for e := 1; e <= 6; e++ {
			out = append(out, namedFile{fmt.Sprintf("Serie.Finta.S01E%02d.mkv", e), []int{e}, 1})
		}
		return append(out, namedFile{"Serie.Finta.S01E06.v2.mkv", []int{6}, 1})
	}, false},
	{"numbers and titles of different episodes", func() (out []namedFile) {
		for i, e := range []int{2, 3, 1, 4, 5, 6} {
			out = append(out, namedFile{fmt.Sprintf("Serie.Finta.S01E%02d.%s.mkv", i+1, strings.ReplaceAll(plainTitles[e-1], " ", ".")), []int{e}, 1})
		}
		return out
	}, false},
	{"numbers with no season that TMDB does not say", func() (out []namedFile) {
		for i, e := range []int{4, 2, 3, 1, 5, 6} {
			out = append(out, namedFile{fmt.Sprintf("%02d - %s.mkv", i+1, plainTitles[e-1]), []int{e}, 1})
		}
		return out
	}, true},
}

func TestAnUpgradeWhoseFilesDoNotSayTheEpisodes(t *testing.T) {
	t.Parallel()
	for _, tag := range []string{"", "E01-E06"} {
		for _, bad := range badFiles {
			t.Run("not sent, the next one is/"+bad.name+tag, func(t *testing.T) {
				if bad.matched {
					t.Skip("known only once it is sent")
				}
				u := newUndoWorld(t, 1, 6)
				u.put(t, fmt.Sprintf(undoTitle, tag, "U"), bad.files(), false)
				if res := u.up(t); res.Status != UpgradeNone || u.groups(t) != "" {
					t.Errorf("%s %q, sent %q; want nothing", res.Status, res.Note, u.groups(t))
				}
				u.asBefore(t)
				u.season(t, "", "1080p", "P", 1, 6)
				if res := u.up(t); res.Status != UpgradeSent || u.groups(t) != "P" {
					t.Errorf("%s %q, sent %q; want P", res.Status, res.Note, u.groups(t))
				}
			})
			for _, magnet := range []bool{true, false} {
				if !magnet && !bad.matched {
					continue
				}
				name := fmt.Sprintf("%s%s, magnet %v", bad.name, tag, magnet)
				t.Run("on its way/"+name, func(t *testing.T) {
					u := newUndoWorld(t, 1, 6)
					u.put(t, fmt.Sprintf(undoTitle, tag, "U"), bad.files(), magnet)
					if res := u.up(t); res.Status != UpgradeSent {
						t.Fatalf("%s %q, want sent", res.Status, res.Note)
					}
					u.rounds(t)
					u.asBefore(t, "U")
					u.notAgain(t)
				})
				t.Run("complete at once/"+name, func(t *testing.T) {
					u := newUndoWorld(t, 1, 6)
					u.put(t, fmt.Sprintf(undoTitle, tag, "U"), bad.files(), magnet)
					if res := u.up(t); res.Status != UpgradeSent {
						t.Fatalf("%s %q, want sent", res.Status, res.Note)
					}
					u.justArrived(t, "U")
					u.check(t)
					if g := u.of(t, "U"); g.State == store.GrabImportFailed {
						t.Errorf("it waits for a person: %q", g.Note)
					}
					u.rounds(t)
					u.asBefore(t, "U")
					u.notAgain(t)
				})
			}
		}
	}
}

// Numbers with no season that TMDB does say take the place of what is there,
// also when the download was complete before any round of the scheduler.
func TestAnUpgradeByNumbersThatTMDBSays(t *testing.T) {
	t.Parallel()
	for _, tag := range []string{"", "E01-E06"} {
		for _, magnet := range []bool{true, false} {
			for _, atOnce := range []bool{true, false} {
				t.Run(fmt.Sprintf("%q, magnet %v, complete at once %v", tag, magnet, atOnce), func(t *testing.T) {
					u := newUndoWorld(t, 1, 6)
					var files []namedFile
					for e := 1; e <= 6; e++ {
						files = append(files, namedFile{fmt.Sprintf("%02d - %s.mkv", e, plainTitles[e-1]), []int{e}, 1})
					}
					u.put(t, fmt.Sprintf(undoTitle, tag, "U"), files, magnet)
					if res := u.up(t); res.Status != UpgradeSent {
						t.Fatalf("%s %q, want sent", res.Status, res.Note)
					}
					if !atOnce {
						u.rounds(t)
					}
					u.justArrived(t, "U")
					u.check(t)
					u.rounds(t)
					if g := u.of(t, "U"); g.State != store.GrabImported {
						t.Errorf("it is %s %q, want imported", g.State, g.Note)
					}
					u.all(t, "1-6")
					u.right(t)
				})
			}
		}
	}
}

// One of a single episode whose file has the title of another one, or whose
// files have the numbers of others.
func TestAnUpgradeOfAnEpisodeWhoseFileIsOfAnother(t *testing.T) {
	t.Parallel()
	for name, names := range map[string][]string{"title": {"Serie.Finta.S01E02.Il.ritorno.mkv"}, "numbers": {"Serie.Finta.S01E05.mkv", "Serie.Finta.S01E06.mkv"}} {
		t.Run(name, func(t *testing.T) {
			for _, atOnce := range []bool{false, true} {
				u := newUndoWorld(t, 2, 2)
				var files []namedFile
				for _, n := range names {
					files = append(files, namedFile{n, []int{3}, 1})
				}
				u.put(t, fmt.Sprintf(undoTitle, "E02", "U"), files, true)
				if res := u.up(t); res.Status != UpgradeSent {
					t.Fatalf("%s %q, want sent", res.Status, res.Note)
				}
				if atOnce {
					u.justArrived(t, "U")
				}
				u.rounds(t)
				u.asBefore(t, "U")
				u.notAgain(t)
			}
		})
	}
}

// Several releases together: one whose files say nothing is left out before
// anything is sent, and as a magnet it gives up the group on its way.
func TestAGroupWithFilesThatDoNotSayTheEpisodes(t *testing.T) {
	t.Parallel()
	silent := func() []namedFile {
		return []namedFile{{plainTitles[0] + ".mkv", []int{1}, 1}, {plainTitles[1] + ".mkv", []int{2}, 1}, {plainTitles[2] + ".mkv", []int{3}, 1}}
	}
	t.Run("a .torrent", func(t *testing.T) {
		u := newUndoWorld(t, 1, 6)
		u.put(t, fmt.Sprintf(undoTitle, "E01-E03", "U"), silent(), false)
		u.season(t, "E04-E06", "1080p", "B", 4, 6)
		if res := u.up(t); res.Status == UpgradeSent || u.groups(t) != "" {
			t.Errorf("%s %q, sent %q", res.Status, res.Note, u.groups(t))
		}
		u.asBefore(t)
		u.season(t, "E01-E03", "1080p", "C", 1, 3)
		if res := u.up(t); res.Status != UpgradeSent || !slices.Equal(strings.Fields(u.groups(t)), []string{"C", "B"}) {
			t.Errorf("%s %q, sent %q; want C and B", res.Status, res.Note, u.groups(t))
		}
	})
	t.Run("a magnet", func(t *testing.T) {
		u := newUndoWorld(t, 1, 6)
		u.put(t, fmt.Sprintf(undoTitle, "E01-E03", "U"), silent(), true)
		u.season(t, "E04-E06", "1080p", "B", 4, 6)
		if res := u.up(t); res.Status != UpgradeSent || u.groups(t) != "U B" {
			t.Fatalf("%s %q, sent %q", res.Status, res.Note, u.groups(t))
		}
		u.rounds(t)
		u.asBefore(t, "U", "B")
	})
}

// Chosen by hand the same release stays, and asks; so it does when it is one
// that an automatic replacement was undone for.
func TestAChoiceByHandWhoseFilesDoNotSayTheEpisodesAsks(t *testing.T) {
	t.Parallel()
	for _, bad := range badFiles {
		t.Run(bad.name, func(t *testing.T) {
			u := newUndoWorld(t, 1, 6)
			r := u.put(t, fmt.Sprintf(undoTitle, "", "U"), bad.files(), true)
			if res := u.up(t); res.Status != UpgradeSent {
				t.Fatalf("%s %q, want sent", res.Status, res.Note)
			}
			u.rounds(t)
			u.asBefore(t, "U")
			e, _, _ := LibraryEpisode(ctx, u.st, u.old)
			plan, err := u.svc.PlanChoose(ctx, ChooseRequest{RequestID: u.req.ID, Season: 1, Episode: e, ReleaseID: r.ID(), Replace: true, Override: true, Target: &AdoptTarget{Season: 1}})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := u.svc.Adopt(ctx, plan); err != nil {
				t.Fatal(err)
			}
			u.rounds(t)
			if g := u.of(t, "U"); g.State != store.GrabDownloading {
				t.Fatalf("chosen by hand it is %s %q", g.State, g.Note)
			}
			u.justArrived(t, "U")
			u.rounds(t)
			if g := u.of(t, "U"); g.State != store.GrabImportFailed || !u.has(g.InfoHash) {
				t.Errorf("chosen by hand it is %s %q, in the client %v; want a question", g.State, g.Note, u.has(g.InfoHash))
			}
			if now := u.snap(t); !now.sameLibrary(u.lib) {
				t.Errorf("the library changed:\n%s", now)
			}
		})
	}
}

// What is not in the names stays as it was: a file that cannot be placed.
func TestAnUpgradeWhoseFileCannotBePlacedWaits(t *testing.T) {
	t.Parallel()
	u := newUndoWorld(t, 1, 6)
	u.season(t, "", "1080p", "P", 1, 6)
	if res := u.up(t); res.Status != UpgradeSent {
		t.Fatalf("%s %q, want sent", res.Status, res.Note)
	}
	u.justArrived(t, "P")
	p := u.of(t, "P")
	if err := os.Remove(filepath.Join(u.downloads(), filepath.FromSlash(u.qbt.files[p.InfoHash][0].Name))); err != nil {
		t.Fatal(err)
	}
	u.rounds(t)
	if g := u.of(t, "P"); g.State != store.GrabImportFailed || !u.has(g.InfoHash) {
		t.Errorf("it is %s %q, in the client %v; want it to wait as before", g.State, g.Note, u.has(g.InfoHash))
	}
	if o := u.grabNow(t, u.old.ID); o.State != store.GrabImported {
		t.Errorf("the old one is %s", o.State)
	}
	if now := u.snap(t); !now.sameLibrary(u.lib) {
		t.Errorf("the library changed:\n%s", now)
	}
}

// One found out when it is complete goes as any complete torrent does: it is
// left to seed to the minimum, and its files are not removed with the library's.
func TestAnUpgradeUndoneCompleteIsLeftToSeed(t *testing.T) {
	t.Parallel()
	u := newUndoWorld(t, 1, 6)
	u.put(t, fmt.Sprintf(undoTitle, "", "U"), badFiles[0].files(), true)
	if res := u.up(t); res.Status != UpgradeSent {
		t.Fatalf("%s %q, want sent", res.Status, res.Note)
	}
	u.justArrived(t, "U")
	sr := &retiringTorrents{Torrents: u.svc.Torrents}
	u.svc.Torrents = sr
	u.check(t)
	u.check(t)
	g := u.of(t, "U")
	if !slices.Equal(sr.retired, []string{g.InfoHash}) || len(u.qbt.deletes) != 0 {
		t.Errorf("retired %v, deleted %v; want it left to seed", sr.retired, u.qbt.deletes)
	}
	if g.State != store.GrabReplaced || !strings.Contains(g.Note, "seminare fino al minimo") || !strings.Contains(g.Note, "i nomi dei file non dicono le puntate") {
		t.Errorf("it is %s %q", g.State, g.Note)
	}
	if now := u.snap(t); !now.sameLibrary(u.lib) {
		t.Errorf("the library changed:\n%s", now)
	}
}

// completeAt is complete for a torrent that has its folder only now.
func (u *undoWorld) completeAt(t *testing.T, hash, folder string, files map[string]string) {
	t.Helper()
	for i := range u.qbt.Entries {
		if u.qbt.Entries[i].Hash == hash {
			u.qbt.Entries[i].SavePath, u.qbt.Entries[i].ContentPath = u.downloads(), filepath.Join(u.downloads(), folder)
		}
	}
	u.complete(t, hash, files)
}

// TMDB does not answer: a complete one whose files have numbers waits for it a
// day, then it is undone as if it had said nothing.
func TestAnUpgradeByNumbersWaitsForTMDBADay(t *testing.T) {
	t.Parallel()
	u := newUndoWorld(t, 1, 6)
	u.put(t, fmt.Sprintf(undoTitle, "", "U"), badFiles[4].files(), true)
	if res := u.up(t); res.Status != UpgradeSent {
		t.Fatalf("%s %q, want sent", res.Status, res.Note)
	}
	u.svc.TMDB.(*groupsTMDB).fakeTMDB.err = errors.New("no answer")
	u.justArrived(t, "U")
	u.rounds(t)
	if g := u.of(t, "U"); g.State != store.GrabCompleted || g.Note != upgradeMatchNote {
		t.Errorf("it is %s %q, want it to wait", g.State, g.Note)
	}
	if now := u.snap(t); !now.sameLibrary(u.lib) {
		t.Errorf("the library changed:\n%s", now)
	}
	u.now = u.now.Add(upgradeMatchWait + time.Hour)
	u.rounds(t)
	u.asBefore(t, "U")
}

// A pack for the only episode there is: undone, that episode stays, and those
// that the pack was to give besides are searched again.
func TestAnUpgradeByAPackUndoneSearchesTheOthers(t *testing.T) {
	t.Parallel()
	u := newUndoWorld(t, 2, 2)
	u.put(t, fmt.Sprintf(undoTitle, "", "U"), badFiles[0].files(), true)
	if res := u.up(t); res.Status != UpgradeSent {
		t.Fatalf("%s %q, want sent", res.Status, res.Note)
	}
	u.rounds(t)
	if now := u.snap(t); !now.sameLibrary(u.lib) {
		t.Errorf("the library changed:\n%s", now)
	}
	if o := u.grabNow(t, u.old.ID); o.State != store.GrabImported {
		t.Errorf("the old one is %s", o.State)
	}
	now := u.itemsNow(t)
	for e := 1; e <= 6; e++ {
		want := string(store.StateRequested)
		if e == 2 {
			want = string(store.StateSent)
		}
		if got := now[fmt.Sprintf("1/%d", e)]; !strings.HasPrefix(got, want+" ") {
			t.Errorf("the episode %d is %q, want %s", e, got, want)
		}
	}
}

// A movie with no video, only archives: nothing to import, and what was there
// stays.
func TestAnUpgradeOfAMovieWithNoVideo(t *testing.T) {
	t.Parallel()
	for _, atOnce := range []bool{false, true} {
		w := newUpgradeWorld(t)
		w.offer(rel(upNew1080, 4*gib, 10))
		before := w.snap(t)
		if res := w.upgrade(t); res.Status != UpgradeSent {
			t.Fatalf("%s %q, want sent", res.Status, res.Note)
		}
		grabs, _ := w.st.Grabs(ctx, w.req.ID)
		g := grabs[len(grabs)-1]
		for i := range w.qbt.Entries {
			if w.qbt.Entries[i].Hash == g.InfoHash {
				w.qbt.Entries[i].SavePath, w.qbt.Entries[i].ContentPath = w.downloads(), filepath.Join(w.downloads(), "Film")
			}
		}
		if atOnce {
			w.complete(t, g.InfoHash, map[string]string{"Film/film.rar": "RAR"})
		} else {
			w.knows(g.InfoHash, "Film/film.rar")
		}
		for range 3 {
			w.check(t)
		}
		if g = w.grabNow(t, g.ID); g.State != store.GrabReplaced || w.has(g.InfoHash) || !strings.Contains(g.Note, "nessun file video") {
			t.Errorf("at once %v: it is %s %q, in the client %v", atOnce, g.State, g.Note, w.has(g.InfoHash))
		}
		if now := w.snap(t); !now.sameLibrary(before) {
			t.Errorf("the library changed:\n%s", now)
		}
		if o := w.grabNow(t, grabs[0].ID); o.State != store.GrabImported || o.RemovePending || !w.has(o.InfoHash) {
			t.Errorf("the old one is %s", o.State)
		}
	}
}

// Of a season on the air, a pack in the place of the only episode that is out:
// undone, the season is again one with episodes still to come, and they are
// searched as they air. So it is when it is closed because it is blocked.
func TestAnUpgradeByAPackUndoneBeforeTheOthersAir(t *testing.T) {
	t.Parallel()
	for _, closed := range []bool{false, true} {
		w := newNamedWorld(t, 3, 1)
		old := w.thereAs(t, 1, 1, "720p", "A", "torrent")
		if err := w.st.SetItem(ctx, w.req.ID, 1, 0, store.StatePartial, ""); err != nil {
			t.Fatal(err)
		}
		before := w.itemsNow(t)
		r := w.put(t, fmt.Sprintf(undoTitle, "", "U"), []namedFile{{"Uno.mkv", []int{1}, 1}, {"Due.mkv", []int{2}, 1}}, true)
		if res, err := w.svc.UpgradeItem(ctx, w.req.ID, 1, 1); err != nil || res.Status != UpgradeSent {
			t.Fatalf("%+v, %v; want sent", res, err)
		}
		if closed {
			grabs, _ := w.st.Grabs(ctx, w.req.ID)
			g := grabs[len(grabs)-1]
			g.State = store.GrabStalled
			if err := w.st.UpdateGrab(ctx, g); err != nil {
				t.Fatal(err)
			}
			if done, err := w.svc.CloseUpgrade(ctx, w.req.ID, g.ID); err != nil || !done {
				t.Fatalf("CloseUpgrade: %v, %v", done, err)
			}
		}
		for range 3 {
			w.known(t, true)
			w.check(t)
		}
		if w.has(r.InfoHash) || w.grabNow(t, old.ID).State != store.GrabImported {
			t.Errorf("closed %v: the old one is %s", closed, w.grabNow(t, old.ID).State)
		}
		if now := w.itemsNow(t); fmt.Sprint(now) != fmt.Sprint(before) {
			t.Errorf("closed %v: items %v, they were %v", closed, now, before)
		}
		w.now = w.now.AddDate(0, 0, 7)
		w.season(t, "E02", "1080p", "S", 2, 2)
		w.search(t)
		if got := w.groups(t); got != "U S" {
			t.Errorf("closed %v: sent %q once the second is out, want U S", closed, got)
		}
	}
}

// otherFiles are the other reasons in the files of a release why it cannot take
// the place of the six episodes that are there (message 564, 1): their names are
// read well.
var otherFiles = []struct {
	name  string
	files func() []namedFile
	// ranged: so it is of a release of E01-E06 too
	ranged bool
	why    string
}{
	{"one is not there", func() []namedFile { return episodeFiles(1, 2, 3, 4, 5) }, true, "non ha la puntata 6"},
	{"two are not there, and some that nobody asked for are", func() []namedFile {
		return append(episodeFiles(1, 3, 4, 6), namedFile{"Extra/Serie.Finta.Dietro.le.quinte.mkv", nil, 0.01})
	}, true, "non ha le puntate 2 e 5"},
	{"one file in the place of six", func() []namedFile {
		return []namedFile{{"Serie.Finta.S01E01-E06.mkv", []int{1, 2, 3, 4, 5, 6}, 6}}
	}, true, "un file solo (Serie.Finta.S01E01-E06.mkv) al posto di 6 della libreria"},
	{"a season that is not of the request", func() []namedFile {
		return append(episodeFiles(1, 2, 3, 4, 5, 6), namedFile{"Serie.Finta.S02E01.mkv", nil, 1}, namedFile{"Serie.Finta.S02E02.mkv", nil, 1})
	}, false, "ha anche la stagione 2, che non è nella richiesta"},
}

// episodeFiles are the files of these episodes, one each.
func episodeFiles(eps ...int) (out []namedFile) {
	for _, e := range eps {
		out = append(out, namedFile{fmt.Sprintf("Serie.Finta.S01E%02d.mkv", e), []int{e}, 1})
	}
	return out
}

// says checks the reason in the note of an undone one, and that its event has it.
func (u *undoWorld) says(t *testing.T, group, why string) {
	t.Helper()
	g := u.of(t, group)
	if !strings.HasPrefix(g.Note, upgradeUndonePrefix) || !strings.Contains(g.Note, why) || strings.Contains(g.Note, "Risolvi") {
		t.Errorf("the note is %q, want it to say %q", g.Note, why)
	}
	events, _ := u.st.Events(ctx, u.req.ID)
	if !slices.ContainsFunc(events, func(e store.Event) bool { return e.Kind != EventUpgradeSent && strings.Contains(e.Message, why) }) {
		t.Errorf("no event says %q", why)
	}
}

func TestAnUpgradeWhoseFilesCannotTakeThePlace(t *testing.T) {
	t.Parallel()
	for _, bad := range otherFiles {
		for _, tag := range []string{"", "E01-E06"} {
			if tag != "" && !bad.ranged {
				continue
			}
			t.Run("not sent, the next one is/"+bad.name+tag, func(t *testing.T) {
				u := newUndoWorld(t, 1, 6)
				u.put(t, fmt.Sprintf(undoTitle, tag, "U"), bad.files(), false)
				if res := u.up(t); res.Status != UpgradeNone || res.Note != upgradeAllKnown || u.groups(t) != "" {
					t.Errorf("%s %q, sent %q; want nothing", res.Status, res.Note, u.groups(t))
				}
				u.asBefore(t)
				u.season(t, "", "1080p", "P", 1, 6)
				if res := u.up(t); res.Status != UpgradeSent || u.groups(t) != "P" {
					t.Errorf("%s %q, sent %q; want P", res.Status, res.Note, u.groups(t))
				}
			})
			for _, atOnce := range []bool{false, true} {
				t.Run(fmt.Sprintf("a magnet, complete at once %v/%s%s", atOnce, bad.name, tag), func(t *testing.T) {
					u := newUndoWorld(t, 1, 6)
					u.put(t, fmt.Sprintf(undoTitle, tag, "U"), bad.files(), true)
					if res := u.up(t); res.Status != UpgradeSent {
						t.Fatalf("%s %q, want sent", res.Status, res.Note)
					}
					if atOnce {
						u.justArrived(t, "U")
					} else {
						u.known(t, true)
					}
					u.check(t) // the first round that knows the files
					if g := u.of(t, "U"); g.State != store.GrabReplaced {
						t.Errorf("after a round it is %s %q", g.State, g.Note)
					}
					u.rounds(t)
					u.asBefore(t, "U")
					u.says(t, "U", bad.why)
					u.notAgain(t)
				})
			}
			t.Run("by hand/"+bad.name+tag, func(t *testing.T) {
				u := newUndoWorld(t, 1, 6)
				r := u.put(t, fmt.Sprintf(undoTitle, tag, "U"), bad.files(), true)
				if res := u.up(t); res.Status != UpgradeSent {
					t.Fatalf("%s %q, want sent", res.Status, res.Note)
				}
				u.rounds(t)
				u.asBefore(t, "U")
				e, _, _ := LibraryEpisode(ctx, u.st, u.old)
				plan, err := u.svc.PlanChoose(ctx, ChooseRequest{RequestID: u.req.ID, Season: 1, Episode: e, ReleaseID: r.ID(), Replace: true, Override: true, Target: &AdoptTarget{Season: 1}})
				if err != nil {
					t.Fatal(err)
				}
				if _, err := u.svc.Adopt(ctx, plan); err != nil {
					t.Fatal(err)
				}
				u.rounds(t)
				if g := u.of(t, "U"); g.State != store.GrabDownloading {
					t.Fatalf("chosen by hand it is %s %q", g.State, g.Note)
				}
				u.justArrived(t, "U")
				u.rounds(t)
				if g := u.of(t, "U"); strings.HasPrefix(g.Note, upgradeUndonePrefix) || !u.has(g.InfoHash) {
					t.Errorf("chosen by hand it is %s %q, in the client %v", g.State, g.Note, u.has(g.InfoHash))
				}
			})
		}
	}
}

// All the episodes that are needed and some files more: it takes the place.
func TestAnUpgradeWithSomeFilesMoreIsImported(t *testing.T) {
	t.Parallel()
	for _, magnet := range []bool{true, false} {
		for _, atOnce := range []bool{true, false} {
			t.Run(fmt.Sprintf("magnet %v, complete at once %v", magnet, atOnce), func(t *testing.T) {
				u := newUndoWorld(t, 2, 4)
				u.put(t, fmt.Sprintf(undoTitle, "", "U"), append(episodeFiles(1, 2, 3, 4, 5), namedFile{"Serie.Finta.Dietro.le.quinte.mkv", nil, 1},
					namedFile{"Sample/sample.mkv", nil, 0.01}), magnet)
				if res := u.up(t); res.Status != UpgradeSent {
					t.Fatalf("%s %q, want sent", res.Status, res.Note)
				}
				if !atOnce {
					u.rounds(t)
				}
				u.justArrived(t, "U")
				u.rounds(t)
				if g := u.of(t, "U"); !inTheLibrary(g) {
					t.Errorf("it is %s %q, want imported", g.State, g.Note)
				}
				if o := u.grabNow(t, u.old.ID); o.State != store.GrabReplaced {
					t.Errorf("the old one is %s", o.State)
				}
				u.right(t)
			})
		}
	}
}

// One of a group that does not have its episode, or has one file for many: it is
// left out before anything is sent, and as a magnet it gives up the group, also
// when another of the group has that episode.
func TestAGroupWithOneThatCannotTakeItsPlace(t *testing.T) {
	t.Parallel()
	for _, bad := range []struct {
		name, why string
		files     []namedFile
	}{
		{"an episode is not there", "non ha la puntata 3", episodeFiles(1, 2)},
		{"one file for three", "un file solo", []namedFile{{"Serie.Finta.S01E01-E03.mkv", []int{1, 2, 3}, 3}}},
	} {
		t.Run(bad.name+"/a .torrent", func(t *testing.T) {
			u := newUndoWorld(t, 1, 6)
			u.put(t, fmt.Sprintf(undoTitle, "E01-E03", "U"), bad.files, false)
			u.season(t, "E04-E06", "1080p", "B", 4, 6)
			if res := u.up(t); res.Status == UpgradeSent || u.groups(t) != "" {
				t.Errorf("%s %q, sent %q", res.Status, res.Note, u.groups(t))
			}
			u.asBefore(t)
			u.season(t, "E01-E03", "1080p", "C", 1, 3)
			if res := u.up(t); res.Status != UpgradeSent || !slices.Equal(strings.Fields(u.groups(t)), []string{"C", "B"}) {
				t.Errorf("%s %q, sent %q; want C and B", res.Status, res.Note, u.groups(t))
			}
		})
		for _, atOnce := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/a magnet, complete at once %v", bad.name, atOnce), func(t *testing.T) {
				u := newUndoWorld(t, 1, 6)
				u.put(t, fmt.Sprintf(undoTitle, "E01-E03", "U"), bad.files, true)
				u.put(t, fmt.Sprintf(undoTitle, "E04-E06", "B"), episodeFiles(3, 4, 5, 6), false)
				if res := u.up(t); res.Status != UpgradeSent || u.groups(t) != "U B" {
					t.Fatalf("%s %q, sent %q", res.Status, res.Note, u.groups(t))
				}
				if atOnce {
					u.justArrived(t, "U")
					u.justArrived(t, "B")
				}
				u.rounds(t)
				u.asBefore(t, "U", "B")
				u.says(t, "U", bad.why)
				u.says(t, "B", bad.why)
			})
		}
	}
	t.Run("a group with files more is imported", func(t *testing.T) {
		u := newUndoWorld(t, 1, 6)
		u.put(t, fmt.Sprintf(undoTitle, "E01-E03", "U"), append(episodeFiles(1, 2, 3), namedFile{"Serie.Finta.Dietro.le.quinte.mkv", nil, 1}), true)
		u.season(t, "E04-E06", "1080p", "B", 4, 6)
		if res := u.up(t); res.Status != UpgradeSent {
			t.Fatalf("%s %q, want sent", res.Status, res.Note)
		}
		u.rounds(t)
		u.justArrived(t, "U")
		u.justArrived(t, "B")
		u.rounds(t)
		for _, group := range []string{"U", "B"} {
			if g := u.of(t, group); g.State != store.GrabImported {
				t.Errorf("%s is %s %q", group, g.State, g.Note)
			}
		}
		u.all(t, "1-6")
		u.right(t)
	})
}

// Numbers that TMDB says are of another season: nothing of this one is there.
func TestAnUpgradeByNumbersOfAnotherSeason(t *testing.T) {
	t.Parallel()
	for _, atOnce := range []bool{false, true} {
		u := newUndoWorld(t, 1, 6)
		r := u.put(t, fmt.Sprintf(undoTitle, "", "U"), []namedFile{{"07 - Uno.mkv", nil, 1}, {"08 - Due.mkv", nil, 1}}, true)
		if res := u.up(t); res.Status != UpgradeSent {
			t.Fatalf("%s %q, want sent", res.Status, res.Note)
		}
		if err := u.st.SetAbsoluteMap(ctx, u.req.ID, r.InfoHash, store.MapAuto, []store.MapRow{
			{Path: r.Title + "/07 - Uno.mkv", Season: 2, First: 1, Last: 1}, {Path: r.Title + "/08 - Due.mkv", Season: 2, First: 2, Last: 2}}); err != nil {
			t.Fatal(err)
		}
		if atOnce {
			u.justArrived(t, "U")
		}
		u.rounds(t)
		u.asBefore(t, "U")
		u.says(t, "U", "nessun file della stagione 1")
	}
}

// The files of a magnet that cannot be judged at the first round are judged at
// the next one, before the rest is downloaded.
func TestAnUpgradeNotJudgedIsJudgedAtTheNextRound(t *testing.T) {
	t.Parallel()
	u := newUndoWorld(t, 1, 6)
	u.put(t, fmt.Sprintf(undoTitle, "", "U"), episodeFiles(1, 2, 3, 4, 5), true)
	if res := u.up(t); res.Status != UpgradeSent {
		t.Fatalf("%s %q, want sent", res.Status, res.Note)
	}
	u.known(t, true)
	all := u.svc.Torrents
	u.svc.Torrents = &filesFailOnce{Torrents: all}
	u.check(t)
	if g := u.of(t, "U"); g.State != store.GrabDownloading || len(g.Gives) > 0 {
		t.Errorf("not judged, it is %s and gives %v", g.State, g.Gives)
	}
	u.check(t)
	u.svc.Torrents = all
	u.check(t)
	u.asBefore(t, "U")
	u.says(t, "U", "non ha la puntata 6")
}

// filesFailOnce fails the first time the files of a torrent are asked for.
type filesFailOnce struct {
	Torrents
	failed bool
}

func (f *filesFailOnce) Files(ctx context.Context, hash string) ([]download.File, error) {
	if !f.failed {
		f.failed = true
		return nil, errors.New("no answer")
	}
	return f.Torrents.Files(ctx, hash)
}

// Chosen again by hand while its torrent is still there (another request has it),
// the undone one is the same download, and now it is the person's: it is not
// undone again.
func TestAnUpgradeUndoneAndChosenAgainByHandStays(t *testing.T) {
	t.Parallel()
	for _, atOnce := range []bool{false, true} {
		u := newUndoWorld(t, 1, 6)
		r := u.put(t, fmt.Sprintf(undoTitle, "", "U"), episodeFiles(1, 2, 3, 4, 5), true)
		if res := u.up(t); res.Status != UpgradeSent {
			t.Fatalf("%s %q, want sent", res.Status, res.Note)
		}
		other, _, err := u.st.AddRequest(ctx, store.Request{Kind: u.req.Kind, TMDBID: 9, Title: "Altra"}, []store.Item{{Season: 1, State: store.StateSent}})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := u.st.AddGrab(ctx, store.Grab{RequestID: other.ID, Season: 1, ReleaseID: "o", InfoHash: r.InfoHash, Title: r.Title, Method: MethodManual, State: store.GrabReplaced}); err != nil {
			t.Fatal(err)
		}
		if atOnce {
			u.justArrived(t, "U")
		}
		u.rounds(t)
		if g := u.of(t, "U"); g.State != store.GrabReplaced || g.RemovePending || !u.has(g.InfoHash) {
			t.Fatalf("it is %s %q, in the client %v", g.State, g.Note, u.has(g.InfoHash))
		}
		e, _, _ := LibraryEpisode(ctx, u.st, u.old)
		plan, err := u.svc.PlanChoose(ctx, ChooseRequest{RequestID: u.req.ID, Season: 1, Episode: e, ReleaseID: r.ID(), Replace: true, Override: true, Target: &AdoptTarget{Season: 1}})
		if err != nil {
			t.Fatal(err)
		}
		if plan.Revive == nil {
			t.Fatal("it is not brought back")
		}
		if _, err := u.svc.Adopt(ctx, plan); err != nil {
			t.Fatal(err)
		}
		u.rounds(t)
		if g := u.of(t, "U"); g.State == store.GrabReplaced {
			t.Errorf("at once %v: chosen again by hand it is %s %q", atOnce, g.State, g.Note)
		}
		if now := u.snap(t); !now.sameLibrary(u.lib) {
			t.Errorf("the library changed:\n%s", now)
		}
	}
}

// A release of the library replaced by hand and chosen again before the other
// arrives is in the library as it was, with a note that says what it has: one of
// the automatic replacement that gave a part is not taken for one left halfway
// (message 568, 1).
func TestARevivedReleaseSaysWhatItHas(t *testing.T) {
	t.Parallel()
	for _, upgrade := range []bool{true, false} {
		for _, last := range []int{5, 6} {
			t.Run(fmt.Sprintf("upgrade %v, episodes 1-%d", upgrade, last), func(t *testing.T) {
				u := newUndoWorld(t, 2, 4)
				eps, state, note := []int{1, 2, 3, 4, 5, 6}[:last], store.GrabImported, "6 file importati (6 hardlink)"
				if last == 5 {
					state, note = store.GrabPartial, "5 file importati (5 hardlink)"
				}
				title, method := fmt.Sprintf(undoTitle, "", "U"), MethodUpgrade
				if !upgrade {
					title, method = strings.Replace(title, "ITA", "ENG", 1), MethodManual // found, and not taken by itself
				}
				r := u.put(t, title, episodeFiles(eps...), false)
				again := func() {
					t.Helper()
					e, _, _ := LibraryEpisode(ctx, u.st, u.old)
					plan, err := u.svc.PlanChoose(ctx, ChooseRequest{RequestID: u.req.ID, Season: 1, Episode: e, ReleaseID: r.ID(), Replace: true, Override: true, Target: &AdoptTarget{Season: 1}})
					if err != nil {
						t.Fatal(err)
					}
					if _, err := u.svc.Adopt(ctx, plan); err != nil {
						t.Fatal(err)
					}
				}
				if res := u.up(t); (res.Status == UpgradeSent) != upgrade {
					t.Fatalf("%s %q", res.Status, res.Note)
				}
				if !upgrade {
					again()
				}
				u.justArrived(t, "U")
				u.rounds(t)
				if g := u.of(t, "U"); g.State != state || g.Method != method {
					t.Fatalf("it is %s %s %q", g.Method, g.State, g.Note)
				}
				if _, ok := u.linked(t, "Serie.Finta.S01.1080p.WEB-DL.x264.ITA-H", episodeFiles(1, 2, 3, 4, 5, 6)); !ok {
					t.Fatal("not linked")
				}
				again()
				u.check(t)
				g := u.of(t, "U")
				if g.State != state || g.Note != note+"; scelta di nuovo a mano" {
					t.Errorf("it is %s %q, want %s with %q", g.State, g.Note, state, note)
				}
				if _, ok, err := LibraryEpisode(ctx, u.st, g); !ok || err != nil || UpgradeStopped(g) {
					t.Errorf("it is not an item to look for better ones of: %v, %v, stopped %v", ok, err, UpgradeStopped(g))
				}
				u.right(t)
			})
		}
	}
}
