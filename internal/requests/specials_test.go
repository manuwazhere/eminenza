package requests

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/store"
)

// The specials beside the episodes of a pack (message 566): the season comes in
// whole, they stay in the torrent, and nothing says a word of them.

// packWithSpecials are the files of a pack of the season with three specials: one
// as long as a film, one with the number of an episode, one in its folder.
func packWithSpecials(eps ...int) []namedFile {
	return append([]namedFile{{"Serie.Finta.S00E01.Speciale.di.Natale.mkv", nil, 7}, {"Serie.Finta.S00E02.mkv", nil, 0.1}, {"Season 00/Ep. 03.mkv", nil, 1}}, episodeFiles(eps...)...)
}

// quiet checks that the specials are in no file of the library, and in no note,
// event or warning.
func (w *namedWorld) quiet(t *testing.T, warnings ...string) {
	t.Helper()
	says := func(what, s string) {
		if strings.Contains(s, "S00") || strings.Contains(s, "Season 00") || strings.Contains(s, "Speciale") {
			t.Errorf("%s: %q", what, s)
		}
	}
	for _, s := range warnings {
		says("a warning", s)
	}
	grabs, _ := w.st.Grabs(ctx, w.req.ID)
	for _, g := range grabs {
		says("a note", g.Note)
	}
	events, _ := w.st.Events(ctx, w.req.ID)
	for _, e := range events {
		says("an event", e.Message)
	}
	imports, _ := w.st.Imports(ctx, w.req.ID)
	for _, im := range imports {
		says("a file of the library", im.Source)
	}
	w.right(t)
}

func TestAPackWithSpecialsComesInWhole(t *testing.T) {
	t.Parallel()
	for _, how := range []string{"torrent", "magnet", "by hand"} {
		t.Run(how, func(t *testing.T) {
			u := &undoWorld{namedWorld: newNamedWorld(t, 6, 6)}
			title := fmt.Sprintf(undoTitle, "", "S")
			var warnings []string
			if how == "by hand" {
				title = strings.Replace(title, "ITA", "ENG", 1) // the search does not take it by itself
			}
			r := u.put(t, title, packWithSpecials(1, 2, 3, 4, 5, 6), how == "magnet")
			u.search(t)
			if how == "by hand" {
				plan, err := u.svc.PlanChoose(ctx, ChooseRequest{RequestID: u.req.ID, Season: 1, Episode: 0, ReleaseID: r.ID(), Replace: true, Override: true, Target: &AdoptTarget{Season: 1}})
				if err != nil {
					t.Fatal(err)
				}
				if _, err := u.svc.Adopt(ctx, plan); err != nil {
					t.Fatal(err)
				}
				warnings = plan.Warnings
				if len(plan.Imports) != 6 {
					t.Errorf("the plan imports %q", plan.Imports)
				}
			}
			u.known(t, true)
			u.check(t)
			u.check(t)
			if g := u.of(t, "S"); g.State != store.GrabDownloading || !slices.Equal(g.Gives, []int{1, 2, 3, 4, 5, 6}) {
				t.Errorf("on its way it is %s and gives %v", g.State, g.Gives)
			}
			u.justArrived(t, "S")
			u.check(t)
			u.check(t)
			if g := u.of(t, "S"); g.State != store.GrabImported || !u.has(g.InfoHash) {
				t.Errorf("it is %s %q", g.State, g.Note)
			}
			u.all(t, "1-6")
			u.quiet(t, warnings...)
		})
	}
}

// One that lacks an episode with the number of a special: the special is not
// taken for it, and it is searched.
func TestASpecialIsNotTheEpisodeOfItsNumber(t *testing.T) {
	t.Parallel()
	u := &undoWorld{namedWorld: newNamedWorld(t, 6, 6)}
	u.put(t, fmt.Sprintf(undoTitle, "", "S"), packWithSpecials(2, 3, 4, 5, 6), true)
	u.search(t)
	u.known(t, true)
	u.check(t)
	u.justArrived(t, "S")
	u.check(t)
	u.check(t)
	u.all(t, "2-6")
	if st := u.states(t); st[1] != store.StateRequested {
		t.Errorf("the episode 1 is %s, want it searched", st[1])
	}
	u.right(t)
}

// The automatic replacement takes a pack with specials, as any other.
func TestAnUpgradeWithSpecialsIsImported(t *testing.T) {
	t.Parallel()
	for _, magnet := range []bool{true, false} {
		for _, atOnce := range []bool{true, false} {
			u := newUndoWorld(t, 1, 6)
			u.put(t, fmt.Sprintf(undoTitle, "", "S"), packWithSpecials(1, 2, 3, 4, 5, 6), magnet)
			if res := u.up(t); res.Status != UpgradeSent {
				t.Fatalf("%s %q, want sent", res.Status, res.Note)
			}
			if !atOnce {
				u.rounds(t)
			}
			u.justArrived(t, "S")
			u.rounds(t)
			if g, o := u.of(t, "S"), u.grabNow(t, u.old.ID); g.State != store.GrabImported || o.State != store.GrabReplaced {
				t.Errorf("magnet %v, at once %v: it is %s %q, the old one %s", magnet, atOnce, g.State, g.Note, o.State)
			}
			u.all(t, "1-6")
			u.quiet(t)
		}
	}
}

