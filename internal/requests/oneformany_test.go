package requests

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/library"
	"github.com/manuwazhere/eminenza/internal/store"
)

// One file does not take the place of many by itself (message 546, 2).

// The third episode of a season of 24, whose title is "24": its name reads as
// the episodes 3 to 24, and all the others are there.
func TestTheEpisodeWhoseTitleIsANumberTakesNothingAway(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name string
		said bool // the .torrent says its files
	}{{"the .torrent says it", true}, {"a magnet", false}} {
		t.Run(c.name, func(t *testing.T) {
			w := newWorld(t, 24, 24)
			var want []string
			for e := 1; e <= 24; e++ {
				if e != 3 {
					w.thereAs(t, e, e, "720p", "A", "torrent")
					want = append(want, fmt.Sprintf("%dA", e))
				}
			}
			before := w.snap(t)
			title := "Serie Finta S01E03 - 24 1080p WEB-DL x264 ITA-B"
			r := rel(title, 2*gib, 10)
			data := torrentWith(title, []string{"Serie Finta S01E03 - 24.mkv"})
			r.InfoHash, _ = indexer.TorrentInfoHash(data)
			w.ix.payloads[title] = indexer.Payload{Torrent: data}
			if !c.said {
				w.ix.payloads[title] = indexer.Payload{Magnet: "magnet:?xt=urn:btih:" + r.InfoHash}
			}
			w.layout[title] = []string{"=Serie Finta S01E03 - 24.mkv"}
			w.site = append(w.site, r)
			for range 3 {
				w.search(t)
				w.finish(t)
			}
			if got := w.holds(t); got != strings.Join(want, " ") {
				t.Errorf("library %q", got)
			}
			if now := w.snap(t); !now.sameLibrary(before) {
				t.Errorf("the library changed:\n%s", now)
			}
			// A magnet goes as soon as it says its files (message 552, 3): before
			// it was downloaded, and its import failed.
			if sent := len(w.qbt.added) > 0; sent == c.said {
				t.Errorf("sent %v, want %v", sent, !c.said)
			}
			if got := w.noteOf(t, 3); !strings.Contains(got, oneForManyNote) {
				t.Errorf("note %q, want %q", got, oneForManyNote)
			}
			if c.said {
				return
			}
			grabs, _ := w.st.Grabs(ctx, w.req.ID)
			if left, _ := w.svc.leftMagnets(ctx, w.req.ID); len(w.qbt.added) != 1 || grabs[len(grabs)-1].State != store.GrabReplaced || len(left) != 1 {
				t.Errorf("sent %d times, left %v, the download = %+v", len(w.qbt.added), left, grabs[len(grabs)-1])
			}
		})
	}
}

// A finished download that nobody chose, over what is there.
func TestOneFileOverWhatIsThere(t *testing.T) {
	t.Parallel()
	singles := each(1, 6)
	for _, c := range []struct {
		name        string
		first, last int      // of the new one; 0: the pack of the season
		there       []string // the files of the old downloads, one each
		files       []string
		method      string
		taken       bool
	}{
		{"six over six", 1, 6, singles, []string{"E01-E06"}, "torrent", false},
		{"six over one of six", 1, 6, []string{"E01-E06"}, []string{"E01-E06"}, "torrent", true},
		{"three over a double and one", 1, 3, []string{"E01-E02", "E03"}, []string{"E01-E03"}, "torrent", false},
		{"a double over two", 1, 2, []string{"E01", "E02"}, []string{"E01-E02"}, "torrent", true},
		{"three doubles over six", 1, 6, singles, []string{"E01-E02", "E03-E04", "E05-E06"}, "torrent", true},
		{"a pack in one file over six", 0, 0, singles, []string{"E01-E06"}, "torrent", false},
		{"a pack in two files over six", 0, 0, singles, []string{"E01-E03", "E04-E06"}, "torrent", false},
		{"a pack of six over six", 0, 0, singles, singles, "torrent", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			l := newLargerEnv(t, 6)
			for _, s := range c.there {
				var first, last int
				if n, _ := fmt.Sscanf(s, "E%02d-E%02d", &first, &last); n < 2 {
					last = first
				}
				g := l.grabOf(t, first, last, "720p", "torrent")
				files := map[string]string{}
				for _, ext := range []string{".mkv", ".it.srt"} { // a subtitle is no other file
					files[g.Title+"/Serie.Finta.S01"+s+ext] = g.Title + ext
				}
				l.complete(t, g.InfoHash, files)
				l.check(t)
			}
			before, owners := l.snap(t), l.owners(t)
			g := l.grabOf(t, c.first, c.last, "1080p", c.method)
			l.done(t, g, c.files...)
			l.check(t)
			l.check(t)
			g = l.grabNow(t, g.ID)
			if c.taken {
				if g.State != store.GrabImported || strings.Contains(l.owners(t), ":1") {
					t.Errorf("the new one = %s %q, library %s", g.State, g.Note, l.owners(t))
				}
				return
			}
			if g.State != store.GrabImportFailed || !strings.Contains(g.Note, "un file solo (") {
				t.Errorf("the new one = %s %q, want it refused", g.State, g.Note)
			}
			if now := l.snap(t); !now.sameLibrary(before) || l.owners(t) != owners {
				t.Errorf("the library changed: %s, was %s", l.owners(t), owners)
			}
		})
	}
}

