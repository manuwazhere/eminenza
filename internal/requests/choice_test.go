package requests

import (
	"bufio"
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
	"github.com/manuwazhere/eminenza/internal/download/downloadtest"
	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/tmdb"
)

// The order of choice (message 540, 4), on a small world: a show with its
// library, a site with releases and their files, and the rounds of the
// scheduler and of the monitor.

type world struct {
	*largerEnv
	site   []indexer.Release
	layout map[string][]string // the spans of the files, by title
}

// newWorld is a show whose season 1 has n episodes, one a week; the clock is a
// day after the episode aired came out.
func newWorld(t *testing.T, n, aired int) *world {
	t.Helper()
	w := &world{largerEnv: newLargerEnv(t, n), layout: map[string][]string{}}
	first := w.now.AddDate(0, 0, -7*(aired-1)-1)
	sd := tmdb.Season{Number: 1}
	var eps []store.Episode
	for i := 1; i <= n; i++ {
		air := first.AddDate(0, 0, 7*(i-1))
		sd.Episodes = append(sd.Episodes, tmdb.Episode{Number: i, AirDate: air, Runtime: 50})
		eps = append(eps, store.Episode{Season: 1, Episode: i, AirDate: air, Runtime: 50})
	}
	if err := w.st.ReplaceSeason(ctx, w.req.ID, 1, first, eps, w.now); err != nil {
		t.Fatal(err)
	}
	if err := w.st.SetFollowing(ctx, w.req.ID, true, 1); err != nil {
		t.Fatal(err)
	}
	w.svc.TMDB = &fakeTMDB{show: tmdb.Show{Details: tmdb.Details{ID: 8, Title: "Serie Finta", OriginalTitle: "Serie Finta", OriginalLanguage: "it", Year: 2025},
		EpisodeRuntime: 50, Seasons: []tmdb.SeasonSummary{{Number: 1, EpisodeCount: n}}}, seasons: map[int]tmdb.Season{1: sd}}
	w.svc.AddedWait = []time.Duration{time.Millisecond}
	w.ix.payloads = map[string]indexer.Payload{}
	w.ix.search = func(q indexer.Query) []indexer.Release {
		var out []indexer.Release
		for _, r := range w.site {
			if q.Episode > 0 || isSeasonPack(r.Title) { // the search of an episode finds the packs too
				out = append(out, r)
			}
		}
		return out
	}
	return w
}

// torrentWith is a .torrent of the folder name with the files.
func torrentWith(name string, files []string) []byte {
	var b strings.Builder
	b.WriteString("d8:announce3:foo4:infod5:filesl")
	for _, f := range files {
		fmt.Fprintf(&b, "d6:lengthi1073741824e4:pathl%d:%see", len(f), f)
	}
	fmt.Fprintf(&b, "e4:name%d:%see", len(name), name)
	return []byte(b.String())
}

// worldFile is the name of the file of a span, or, after "=", the name itself.
func worldFile(span string) string {
	if name, ok := strings.CutPrefix(span, "="); ok {
		return name
	}
	return "Serie.Finta.S01" + span + ".mkv"
}

// offer puts a release on the site: the episodes first to last (0: the pack),
// 1 GiB each, with a file for each of spans (one for each episode when none).
func (w *world) offer(t *testing.T, first, last int, quality, group string, spans ...string) indexer.Release {
	t.Helper()
	tag, n := "S01", len(w.aired(t))
	if first > 0 {
		tag, n = tag+span(first, last), last-first+1
	} else if len(spans) == 0 {
		spans = each(1, n)
	}
	if len(spans) == 0 {
		spans = each(first, last)
	}
	title := "Serie.Finta." + tag + "." + quality + ".WEB-DL.x264.ITA-" + group
	var files []string
	for _, s := range spans {
		files = append(files, worldFile(s))
	}
	r := rel(title, int64(n)<<30, 10)
	data := torrentWith(title, files)
	h, err := indexer.TorrentInfoHash(data)
	if err != nil {
		t.Fatal(err)
	}
	r.InfoHash, w.ix.payloads[title], w.layout[title] = h, indexer.Payload{Torrent: data}, spans
	w.site = append(w.site, r)
	return r
}