// A release chosen by hand with seasons that are not of the request and one file
// in the place of many: the plan says it, whatever else its files are.
func TestAChoiceWithOtherSeasonsStillSaysOneFileForMany(t *testing.T) {
	t.Parallel()
	u := newUndoWorld(t, 1, 6)
	r := u.put(t, fmt.Sprintf(undoTitle, "", "U"), []namedFile{{"Serie.Finta.S01E01-E06.mkv", []int{1, 2, 3, 4, 5, 6}, 6}, {"Serie.Finta.S02E01.mkv", nil, 1}}, false)
	if res := u.up(t); res.Status != UpgradeNone {
		t.Fatalf("%s %q, want nothing sent", res.Status, res.Note)
	}
	e, _, _ := LibraryEpisode(ctx, u.st, u.old)
	plan, err := u.svc.PlanChoose(ctx, ChooseRequest{RequestID: u.req.ID, Season: 1, Episode: e, ReleaseID: r.ID(), Replace: true, Override: true, Target: &AdoptTarget{Season: 1}})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(plan.Warnings, func(s string) bool { return strings.HasPrefix(s, "un file solo (") }) {
		t.Errorf("warnings %q, want the one of the file", plan.Warnings)
	}
}

// Files with a number only are matched with TMDB as if the specials that say S00
// were not there: by itself, with titles or without, and from «Risolvi…» when a
// person has to confirm it (message 568, 2).
func TestSpecialsBesideNumbersOnly(t *testing.T) {
	t.Parallel()
	numbers := func(titled bool, order ...int) (out []namedFile) {
		for i, e := range order {
			name := fmt.Sprintf("%02d.mkv", i+1)
			if titled {
				name = fmt.Sprintf("%02d - %s.mkv", i+1, plainTitles[e-1])
			}
			out = append(out, namedFile{name, []int{e}, 1})
		}
		return append(out, namedFile{"Serie.Finta.S00E01.Speciale.mkv", nil, 7}, namedFile{"0x02.mkv", nil, 0.1})
	}
	for _, titled := range []bool{true, false} {
		for _, magnet := range []bool{true, false} {
			t.Run(fmt.Sprintf("by itself, titles %v, magnet %v", titled, magnet), func(t *testing.T) {
				u := &undoWorld{namedWorld: newNamedWorld(t, 6, 6)}
				u.titled(6)
				u.put(t, fmt.Sprintf(undoTitle, "", "S"), numbers(titled, 1, 2, 3, 4, 5, 6), magnet)
				u.search(t)
				u.rounds(t)
				if g := u.of(t, "S"); g.State != store.GrabDownloading || !slices.Equal(g.Gives, []int{1, 2, 3, 4, 5, 6}) {
					t.Errorf("on its way it is %s %q and gives %v", g.State, g.Note, g.Gives)
				}
				u.justArrived(t, "S")
				u.rounds(t)
				if g := u.of(t, "S"); g.State != store.GrabImported {
					t.Errorf("it is %s %q", g.State, g.Note)
				}
				u.all(t, "1-6")
				u.quiet(t)
			})
		}
	}
	t.Run("to be confirmed", func(t *testing.T) {
		w := newNamedWorld(t, 6, 6)
		w.titled(6)
		files := numbers(true, 1, 2, 3, 4, 5, 6)
		files[0].name, files[1].name = "01 - La fuga.mkv", "02 - Il pilota.mkv" // the titles are wrong, the numbers right
		if _, ok := w.linked(t, "Serie.Finta.S01.1080p.WEB-DL.x264.ITA-H", files); !ok {
			t.Fatal("not linked")
		}
		w.arrive(t)
		w.svc.MatchPending(ctx)
		g := w.grabOf(t, "H")
		if g.State != store.GrabImportFailed || !awaitsConfirmation(g.Note) {
			t.Fatalf("complete: %s %q", g.State, g.Note)
		}
		plan, err := w.svc.PlanFailed(ctx, w.req.ID, g.ID, FailedMatch)
		if err != nil || plan.Problem != "" || plan.Match == nil || plan.Match.Files != 6 {
			t.Fatalf("plan: %+v, %q, %v", plan.Match, plan.Problem, err)
		}
		if _, err := w.svc.DoFailed(ctx, plan); err != nil {
			t.Fatal(err)
		}
		w.check(t)
		if g := w.grabOf(t, "H"); g.State != store.GrabImported {
			t.Errorf("confirmed: %s %q", g.State, g.Note)
		}
		w.all(t, "1-6")
		w.quiet(t)
	})
	t.Run("the folder of the specials with numbers too", func(t *testing.T) {
		w := newNamedWorld(t, 6, 6)
		w.titled(6)
		files := append(numbers(true, 1, 2, 3, 4, 5, 6)[:6], namedFile{"Season 00/01 - Speciale.mkv", nil, 1})
		if _, ok := w.linked(t, "Serie.Finta.S01.1080p.WEB-DL.x264.ITA-H", files); !ok {
			t.Fatal("not linked")
		}
		w.arrive(t)
		w.svc.MatchPending(ctx)
		if g := w.grabOf(t, "H"); g.State != store.GrabImportFailed {
			t.Errorf("it is %s %q, want it to ask", g.State, g.Note)
		}
	})
}