// A held pack stays held, and says why; the round after changes nothing.
func TestAHeldPackInOneFile(t *testing.T) {
	t.Parallel()
	l := newLargerEnv(t, 6)
	for e := 1; e <= 6; e++ {
		l.there(t, e, e, "720p", "torrent")
	}
	before := l.snap(t)
	g := l.grabOf(t, 0, 0, "1080p", "torrent")
	g.State = store.GrabHeld
	if err := l.st.UpdateGrab(ctx, g); err != nil {
		t.Fatal(err)
	}
	l.done(t, g, "E01-E06")
	for range 3 {
		l.check(t)
		if g := l.grabNow(t, g.ID); g.State != store.GrabHeld || !strings.Contains(g.Note, "un file solo (") {
			t.Fatalf("the pack = %s %q", g.State, g.Note)
		}
	}
	if now := l.snap(t); !now.sameLibrary(before) {
		t.Errorf("the library changed:\n%s", now)
	}
}

// The automatic replacement: of a download of six files by one of a file, and
// by a group with a file for four of them.
func TestUpgradeWithOneFileForMany(t *testing.T) {
	t.Parallel()
	six := func(t *testing.T) *showWorld {
		dests := map[string]int{}
		for e := 1; e <= 6; e++ {
			dests[fmt.Sprintf("Serie Finta (2025) - S01E%02d.mkv", e)] = e
		}
		return newShowWorld(t, "Serie.Finta.S01E01-E06.720p.WEB-DL.x264.ITA-OLD", dests)
	}
	same := func(t *testing.T, sw *showWorld, before libSnap) {
		t.Helper()
		if now := sw.snap(t); !now.sameLibrary(before) {
			t.Errorf("the library changed:\n%s", now)
		}
		if g := sw.grabNow(t, sw.old.ID); g.State != store.GrabImported {
			t.Errorf("the old one = %s", g.State)
		}
	}
	t.Run("found out at the import", func(t *testing.T) {
		sw := six(t)
		before, r := sw.snap(t), up1080("E01-E06")
		sw.results = []indexer.Release{r}
		if res := sw.upgrade(t); res.Status != UpgradeSent {
			t.Fatalf("result = %+v, want sent", res)
		}
		sw.arrives(t, r, "E01-E06")
		sw.check(t)
		if g := sw.byTitle(t, r.Title); g.State != store.GrabReplaced || !strings.HasPrefix(g.Note, upgradeUndonePrefix+"un file solo (") || sw.has(r.InfoHash) {
			t.Errorf("the new one = %s %q", g.State, g.Note)
		}
		same(t, sw, before)
	})
	t.Run("a group", func(t *testing.T) {
		sw := six(t)
		before, a, b := sw.snap(t), up1080("E01-E02"), up1080("E03-E06")
		sw.results = []indexer.Release{a, b}
		if res := sw.upgrade(t); res.Status != UpgradeSent {
			t.Fatalf("result = %+v, want sent", res)
		}
		sw.arrives(t, a, "E01", "E02")
		sw.arrives(t, b, "E03-E06")
		sw.check(t)
		for _, r := range []indexer.Release{a, b} { // given up at once, before any of them is imported
			if g := sw.byTitle(t, r.Title); g.State != store.GrabReplaced || sw.has(r.InfoHash) {
				t.Errorf("%s = %s %q, in the client %v", r.Title, g.State, g.Note, sw.has(r.InfoHash))
			}
		}
		same(t, sw, before)
	})
	t.Run("the .torrent says it: the next one is taken", func(t *testing.T) {
		sw := six(t)
		bad, good := up1080("E01-E06"), rel("Serie.Finta.S01E01-E06.1080p.WEB-DL.x264.ITA-TWO", 2*gib, 5)
		sw.ix.payloads = map[string]indexer.Payload{}
		for _, r := range []*indexer.Release{&bad, &good} {
			files := []string{"Serie.Finta.S01E01-E06.mkv"}
			if r == &good {
				files = nil
				for _, s := range each(1, 6) {
					files = append(files, worldFile(s))
				}
			}
			data := torrentWith(r.Title, files)
			r.InfoHash, _ = indexer.TorrentInfoHash(data)
			sw.ix.payloads[r.Title] = indexer.Payload{Torrent: data}
		}
		sw.results = []indexer.Release{bad, good}
		if res := sw.upgrade(t); res.Status != UpgradeSent || res.Release != good.Title {
			t.Fatalf("result = %+v, want %s sent", res, good.Title)
		}
	})
}

