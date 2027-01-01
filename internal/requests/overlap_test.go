package requests

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/scoring"
	"github.com/manuwazhere/eminenza/internal/store"
)

// The end of a larger release (message 540, 3), with real files.

// largerEnv is a show, season 1 of n aired episodes.
type largerEnv struct{ *swapEnv }

func newLargerEnv(t *testing.T, n int) *largerEnv {
	t.Helper()
	w := newSwapEnv(t, true)
	w.downloads()
	profile, err := scoring.Load("", 1)
	if err != nil {
		t.Fatal(err)
	}
	w.svc.Profile = profile
	r, _, err := w.st.AddRequest(ctx, store.Request{Kind: "tv", TMDBID: 8, Title: "Serie Finta", Year: 2025, OriginalLanguage: "it", Runtime: 50}, []store.Item{{Season: 1}})
	if err != nil {
		t.Fatal(err)
	}
	w.req = r
	var eps []store.Episode
	for i := 1; i <= n; i++ {
		eps = append(eps, store.Episode{Season: 1, Episode: i, AirDate: w.now.AddDate(0, 0, i-100), Runtime: 50})
	}
	if err := w.st.ReplaceSeason(ctx, r.ID, 1, eps[0].AirDate, eps, w.now); err != nil {
		t.Fatal(err)
	}
	return &largerEnv{w}
}

// span is "E03" or "E03-E06".
func span(first, last int) string {
	if first == last {
		return fmt.Sprintf("E%02d", first)
	}
	return fmt.Sprintf("E%02d-E%02d", first, last)
}

// grabOf records the download of the episodes first to last (first 0: the
// season) of a quality, 1 GiB each, with its torrent at 40%.
func (l *largerEnv) grabOf(t *testing.T, first, last int, quality, method string) store.Grab {
	t.Helper()
	tag := "S01"
	if first > 0 {
		tag += span(first, last)
	}
	title := "Serie.Finta." + tag + "." + quality + ".WEB-DL.x264.ITA-G" + fmt.Sprint(len(l.qbt.Entries))
	g, err := l.st.AddGrab(ctx, store.Grab{RequestID: l.req.ID, Season: 1, Episode: first, ReleaseID: title, InfoHash: hashOf(title), Title: title,
		Method: method, Quality: "WEBDL-" + quality, Size: int64(max(1, last-first+1)) << 30})
	if err != nil {
		t.Fatal(err)
	}
	l.partial(title)
	for e := first; e <= last; e++ { // the season with a pack, else its episodes
		if err := l.st.SetItem(ctx, l.req.ID, 1, e, store.StateSent, ""); err != nil {
			t.Fatal(err)
		}
	}
	return g
}

// done completes the torrent of g with a file for each span.
func (l *largerEnv) done(t *testing.T, g store.Grab, spans ...string) {
	t.Helper()
	files := map[string]string{}
	for _, s := range spans {
		files[g.Title+"/Serie.Finta.S01"+s+".mkv"] = g.Title + " " + s
	}
	l.complete(t, g.InfoHash, files)
}

// each are the spans of one episode a file.
func each(first, last int) []string {
	var out []string
	for e := first; e <= last; e++ {
		out = append(out, span(e, e))
	}
	return out
}

// there is a download already in the library.
func (l *largerEnv) there(t *testing.T, first, last int, quality, method string) store.Grab {
	t.Helper()
	g := l.grabOf(t, first, last, quality, method)
	l.done(t, g, each(first, last)...)
	l.check(t)
	if got := l.grabNow(t, g.ID); got.State != store.GrabImported {
		t.Fatalf("setup: %s = %s %q", g.Title, got.State, got.Note)
	}
	return g
}

// owners says which grab holds each episode of the library: "1:4 2:4 3:7".
func (l *largerEnv) owners(t *testing.T) string {
	t.Helper()
	imports, err := l.st.Imports(ctx, l.req.ID)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	files := l.snap(t).Files
	for _, im := range imports {
		rel, _ := filepath.Rel(l.root, im.Dest)
		if _, ok := files[rel]; !ok {
			t.Errorf("a row of the library with no file: %s", rel)
		}
		for _, e := range ImportedEpisodes(im) {
			out = append(out, fmt.Sprintf("%02d:%d", e, im.GrabID))
		}
	}
	slices.Sort(out)
	return strings.Join(out, " ")
}

