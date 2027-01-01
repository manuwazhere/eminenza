package requests

import (
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/scoring"
	"github.com/manuwazhere/eminenza/internal/store"
)

// The automatic replacement by more releases together (message 540, 6).

const (
	upDouble = "Serie.Finta.S01E01E02.720p.WEB-DL.x264.ITA-OLD"
	upFour   = "Serie.Finta.S01E01-E04.720p.WEB-DL.x264.ITA-OLD"
)

func up1080(tag string) indexer.Release {
	return rel("Serie.Finta.S01"+tag+".1080p.WEB-DL.x264.ITA-GRP", 2*gib, 10)
}

// arrives completes the torrent of a release, one file for each of spans, and
// runs a round.
func (sw *showWorld) arrives(t *testing.T, r indexer.Release, spans ...string) {
	t.Helper()
	files := map[string]string{}
	for _, s := range spans {
		files[r.Title+"/Serie.Finta.S01"+s+".mkv"] = "NEW" + s
	}
	sw.completeSent(t, r.InfoHash, files)
	sw.check(t)
}

// completeSent is complete for a torrent sent, which has no folder yet.
func (sw *showWorld) completeSent(t *testing.T, hash string, files map[string]string) {
	t.Helper()
	for i := range sw.qbt.Entries {
		if sw.qbt.Entries[i].Hash == hash {
			sw.qbt.Entries[i].SavePath, sw.qbt.Entries[i].ContentPath = sw.downloads(), filepath.Join(sw.downloads(), hash)
		}
	}
	sw.complete(t, hash, files)
}