func (w *world) aired(t *testing.T) []int {
	t.Helper()
	eps, err := w.st.Episodes(ctx, w.req.ID)
	if err != nil {
		t.Fatal(err)
	}
	var out []int
	for _, e := range eps {
		if EpisodeAired(e, w.now) {
			out = append(out, e.Episode)
		}
	}
	return out
}

// search is a round of the scheduler: the pack of a season over with
// something missing, then the missing episodes (scheduler.wants), and the last
// choice after them.
func (w *world) search(t *testing.T) {
	t.Helper()
	todo := func() (missing []int, over bool) {
		st := w.states(t)
		if st[0] == store.StateSent {
			return nil, false
		}
		aired := w.aired(t)
		eps, _ := w.st.Episodes(ctx, w.req.ID)
		for _, e := range aired {
			if st[e] != store.StateSent {
				missing = append(missing, e)
			}
		}
		return missing, len(aired) == len(eps)
	}
	do := func(episode int) {
		if err, _ := w.serve(func(ctx context.Context) error {
			_, err := w.svc.ProcessItem(ctx, w.req.ID, 1, episode, false)
			return err
		}); err != nil && !errors.Is(err, ErrAlreadySent) && !errors.Is(err, ErrNotPackable) {
			t.Fatalf("search of %d: %v", episode, err)
		}
	}
	missing, over := todo()
	grabs, _ := w.st.Grabs(ctx, w.req.ID)
	held := slices.ContainsFunc(grabs, EpisodesUnder) // as the scheduler does
	if over && len(missing) > 0 && !held {
		do(0)
	}
	for _, e := range missing {
		if left, _ := todo(); slices.Contains(left, e) {
			do(e)
		}
	}
	if left, over := todo(); over && len(left) > 0 && !held {
		if err, _ := w.serve(func(ctx context.Context) error {
			_, err := w.svc.SendOverLimitPack(ctx, w.req.ID, 1)
			return err
		}); err != nil && !errors.Is(err, ErrNoSuchItem) && !errors.Is(err, ErrNotPackable) {
			t.Fatal(err)
		}
	}
}

// sent are the releases sent, each with its episodes and its group: "E01-A".
func (w *world) sent(t *testing.T) string {
	t.Helper()
	byHash := map[string]string{}
	for _, r := range w.site {
		name := strings.TrimPrefix(r.Title, "Serie.Finta.S01")
		byHash[r.InfoHash] = strings.TrimPrefix(name[:strings.Index(name, ".")]+name[strings.LastIndex(name, "-"):], "-")
	}
	var out []string
	for _, h := range w.qbt.added {
		out = append(out, byHash[h])
	}
	return strings.Join(out, " ")
}