func (l *largerEnv) states(t *testing.T) map[int]store.State {
	t.Helper()
	items, err := l.st.Items(ctx, l.req.ID)
	if err != nil {
		t.Fatal(err)
	}
	out := map[int]store.State{}
	for _, it := range items {
		out[it.Episode] = it.State
	}
	return out
}

// One case for each line of the rule: what there is (quality by episode; "m"
// before it: chosen by hand, "a": linked by hand), the larger release of the
// first four episodes, and who holds what in the end.
func TestLargerReleaseAgainstWhatIsThere(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name, larger string
		there        map[int]string
		takes        []int // episodes the larger one gives
		state        store.GrabState
	}{
		{"1080p over a worse one", "1080p", map[int]string{2: "720p"}, []int{1, 2, 3, 4}, store.GrabImported},
		{"1080p over a better one", "1080p", map[int]string{2: "2160p", 3: "720p"}, []int{1, 2, 3, 4}, store.GrabImported},
		{"720p over the same", "720p", map[int]string{2: "720p"}, []int{1, 2, 3, 4}, store.GrabImported},
		{"720p over a better one", "720p", map[int]string{2: "1080p"}, []int{1, 3, 4}, store.GrabPartial},
		{"720p, one better and one the same: all or nothing", "720p", map[int]string{2: "1080p", 3: "720p"}, []int{1, 4}, store.GrabPartial},
		{"1080p, one by hand", "1080p", map[int]string{2: "m720p", 3: "720p"}, []int{1, 3, 4}, store.GrabPartial},
		{"1080p, one linked by hand", "1080p", map[int]string{2: "a720p", 3: "2160p"}, []int{1, 3, 4}, store.GrabPartial},
		{"720p, one by hand: the others go", "720p", map[int]string{2: "m2160p", 3: "720p"}, []int{1, 3, 4}, store.GrabPartial},
		{"720p, one by hand and one better", "720p", map[int]string{2: "m720p", 3: "1080p"}, []int{1, 4}, store.GrabPartial},
	} {
		t.Run(c.name, func(t *testing.T) {
			l := newLargerEnv(t, 6)
			olds := map[int]store.Grab{}
			for _, e := range sortedKeysOf(c.there) {
				q, method := c.there[e], "torrent"
				if m, ok := strings.CutPrefix(q, "m"); ok {
					q, method = m, MethodManual
				} else if m, ok := strings.CutPrefix(q, "a"); ok {
					q, method = m, MethodAdopted
				}
				olds[e] = l.there(t, e, e, q, method)
			}
			before := l.shown(t, 1)
			g := l.grabOf(t, 1, 4, c.larger, "torrent")
			l.check(t)
			for e, o := range olds {
				if got := l.grabNow(t, o.ID); got.State != store.GrabImported {
					t.Errorf("episode %d while the larger one downloads = %s", e, got.State)
				}
			}
			l.done(t, g, each(1, 4)...)
			for range 3 { // the rounds after change nothing
				l.check(t)
			}
			l.noneLost(t, "after", 1, before)
			var want []string
			for e := 1; e <= 4; e++ {
				id := g.ID
				if !slices.Contains(c.takes, e) {
					id = olds[e].ID
				}
				want = append(want, fmt.Sprintf("%02d:%d", e, id))
			}
			if got := l.owners(t); got != strings.Join(want, " ") {
				t.Errorf("library = %s, want %s", got, strings.Join(want, " "))
			}
			if got := l.grabNow(t, g.ID); got.State != c.state {
				t.Errorf("larger one = %s %q, want %s", got.State, got.Note, c.state)
			}
			if !l.has(g.InfoHash) {
				t.Error("the torrent of the larger one went: it seeds on")
			}
			discarded, _ := l.st.Discarded(ctx, l.req.ID)
			for e, o := range olds {
				got, gone := l.grabNow(t, o.ID), slices.Contains(c.takes, e)
				if (got.State == store.GrabReplaced) != gone || got.RemovePending || l.has(o.InfoHash) == gone || discarded[o.ReleaseID] != gone {
					t.Errorf("episode %d = %s, pending %v, in the client %v, discarded %v; want replaced %v", e, got.State, got.RemovePending, l.has(o.InfoHash), discarded[o.ReleaseID], gone)
				}
			}
			if st := l.states(t); st[1] != store.StateSent || st[2] != store.StateSent || st[4] != store.StateSent {
				t.Errorf("items = %v", st)
			}
			l.noLeftovers(t, "after")
			l.noJournal(t, "after")
		})
	}
}

