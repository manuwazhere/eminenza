package requests

import (
	"fmt"
	"slices"
	"testing"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/store"
)

// What a download has inside, read from its files before they are downloaded
// (message 550, 4).

// knows gives a torrent on its way the files names, as when its metadata came.
func (w *swapEnv) knows(hash string, names ...string) {
	var files []download.File
	for _, n := range names {
		files = append(files, download.File{Name: n, Size: gib, Wanted: true})
	}
	w.qbt.files[hash] = files
}

// inFolder are the names of files in the folder of a torrent.
func inFolder(folder string, names ...string) []string {
	var out []string
	for _, n := range names {
		out = append(out, folder+"/"+n)
	}
	return out
}

func TestTheEpisodesOfTheFilesAreRead(t *testing.T) {
	t.Parallel()
	five := []string{"S01E01.mkv", "S01E02.mkv", "S01E03.mkv", "S01E04.mkv", "S01E05.mkv"}
	for _, c := range []struct {
		name        string
		first, last int // of the title; 0: the pack
		files       []string
		want        []int
	}{
		{"a pack that lacks the last one", 0, 0, five, []int{1, 2, 3, 4, 5}},
		{"a pack with a double", 0, 0, []string{"S01E01-E02.mkv", "S01E03.mkv"}, []int{1, 2, 3}},
		{"with a file that has a title only", 0, 0, append(slices.Clone(five), "Serie - Il finale.mkv"), nil},
		{"names that say nothing", 0, 0, []string{"01 - Uno.mkv", "02 - Due.mkv"}, nil},
		{"a range that lacks one", 1, 3, []string{"S01E01.mkv", "S01E03.mkv"}, []int{1, 3}},
		{"an episode", 4, 4, []string{"S01E04.mkv"}, []int{4}},
		{"a magnet with no metadata", 0, 0, nil, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			l := newLargerEnv(t, 6)
			g := l.grabOf(t, c.first, c.last, "1080p", "torrent")
			l.knows(g.InfoHash, inFolder(g.Title, c.files...)...)
			l.check(t)
			if got := l.grabNow(t, g.ID); !slices.Equal(got.Gives, c.want) || got.State != store.GrabDownloading {
				t.Errorf("gives %v (%s), want %v", got.Gives, got.State, c.want)
			}
		})
	}
	t.Run("a pack of several seasons", func(t *testing.T) {
		t.Parallel()
		l := newLargerEnv(t, 6)
		title := "Serie.Finta.S01-S02.1080p.WEB-DL.x264.ITA-GRP"
		g, err := l.st.AddGrab(ctx, store.Grab{RequestID: l.req.ID, Season: 1, ReleaseID: title, InfoHash: hashOf(title), Title: title, Method: "torrent"})
		if err != nil {
			t.Fatal(err)
		}
		l.partial(title)
		l.knows(g.InfoHash, inFolder(title, five...)...)
		l.check(t)
		if got := l.grabNow(t, g.ID); !slices.Equal(got.Gives, []int{1, 2, 3, 4, 5}) {
			t.Errorf("gives %v, want those of its files", got.Gives)
		}
	})
}

// The metadata of a magnet come later, and the episodes TMDB lists change: what
// was not known is read then, what was read is not read again.
func TestTheFilesAreReadWhenTheyAreKnown(t *testing.T) {
	t.Parallel()
	l := newLargerEnv(t, 3)
	g := l.grabOf(t, 0, 0, "1080p", "magnet")
	gives := func(want string) {
		t.Helper()
		l.check(t)
		if got := fmt.Sprint(l.grabNow(t, g.ID).Gives); got != want {
			t.Errorf("gives %s, want %s", got, want)
		}
	}
	gives("[]")
	l.knows(g.InfoHash, inFolder(g.Title, "S01E01.mkv", "S01E02.mkv", "S01E03.mkv", "S01E04.mkv")...)
	gives("[]") // TMDB has no E04: whose numbers are they?
	var eps []store.Episode
	for i := 1; i <= 5; i++ {
		eps = append(eps, store.Episode{Season: 1, Episode: i, AirDate: l.now.AddDate(0, 0, i-100), Runtime: 50})
	}
	if err := l.st.ReplaceSeason(ctx, l.req.ID, 1, eps[0].AirDate, eps, l.now); err != nil {
		t.Fatal(err)
	}
	gives("[1 2 3 4]")
	l.knows(g.InfoHash, inFolder(g.Title, "S01E01.mkv")...)
	gives("[1 2 3 4]")
}

// packOf is a pack on its way whose files have the episodes eps, looked at by a
// round.
func (l *largerEnv) packOf(t *testing.T, method string, eps ...int) store.Grab {
	t.Helper()
	g := l.grabOf(t, 0, 0, "1080p", method)
	var names []string
	for _, e := range eps {
		names = append(names, fmt.Sprintf("Serie.Finta.S01E%02d.mkv", e))
	}
	l.knows(g.InfoHash, inFolder(g.Title, names...)...)
	l.check(t)
	return l.grabNow(t, g.ID)
}