// finish completes every torrent on its way, and lets the monitor see it.
func (w *world) finish(t *testing.T) {
	t.Helper()
	grabs, err := w.st.Grabs(ctx, w.req.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, g := range grabs { // a magnet says its files first
		if g.Method == "magnet" && g.State == store.GrabDownloading {
			var names []string
			for _, s := range w.layout[g.Title] {
				names = append(names, g.Title+"/"+worldFile(s))
			}
			w.knows(g.InfoHash, names...)
		}
	}
	w.check(t)
	if grabs, err = w.st.Grabs(ctx, w.req.ID); err != nil {
		t.Fatal(err)
	}
	for _, g := range grabs {
		if g.State != store.GrabDownloading {
			continue
		}
		files := map[string]string{}
		for _, s := range w.layout[g.Title] {
			files[g.Title+"/"+worldFile(s)] = g.Title + " " + s
		}
		for i := range w.qbt.Entries {
			if w.qbt.Entries[i].Hash == g.InfoHash {
				w.qbt.Entries[i].SavePath = w.downloads()
				w.qbt.Entries[i].ContentPath = filepath.Join(w.downloads(), g.Title)
			}
		}
		w.complete(t, g.InfoHash, files)
	}
	w.check(t)
	w.check(t)
}

// holds says which group holds each episode of the library: "1A 2A 3B".
func (w *world) holds(t *testing.T) string {
	t.Helper()
	grabs, _ := w.st.Grabs(ctx, w.req.ID)
	names := map[int64]string{}
	for _, g := range grabs {
		names[g.ID] = g.Title[strings.LastIndex(g.Title, "-")+1:]
	}
	var out []string
	for _, f := range strings.Fields(w.owners(t)) {
		var e int
		var id int64
		fmt.Sscanf(f, "%d:%d", &e, &id)
		out = append(out, fmt.Sprint(e)+names[id])
	}
	return strings.Join(out, " ")
}

// steady checks that more rounds send nothing and change nothing.
func (w *world) steady(t *testing.T) {
	t.Helper()
	sent, holds := w.sent(t), w.holds(t)
	for range 3 {
		w.now = w.now.Add(6 * time.Hour)
		w.search(t)
		w.finish(t)
	}
	if got := w.sent(t); got != sent {
		t.Errorf("more rounds sent something: %q, was %q", got, sent)
	}
	if got := w.holds(t); got != holds {
		t.Errorf("more rounds changed the library: %q, was %q", got, holds)
	}
}

// What is sent for a season with something missing, group by group.
func TestTheOrderOfChoice(t *testing.T) {
	t.Parallel()
	type r struct {
		first, last    int
		quality, group string
	}
	for _, c := range []struct {
		name        string
		aired       int // of 6
		there       []r // in the library already
		site        []r
		sent, holds string
	}{
		{"over: the pack before the missing episode alone", 6, []r{{1, 1, "1080p", "A"}, {2, 2, "1080p", "A"}, {4, 4, "1080p", "A"}, {5, 5, "1080p", "A"}, {6, 6, "1080p", "A"}},
			[]r{{3, 3, "2160p", "S"}, {0, 0, "1080p", "P"}}, "P", "1P 2P 3P 4P 5P 6P"},
		{"over: the pack of 1080p over better episodes", 6, []r{{1, 1, "2160p", "A"}},
			[]r{{0, 0, "1080p", "P"}, {2, 2, "2160p", "S"}}, "P", "1P 2P 3P 4P 5P 6P"},
		{"over, no pack: the one that gives more", 6, []r{{1, 1, "1080p", "A"}},
			[]r{{2, 2, "2160p", "S"}, {1, 3, "1080p", "B"}, {2, 6, "1080p", "C"}, {4, 6, "1080p", "D"}}, "E02-E06-C", "1A 2C 3C 4C 5C 6C"},
		{"over, below 1080p and worse than the one alone: after it", 6, []r{{1, 1, "480p", "A"}, {4, 4, "720p", "A"}, {5, 5, "720p", "A"}, {6, 6, "720p", "A"}},
			[]r{{2, 3, "720p", "B"}, {2, 2, "1080p", "S"}, {3, 3, "1080p", "S"}}, "E02-S E03-S", "1A 2S 3S 4A 5A 6A"},
		{"over, one missing: alone before a double with one that is there", 6, []r{{1, 1, "1080p", "A"}, {3, 6, "1080p", "A"}},
			[]r{{1, 2, "2160p", "B"}, {2, 2, "720p", "S"}}, "E02-S", "1A 2S 3A 4A 5A 6A"},
		{"over, one missing, only in a double", 6, []r{{1, 1, "1080p", "A"}, {3, 6, "1080p", "A"}},
			[]r{{1, 2, "1080p", "B"}}, "E01-E02-B", "1B 2B 3A 4A 5A 6A"},
		{"not over: alone before what touches the others", 3, []r{{1, 1, "1080p", "A"}, {2, 2, "1080p", "A"}},
			[]r{{1, 3, "2160p", "B"}, {3, 3, "720p", "S"}}, "E03-S", "1A 2A 3S"},
		{"not over, only in a larger one", 3, []r{{1, 1, "1080p", "A"}, {2, 2, "1080p", "A"}},
			[]r{{1, 3, "1080p", "B"}}, "E01-E03-B", "1B 2B 3B"},
		{"not over: the pack when it is not alone", 3, []r{{1, 1, "1080p", "A"}, {2, 2, "1080p", "A"}},
			[]r{{0, 0, "1080p", "P"}}, "P", "1P 2P 3P"},
		{"not over: the episode alone before the pack", 3, []r{{1, 1, "1080p", "A"}, {2, 2, "1080p", "A"}},
			[]r{{0, 0, "2160p", "P"}, {3, 3, "720p", "S"}}, "E03-S", "1A 2A 3S"},
		{"not over, nothing there: the episode alone before the pack", 1, nil,
			[]r{{0, 0, "2160p", "P"}, {1, 1, "720p", "S"}}, "E01-S", "1S"},
		{"nothing missing: nothing starts", 6, []r{{1, 6, "720p", "A"}},
			[]r{{0, 0, "2160p", "P"}, {1, 1, "2160p", "S"}}, "", "1A 2A 3A 4A 5A 6A"},
		{"nothing there: the pack first, as before", 6, nil,
			[]r{{1, 1, "2160p", "S"}, {0, 0, "1080p", "P"}}, "P", "1P 2P 3P 4P 5P 6P"},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := newWorld(t, 6, c.aired)
			for _, x := range c.there {
				w.thereAs(t, x.first, x.last, x.quality, x.group, "torrent")
			}
			for _, x := range c.site {
				w.offer(t, x.first, x.last, x.quality, x.group)
			}
			before := w.shown(t, 1)
			w.search(t)
			w.finish(t)
			w.search(t)
			w.finish(t)
			if got := w.sent(t); got != c.sent {
				t.Errorf("sent %q, want %q", got, c.sent)
			}
			if got := w.holds(t); got != c.holds {
				t.Errorf("library %q, want %q", got, c.holds)
			}
			w.noneLost(t, "after", 1, before)
			w.steady(t)
		})
	}
}

