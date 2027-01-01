package requests

import (
	"fmt"
	"testing"

	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/store"
)

func (u *undoWorld) byHandAgain(t *testing.T, r indexer.Release) AdoptPlan {
	t.Helper()
	e, _, _ := LibraryEpisode(ctx, u.st, u.old)
	plan, err := u.svc.PlanChoose(ctx, ChooseRequest{RequestID: u.req.ID, Season: 1, Episode: e, ReleaseID: r.ID(), Replace: true, Override: true, Target: &AdoptTarget{Season: 1}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := u.svc.Adopt(ctx, plan); err != nil {
		t.Fatal(err)
	}
	return plan
}

// Finding 1.7: an undone upgrade chosen again by hand: before its torrent goes (in the
// client) and after it went (sent again) it must end the same way.
func TestRevivedUpgradeIsByHand(t *testing.T) {
	for _, c := range []struct {
		name        string
		first, last int
		files       []namedFile
		want        string
	}{
		{"one file for many", 1, 6, []namedFile{{"Serie.Finta.S01E01-E06.mkv", []int{1, 2, 3, 4, 5, 6}, 6}}, "1-6"},
		{"gives one more, lacks one", 2, 4, episodeFiles(1, 2, 3), "1-4"},
	} {
		for _, gone := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s, torrent gone %v", c.name, gone), func(t *testing.T) {
				u := newUndoWorld(t, c.first, c.last)
				r := u.put(t, fmt.Sprintf(undoTitle, "", "U"), c.files, true)
				if res := u.up(t); res.Status != UpgradeSent {
					t.Fatalf("%s %q", res.Status, res.Note)
				}
				u.known(t, true)
				u.check(t) // undone
				if g := u.of(t, "U"); g.State != store.GrabReplaced || !u.has(g.InfoHash) {
					t.Fatalf("not undone: %s %q", g.State, g.Note)
				}
				if gone {
					u.check(t) // the torrent goes
				}
				plan := u.byHandAgain(t, r)
				t.Logf("revive %+v", plan.Revive != nil && plan.Revive.How == ReviveInClient)
				u.justArrived(t, "U")
				u.rounds(t)
				g := u.of(t, "U")
				t.Logf("U is %s %s %q, library %s", g.Method, g.State, g.Note, episodeRanges(u.shown(t, 1)))
				if g.Method != MethodManual {
					t.Errorf("its method is %q, want %q", g.Method, MethodManual)
				}
				if !inTheLibrary(g) {
					t.Errorf("chosen by hand it is %s %q, want in the library", g.State, g.Note)
				}
				if got := episodeRanges(u.shown(t, 1)); got != c.want {
					t.Errorf("library %s, want %s", got, c.want)
				}
			})
		}
	}
}

// Finding 1.8: a magnet left for the names of its files and chosen again by hand while
// its torrent is still in the client is not left again.
func TestMagnetChosenAgainByHandStays(t *testing.T) {
	for _, gone := range []bool{true, false} {
		t.Run(fmt.Sprintf("torrent gone %v", gone), func(t *testing.T) {
			w := newNamedWorld(t, 6, 6)
			var files []namedFile
			for e := 1; e <= 6; e++ {
				files = append(files, namedFile{plainTitles[e-1] + ".mkv", []int{e}, 1})
			}
			r := w.put(t, "Serie.Finta.S01.1080p.WEB-DL.x264.ITA-M", files, true)
			w.search(t)
			w.known(t, true)
			w.check(t)
			m := func() store.Grab {
				grabs, _ := w.st.Grabs(ctx, w.req.ID)
				for _, g := range grabs {
					if g.InfoHash == r.InfoHash {
						return g
					}
				}
				t.Fatal("no M")
				return store.Grab{}
			}
			if g := m(); g.State != store.GrabReplaced || !w.has(g.InfoHash) {
				t.Fatalf("not left: %s %q", g.State, g.Note)
			}
			if gone {
				w.check(t)
			}
			plan, err := w.svc.PlanChoose(ctx, ChooseRequest{RequestID: w.req.ID, Season: 1, Episode: 0, ReleaseID: r.ID(), Replace: true, Override: true, Target: &AdoptTarget{Season: 1}})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := w.svc.Adopt(ctx, plan); err != nil {
				t.Fatal(err)
			}
			for range 3 {
				w.known(t, true)
				w.check(t)
			}
			if g := m(); g.State != store.GrabDownloading {
				t.Errorf("revived in the client %v: chosen by hand it is %s %s %q, in the client %v", plan.Revive.How == ReviveInClient, g.Method, g.State, g.Note, w.has(g.InfoHash))
			}
		})
	}
}