// The episode a pack does not have is searched as soon as its files are known,
// chosen by hand or not, and told once: neither when it is complete, nor when
// another download has it meanwhile.
func TestWhatAPackLacksIsSearchedAtOnce(t *testing.T) {
	t.Parallel()
	for _, method := range []string{"torrent", MethodManual, MethodAdopted} {
		t.Run(method, func(t *testing.T) {
			t.Parallel()
			l := newLargerEnv(t, 4)
			g := l.packOf(t, method, 1, 2, 3)
			const split = "0:partial 1:sent 2:sent 3:sent 4:requested"
			l.wantItems(t, split)
			l.check(t)
			if err := l.st.SetItem(ctx, l.req.ID, 1, 4, store.StateNotFound, "nota"); err != nil { // a search of it
				t.Fatal(err)
			}
			l.done(t, g, each(1, 3)...)
			l.check(t)
			l.wantItems(t, "0:partial 1:sent 2:sent 3:sent 4:not_found")
			if g = l.grabNow(t, g.ID); g.State != store.GrabPartial || l.told(t) != 1 {
				t.Errorf("the pack = %s, told %d times; want partial, once", g.State, l.told(t))
			}
		})
	}
	t.Run("with another download of it meanwhile", func(t *testing.T) {
		t.Parallel()
		l := newLargerEnv(t, 4)
		g := l.packOf(t, "torrent", 1, 2, 3)
		one := l.grabOf(t, 4, 4, "1080p", "torrent")
		l.done(t, g, each(1, 3)...)
		l.check(t)
		if st := l.states(t); st[4] != store.StateSent || l.told(t) != 1 {
			t.Errorf("items %v, told %d times", st, l.told(t))
		}
		l.done(t, one, "E04")
		l.check(t)
		if got, want := l.owners(t), fmt.Sprintf("01:%d 02:%[1]d 03:%[1]d 04:%d", g.ID, one.ID); got != want {
			t.Errorf("library = %s, want %s", got, want)
		}
	})
	t.Run("the last one has its title only", func(t *testing.T) {
		t.Parallel()
		l := newLargerEnv(t, 4)
		g := l.grabOf(t, 0, 0, "1080p", "torrent")
		l.knows(g.InfoHash, inFolder(g.Title, "S01E01.mkv", "S01E02.mkv", "S01E03.mkv", "Serie Finta - Il finale.mkv")...)
		l.check(t)
		l.wantItems(t, "0:sent")
	})
	t.Run("one the library has still", func(t *testing.T) {
		t.Parallel()
		l := newLargerEnv(t, 4)
		o := l.there(t, 4, 4, "720p", "torrent")
		g := l.link(t, "Serie.Finta.S01.1080p.WEB-DL.x264.ITA-HAND")
		l.knows(g.InfoHash, inFolder(g.Title, "S01E01.mkv", "S01E02.mkv")...)
		l.check(t)
		if st := l.states(t); st[3] != store.StateRequested || st[4] != store.StateSent {
			t.Errorf("items = %v, want E03 to search and not E04", st)
		}
		l.done(t, g, "E01", "E02")
		l.check(t)
		if got, want := l.owners(t), fmt.Sprintf("01:%d 02:%[1]d 04:%d", g.ID, o.ID); got != want {
			t.Errorf("library = %s, want %s", got, want)
		}
	})
}

// A round stopped between the reading of the files and the saving leaves all as
// it was, and the next one does it.
func TestTheReadingOfTheFilesInterrupted(t *testing.T) {
	t.Parallel()
	l := newLargerEnv(t, 3)
	g := l.grabOf(t, 0, 0, "1080p", "torrent")
	l.knows(g.InfoHash, inFolder(g.Title, "S01E01.mkv", "S01E02.mkv")...)
	l.interrupted()
	if got := l.grabNow(t, g.ID); got.Gives != nil {
		t.Errorf("gives %v after the interruption", got.Gives)
	}
	l.wantItems(t, "0:sent")
	l.check(t)
	l.wantItems(t, "0:partial 1:sent 2:sent 3:requested")
}