// A person may do it, and the plan says it.
func TestOneFileForManyByHand(t *testing.T) {
	t.Parallel()
	w := newWorld(t, 6, 6)
	for e := 1; e <= 5; e++ {
		w.thereAs(t, e, e, "720p", "A", "torrent")
	}
	r := w.offer(t, 1, 6, "1080p", "B", "E01-E06")
	w.search(t)
	if len(w.qbt.added) > 0 {
		t.Fatal("sent by itself")
	}
	plan, err := w.svc.PlanChoose(ctx, ChooseRequest{RequestID: w.req.ID, Season: 1, Episode: 6, ReleaseID: r.ID(), Replace: true})
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(plan.Warnings, "\n"); !strings.Contains(got, "un file solo (Serie.Finta.S01E01-E06.mkv) al posto di 5 della libreria") {
		t.Errorf("warnings %q", got)
	}
	if _, err := w.svc.Adopt(ctx, plan); err != nil {
		t.Fatal(err)
	}
	w.finish(t)
	if got := w.holds(t); got != "1B 2B 3B 4B 5B 6B" {
		t.Errorf("library %q", got)
	}
}

func TestOneForMany(t *testing.T) {
	t.Parallel()
	row := func(season, first int, name string) store.Import {
		return store.Import{Season: season, Episode: first, Dest: "/tv/" + name}
	}
	item := library.Item{Source: "/d/x.mkv", Season: 1, Episodes: []int{1, 2, 3}}
	for _, c := range []struct {
		name string
		gone []store.Import
		many bool
	}{
		{"none", nil, false},
		{"two", []store.Import{row(1, 1, "S - S01E01.mkv"), row(1, 2, "S - S01E02.mkv")}, true},
		{"one and its subtitle", []store.Import{row(1, 1, "S - S01E01-E03.mkv"), row(1, 1, "S - S01E01-E03.it.srt")}, false},
		{"one of the same episodes, one of others", []store.Import{row(1, 1, "S - S01E01-E03.mkv"), row(1, 4, "S - S01E04.mkv")}, false},
		{"two whose names say nothing", []store.Import{row(1, 1, "uno.mkv"), row(1, 2, "due.mkv")}, true},
		{"another season", []store.Import{row(2, 1, "S - S02E01.mkv"), row(2, 2, "S - S02E02.mkv")}, false},
	} {
		if err := oneForMany([]library.Item{item}, c.gone); errors.Is(err, errManyForOne) != c.many {
			t.Errorf("%s: %v", c.name, err)
		}
	}
}