func sortedKeysOf[V any](m map[int]V) []int {
	out := make([]int, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

// Twelve episodes taken as three releases of four, with some single ones in
// the library: each block takes the place of its own, nothing is missing
// meanwhile.
func TestThreeBlocksOverSingleEpisodes(t *testing.T) {
	t.Parallel()
	l := newLargerEnv(t, 12)
	for _, e := range []int{2, 6, 7, 11} {
		l.there(t, e, e, "2160p", "torrent")
	}
	var want []string
	have := l.shown(t, 1)
	for i, first := range []int{5, 1, 9} {
		g := l.grabOf(t, first, first+3, "1080p", "torrent")
		l.done(t, g, each(first, first+3)...)
		l.check(t)
		l.noneLost(t, fmt.Sprint("after block ", i+1), 1, have)
		have = l.shown(t, 1)
		for e := first; e < first+4; e++ {
			want = append(want, fmt.Sprintf("%02d:%d", e, g.ID))
		}
	}
	slices.Sort(want)
	if got := l.owners(t); got != strings.Join(want, " ") {
		t.Errorf("library = %s, want %s", got, strings.Join(want, " "))
	}
}

// Two larger releases that overlap by half: the second gives what the first
// has not, whatever their quality, for it does not hold all of the first.
func TestLargerReleasesThatOverlapByHalf(t *testing.T) {
	t.Parallel()
	l := newLargerEnv(t, 6)
	first := l.there(t, 1, 4, "1080p", "torrent")
	second := l.grabOf(t, 3, 6, "2160p", "torrent")
	l.done(t, second, each(3, 6)...)
	l.check(t)
	l.check(t)
	want := fmt.Sprintf("01:%d 02:%[1]d 03:%[1]d 04:%[1]d 05:%[2]d 06:%[2]d", first.ID, second.ID)
	if got := l.owners(t); got != want {
		t.Errorf("library = %s, want %s", got, want)
	}
	if got := l.grabNow(t, first.ID); got.State != store.GrabImported {
		t.Errorf("first = %s", got.State)
	}
}

// An episode in common still in download goes on by itself until the larger
// one is complete; then it goes, imported or not, unless it was chosen by hand.
func TestLargerReleaseAndAnEpisodeStillInDownload(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name, method string
		first        bool // the episode is complete before the larger one
		stays        bool
	}{
		{"on its way", "torrent", false, false},
		{"imported meanwhile", "torrent", true, false},
		{"by hand, on its way", MethodManual, false, true},
		{"by hand, imported meanwhile", MethodManual, true, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			l := newLargerEnv(t, 4)
			o := l.grabOf(t, 2, 2, "2160p", c.method)
			g := l.grabOf(t, 1, 4, "1080p", "torrent")
			l.check(t)
			if c.first {
				l.done(t, o, "E02")
				l.check(t)
				if got := l.grabNow(t, o.ID); got.State != store.GrabImported {
					t.Fatalf("the episode = %s %q, want imported on its own", got.State, got.Note)
				}
			}
			l.done(t, g, each(1, 4)...)
			l.check(t)
			l.check(t)
			if c.stays && !c.first {
				l.done(t, o, "E02")
				l.check(t)
			}
			got := l.grabNow(t, o.ID)
			if c.stays {
				if got.State != store.GrabImported || !l.has(o.InfoHash) {
					t.Errorf("the episode by hand = %s %q", got.State, got.Note)
				}
			} else if got.State != store.GrabReplaced || got.RemovePending || l.has(o.InfoHash) {
				t.Errorf("the episode = %s, pending %v, in the client %v; want gone", got.State, got.RemovePending, l.has(o.InfoHash))
			}
			owner := map[bool]int64{true: o.ID, false: g.ID}[c.stays]
			want := fmt.Sprintf("01:%d 02:%d 03:%[1]d 04:%[1]d", g.ID, owner)
			if got := l.owners(t); got != want {
				t.Errorf("library = %s, want %s", got, want)
			}
		})
	}
}