// thereAs is there with a group of its own.
func (w *world) thereAs(t *testing.T, first, last int, quality, group, method string) store.Grab {
	t.Helper()
	g := w.grabOf(t, first, last, quality, method)
	title := strings.TrimSuffix(g.Title, g.Title[strings.LastIndex(g.Title, "-"):]) + "-" + group
	if err := w.st.DeleteGrab(ctx, g.ID); err != nil {
		t.Fatal(err)
	}
	w.qbt.Entries = w.qbt.Entries[:len(w.qbt.Entries)-1]
	g.ReleaseID, g.Title, g.InfoHash = title, title, hashOf(title)
	g, err := w.st.AddGrab(ctx, g)
	if err != nil {
		t.Fatal(err)
	}
	w.partial(title)
	w.done(t, g, each(first, last)...)
	w.check(t)
	if got := w.grabNow(t, g.ID); got.State != store.GrabImported {
		t.Fatalf("setup: %s = %s %q", title, got.State, got.Note)
	}
	return g
}

// Six weeks of a season under way, each with the episode alone and a larger
// release of all those so far: only the ones alone are downloaded. The week
// the season ends its pack is there: one download, which takes the place of
// all of them.
func TestSixWeeksAndTheEndOfTheSeason(t *testing.T) {
	t.Parallel()
	w := newWorld(t, 7, 1)
	want := []string{}
	for week := 1; week <= 6; week++ {
		if week > 1 {
			w.offer(t, 1, week, "2160p", fmt.Sprint("B", week))
		}
		w.offer(t, week, week, "1080p", "S")
		w.search(t)
		w.finish(t)
		want = append(want, fmt.Sprintf("E%02d-S", week))
		if got := w.sent(t); got != strings.Join(want, " ") {
			t.Fatalf("week %d: sent %q, want %q", week, got, strings.Join(want, " "))
		}
		w.now = w.now.AddDate(0, 0, 7)
	}
	w.offer(t, 7, 7, "1080p", "S")
	w.offer(t, 0, 0, "1080p", "P")
	w.search(t)
	w.finish(t)
	if got := w.sent(t); got != strings.Join(want, " ")+" P" {
		t.Errorf("at the end sent %q, want the pack alone", got)
	}
	if got := w.holds(t); got != "1P 2P 3P 4P 5P 6P 7P" {
		t.Errorf("library = %q", got)
	}
	if st := w.states(t); st[0] != store.StateSent {
		t.Errorf("season = %s", st[0])
	}
	w.steady(t)
}

