package requests

import (
	"fmt"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/release"
	"github.com/manuwazhere/eminenza/internal/schedule"
	"github.com/manuwazhere/eminenza/internal/scoring"
	"github.com/manuwazhere/eminenza/internal/store"
)

// The episode 1 is of a person; a 2160p pack of 3 episodes of 40 GiB gives the
// other two only. What is lighter by a quarter is so than these 80 GiB, not than
// the 120 of the pack: 88 GiB are not, 58 are.
func TestLighterThanWhatThePackPutInTheLibrary(t *testing.T) {
	t.Parallel()
	for gib, want := range map[float64]bool{44: false, 29: true} {
		w := newNamedWorld(t, 3, 3)
		w.svc.Bands = func(string) schedule.Policy { return WaitBands }
		w.svc.NoAutoUpgrade = true
		w.st.SetClock(func() time.Time { return w.now })
		if err := w.st.SetQuality(ctx, w.req.ID, 2160); err != nil {
			t.Fatal(err)
		}
		statuses := func(silent bool) {
			w.ix.statuses = []indexer.Status{{Indexer: "fake", Planned: 1, Done: 1}, {Indexer: "MagnetoDue", Planned: 1, Done: 1}}
			if silent {
				w.ix.statuses[1] = indexer.Status{Indexer: "MagnetoDue", Planned: 1, Timeout: time.Minute}
			}
		}
		files := func(first, last int, gib float64) (out []namedFile) {
			for e := first; e <= last; e++ {
				out = append(out, namedFile{fmt.Sprintf("Serie.Finta.S01E%02d.mkv", e), []int{e}, gib})
			}
			return out
		}
		w.takeHand(t, w.put(t, "Serie.Finta.S01E01.2160p.WEB-DL.x265.ITA-HAND", files(1, 1, 10), false), 1)
		w.arrive(t)
		w.site = nil
		statuses(true)
		w.put(t, "Serie.Finta.S01.2160p.WEB-DL.x265.ITA-PACK", files(1, 3, 40), false)
		if _, err := w.svc.Process(ctx, w.req.ID, false); err != nil {
			t.Fatal(err)
		}
		w.arrive(t)
		old := w.grabOf(t, "PACK")
		if old.State != store.GrabPartial || !old.SearchedAgain() {
			t.Fatalf("setup: the pack is %s %q, silent %q", old.State, old.Note, old.Silent)
		}
		statuses(false)
		w.put(t, "Serie.Finta.S01E02-E03.2160p.WEB-DL.x265.ITA-NEXT", files(2, 3, gib), false)
		w.now = w.now.Add(time.Hour)
		res, err := w.svc.UpgradeItem(ctx, w.req.ID, 1, 2)
		if err != nil {
			t.Fatal(err)
		}
		if sent := res.Status == UpgradeSent; sent != want {
			t.Errorf("two episodes of %v GiB for 80 GiB in the library: sent %v (%s %q), want %v", gib, sent, res.Status, res.Note, want)
		}
	}
}

// What a download put in the library is the sum of its files; without them, or
// with one of unknown size, the weight of the release.
func TestTheWeightInTheLibrary(t *testing.T) {
	t.Parallel()
	g := store.Grab{ID: 7, Size: 120}
	of := func(grab int64, size int64) store.Import { return store.Import{GrabID: grab, Size: size} }
	for _, c := range []struct {
		name    string
		imports []store.Import
		want    int64
	}{
		{"none", nil, 120},
		{"of another", []store.Import{of(8, 40)}, 120},
		{"some episodes", []store.Import{of(7, 40), of(8, 10), of(7, 41)}, 81},
		{"one unknown", []store.Import{of(7, 40), of(7, 0)}, 120},
	} {
		if got := inLibrary(g, c.imports); got != c.want {
			t.Errorf("%s: %d, want %d", c.name, got, c.want)
		}
	}
}

// The same for a pack that takes the place of a whole season: its downloads
// weigh what they gave.
func TestAPackIsLighterThanWhatTheSeasonPutInTheLibrary(t *testing.T) {
	t.Parallel()
	old := store.Grab{ID: 1, Season: 1, Title: "Serie.Finta.S01.2160p.WEB-DL.x265.ITA-A", Size: 120, State: store.GrabPartial, Silent: []string{"x"}}
	for size, want := range map[int64]bool{88: false, 60: true} {
		title := "Serie.Finta.S01.2160p.WEB-DL.x265.ITA-B"
		d := scoring.Decision{ID: "b", Name: title, Size: size, Info: release.Parse(title)}
		if !d.Accepted() {
			t.Fatalf("setup: %+v", d)
		}
		u := upgradeAmong{old: old, grabs: []store.Grab{old}, imports: []store.Import{{GrabID: 1, Season: 1, Episode: 2, Size: 40}, {GrabID: 1, Season: 1, Episode: 3, Size: 40}}, show: true}
		if got := u.wholeSeason(&retrying{heavy: true, over: true}, []scoring.Decision{d}) != nil; got != want {
			t.Errorf("a pack of %d for 80 in the library: taken %v, want %v", size, got, want)
		}
	}
}