// One file with the missing episode and one that stays cannot be imported: the
// import fails with its reason, nothing is touched, the episode counts as
// taken (it is not downloaded again), and a retry says the same.
func TestLargerReleaseInOneFileWithAnEpisodeThatStays(t *testing.T) {
	t.Parallel()
	l := newLargerEnv(t, 3)
	o := l.there(t, 2, 2, "720p", MethodManual)
	g := l.grabOf(t, 1, 2, "1080p", "torrent")
	l.done(t, g, "E01-E02")
	for range 2 {
		l.check(t)
		got := l.grabNow(t, g.ID)
		if got.State != store.GrabImportFailed || !strings.Contains(got.Note, "la puntata 1 è in un file solo con la puntata 2") {
			t.Fatalf("larger one = %s %q", got.State, got.Note)
		}
		if owners := l.owners(t); owners != fmt.Sprintf("02:%d", o.ID) {
			t.Errorf("library = %s", owners)
		}
		grabs, _ := l.st.Grabs(ctx, l.req.ID)
		if len(coveringGrabs(grabs, nil, targetOf(true, 1, []int{1}), "")) != 1 {
			t.Error("the episode is not covered by the failed download: it would be searched")
		}
		if plan, err := l.svc.PlanFailed(ctx, l.req.ID, g.ID, FailedRetry); err != nil || !strings.Contains(plan.Problem, "in un file solo") {
			t.Errorf("«Risolvi…» says %q, %v; want the reason", plan.Problem, err)
		}
		if _, err := l.svc.RetryImports(ctx, l.req.ID); err != nil {
			t.Fatal(err)
		}
	}
	if len(l.qbt.deletes) != 0 {
		t.Errorf("deletes = %v", l.qbt.deletes)
	}
}

// With one more episode in a file of its own, that one is imported and the
// one of the shared file is searched again.
func TestLargerReleaseGivesWhatItCan(t *testing.T) {
	t.Parallel()
	l := newLargerEnv(t, 3)
	o := l.there(t, 2, 2, "720p", MethodManual)
	g := l.grabOf(t, 1, 3, "1080p", "torrent")
	l.done(t, g, "E01-E02", "E03")
	l.check(t)
	if want, got := fmt.Sprintf("02:%d 03:%d", o.ID, g.ID), l.owners(t); got != want {
		t.Errorf("library = %s, want %s", got, want)
	}
	if got := l.grabNow(t, g.ID); got.State != store.GrabPartial {
		t.Errorf("larger one = %s %q", got.State, got.Note)
	}
	if st := l.states(t); st[1] != store.StateRequested || st[2] != store.StateSent || st[3] != store.StateSent || st[0] != store.StatePartial {
		t.Errorf("items = %v, want the first episode to search", st)
	}
}

// Complete with nothing left to give, it goes as any replaced download.
func TestLargerReleaseWithNothingToGiveGoes(t *testing.T) {
	t.Parallel()
	l := newLargerEnv(t, 3)
	a, b := l.there(t, 1, 1, "1080p", "torrent"), l.there(t, 2, 2, "1080p", "torrent")
	g := l.grabOf(t, 1, 2, "720p", "torrent")
	l.done(t, g, "E01", "E02")
	l.check(t)
	l.check(t)
	if got := l.grabNow(t, g.ID); got.State != store.GrabReplaced || got.RemovePending || l.has(g.InfoHash) {
		t.Errorf("larger one = %+v, in the client %v", got, l.has(g.InfoHash))
	}
	if want, got := fmt.Sprintf("01:%d 02:%d", a.ID, b.ID), l.owners(t); got != want {
		t.Errorf("library = %s, want %s", got, want)
	}
}