// The search by hand of the whole request follows the same order.
func TestSearchByHandFollowsTheOrder(t *testing.T) {
	t.Parallel()
	w := newWorld(t, 4, 4)
	w.thereAs(t, 1, 1, "1080p", "A", "torrent")
	w.offer(t, 2, 2, "2160p", "S")
	w.offer(t, 1, 3, "1080p", "B")
	w.offer(t, 4, 4, "1080p", "S")
	if _, err := w.svc.Process(ctx, w.req.ID, false); err != nil {
		t.Fatal(err)
	}
	w.finish(t)
	if got := w.sent(t); got != "E01-E03-B E04-S" {
		t.Errorf("sent %q", got)
	}
	if got := w.holds(t); got != "1B 2B 3B 4S" {
		t.Errorf("library %q", got)
	}
	w.offer(t, 0, 0, "1080p", "P")
	if _, err := w.svc.Process(ctx, w.req.ID, false); err != nil {
		t.Fatal(err)
	}
	if got := w.sent(t); got != "E01-E03-B E04-S" {
		t.Errorf("with nothing missing sent %q", got)
	}
}

// The size limit and the free space: a larger release over either is not
// taken, with its note; the space is asked for only when more than what is
// missing would be downloaded.
func TestALargerReleaseWithinTheLimits(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name string
		set  func(w *world)
		note string
	}{
		{"over the size limit", func(w *world) { w.site[0].Size = 60 << 30 }, tooLargeNote},
		{"no space", func(w *world) {
			w.svc.UpgradeMinFree, w.svc.FreeSpace = 50<<30, func(string) (int64, error) { return 51 << 30, nil }
		}, fmt.Sprintf(noSpaceNote, "2,0 GiB")},
		{"space not read", func(w *world) {
			w.svc.UpgradeMinFree, w.svc.FreeSpace = 50<<30, func(string) (int64, error) { return 0, errors.New("no") }
		}, fmt.Sprintf(noSpaceNote, "2,0 GiB")},
		{"space enough", func(w *world) {
			w.svc.UpgradeMinFree, w.svc.FreeSpace = 50<<30, func(string) (int64, error) { return 60 << 30, nil }
		}, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := newWorld(t, 3, 2)
			w.thereAs(t, 1, 1, "1080p", "A", "torrent")
			w.offer(t, 1, 2, "1080p", "B")
			c.set(w)
			w.search(t)
			want := map[bool]string{true: "E01-E02-B", false: ""}[c.note == ""]
			if got := w.sent(t); got != want {
				t.Errorf("sent %q, want %q", got, want)
			}
			if c.note != "" {
				items, _ := w.st.Items(ctx, w.req.ID)
				if !slices.ContainsFunc(items, func(it store.Item) bool { return it.Episode == 2 && it.Note == c.note }) {
					t.Errorf("items = %+v, want the note %q", items, c.note)
				}
				w.offer(t, 2, 2, "720p", "S")
				w.search(t)
				if got := w.sent(t); got != "E02-S" {
					t.Errorf("with the episode alone sent %q", got)
				}
			}
		})
	}
}

