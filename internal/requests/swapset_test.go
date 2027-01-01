package requests

import (
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/release"
	"github.com/manuwazhere/eminenza/internal/store"
)

// The swap by sets of episodes (message 540, 2).

// setOf is a release of the show of swapEnv, with the episodes of each file.
type setOf struct {
	name            string
	season, episode int
	tag             string
	files           [][]int
}

var sets = []setOf{
	{"single", 1, 2, "S01E02", [][]int{{2}}},
	{"double", 1, 1, "S01E01E02", [][]int{{1, 2}}},
	{"1-4", 1, 1, "S01E01-E04", [][]int{{1}, {2}, {3}, {4}}},
	{"3-6", 1, 3, "S01E03-E06", [][]int{{3}, {4}, {5}, {6}}},
	{"pack", 1, 0, "S01", [][]int{{1}, {2}, {3}, {4}, {5}, {6}}},
	{"special", 0, 2, "S00E02", [][]int{{2}}},
}

func (s setOf) file(eps []int) string {
	name := fmt.Sprintf("Serie Finta (2025) - S%02dE%02d", s.season, eps[0])
	if len(eps) > 1 {
		name += fmt.Sprintf("-E%02d", eps[len(eps)-1])
	}
	return name
}

// inLibrary puts s in the library of w, its grab in the given state.
func (s setOf) inLibrary(t *testing.T, w *swapEnv, state store.GrabState) store.Grab {
	t.Helper()
	g := w.grab(t, s.season, s.episode, "Serie.Finta."+s.tag+".OLD-"+s.name, state)
	for _, eps := range s.files {
		w.oldFile(t, g, filepath.Join(w.im.TVDir, "Serie Finta (2025) [tmdbid-7]", fmt.Sprintf("Season %02d", s.season), s.file(eps)+".avi"), "OLD-"+s.name, s.season, eps[0])
	}
	return g
}

// completed is s downloaded and to import.
func (s setOf) completed(t *testing.T, w *swapEnv) store.Grab {
	t.Helper()
	g := w.grab(t, s.season, s.episode, "Serie.Finta."+s.tag+".NEW-"+s.name, store.GrabCompleted)
	files := map[string]string{}
	for _, eps := range s.files {
		files["N/"+s.file(eps)+".mkv"] = "NEW-" + s.name
	}
	w.torrent(t, g, files)
	return g
}