// The library row of an old grab that waits for a choice by hand is not mixed
// with a larger release: what the choice is for stays.
func TestLargerReleaseLeavesAReplacementByHandUnderWay(t *testing.T) {
	t.Parallel()
	l := newLargerEnv(t, 3)
	o := l.there(t, 2, 2, "720p", "torrent")
	plan, err := l.adoptPlan(t, "Serie.Finta.S01E02.1080p.WEB-DL.x264.ITA-HAND", nil)
	if err != nil {
		t.Fatal(err)
	}
	res, err := l.svc.Adopt(ctx, plan)
	if err != nil {
		t.Fatal(err)
	}
	g := l.grabOf(t, 1, 3, "1080p", "torrent")
	l.done(t, g, each(1, 3)...)
	l.check(t)
	if want, got := fmt.Sprintf("01:%d 02:%d 03:%[1]d", g.ID, o.ID), l.owners(t); got != want {
		t.Fatalf("library = %s, want %s", got, want)
	}
	l.complete(t, res.Grab.InfoHash, map[string]string{res.Grab.Title + "/Serie.Finta.S01E02.mkv": "HAND"})
	l.check(t)
	l.check(t)
	if want, got := fmt.Sprintf("01:%d 02:%d 03:%[1]d", g.ID, res.Grab.ID), l.owners(t); got != want {
		t.Errorf("library after the choice is imported = %s, want %s", got, want)
	}
}

// The swap of a larger release cut after every step and resumed: no episode
// ever leaves the library, and the end is the same.
func TestLargerReleaseCutAfterEveryStep(t *testing.T) {
	t.Parallel()
	build := func(t *testing.T) (*largerEnv, store.Grab) {
		l := newLargerEnv(t, 4)
		l.there(t, 2, 2, "720p", "torrent")
		l.there(t, 3, 3, "720p", MethodManual)
		g := l.grabOf(t, 1, 4, "1080p", "torrent")
		l.done(t, g, each(1, 4)...)
		return l, g
	}
	ref, _ := build(t)
	var steps []string
	ref.svc.swapStep = func(step string, n int) error { steps = append(steps, step); return nil }
	ref.check(t)
	ref.check(t)
	want := ref.owners(t)
	if len(steps) < 6 {
		t.Fatalf("steps = %v", steps)
	}
	for k, step := range steps {
		t.Run(fmt.Sprintf("%d %s", k, step), func(t *testing.T) {
			l, g := build(t)
			i := 0
			l.svc.swapStep = func(string, int) error {
				if i++; i == k+1 {
					return fmt.Errorf("cut here")
				}
				return nil
			}
			l.svc.Check(ctx, false) // cut
			l.noneLost(t, "at the cut", 1, []int{2, 3})
			svc := l.fresh()
			svc.Profile = l.svc.Profile
			for range 3 {
				if _, err := svc.Check(ctx, false); err != nil {
					t.Fatal(err)
				}
				l.noneLost(t, "after a round", 1, []int{2, 3})
			}
			if got := l.owners(t); got != want {
				t.Errorf("library = %s, want %s", got, want)
			}
			if got := l.grabNow(t, g.ID); got.State != store.GrabPartial {
				t.Errorf("larger one = %s %q", got.State, got.Note)
			}
			l.noLeftovers(t, "after")
			l.noJournal(t, "after")
		})
	}
}

// Nothing is decided while an episode in common is being sent, or has a swap
// under way.
func TestLargerReleaseWaitsForASend(t *testing.T) {
	t.Parallel()
	l := newLargerEnv(t, 3)
	g := l.grabOf(t, 1, 3, "1080p", "torrent")
	l.done(t, g, each(1, 3)...)
	items := l.planned(t, g)
	o, err := l.st.AddGrab(ctx, store.Grab{RequestID: l.req.ID, Season: 1, Episode: 2, ReleaseID: "x", InfoHash: hashOf("x"), Title: "Serie.Finta.S01E02.x", Method: "torrent", State: store.GrabReserved})
	if err != nil {
		t.Fatal(err)
	}
	if got, action, done := l.svc.importOverlap(ctx, g, items, nil, l.svc.log(), false); !done || got.State != g.State || !strings.Contains(action, "rimandato") {
		t.Errorf("with %+v being sent: %+v, %q, %v", o, got, action, done)
	}
	if got := l.owners(t); got != "" {
		t.Errorf("library = %s", got)
	}
}