func (sw *showWorld) byTitle(t *testing.T, title string) store.Grab {
	t.Helper()
	grabs, err := sw.st.Grabs(ctx, sw.req.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, g := range grabs {
		if g.Title == title {
			return g
		}
	}
	t.Fatalf("no grab %s in %+v", title, grabs)
	return store.Grab{}
}

// startedGroup is an old double whose replacement by two episodes was sent.
func startedGroup(t *testing.T) (sw *showWorld, e1, e2 indexer.Release) {
	t.Helper()
	sw = newShowWorld(t, upDouble, map[string]int{"Serie Finta - S01E01-E02.mkv": 1})
	e1, e2 = up1080("E01"), up1080("E02")
	sw.results = []indexer.Release{e1, e2}
	if res := sw.upgrade(t); res.Status != UpgradeSent {
		t.Fatalf("result = %+v, want sent", res)
	}
	return sw, e1, e2
}

// Two episodes alone for a double: both are sent, the double stays whole until
// both are complete, then it goes, and no episode ever leaves the library.
func TestADoubleUpgradedByTwoEpisodes(t *testing.T) {
	t.Parallel()
	sw, e1, e2 := startedGroup(t)
	if len(sw.qbt.added) != 2 {
		t.Fatalf("sent %v, want the two episodes", sw.qbt.added)
	}
	before := sw.snap(t)
	for range 2 {
		sw.check(t)
	}
	sw.arrives(t, e1, "E01")
	sw.check(t)
	if now := sw.snap(t); !now.sameLibrary(before) {
		t.Errorf("with one of two complete the library changed:\n%s", now)
	}
	if g := sw.byTitle(t, e1.Title); g.State != store.GrabCompleted || !GroupWaiting(g) {
		t.Errorf("the first = %s %q, want waiting", g.State, g.Note)
	}
	if g := sw.grabNow(t, sw.old.ID); g.State != store.GrabImported || !sw.has(sw.old.InfoHash) {
		t.Errorf("the double = %s", g.State)
	}
	if res := sw.upgrade(t); res.Status != UpgradeWaits || len(sw.qbt.added) != 2 {
		t.Errorf("a second search while it is under way: %+v", res)
	}
	sw.arrives(t, e2, "E02")
	sw.check(t)
	for _, r := range []indexer.Release{e1, e2} {
		if g := sw.byTitle(t, r.Title); g.State != store.GrabImported {
			t.Errorf("%s = %s %q", r.Title, g.State, g.Note)
		}
	}
	if g := sw.grabNow(t, sw.old.ID); g.State != store.GrabReplaced || g.RemovePending || sw.has(sw.old.InfoHash) {
		t.Errorf("the double = %s, pending %v, in the client %v; want gone", g.State, g.RemovePending, sw.has(sw.old.InfoHash))
	}
	sw.noneLost(t, "after", 1, []int{1, 2})
	for name, content := range sw.snap(t).Files {
		if strings.HasPrefix(content, "OLD") {
			t.Errorf("old file still there: %s", name)
		}
	}
	sw.noJournal(t, "after")
}

// The two swaps of a group cut after every step: two doubles for a release of
// four with a file for each episode, whose names are those of the new files,
// and two episodes for a double in one file, which goes only with the second.
func TestAGroupCutAfterEveryStep(t *testing.T) {
	t.Parallel()
	t.Run("one file", func(t *testing.T) {
		t.Parallel()
		cutGroup(t, []int{1, 2}, func(t *testing.T) *showWorld {
			sw, e1, e2 := startedGroup(t)
			sw.completeSent(t, e1.InfoHash, map[string]string{"A/Serie.Finta.S01E01.mkv": "NEW1"})
			sw.completeSent(t, e2.InfoHash, map[string]string{"B/Serie.Finta.S01E02.mkv": "NEW2"})
			return sw
		})
	})
	all := []int{1, 2, 3, 4}
	cutGroup(t, all, func(t *testing.T) *showWorld {
		dests := map[string]int{}
		for _, e := range all {
			dests[fmt.Sprintf("Serie Finta - S01E%02d.mkv", e)] = e
		}
		sw := newShowWorld(t, upFour, dests)
		a, b := up1080("E01E02"), up1080("E03E04")
		sw.results = []indexer.Release{a, b}
		if res := sw.upgrade(t); res.Status != UpgradeSent || len(sw.qbt.added) != 2 {
			t.Fatalf("result = %+v", res)
		}
		sw.completeSent(t, a.InfoHash, map[string]string{"A/Serie.Finta.S01E01.mkv": "NEW1", "A/Serie.Finta.S01E02.mkv": "NEW2"})
		sw.completeSent(t, b.InfoHash, map[string]string{"B/Serie.Finta.S01E03.mkv": "NEW3", "B/Serie.Finta.S01E04.mkv": "NEW4"})
		return sw
	})
}

// cutGroup cuts the import of the group of build, of the episodes all, after
// every step, and lets another service go on: no episode ever leaves the
// library.
func cutGroup(t *testing.T, all []int, build func(t *testing.T) *showWorld) {
	t.Helper()
	end := func(t *testing.T, sw *showWorld) {
		t.Helper()
		sw.noneLost(t, "at the end", 1, all)
		imports, _ := sw.st.Imports(ctx, sw.req.ID)
		if len(imports) != len(all) || slices.ContainsFunc(imports, func(im store.Import) bool { return im.GrabID == sw.old.ID }) {
			t.Errorf("imports = %+v, want those of the new ones", imports)
		}
		for name, content := range sw.snap(t).Files {
			if !strings.HasPrefix(content, "NEW") {
				t.Errorf("%s = %q", name, content)
			}
		}
		if g := sw.grabNow(t, sw.old.ID); g.State != store.GrabReplaced {
			t.Errorf("the old one = %s %q", g.State, g.Note)
		}
		sw.noLeftovers(t, "at the end")
		sw.noJournal(t, "at the end")
	}
	ref := build(t)
	var steps []string
	ref.svc.swapStep = func(step string, n int) error { steps = append(steps, step); return nil }
	ref.check(t)
	ref.check(t)
	end(t, ref)
	if n := len(slices.DeleteFunc(slices.Clone(steps), func(s string) bool { return s != "commit" })); n != 2 {
		t.Fatalf("steps = %v, want two swaps", steps)
	}
	for k, step := range steps {
		t.Run(fmt.Sprintf("%d %s", k, step), func(t *testing.T) {
			sw := build(t)
			i := 0
			sw.svc.swapStep = func(string, int) error {
				if i++; i == k+1 {
					return errors.New("cut here")
				}
				return nil
			}
			sw.svc.Check(ctx, false) // cut
			sw.noneLost(t, "at the cut", 1, all)
			svc := sw.fresh()
			svc.Profile = sw.svc.Profile
			for range 4 {
				if _, err := svc.Check(ctx, false); err != nil {
					t.Fatal(err)
				}
				sw.noneLost(t, "after a round", 1, all)
			}
			end(t, sw)
		})
	}
}

// Not all there in seven days: the new ones go, their releases discarded, and
// the old one stays as it was. The same at once when one is closed by the
// round of the library (blocked, or gone).
func TestAGroupNotAllThereIsGivenUp(t *testing.T) {
	t.Parallel()
	check := func(t *testing.T, sw *showWorld, before libSnap, rels ...indexer.Release) {
		t.Helper()
		sw.check(t)
		discarded, _ := sw.st.Discarded(ctx, sw.req.ID)
		for _, r := range rels {
			if g := sw.byTitle(t, r.Title); g.State != store.GrabReplaced || g.RemovePending || sw.has(r.InfoHash) || !discarded[r.ID()] {
				t.Errorf("%s = %s, pending %v, in the client %v", r.Title, g.State, g.RemovePending, sw.has(r.InfoHash))
			}
		}
		if now := sw.snap(t); !now.sameLibrary(before) {
			t.Errorf("the library changed:\n%s", now)
		}
		if g := sw.grabNow(t, sw.old.ID); g.State != store.GrabImported || !sw.has(sw.old.InfoHash) || discarded[g.ReleaseID] {
			t.Errorf("the old one = %s", g.State)
		}
		sw.svc.UpgradeMinFree = 0
		if res := sw.upgrade(t); res.Status != UpgradeNone {
			t.Errorf("searched again: %+v, want nothing to replace with", res)
		}
	}
	t.Run("seven days", func(t *testing.T) {
		sw, e1, e2 := startedGroup(t)
		before := sw.snap(t)
		sw.arrives(t, e1, "E01")
		sw.now = sw.now.Add(GroupWait - time.Hour)
		sw.check(t)
		if g := sw.byTitle(t, e1.Title); g.State != store.GrabCompleted {
			t.Fatalf("before the end of the wait = %s", g.State)
		}
		sw.now = sw.now.Add(2 * time.Hour)
		sw.check(t)
		check(t, sw, before, e1, e2)
	})
	t.Run("one closed", func(t *testing.T) {
		sw, e1, e2 := startedGroup(t)
		before := sw.snap(t)
		g := sw.byTitle(t, e1.Title)
		if err := sw.st.SetGrabState(ctx, g.ID, store.GrabStalled); err != nil {
			t.Fatal(err)
		}
		if closed, err := sw.svc.CloseUpgrade(ctx, sw.req.ID, g.ID); err != nil || !closed {
			t.Fatalf("CloseUpgrade = %v, %v", closed, err)
		}
		check(t, sw, before, e1, e2)
	})
	t.Run("without all the episodes", func(t *testing.T) {
		sw := newShowWorld(t, upFour, map[string]int{"Serie Finta - S01E01-E04.mkv": 1})
		a, b := up1080("E01E02"), up1080("E03E04")
		sw.results = []indexer.Release{a, b}
		if res := sw.upgrade(t); res.Status != UpgradeSent {
			t.Fatalf("result = %+v", res)
		}
		before := sw.snap(t)
		sw.arrives(t, a, "E01", "E02")
		sw.arrives(t, b, "E03") // no episode 4
		check(t, sw, before, a, b)
	})
}

// Only some of the episodes have a better release: nothing is sent.
func TestNoGroupWithoutEveryEpisode(t *testing.T) {
	t.Parallel()
	sw := newShowWorld(t, upDouble, map[string]int{"Serie Finta - S01E01-E02.mkv": 1})
	low := rel("Serie.Finta.S01E02.720p.WEB-DL.x264.ITA-GRP", gib, 10)
	sw.results = []indexer.Release{up1080("E01"), low, up1080("E02E03")}
	if res := sw.upgrade(t); res.Status != UpgradeNone {
		t.Errorf("result = %+v, want none", res)
	}
	sw.untouched(t)
	if len(sw.qbt.added) != 0 {
		t.Errorf("sent %v", sw.qbt.added)
	}
}

// The downloader refuses the second: the first does not stay, and nothing is
// recorded. The free space is asked for all of them together.
func TestAGroupIsSentWholeOrNotAtAll(t *testing.T) {
	t.Parallel()
	t.Run("one refused", func(t *testing.T) {
		sw := newShowWorld(t, upDouble, map[string]int{"Serie Finta - S01E01-E02.mkv": 1})
		sw.results = []indexer.Release{up1080("E01"), up1080("E02")}
		n := 0
		sw.qbt.beforeAdd = func() {
			if n++; n == 2 {
				sw.qbt.AddErr = download.ErrRejected
			}
		}
		if res := sw.upgrade(t); res.Status != UpgradeNotDone {
			t.Errorf("result = %+v, want not done", res)
		}
		grabs, _ := sw.st.Grabs(ctx, sw.req.ID)
		if len(grabs) != 1 || len(sw.qbt.Entries) != 1 {
			t.Errorf("grabs %+v, torrents %d; want the old one alone", grabs, len(sw.qbt.Entries))
		}
	})
	t.Run("space", func(t *testing.T) {
		sw := newShowWorld(t, upDouble, map[string]int{"Serie Finta - S01E01-E02.mkv": 1})
		sw.results = []indexer.Release{up1080("E01"), up1080("E02")}
		sw.svc.UpgradeMinFree, sw.svc.FreeSpace = 10*gib, func(string) (int64, error) { return 13 * gib, nil } // room for one of 2 GiB, not for two
		if res := sw.upgrade(t); res.Status != UpgradePostponed || len(sw.qbt.added) != 0 {
			t.Errorf("result = %+v, sent %v; want postponed", res, sw.qbt.added)
		}
	})
}

// For the ceilings a group is one replacement: one under way, one of the two
// of a day; complete and waiting for the others it holds no place.
func TestAGroupIsOneReplacementForTheCeilings(t *testing.T) {
	t.Parallel()
	sw, e1, _ := startedGroup(t)
	room := func() bool {
		ok, _, err := sw.svc.upgradeRoom(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return ok
	}
	if room() {
		t.Error("room for another with a group under way")
	}
	sw.arrives(t, e1, "E01")
	e2 := sw.byTitle(t, up1080("E02").Title)
	if err := sw.st.SetGrabState(ctx, e2.ID, store.GrabStalled); err != nil {
		t.Fatal(err)
	}
	if !room() {
		t.Error("no room: the group counts as two, or its waiting release as one under way")
	}
	if _, err := sw.st.AddGrab(ctx, store.Grab{RequestID: sw.req.ID, Season: 2, Episode: 1, ReleaseID: "x", InfoHash: hashOf("x"), Title: "Serie.Finta.S02E01.1080p", Method: MethodUpgrade, State: store.GrabImported}); err != nil {
		t.Fatal(err)
	}
	if room() {
		t.Error("room for a third in a day")
	}
}

func TestPickGroup(t *testing.T) {
	t.Parallel()
	c := func(eps ...int) groupCandidate { return groupCandidate{d: scoring.Decision{}, eps: eps} }
	for _, x := range []struct {
		name  string
		cands []groupCandidate
		eps   []int
		want  string
	}{
		{"two alone", []groupCandidate{c(2), c(1)}, []int{1, 2}, "[1] [2]"},
		{"two doubles before four alone", []groupCandidate{c(1), c(2), c(3), c(4), c(1, 2), c(3, 4)}, []int{1, 2, 3, 4}, "[1 2] [3 4]"},
		{"one alone and a triple", []groupCandidate{c(2, 3, 4), c(1)}, []int{1, 2, 3, 4}, "[1] [2 3 4]"},
		{"one is missing", []groupCandidate{c(1), c(3)}, []int{1, 2, 3}, ""},
		{"they overlap", []groupCandidate{c(1, 2), c(2, 3)}, []int{1, 2, 3}, ""},
		{"one that holds them all is no group", []groupCandidate{c(1, 2)}, []int{1, 2}, ""},
	} {
		var got []string
		for _, g := range pickGroup(x.cands, x.eps) {
			got = append(got, fmt.Sprint(g.eps))
		}
		if strings.Join(got, " ") != x.want {
			t.Errorf("%s: %v, want %s", x.name, got, x.want)
		}
	}
}