// shown are the episodes of a season with a file in the library, by the names
// on the disk.
func (w *swapEnv) shown(t *testing.T, season int) []int {
	t.Helper()
	var out []int
	err := filepath.WalkDir(w.im.TVDir, func(p string, d fs.DirEntry, err error) error {
		if errors.Is(err, fs.ErrNotExist) {
			return nil // nothing imported yet
		}
		if err != nil || !d.Type().IsRegular() || strings.HasPrefix(d.Name(), ".") {
			return err
		}
		if info := release.Parse(d.Name()); info.Season == season {
			out = append(out, info.Episodes...)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return sortedCopy(out)
}

// noneLost checks that the episodes before are all still in the library, and
// that every row of it has its file.
func (w *swapEnv) noneLost(t *testing.T, when string, season int, before []int) {
	t.Helper()
	now := w.shown(t, season)
	for _, e := range before {
		if !slices.Contains(now, e) {
			t.Errorf("%s: episode %d is in the library no more: %v, had %v", when, e, now, before)
		}
	}
}

// Every pair, both ways: the new one replaces the old one only when it has
// every episode of it, and no episode ever leaves the library.
func TestSwapOfEveryPairOfSets(t *testing.T) {
	t.Parallel()
	replaces := map[string]string{ // new: the old ones it replaces
		"single":  "single",
		"double":  "single double",
		"1-4":     "single double 1-4",
		"3-6":     "3-6",
		"pack":    "single double 1-4 3-6 pack",
		"special": "special",
	}
	for _, n := range sets {
		for _, o := range sets {
			t.Run(n.name+" over "+o.name, func(t *testing.T) {
				want := slices.Contains(strings.Fields(replaces[n.name]), o.name)
				w := newSwapEnv(t, true)
				old := o.inLibrary(t, w, store.GrabReplaced)
				w.replaced(t, old)
				before := w.shown(t, o.season)
				ng := n.completed(t, w)
				olds, err := w.svc.oldGrabsToReplace(ctx, ng)
				if err != nil || (len(olds) == 1) != want {
					t.Fatalf("old grabs = %+v, %v; want replaced %v", olds, err, want)
				}
				imports, _ := w.st.Imports(ctx, w.req.ID)
				if got := importedReplaceable(old, imports, targetOf(true, n.season, GrabEpisodes(ng))); got != want {
					t.Errorf("importedReplaceable = %v, want %v", got, want)
				}
				if got, err := w.svc.replacementTarget(ctx, old, ng); err != nil || got != want {
					t.Errorf("replacementTarget = %v, %v, want %v", got, err, want)
				}
				g, note := w.importNow(t, ng)
				w.noneLost(t, "after", o.season, before)
				if !want {
					return
				}
				if g.State != store.GrabImported {
					t.Errorf("new grab = %s, %s", g.State, note)
				}
				for name, content := range w.snap(t).Files {
					if strings.HasPrefix(content, "OLD") {
						t.Errorf("old file still there: %s", name)
					}
				}
			})
		}
	}
	// The film is never in a set of episodes, nor the other way round.
	film := store.Grab{Title: "Film.2025.OLD"}
	for _, s := range sets {
		g := store.Grab{Season: s.season, Episode: s.episode, Title: "Serie.Finta." + s.tag}
		if swapMatches(film, nil, holdingOf(g)) || swapMatches(g, nil, holdingOf(film)) {
			t.Errorf("%s and the film replace each other", s.name)
		}
	}
	if !swapMatches(film, nil, holdingOf(film)) {
		t.Error("a film does not replace itself")
	}
}

// What cannot be read, or does not agree with the title, is never replaced.
func TestOldGrabThatCannotBeReadIsNotReplaced(t *testing.T) {
	t.Parallel()
	pack := holding{season: 1, whole: true}
	row := func(season, episode int, dest string) []store.Import {
		return []store.Import{{GrabID: 1, Season: season, Episode: episode, Dest: "/tv/" + dest}}
	}
	single := store.Grab{ID: 1, Season: 1, Episode: 2, Title: "S.S01E02"}
	double := store.Grab{ID: 1, Season: 1, Episode: 1, Title: "S.S01E01E02"}
	whole := store.Grab{ID: 1, Season: 1, Title: "S.S01"}
	for _, c := range []struct {
		name string
		old  store.Grab
		rows []store.Import
		by   holding
		want bool
	}{
		{"they agree", single, row(1, 2, "S - S01E02.mkv"), pack, true},
		{"the file has an episode the title has not", single, row(1, 2, "S - S01E02-E03.mkv"), pack, false},
		{"the name and the row differ", single, row(1, 2, "S - S01E01.mkv"), pack, false},
		{"another season", single, row(1, 2, "S - S02E02.mkv"), pack, false},
		{"no episode at all", single, row(1, 0, "extra.mkv"), pack, false},
		{"a pack placed as it is", whole, row(1, 0, "Disc 1.mkv"), pack, false},
		{"a pack whose names do not say", whole, row(1, 1, "Disc 1.mkv"), pack, false},
		{"a double whose name does not say, by its first", double, row(1, 1, "Disc 1.mkv"), holding{season: 1, eps: []int{1}}, false},
		{"a double whose name does not say, by both", double, row(1, 1, "Disc 1.mkv"), holding{season: 1, eps: []int{1, 2}}, true},
		{"a pack that gave one episode, by it", whole, row(1, 2, "S - S01E02.mkv"), holding{season: 1, eps: []int{2}}, true},
		{"a pack not imported, by an episode", whole, nil, holding{season: 1, eps: []int{2}}, false},
	} {
		if got := swapMatches(c.old, c.rows, c.by); got != c.want {
			t.Errorf("%s: replaced = %v, want %v", c.name, got, c.want)
		}
	}
}

// doubleOverTwo: episodes 1 and 2 from two grabs, replaced by one file of both.
func doubleOverTwo(t *testing.T) *scenario {
	w := newSwapEnv(t, true)
	e1, e2 := setOf{"e1", 1, 1, "S01E01", [][]int{{1}}}, setOf{"e2", 1, 2, "S01E02", [][]int{{2}}}
	o1, o2 := e1.inLibrary(t, w, store.GrabReplaced), e2.inLibrary(t, w, store.GrabReplaced)
	w.replaced(t, o1)
	w.replaced(t, o2)
	imports, _ := w.st.Imports(ctx, w.req.ID)
	sc := &scenario{swapEnv: w, newGrab: sets[1].completed(t, w), oldGrabs: []store.Grab{o1, o2}, oldOnly: []string{imports[0].Dest, imports[1].Dest}}
	for _, it := range w.planned(t, sc.newGrab) {
		sc.newDests = append(sc.newDests, it.Dest)
	}
	return sc
}

// packLacks: a pack chosen by hand over an episode, a file of two and another
// episode, which turns out to hold the first two episodes only.
func packLacks(t *testing.T) (sc *scenario, first, double, last store.Grab) {
	w := newSwapEnv(t, true)
	first = setOf{"e1", 1, 1, "S01E01", [][]int{{1}}}.inLibrary(t, w, store.GrabReplaced)
	double = setOf{"e23", 1, 2, "S01E02E03", [][]int{{2, 3}}}.inLibrary(t, w, store.GrabReplaced)
	last = setOf{"e5", 1, 5, "S01E05", [][]int{{5}}}.inLibrary(t, w, store.GrabReplaced)
	for _, g := range []store.Grab{first, double, last} {
		w.replaced(t, g)
	}
	short := setOf{"short", 1, 0, "S01", [][]int{{1}, {2}}}
	return &scenario{swapEnv: w, newGrab: short.completed(t, w)}, first, double, last
}

// An old grab with an episode the new download turned out not to have stays,
// with its files, and so does what shares a file with it.
func TestAPackThatLacksEpisodesLeavesTheOldOnes(t *testing.T) {
	t.Parallel()
	sc, first, double, last := packLacks(t)
	check := func(t *testing.T, sc *scenario) {
		t.Helper()
		sc.noneLost(t, "after", 1, []int{1, 2, 3, 5})
		if g := sc.grabNow(t, sc.newGrab.ID); g.State != store.GrabPartial {
			t.Errorf("new grab = %s, %s", g.State, g.Note)
		}
		if g := sc.grabNow(t, first.ID); g.State != store.GrabReplaced {
			t.Errorf("episode 1 = %s", g.State)
		}
		for _, o := range []store.Grab{double, last} {
			if g := sc.grabNow(t, o.ID); g.State != store.GrabImported || g.RemovePending || g.Note != lackedOldNote {
				t.Errorf("old grab kept = %+v", g)
			}
		}
		imports, _ := sc.st.Imports(ctx, sc.req.ID)
		if len(imports) != 3 {
			t.Errorf("imports = %+v, want one of the pack and two old ones", imports)
		}
	}
	sc.importIt(t)
	check(t, sc)

	// The same, cut after every step and resumed.
	ref, _, _, _ := packLacks(t)
	var steps []string
	ref.svc.swapStep = func(step string, n int) error { steps = append(steps, step); return nil }
	ref.importIt(t)
	if len(steps) < 5 {
		t.Fatalf("steps = %v", steps)
	}
	for k, step := range steps {
		t.Run(fmt.Sprintf("cut after %d %s", k, step), func(t *testing.T) {
			sc, _, _, _ := packLacks(t)
			i := 0
			sc.svc.swapStep = func(string, int) error {
				if i++; i == k+1 {
					return errors.New("cut here")
				}
				return nil
			}
			sc.importIt(t)
			sc.noneLost(t, "at the cut", 1, []int{1, 2, 3, 5})
			for range 2 {
				if _, err := sc.fresh().Check(ctx, false); err != nil {
					t.Fatal(err)
				}
			}
			sc.noLeftovers(t, "after")
			sc.noJournal(t, "after")
			check(t, sc)
		})
	}
}

// A pack with none of the episodes it was to replace replaces nothing.
func TestAPackWithNothingOfTheOldOnesFails(t *testing.T) {
	t.Parallel()
	w := newSwapEnv(t, true)
	old := setOf{"e23", 1, 2, "S01E02E03", [][]int{{2, 3}}}.inLibrary(t, w, store.GrabReplaced)
	w.replaced(t, old)
	ng := setOf{"short", 1, 0, "S01", [][]int{{2}}}.completed(t, w)
	if g, _ := w.importNow(t, ng); g.State != store.GrabImportFailed {
		t.Errorf("new grab = %s", g.State)
	}
	if g := w.grabNow(t, old.ID); g.State != store.GrabImported || g.RemovePending {
		t.Errorf("old grab = %+v", g)
	}
	w.noneLost(t, "after", 1, []int{2, 3})
}

// A double chosen by hand over the two episodes in the library, each from its
// own download: the plan shows both, both wait while it downloads, its cancel
// brings both back, and imported it takes the place of both.
func TestADoubleByHandOverTwoEpisodes(t *testing.T) {
	t.Parallel()
	const name = "Serie.Finta.S01E01E02.NEW"
	start := func(t *testing.T) (w *swapEnv, o1, o2, ng store.Grab) {
		w = newSwapEnv(t, true)
		w.downloads()
		o1 = setOf{"e1", 1, 1, "S01E01", [][]int{{1}}}.inLibrary(t, w, store.GrabImported)
		o2 = setOf{"e2", 1, 2, "S01E02", [][]int{{2}}}.inLibrary(t, w, store.GrabImported)
		for _, o := range []store.Grab{o1, o2} {
			w.torrent(t, o, map[string]string{o.Title + "/x.mkv": "OLD"})
		}
		plan, err := w.adoptPlan(t, name, nil)
		if err != nil {
			t.Fatal(err)
		}
		if len(plan.Replaces) != 2 || !plan.Replaces[0].Imported || !plan.Replaces[1].Imported {
			t.Fatalf("replaces = %+v, want both episodes", plan.Replaces)
		}
		res, err := w.svc.Adopt(ctx, plan)
		if err != nil {
			t.Fatal(err)
		}
		w.check(t)
		w.check(t)
		for _, o := range []store.Grab{o1, o2} {
			if g := w.grabNow(t, o.ID); g.State != store.GrabReplaced || !g.RemovePending || !w.has(o.InfoHash) {
				t.Errorf("while the double downloads: %+v, want waiting with its torrent", g)
			}
		}
		w.noneLost(t, "while it downloads", 1, []int{1, 2})
		return w, o1, o2, res.Grab
	}
	t.Run("cancelled", func(t *testing.T) {
		w, o1, o2, ng := start(t)
		plan, err := w.svc.PlanCancel(ctx, w.req.ID, ng.ID)
		if err != nil || len(plan.Olds) != 2 {
			t.Fatalf("cancel plan = %+v, %v; want both episodes back", plan, err)
		}
		if _, err := w.svc.CancelReplacement(ctx, w.req.ID, ng.ID, plan); err != nil {
			t.Fatal(err)
		}
		for _, o := range []store.Grab{o1, o2} {
			if g := w.grabNow(t, o.ID); g.State != store.GrabImported || g.RemovePending {
				t.Errorf("after the cancel: %+v", g)
			}
		}
		w.noneLost(t, "after the cancel", 1, []int{1, 2})
	})
	t.Run("imported", func(t *testing.T) {
		w, o1, o2, ng := start(t)
		w.complete(t, ng.InfoHash, map[string]string{name + "/Serie.Finta.S01E01E02.mkv": "NEW"})
		w.check(t)
		w.check(t)
		if g := w.grabNow(t, ng.ID); g.State != store.GrabImported {
			t.Fatalf("the double = %s %s", g.State, g.Note)
		}
		for _, o := range []store.Grab{o1, o2} {
			if g := w.grabNow(t, o.ID); g.State != store.GrabReplaced || g.RemovePending || w.has(o.InfoHash) {
				t.Errorf("after the import: %+v", g)
			}
		}
		if imports, _ := w.st.Imports(ctx, w.req.ID); len(imports) != 1 {
			t.Errorf("imports = %+v, want the one file", imports)
		}
		w.noneLost(t, "after the import", 1, []int{1, 2})
	})
}

// The torrent of an episode in download, replaced by a double whose metadata
// is not here yet, waits for it: their files might be the same (D38).
func TestAnEpisodeWaitsForTheMetadataOfTheDoubleThatReplacesIt(t *testing.T) {
	t.Parallel()
	w := newSwapEnv(t, true)
	old := w.grab(t, 1, 2, "Serie.Finta.S01E02.OLD", store.GrabReplaced)
	w.replaced(t, old)
	w.partial(old.Title)
	w.grab(t, 1, 1, "Serie.Finta.S01E01E02.NEW", store.GrabDownloading)
	w.partial("Serie.Finta.S01E01E02.NEW")
	w.qbt.Entries[1].ContentPath, w.qbt.Entries[1].State = "", download.StateMeta
	if _, st := w.svc.replacementPath(ctx, old); st != replacementWaiting {
		t.Errorf("replacementPath = %v, want waiting", st)
	}
}
