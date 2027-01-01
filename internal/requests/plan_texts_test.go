package requests

import (
	"slices"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/store"
)

// «Usa questa» of a pack from the list of an episode says what its files have, and that
// only that episode is taken (message 608, 3.4).
func TestAPackChosenForOneEpisodeSaysWhatItHas(t *testing.T) {
	t.Parallel()
	w := newNamedWorld(t, 6, 6)
	w.tmdbTitled(t, true)
	files := []namedFile{numbered(1, 1), numbered(2, 2), numbered(3, 3), numbered(4, 4), numbered(5, 5), numbered(6, 6)}
	r := w.put(t, "Serie.Finta.S01.1080p.WEB-DL.x264.ITA-U", files, false)
	if err := w.st.ReplaceFound(ctx, w.req.ID, 1, 2, []store.FoundRelease{{ReleaseID: r.ID(), InfoHash: r.InfoHash, Status: store.FoundAccepted, Title: r.Title, Size: r.Size, FoundAt: w.now}}); err != nil {
		t.Fatal(err)
	}
	plan, err := w.svc.PlanChoose(ctx, ChooseRequest{RequestID: w.req.ID, Season: 1, Episode: 2, ReleaseID: r.ID(), Replace: true})
	if err != nil {
		t.Fatal(err)
	}
	all := []int{1, 2, 3, 4, 5, 6}
	if in := plan.Inside; !slices.Equal(in.Episodes, all) || !slices.Equal(in.Gives, all) || !slices.Equal(in.Takes, []int{2}) || len(in.Lacks) != 0 {
		t.Errorf("inside %+v", *in)
	}
	if len(plan.Imports) != 1 {
		t.Errorf("what is imported changed: %q", plan.Imports)
	}
}

// An episode that is not out, or with no date on TMDB, is neither there nor coming
// (message 608, 3.10).
func TestAnEpisodeNotOutIsNotSaidToBeThere(t *testing.T) {
	t.Parallel()
	for _, dated := range []bool{false, true} {
		w := newNamedWorld(t, 4, 2)
		var date time.Time
		if dated {
			date = w.now.AddDate(0, 0, 20)
		}
		eps, err := w.st.Episodes(ctx, w.req.ID)
		if err != nil {
			t.Fatal(err)
		}
		for i := range eps {
			if eps[i].Episode > 2 {
				eps[i].AirDate = date
			}
		}
		if err := w.st.ReplaceSeason(ctx, w.req.ID, 1, w.now, eps, w.now); err != nil {
			t.Fatal(err)
		}
		r := w.season(t, "E03", "1080p", "U", 3, 3)
		if err := w.st.ReplaceFound(ctx, w.req.ID, 1, 3, []store.FoundRelease{{ReleaseID: r.ID(), InfoHash: r.InfoHash, Status: store.FoundAccepted, Title: r.Title, Size: r.Size, FoundAt: w.now}}); err != nil {
			t.Fatal(err)
		}
		plan, err := w.svc.PlanChoose(ctx, ChooseRequest{RequestID: w.req.ID, Season: 1, Episode: 3, ReleaseID: r.ID(), Replace: true})
		if err != nil {
			t.Fatal(err)
		}
		in := *plan.Inside
		said := in.NoDate
		if dated {
			said = in.NotOut
		}
		if !slices.Equal(said, []int{3}) || len(in.NoDate)+len(in.NotOut) != 1 || len(in.Gives) != 0 {
			t.Errorf("dated %t: %+v", dated, in)
		}
	}
}

// What is missing «e si continua a cercare» is of the seasons of the request
// (message 608, 3.11).
func TestWhatIsStillSearchedIsOfTheRequest(t *testing.T) {
	t.Parallel()
	e := duckPart(t, "DuckTales ITA 1080p", 60, 70, nil)
	e.check(t)
	plan, err := e.svc.PlanFailed(ctx, e.req.ID, e.grab.ID, FailedMatch)
	if err != nil {
		t.Fatal(err)
	}
	if plan.Match == nil {
		t.Fatalf("problem %q", plan.Problem)
	}
	items, err := e.st.Items(ctx, e.req.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range plan.Match.Lacks {
		if !slices.ContainsFunc(items, func(it store.Item) bool { return it.Season == l.Season }) {
			t.Errorf("%d episodes of the season %d are said to be searched, and it is not in the request", len(l.Episodes), l.Season)
		}
	}
}

// A video with no number is named among those left in the torrent, and only it
// (message 608, 3.12).
func TestAVideoWithNoNumberIsNamed(t *testing.T) {
	t.Parallel()
	w := newNamedWorld(t, 4, 4)
	w.tmdbTitled(t, true)
	const loose = "Serie Finta - Un ospite inatteso.mkv"
	files := []namedFile{numbered(1, 2), numbered(2, 1), numbered(3, 3), {loose, []int{4}, 1}}
	w.put(t, "Serie.Finta.S01.1080p.WEB-DL.x264.ITA-O", files, false)
	w.round(t, true)
	w.arrive(t)
	for _, action := range []FailedAction{FailedTitles, FailedNumbers} {
		plan, err := w.svc.PlanFailed(ctx, w.req.ID, w.grabOf(t, "O").ID, action)
		if err != nil || plan.Problem != "" || plan.Match == nil {
			t.Fatalf("%s: %v, %q", action, err, plan.Problem)
		}
		m := plan.Match
		if len(m.Unnumbered) != 1 || !slices.Contains([]string{loose, "Serie.Finta.S01.1080p.WEB-DL.x264.ITA-O/" + loose}, m.Unnumbered[0]) || len(m.Plan.Best.Rows)+len(m.Unknown) != 3 {
			t.Errorf("%s: unnumbered %q, unknown %q, %d rows", action, m.Unnumbered, m.Unknown, len(m.Plan.Best.Rows))
		}
	}
}

// Only what is read changes: the note saved, new or of before, is known as it was.
func TestTheNoteOfAWaitDoesNotSayThatSomebodyChose(t *testing.T) {
	for _, n := range []string{replaceWaitingNote, replaceWaitingNoteLegacy} {
		if got := NoteText(n); got == n || !IsReplacementNote(n) {
			t.Errorf("%q is read as %q", n, got)
		}
	}
	for _, n := range []string{"", keptInLibraryNote, replaceUndoneNote, lackedOldNote} {
		if got := NoteText(n); got != n {
			t.Errorf("%q is read as %q", n, got)
		}
	}
}
