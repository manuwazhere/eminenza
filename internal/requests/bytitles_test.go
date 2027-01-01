package requests

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/store"
)

// untitledFile is a file whose name has a number and no title.
func untitledFile(number, real int) namedFile {
	f := numbered(number, real)
	f.name = f.name[:len("Serie.Finta.S01E00")] + ".mkv"
	return f
}

// One file alone with the title of another episode, word for word, stops the
// import (message 560, 1); a title that two files have is the slip of who wrote
// it, and does not.
func TestOneFileWithTheTitleOfAnotherIsEnough(t *testing.T) {
	t.Parallel()
	w := newNamedWorld(t, 6, 6)
	w.tmdbTitled(t, true)
	w.put(t, "Serie.Finta.S01.1080p.WEB-DL.x264.ITA-O", []namedFile{numbered(1, 1), numbered(2, 2), numbered(3, 6), numbered(4, 4), numbered(5, 5)}, false)
	w.round(t, true)
	w.arrive(t)
	if g := w.grabOf(t, "O"); !TitlesApart(g.Note) {
		t.Errorf("the download is %s, %q", g.State, g.Note)
	}
	w.right(t)
}

// What «Importa secondo i titoli» does of the files that the numbers alone lost,
// or whose place was taken (message 560, 2).
func TestByTheTitlesNoFileIsLost(t *testing.T) {
	t.Parallel()
	const title = "Serie.Finta.S01.1080p.WEB-DL.x264.ITA-O"
	for _, c := range []struct {
		name  string
		files []namedFile
		has   string
	}{
		{"a file without a title, where the others leave it a place", []namedFile{numbered(1, 1), numbered(2, 2), numbered(4, 3), untitledFile(5, 4), numbered(6, 5)}, "1-5"},
		{"a number that TMDB does not have", []namedFile{numbered(1, 1), numbered(3, 2), numbered(4, 3), numbered(5, 4), numbered(6, 5), numbered(7, 6)}, "1-6"},
		{"two in one, the number of the first", []namedFile{
			numbered(1, 1), {"Serie.Finta.S01E02.Le nozze & La lettera rubata.mkv", []int{2, 3}, 2}, numbered(3, 4), numbered(4, 5), numbered(5, 6)}, "1-6"},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := newNamedWorld(t, 6, 6)
			w.tmdbTitled(t, true)
			w.put(t, title, c.files, false)
			w.round(t, true)
			w.arrive(t)
			w.resolve(t, "O", FailedTitles)
			w.check(t)
			w.all(t, c.has)
			w.right(t)
		})
	}
}

// A file of which nothing says the episode stays in the torrent, out of what is
// saved, and the episode it might be is searched.
func TestByTheTitlesAFileNobodyKnows(t *testing.T) {
	t.Parallel()
	w := newNamedWorld(t, 6, 6)
	w.tmdbTitled(t, true)
	files := []namedFile{numbered(1, 6), numbered(2, 4), untitledFile(3, 2), numbered(4, 1), untitledFile(5, 3), numbered(6, 5)}
	w.put(t, "Serie.Finta.S01.1080p.WEB-DL.x264.ITA-O", files, false)
	w.round(t, true)
	w.arrive(t)
	w.resolve(t, "O", FailedTitles)
	rows, _, err := w.st.AbsoluteMap(ctx, w.req.ID, w.grabOf(t, "O").InfoHash)
	if err != nil || len(rows) != 4 || slices.ContainsFunc(rows, func(r store.MapRow) bool {
		return strings.Contains(r.Path, "S01E03") || strings.Contains(r.Path, "S01E05")
	}) {
		t.Errorf("saved %+v, %v", rows, err)
	}
	w.check(t)
	w.all(t, "1, 4-6")
	w.right(t)
	if st := w.states(t); st[2] == store.StateSent || st[3] == store.StateSent {
		t.Errorf("states %v: the 2 and the 3 are to be searched", st)
	}
}

// Of a pack chosen by hand for an episode, whose file has its own title, the
// other files are nobody's business.
func TestAPackChosenForAnEpisodeInItsPlace(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name string
		own  namedFile
		stop bool
	}{
		{"its own title", numbered(2, 2), false},
		{"no title", untitledFile(2, 2), true},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := newNamedWorld(t, 6, 6)
			w.tmdbTitled(t, true)
			plan, err := w.adoptPlan(t, "Serie.Finta.S01.1080p.ITA-H", &AdoptTarget{Season: 1, Episodes: []int{2}})
			if err != nil {
				t.Fatal(err)
			}
			w.files[plan.InfoHash] = []namedFile{numbered(1, 3), c.own, numbered(3, 1), numbered(4, 5)}
			if _, err := w.svc.Adopt(ctx, plan); err != nil {
				t.Fatal(err)
			}
			w.arrive(t)
			if g := w.grabOf(t, "H"); TitlesApart(g.Note) != c.stop {
				t.Errorf("the download is %s, %q; want it stopped: %v", g.State, g.Note, c.stop)
			}
			if !c.stop {
				w.all(t, "2")
			}
		})
	}
}

// Two files changed places and their titles say it; two others did too, with
// titles translated in another way. These keep their number, and the plan tells
// them apart: nothing says they are right (review 571, 3.8).
func TestTheNumbersKeptByTheTitlesAreToBeChecked(t *testing.T) {
	t.Parallel()
	w := newNamedWorld(t, 5, 5)
	w.tmdbTitled(t, true)
	w.put(t, "Serie.Finta.S01.1080p.WEB-DL.x264.ITA-O", []namedFile{numbered(1, 2), numbered(2, 1),
		{"Serie.Finta.S01E03.Visita.a.sorpresa.mkv", []int{4}, 1}, {"Serie.Finta.S01E04.Posta.trafugata.mkv", []int{3}, 1}, numbered(5, 5)}, false)
	w.round(t, true)
	w.arrive(t)
	plan, err := w.svc.PlanFailed(ctx, w.req.ID, w.grabOf(t, "O").ID, FailedTitles)
	if err != nil || plan.Problem != "" {
		t.Fatalf("plan: %v, %q", err, plan.Problem)
	}
	var got []string
	for _, r := range plan.Match.Plan.Best.Rows {
		got = append(got, fmt.Sprintf("%d %s", r.First, r.Status))
	}
	if want := "1 mismatch, 2 mismatch, 3 unsaid, 4 unsaid, 5 ok"; strings.Join(got, ", ") != want {
		t.Errorf("the plan has %s, want %s", strings.Join(got, ", "), want)
	}
}