// The episode is there alone and its file cannot be had now: it is waited for,
// a release that touches the others is not taken in its place.
func TestALargerReleaseIsNotTakenForAFileNotHad(t *testing.T) {
	t.Parallel()
	w := newWorld(t, 3, 2)
	w.thereAs(t, 1, 1, "1080p", "A", "torrent")
	s := w.offer(t, 2, 2, "720p", "S")
	w.offer(t, 1, 2, "1080p", "B")
	w.ix.failTitle = map[string]bool{s.Title: true}
	w.search(t)
	if got := w.sent(t); got != "" {
		t.Errorf("sent %q", got)
	}
	w.ix.failTitle = nil
	w.search(t)
	if got := w.sent(t); got != "E02-S" {
		t.Errorf("sent %q", got)
	}
}

// With nothing of the season taken the order is the one of the ranking,
// whatever the releases: the names of testdata/release_names.tsv, over and not
// over. For an episode of a season not over the packs come after the others
// (message 552, 2).
func TestTheOrderOfASeasonWithNothingIsTheRanking(t *testing.T) {
	t.Parallel()
	f, err := os.Open(filepath.Join("..", "..", "testdata", "release_names.tsv"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var names []string
	for sc := bufio.NewScanner(f); sc.Scan(); {
		if cols := strings.Split(sc.Text(), "\t"); len(cols) > 4 && !strings.HasPrefix(cols[0], "#") {
			names = append(names, cols[4])
		}
	}
	if len(names) < 50 {
		t.Fatalf("%d names read", len(names))
	}
	for _, over := range []bool{false, true} {
		v := &seasonView{season: 1, over: over, aired: []int{1, 2, 3, 4, 5, 6, 7, 8, 9, 10}, grabs: []store.Grab{
			{ID: 1, Season: 2, Episode: 1, Title: "S.S02E01", State: store.GrabImported}, {ID: 2, Season: 1, Episode: 1, Title: "S.S01E01", State: store.GrabReplaced},
			{ID: 3, Season: 1, Title: "S.S01", State: store.GrabHeld}}}
		for wanted := range 3 {
			want := make([]int, len(names))
			for i := range want {
				want[i] = i
			}
			if !over && wanted > 0 {
				slices.SortStableFunc(want, func(a, b int) int {
					pack := func(i int) int { return map[bool]int{true: 1}[isSeasonPack(names[i])] }
					return pack(a) - pack(b)
				})
			}
			if got := v.ordered(len(names), wanted, func(i int) *Pick {
				return pickFor(1, wanted, store.FoundRelease{Title: names[i], Size: 1 << 30})
			}); !slices.Equal(got, want) {
				t.Fatalf("over %v, episode %d: tried as %v, want %v", over, wanted, got, want)
			}
		}
	}
}

// A larger release blocked, or gone from the downloader: what there was stays
// as it was, and the missing episode is had another way.
func TestALargerReleaseThatDoesNotCome(t *testing.T) {
	t.Parallel()
	start := func(t *testing.T) (*world, store.Grab, store.Grab) {
		w := newWorld(t, 3, 2)
		a := w.thereAs(t, 1, 1, "1080p", "A", "torrent")
		w.offer(t, 1, 2, "1080p", "B")
		w.search(t)
		if got := w.sent(t); got != "E01-E02-B" {
			t.Fatalf("setup: sent %q", got)
		}
		grabs, _ := w.st.Grabs(ctx, w.req.ID)
		w.check(t)
		return w, a, grabs[len(grabs)-1]
	}
	t.Run("blocked, then the episode alone", func(t *testing.T) {
		w, a, g := start(t)
		for i := range w.qbt.Entries {
			if w.qbt.Entries[i].Hash == g.InfoHash {
				w.qbt.Entries[i].State, w.qbt.Entries[i].Availability = download.StateStalled, 0.2
			}
		}
		w.now = w.now.Add(7 * time.Hour)
		w.check(t)
		if got := w.grabNow(t, g.ID); got.State != store.GrabStalled {
			t.Fatalf("larger one = %s", got.State)
		}
		w.offer(t, 2, 2, "720p", "S")
		if _, err := w.svc.RefreshBlocked(ctx, w.req.ID, g.ID); err != nil {
			t.Fatal(err)
		}
		w.finish(t)
		if got := w.sent(t); got != "E01-E02-B E02-S" {
			t.Errorf("sent %q", got)
		}
		if got := w.holds(t); got != "1A 2S" || w.grabNow(t, a.ID).State != store.GrabImported {
			t.Errorf("library %q", got)
		}
		w.steady(t)
	})
	t.Run("blocked, the episode by hand meanwhile", func(t *testing.T) {
		w, _, g := start(t)
		w.thereAs(t, 2, 2, "720p", "H", MethodManual)
		for i := range w.qbt.Entries {
			if w.qbt.Entries[i].Hash == g.InfoHash {
				w.qbt.Entries[i].State, w.qbt.Entries[i].Availability = download.StateStalled, 0.2
			}
		}
		w.now = w.now.Add(7 * time.Hour)
		w.check(t)
		w.check(t)
		if got := w.grabNow(t, g.ID); got.State != store.GrabReplaced || w.has(g.InfoHash) {
			t.Errorf("larger one = %s %q, in the client %v; want gone", got.State, got.Note, w.has(g.InfoHash))
		}
		if got := w.holds(t); got != "1A 2H" {
			t.Errorf("library %q", got)
		}
	})
	t.Run("an episode blocked while the larger one downloads", func(t *testing.T) {
		w := newWorld(t, 3, 3)
		a := w.grabOf(t, 1, 1, "1080p", "torrent")
		w.offer(t, 0, 0, "1080p", "P")
		w.search(t)
		if got := w.sent(t); got != "P" {
			t.Fatalf("setup: sent %q", got)
		}
		w.check(t)
		for i := range w.qbt.Entries {
			if w.qbt.Entries[i].Hash == a.InfoHash {
				w.qbt.Entries[i].State, w.qbt.Entries[i].Availability = download.StateStalled, 0.2
			}
		}
		w.now = w.now.Add(7 * time.Hour)
		w.check(t)
		w.check(t)
		if got := w.grabNow(t, a.ID); got.State != store.GrabStalled || !w.has(a.InfoHash) {
			t.Errorf("the episode = %s %q, in the client %v; want left as it is until the pack is complete", got.State, got.Note, w.has(a.InfoHash))
		}
		w.finish(t)
		if got := w.holds(t); got != "1P 2P 3P" || w.has(a.InfoHash) {
			t.Errorf("library %q", got)
		}
	})
	t.Run("gone", func(t *testing.T) {
		w, _, g := start(t)
		w.qbt.Entries = slices.DeleteFunc(w.qbt.Entries, func(x downloadtest.Entry) bool { return x.Hash == g.InfoHash })
		w.check(t)
		if got := w.grabNow(t, g.ID); got.State != store.GrabMissing {
			t.Fatalf("at the first look = %s, want missing", got.State)
		}
		w.check(t)
		if got := w.grabNow(t, g.ID); got.State != store.GrabReplaced {
			t.Errorf("larger one = %s", got.State)
		}
		if st := w.states(t); st[1] != store.StateSent || st[2] != store.StateRequested {
			t.Errorf("items = %v, want the missing one to search", st)
		}
		w.offer(t, 2, 2, "720p", "S")
		w.search(t)
		w.finish(t)
		if got := w.holds(t); got != "1A 2S" {
			t.Errorf("library %q", got)
		}
		w.steady(t)
	})
}