// Under a pack that lacks an episode that one is searched alone: another pack is
// never sent beside it.
func TestTheEpisodeAPackLacksIsSentAlone(t *testing.T) {
	t.Parallel()
	w := newWorld(t, 4, 4)
	w.offer(t, 0, 0, "1080p", "P", "E01", "E02", "E03")
	w.search(t)
	grabs, err := w.st.Grabs(ctx, w.req.ID)
	if err != nil || len(grabs) != 1 {
		t.Fatalf("setup: %v, %v", grabs, err)
	}
	w.knows(grabs[0].InfoHash, inFolder(grabs[0].Title, "S01E01.mkv", "S01E02.mkv", "S01E03.mkv")...)
	w.qbt.Entries[len(w.qbt.Entries)-1].SavePath = w.downloads()
	w.check(t)
	w.offer(t, 0, 0, "1080p", "Q")
	w.search(t)
	if got := w.sent(t); got != "P" {
		t.Errorf("sent %q, want P alone", got)
	}
	w.offer(t, 4, 4, "1080p", "A")
	w.search(t)
	if got := w.sent(t); got != "P E04-A" {
		t.Errorf("sent %q, want the episode too", got)
	}
	(&largerEnv{w.swapEnv}).wantItems(t, "0:sent 1:sent 2:sent 3:sent 4:sent")
}

// A pack whose files were known goes: what it had is searched again, on every
// road, and so is what the one in its place lacks.
func TestAPackWhoseFilesWereKnownGoes(t *testing.T) {
	t.Parallel()
	const all = "1:requested 2:requested 3:requested 4:requested"
	t.Run("gone from the downloader", func(t *testing.T) {
		t.Parallel()
		l := newLargerEnv(t, 4)
		g := l.packOf(t, "torrent", 1, 2, 3)
		l.drop(g.InfoHash)
		l.check(t)
		for range NoAltSearchesLimit {
			if _, _, err := l.svc.countMissingPack(ctx, l.grabNow(t, g.ID), l.svc.log()); err != nil {
				t.Fatal(err)
			}
		}
		l.wantItems(t, "0:chosen "+all)
	})
	t.Run("held", func(t *testing.T) {
		t.Parallel()
		l := newLargerEnv(t, 4)
		g := l.packOf(t, "torrent", 1, 2, 3)
		if err := l.st.SetGrabState(ctx, g.ID, store.GrabStalled); err != nil {
			t.Fatal(err)
		}
		for range NoAltSearchesLimit {
			if _, _, err := l.svc.countNoAlternative(ctx, l.grabNow(t, g.ID), l.svc.log()); err != nil {
				t.Fatal(err)
			}
		}
		l.wantItems(t, "0:chosen "+all)
	})
	t.Run("not sent after all", func(t *testing.T) {
		t.Parallel()
		l := newLargerEnv(t, 4)
		g := l.packOf(t, "torrent", 1, 2, 3)
		if err := l.st.DeleteGrab(ctx, g.ID); err != nil {
			t.Fatal(err)
		}
		if err := l.svc.reopenItems(ctx, g, store.StateChosen, "nota"); err != nil {
			t.Fatal(err)
		}
		l.wantItems(t, "0:chosen "+all)
	})
	t.Run("its choice cancelled", func(t *testing.T) {
		t.Parallel()
		l := newLargerEnv(t, 4)
		o := l.there(t, 1, 1, "720p", "torrent")
		g := l.link(t, "Serie.Finta.S01.1080p.WEB-DL.x264.ITA-HAND")
		l.knows(g.InfoHash, inFolder(g.Title, "S01E01.mkv", "S01E02.mkv", "S01E03.mkv")...)
		l.check(t)
		l.wantItems(t, "0:partial 1:sent 2:sent 3:sent 4:requested")
		plan, err := l.svc.PlanCancel(ctx, l.req.ID, g.ID)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := l.svc.CancelReplacement(ctx, l.req.ID, plan.Grab.ID, plan); err != nil {
			t.Fatal(err)
		}
		if got := l.grabNow(t, o.ID); got.State != store.GrabImported {
			t.Errorf("the old one = %s", got.State)
		}
		l.wantItems(t, "0:partial 1:sent 2:requested 3:requested 4:requested")
	})
	t.Run("another in its place", func(t *testing.T) {
		t.Parallel()
		l := newLargerEnv(t, 4)
		g := l.packOf(t, "torrent", 1, 2, 3)
		if err := l.st.SetGrabState(ctx, g.ID, store.GrabReplaced); err != nil {
			t.Fatal(err)
		}
		title := "Serie.Finta.S01.720p.WEB-DL.x264.ITA-NEW"
		n, err := l.st.AddGrab(ctx, store.Grab{RequestID: l.req.ID, Season: 1, ReleaseID: title, InfoHash: hashOf(title), Title: title, Method: "torrent"})
		if err != nil {
			t.Fatal(err)
		}
		l.partial(title)
		if err := l.st.Tx(ctx, func(tx *store.Store) error { return packHoldsIn(ctx, tx, n) }); err != nil {
			t.Fatal(err)
		}
		l.wantItems(t, "0:sent 1:sent 2:sent 3:sent")
		l.knows(n.InfoHash, inFolder(title, "S01E02.mkv", "S01E03.mkv", "S01E04.mkv")...)
		l.check(t)
		l.wantItems(t, "0:partial 1:requested 2:sent 3:sent 4:sent")
	})
}
