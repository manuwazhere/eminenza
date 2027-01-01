package requests

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/absolute"
	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/release"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/tmdb"
)

// tmdbTitles are the titles TMDB gives to the episodes of the season of the
// test, from the first.
var tmdbTitles = []string{"Il pilota", "Le nozze", "La lettera rubata", "Un ospite inatteso", "Notte in bianco", "Il ponte sul fiume", "Vecchi rancori", "Cenere", "Doppio gioco"}

// tmdbTitled gives the episodes of the season their titles, read already or not.
func (w *namedWorld) tmdbTitled(t *testing.T, read bool) {
	t.Helper()
	f := w.svc.TMDB.(*fakeTMDB)
	sd := f.seasons[1]
	sd.Episodes = slices.Clone(sd.Episodes)
	titles := map[int][2]string{}
	for i := range sd.Episodes {
		sd.Episodes[i].Name = tmdbTitles[i]
		titles[i+1] = [2]string{tmdbTitles[i], ""}
	}
	f.seasons[1] = sd
	w.svc.TMDB = &groupsTMDB{fakeTMDB: f}
	if read {
		if err := w.st.SetTitles(ctx, w.req.ID, 1, titles); err != nil {
			t.Fatal(err)
		}
	}
}

// numbered is "S01E02 - Il ponte sul fiume.mkv" for (2, 6): the number and the
// episode it really is, whose title it has.
func numbered(number, real int) namedFile {
	return namedFile{fmt.Sprintf("Serie.Finta.S01E%02d.%s.mkv", number, strings.ReplaceAll(tmdbTitles[real-1], " ", ".")), []int{real}, 1}
}

// otherOrder is a pack of the season whose numbers are those of another order:
// the number i+1 is the episode order[i].
func (w *namedWorld) otherOrder(t *testing.T, group, quality string, magnet bool, order ...int) indexer.Release {
	t.Helper()
	var files []namedFile
	for i, e := range order {
		files = append(files, numbered(i+1, e))
	}
	return w.put(t, "Serie.Finta.S01."+quality+".WEB-DL.x264.ITA-"+group, files, magnet)
}

// resolve takes a way out of the failed import of a group.
func (w *namedWorld) resolve(t *testing.T, group string, action FailedAction) FailedResult {
	t.Helper()
	plan, err := w.svc.PlanFailed(ctx, w.req.ID, w.grabOf(t, group).ID, action)
	if err != nil || plan.Problem != "" {
		t.Fatalf("plan: %v, problem %q", err, plan.Problem)
	}
	res, err := w.svc.DoFailed(ctx, plan)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func (w *namedWorld) right(t *testing.T) {
	t.Helper()
	if wrong := w.wrongFiles(t); len(wrong) > 0 {
		t.Errorf("wrong files: %s", strings.Join(wrong, "; "))
	}
}

// A pack in another order leaves the place to the next release, and is the last
// choice; then its import stops, and asks (message 556, 3).
func TestAPackInAnotherOrder(t *testing.T) {
	t.Parallel()
	for _, magnet := range []bool{false, true} {
		t.Run(fmt.Sprintf("another release, magnet %v", magnet), func(t *testing.T) {
			w := newNamedWorld(t, 4, 4)
			w.tmdbTitled(t, true)
			w.otherOrder(t, "O", "1080p", magnet, 2, 3, 1, 4)
			w.season(t, "", "720p", "P", 1, 4)
			w.round(t, true)
			w.round(t, true)
			w.arrive(t)
			w.arrive(t)
			if got, want := w.groups(t), map[bool]string{false: "P", true: "O P"}[magnet]; got != want {
				t.Errorf("sent %q, want %q", got, want)
			}
			events, _ := w.st.Events(ctx, w.req.ID)
			if told := slices.ContainsFunc(events, func(e store.Event) bool {
				return e.Kind == EventMagnetLeft && strings.Contains(e.Message, "i numeri e i titoli dei file sono di puntate diverse")
			}); told != magnet {
				t.Errorf("the event of the magnet left: %v, want %v", told, magnet)
			}
			w.all(t, "1-4")
			w.right(t)
		})
	}
	stopped := func(t *testing.T) *namedWorld {
		w := newNamedWorld(t, 4, 4)
		w.tmdbTitled(t, true)
		w.otherOrder(t, "O", "1080p", false, 2, 3, 1, 4)
		w.round(t, true)
		if got := w.states(t); got[0] != store.StateSent {
			t.Fatalf("states %v, want the season sent", got)
		}
		if items, _ := w.st.Items(ctx, w.req.ID); !strings.Contains(items[0].Note, "numeri e titoli dei file di puntate diverse") {
			t.Errorf("the note of the season: %q", items[0].Note)
		}
		w.arrive(t)
		g := w.grabOf(t, "O")
		if g.State != store.GrabImportFailed || !TitlesApart(g.Note) || !strings.Contains(g.Note, "in 3 file") || !strings.Contains(g.Note, "la S01E01 ha il titolo della S01E02") {
			t.Fatalf("the download is %s, %q; want it stopped for the titles", g.State, g.Note)
		}
		w.all(t, "")
		w.svc.MatchPending(ctx) // it is no matching to be made
		if again := w.grabOf(t, "O"); again.Note != g.Note || again.State != g.State {
			t.Errorf("a round made it %s, %q", again.State, again.Note)
		}
		ch, err := w.svc.ChoicesFailed(ctx, w.req.ID, g.ID)
		if err != nil {
			t.Fatal(err)
		}
		if len(ch.Choices) < 3 || ch.Choices[0] != (FailedChoice{Action: FailedTitles}) || ch.Choices[1] != (FailedChoice{Action: FailedNumbers}) || ch.Titles == nil || ch.Numbers == nil {
			t.Errorf("choices %+v", ch.Choices)
		}
		return w
	}
	t.Run("by the titles", func(t *testing.T) {
		w := stopped(t)
		w.resolve(t, "O", FailedTitles)
		w.check(t)
		w.all(t, "1-4")
		w.right(t)
		if _, how, err := w.st.AbsoluteMap(ctx, w.req.ID, w.grabOf(t, "O").InfoHash); err != nil || how != store.MapConfirmed {
			t.Errorf("the choice is saved %q, %v", how, err)
		}
	})
	t.Run("by the numbers", func(t *testing.T) {
		w := stopped(t)
		w.resolve(t, "O", FailedNumbers)
		w.check(t)
		w.all(t, "1-4")
		if wrong := w.wrongFiles(t); len(wrong) != 3 {
			t.Errorf("%d files by their number against the title, want 3: %v", len(wrong), wrong)
		}
	})
	t.Run("again", func(t *testing.T) {
		w := stopped(t)
		if _, err := w.svc.RetryImports(ctx, w.req.ID); err != nil {
			t.Fatal(err)
		}
		w.check(t)
		if g := w.grabOf(t, "O"); g.State != store.GrabImportFailed || !TitlesApart(g.Note) {
			t.Errorf("tried again as it was: %s, %q", g.State, g.Note)
		}
	})
}

// What does not stop an import: one slip among files that agree, titles not
// read yet, and what a person said.
func TestWhatTheTitlesDoNotStop(t *testing.T) {
	t.Parallel()
	t.Run("one slip", func(t *testing.T) {
		w := newNamedWorld(t, 4, 4)
		w.tmdbTitled(t, true)
		files := []namedFile{numbered(1, 1), numbered(2, 2), numbered(3, 3), numbered(4, 1)}
		files[3].eps = []int{4} // of who wrote it
		w.put(t, "Serie.Finta.S01.1080p.WEB-DL.x264.ITA-O", files, false)
		w.round(t, true)
		w.arrive(t)
		w.all(t, "1-4")
	})
	t.Run("titles not read", func(t *testing.T) {
		w := newNamedWorld(t, 4, 4)
		w.otherOrder(t, "O", "1080p", false, 2, 3, 1, 4)
		w.round(t, true)
		w.arrive(t)
		w.all(t, "1-4") // as before there were titles
	})
	t.Run("the word of the person", func(t *testing.T) {
		w := newNamedWorld(t, 6, 6)
		w.tmdbTitled(t, true)
		plan, err := w.adoptPlan(t, "Serie.Finta.S01E02.Il.ponte.sul.fiume.1080p.ITA-H", &AdoptTarget{Season: 1, Episodes: []int{6}})
		if err != nil {
			t.Fatal(err)
		}
		w.files[plan.InfoHash] = []namedFile{numbered(2, 6)}
		if _, err := w.svc.Adopt(ctx, plan); err != nil {
			t.Fatal(err)
		}
		w.arrive(t)
		w.all(t, "6")
		w.right(t)
	})
}

// A release of one episode with the title of another: not taken by itself, and
// told where the episode is.
func TestAnEpisodeWithTheTitleOfAnother(t *testing.T) {
	t.Parallel()
	single := func(t *testing.T, name string, magnet bool) *namedWorld {
		w := newNamedWorld(t, 6, 6)
		w.tmdbTitled(t, true)
		w.put(t, "Serie.Finta.S01E02."+name+"1080p.WEB-DL.x264.ITA-O", []namedFile{numbered(2, 6)}, magnet)
		w.round(t, true)
		return w
	}
	note := func(t *testing.T, w *namedWorld, e int) string {
		items, err := w.st.Items(ctx, w.req.ID)
		if err != nil {
			t.Fatal(err)
		}
		return items[slices.IndexFunc(items, func(it store.Item) bool { return it.Season == 1 && it.Episode == e })].Note
	}
	t.Run("the name says it", func(t *testing.T) {
		w := single(t, "Il.ponte.sul.fiume.", false)
		if got := w.groups(t); got != "" {
			t.Errorf("sent %q", got)
		}
		if n := note(t, w, 2); !strings.Contains(n, "il titolo è quello della S01E06") {
			t.Errorf("the note of the episode: %q", n)
		}
		found, err := w.st.Found(ctx, w.req.ID, 1, 2)
		if err != nil || len(found) != 1 || found[0].ReasonCode != "other_episode_title" || found[0].Reason != "il titolo è quello della S01E06" {
			t.Errorf("found %+v, %v", found, err)
		}
	})
	t.Run("the file says it", func(t *testing.T) {
		w := single(t, "", false)
		if got := w.groups(t); got != "" {
			t.Errorf("sent %q", got)
		}
		if n := note(t, w, 2); !strings.Contains(n, "la S01E02 ha il titolo della S01E06") {
			t.Errorf("the note of the episode: %q", n)
		}
	})
	t.Run("a magnet, and the titles", func(t *testing.T) {
		w := single(t, "", true)
		w.arrive(t)
		if g := w.grabOf(t, "O"); g.State != store.GrabImportFailed || !strings.Contains(g.Note, "il numero è della S01E02, ma il titolo è quello della S01E06") {
			t.Fatalf("the download is %s, %q", g.State, g.Note)
		}
		res := w.resolve(t, "O", FailedTitles)
		if !slices.Contains(res.Lines, "la puntata 2 torna da cercare") {
			t.Errorf("lines %q", res.Lines)
		}
		if st := w.states(t); st[2] != store.StateRequested || st[6] != store.StateSent || st[0] != store.StatePartial {
			t.Errorf("states %v, want the 2 to search and the 6 sent", st)
		}
		w.check(t)
		w.all(t, "6")
		w.right(t)
		if g := w.grabOf(t, "O"); g.State != store.GrabImported || !slices.Equal(GrabEpisodes(g), []int{6}) {
			t.Errorf("the download is %s of %v, %q", g.State, GrabEpisodes(g), g.Note)
		}
		for range 3 { // the same release is not taken again for the episode it is not
			w.round(t, true)
			w.arrive(t)
		}
		if got := w.groups(t); got != "O" {
			t.Errorf("sent %q, want only the first", got)
		}
		w.season(t, "E02", "1080p", "S", 2, 2)
		w.round(t, true)
		w.arrive(t)
		w.all(t, "2, 6")
		w.right(t)
	})
	t.Run("a magnet, and the numbers", func(t *testing.T) {
		w := single(t, "", true)
		w.arrive(t)
		w.resolve(t, "O", FailedNumbers)
		w.check(t)
		w.all(t, "2")
	})
	t.Run("the other is there", func(t *testing.T) {
		w := newNamedWorld(t, 6, 6)
		w.tmdbTitled(t, true)
		w.thereAs(t, 6, 6, "1080p", "T", "torrent")
		w.put(t, "Serie.Finta.S01E02.1080p.WEB-DL.x264.ITA-O", []namedFile{numbered(2, 6)}, true)
		w.round(t, true)
		w.arrive(t)
		id := w.grabOf(t, "O").ID
		ch, err := w.svc.ChoicesFailed(ctx, w.req.ID, id)
		if err != nil || len(ch.Choices) == 0 || ch.Choices[0].Unavailable != "la S01E06 c'è già" || ch.Choices[1].Unavailable != "" {
			t.Fatalf("choices %+v, %v", ch.Choices, err)
		}
		plan, err := w.svc.PlanFailed(ctx, w.req.ID, id, FailedTitles)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.svc.DoFailed(ctx, plan); !errors.Is(err, ErrFailedAction) {
			t.Errorf("confirmed all the same: %v", err)
		}
		w.all(t, "6")
	})
}

// Of a pack chosen by hand for an episode the file with its title is taken,
// whatever its number.
func TestAPackChosenForAnEpisodeInAnotherOrder(t *testing.T) {
	t.Parallel()
	w := newNamedWorld(t, 4, 4)
	w.tmdbTitled(t, true)
	plan, err := w.adoptPlan(t, "Serie.Finta.S01.1080p.ITA-H", &AdoptTarget{Season: 1, Episodes: []int{2}})
	if err != nil {
		t.Fatal(err)
	}
	w.files[plan.InfoHash] = []namedFile{numbered(1, 2), numbered(2, 3), numbered(3, 1), numbered(4, 4)}
	if _, err := w.svc.Adopt(ctx, plan); err != nil {
		t.Fatal(err)
	}
	w.arrive(t)
	if g := w.grabOf(t, "H"); !TitlesApart(g.Note) {
		t.Fatalf("the download is %s, %q", g.State, g.Note)
	}
	w.resolve(t, "H", FailedTitles)
	w.check(t)
	w.all(t, "2")
	w.right(t)
}

// Two files with the title of the same episode, in two languages, are not
// imported by the titles, and a way out of another failed import is not one of
// these.
func TestTheTitlesThatCannotBeFollowed(t *testing.T) {
	t.Parallel()
	w := newNamedWorld(t, 5, 5)
	w.tmdbTitled(t, true)
	titles := map[int][2]string{}
	for e := 1; e <= 5; e++ {
		titles[e] = [2]string{tmdbTitles[e-1], fmt.Sprint("The Original ", tmdbTitles[e+3])}
	}
	if err := w.st.SetTitles(ctx, w.req.ID, 1, titles); err != nil {
		t.Fatal(err)
	}
	second := namedFile{"Serie.Finta.S01E02." + strings.ReplaceAll(titles[3][1], " ", ".") + ".mkv", []int{3}, 1}
	w.put(t, "Serie.Finta.S01.1080p.WEB-DL.x264.ITA-O", []namedFile{numbered(1, 3), second}, false)
	w.round(t, true)
	w.arrive(t)
	g := w.grabOf(t, "O")
	plan, err := w.svc.PlanFailed(ctx, w.req.ID, g.ID, FailedTitles)
	if err != nil || !strings.Contains(plan.Problem, "due file sarebbero la S01E03") {
		t.Errorf("problem %q, %v", plan.Problem, err)
	}
	if plan, err = w.svc.PlanFailed(ctx, w.req.ID, g.ID, FailedNumbers); err != nil || plan.Problem != "" {
		t.Errorf("by the numbers: %q, %v", plan.Problem, err)
	}
	g.Note = "import non riuscito: altro"
	if err := w.st.UpdateGrab(ctx, g); err != nil {
		t.Fatal(err)
	}
	if _, err := w.svc.PlanFailed(ctx, w.req.ID, g.ID, FailedTitles); !errors.Is(err, ErrFailedAction) {
		t.Errorf("the plan for another failure: %v", err)
	}
}

// The first search of a request reads the titles of its season, and goes on when
// they cannot be read.
func TestTheFirstSearchReadsTheTitles(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name, lang, sent string
	}{
		{"read", "en", ""},
		{"not read", "xx", "O"},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := newNamedWorld(t, 6, 6)
			w.tmdbTitled(t, false)
			f := w.svc.TMDB.(*groupsTMDB)
			f.show.OriginalLanguage, f.en = c.lang, map[int]tmdb.Season{1: {Number: 1}}
			w.put(t, "Serie.Finta.S01E02.Il.ponte.sul.fiume.1080p.WEB-DL.x264.ITA-O", []namedFile{numbered(2, 6)}, false)
			if _, err := w.svc.ProcessItem(ctx, w.req.ID, 1, 2, false); err != nil {
				t.Fatal(err)
			}
			if got := w.groups(t); got != c.sent {
				t.Errorf("sent %q, want %q", got, c.sent)
			}
			eps, err := w.st.Episodes(ctx, w.req.ID)
			if err != nil || eps[1].TitlesRead != (c.sent == "") {
				t.Errorf("titles read %v, %v", eps[1].TitlesRead, err)
			}
		})
	}
}

// The choice is saved for the whole torrent: the other seasons of it go by it
// too, and an import of theirs stopped for the same goes on.
func TestTheTitlesOfAPackOfTwoSeasons(t *testing.T) {
	t.Parallel()
	w := newNamedWorld(t, 3, 3)
	w.tmdbTitled(t, true)
	second := map[int][2]string{1: {"Vecchi rancori", ""}, 2: {"Cenere", ""}, 3: {"Doppio gioco", ""}}
	var eps []store.Episode
	for e := 1; e <= 3; e++ {
		eps = append(eps, store.Episode{Season: 2, Episode: e, AirDate: w.now.AddDate(0, 0, -30)})
	}
	if err := w.st.ReplaceSeason(ctx, w.req.ID, 2, w.now, eps, w.now); err != nil {
		t.Fatal(err)
	}
	if err := w.st.SetTitles(ctx, w.req.ID, 2, second); err != nil {
		t.Fatal(err)
	}
	if err := w.st.SetItem(ctx, w.req.ID, 2, 0, store.StateSent, ""); err != nil {
		t.Fatal(err)
	}
	files := []namedFile{numbered(1, 2), numbered(2, 1), numbered(3, 3)}
	for i, e := range []int{8, 9, 7} { // 2x01 is Cenere, 2x02 Doppio gioco, 2x03 Vecchi rancori
		files = append(files, namedFile{fmt.Sprintf("Serie.Finta.S02E%02d.%s.mkv", i+1, strings.ReplaceAll(tmdbTitles[e-1], " ", ".")), []int{e - 6}, 1})
	}
	const title = "Serie.Finta.S01-S02.1080p.WEB-DL.x264.ITA-O"
	hash := w.partial(title)
	w.files[hash] = files
	for season := 1; season <= 2; season++ {
		if _, err := w.st.AddGrab(ctx, store.Grab{RequestID: w.req.ID, Season: season, ReleaseID: hash, InfoHash: hash, Title: title, Method: "torrent", Quality: "WEBDL-1080p"}); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.setAll(store.GrabDownloading); err != nil {
		t.Fatal(err)
	}
	w.arrive(t)
	grabs, _ := w.st.Grabs(ctx, w.req.ID)
	for _, g := range grabs {
		if g.State != store.GrabImportFailed || !TitlesApart(g.Note) {
			t.Fatalf("season %d: %s, %q", g.Season, g.State, g.Note)
		}
	}
	plan, err := w.svc.PlanFailed(ctx, w.req.ID, grabs[1].ID, FailedTitles)
	if err != nil || plan.Problem != "" || plan.Match.Files != 6 {
		t.Fatalf("plan %+v, %v", plan.Match, err)
	}
	if _, err := w.svc.DoFailed(ctx, plan); err != nil {
		t.Fatal(err)
	}
	w.check(t)
	w.all(t, "1-3")
	if got := episodeRanges(w.shown(t, 2)); got != "1-3" {
		t.Errorf("season 2 has %q", got)
	}
	w.right(t)
}

func (w *namedWorld) setAll(state store.GrabState) error {
	grabs, err := w.st.Grabs(ctx, w.req.ID)
	for _, g := range grabs {
		if err == nil {
			err = w.st.SetGrabState(ctx, g.ID, state)
		}
	}
	return err
}

// A special with the title of another becomes the download of that one, asked
// too, and the first is no more sent.
func TestASpecialWithTheTitleOfAnother(t *testing.T) {
	t.Parallel()
	w := newNamedWorld(t, 3, 3)
	w.tmdbTitled(t, true)
	specials := map[int][2]string{2: {"Dietro la maschera", ""}, 5: {"Speciale di Natale", ""}}
	if err := w.st.ReplaceSeason(ctx, w.req.ID, 0, w.now, []store.Episode{{Episode: 2, AirDate: w.now.AddDate(-1, 0, 0)}, {Episode: 5, AirDate: w.now.AddDate(-1, 0, 0)}}, w.now); err != nil {
		t.Fatal(err)
	}
	if err := w.st.SetTitles(ctx, w.req.ID, 0, specials); err != nil {
		t.Fatal(err)
	}
	for _, e := range []int{2, 5} {
		if err := w.st.SetItem(ctx, w.req.ID, 0, e, store.StateNotFound, ""); err != nil {
			t.Fatal(err)
		}
	}
	plan, err := w.adoptPlan(t, "Serie.Finta.S00E02.1080p.ITA-H", &AdoptTarget{Season: 0, Episodes: []int{2}, Kind: TargetSpecial})
	if err != nil {
		t.Fatal(err)
	}
	w.files[plan.InfoHash] = []namedFile{{"Serie.Finta.S00E02.Speciale.di.Natale.mkv", []int{5}, 1}}
	if _, err := w.svc.Adopt(ctx, plan); err != nil {
		t.Fatal(err)
	}
	w.arrive(t)
	if g := w.grabOf(t, "H"); !TitlesApart(g.Note) || !strings.Contains(g.Note, "S00E05") {
		t.Fatalf("the download is %s, %q", g.State, g.Note)
	}
	w.resolve(t, "H", FailedTitles)
	w.check(t)
	if got := episodeRanges(w.shown(t, 0)); got != "5" {
		t.Errorf("the specials in the library: %q, want 5", got)
	}
	items, _ := w.st.Items(ctx, w.req.ID)
	for _, it := range items {
		if it.Season == 0 && (it.State == store.StateSent) != (it.Episode == 5) {
			t.Errorf("S00E%02d is %s", it.Episode, it.State)
		}
	}
}

// saidTitles gives the episodes of the season these titles, on TMDB and saved,
// and a pack of all of them where the files 2 and 3 have changed places: the name
// of a file is its number and its title as wrote makes it.
func (w *namedWorld) saidTitles(t *testing.T, titles []string, wrote func(string) string) {
	t.Helper()
	f := w.svc.TMDB.(*fakeTMDB)
	sd := f.seasons[1]
	sd.Episodes = slices.Clone(sd.Episodes)
	saved := map[int][2]string{}
	var files []namedFile
	for i, real := range []int{1, 3, 2, 4} {
		sd.Episodes[i].Name = titles[i]
		saved[i+1] = [2]string{titles[i], ""}
		files = append(files, namedFile{fmt.Sprintf("Serie Finta S01E%02d - %s.mkv", i+1, wrote(titles[real-1])), []int{real}, 1})
	}
	f.seasons[1] = sd
	w.svc.TMDB = &groupsTMDB{fakeTMDB: f}
	if err := w.st.SetTitles(ctx, w.req.ID, 1, saved); err != nil {
		t.Fatal(err)
	}
	w.put(t, "Serie.Finta.S01.1080p.WEB-DL.x264.ITA-O", files, false)
}

// Two files that have changed places are told by their titles though these begin
// with a word that is the code of a language too (review 571, 3.2).
func TestATitleThatBeginsWithTheCodeOfALanguageIsRead(t *testing.T) {
	t.Parallel()
	w := newNamedWorld(t, 4, 4)
	w.saidTitles(t, []string{"Il pilota", "Chi ha rubato la lettera", "Chi suona alla porta", "Un ospite inatteso"}, func(s string) string { return s })
	w.round(t, true)
	w.arrive(t)
	if wrong := w.wrongFiles(t); len(wrong) > 0 {
		t.Errorf("wrong files in the library: %s", strings.Join(wrong, "; "))
	}
	if g := w.grabOf(t, "O"); !TitlesApart(g.Note) {
		t.Errorf("the download is %s, %q", g.State, g.Note)
	}
	w.resolve(t, "O", FailedTitles)
	w.check(t)
	if wrong := w.wrongFiles(t); len(wrong) > 0 || episodeRanges(w.shown(t, 1)) != "1-4" {
		t.Errorf("after «Importa secondo i titoli»: %v, wrong %v", w.shown(t, 1), wrong)
	}
}

// A title that ends with such a word comes cut, for nothing tells it from a tag:
// what is left is never taken for the title of another episode.
func TestATitleCutAtItsLastWordStopsNothing(t *testing.T) {
	for _, own := range []string{"Dimmi chi", "Io so chi", "La notte di Dan", "Il re Dan", "L'ultima web cam", "Non è un film in dvd"} {
		name := "Serie.Finta.S01E02." + strings.ReplaceAll(own, " ", ".") + ".ITA.1080p.WEB-DL.DDP5.1.H.264-GRP"
		cut := strings.ReplaceAll(release.EpisodeTitle(name), ".", " ")
		if cut == own || cut == "" {
			t.Fatalf("%q: read %q, want it cut", name, cut)
		}
		known := []absolute.Entry{{Season: 1, Episode: 1, Titles: []string{"Il pilota"}}, {Season: 1, Episode: 2, Titles: []string{own}}, {Season: 1, Episode: 5, Titles: []string{cut}}}
		file := absolute.Titled{Path: name, Season: 1, Episodes: []int{2}, Title: release.EpisodeTitle(name)}
		if out, stop := absolute.Against([]absolute.Titled{file}, known); stop || len(out) > 0 {
			t.Errorf("%q, read %q, is taken for another episode: %+v", name, cut, out)
		}
	}
}

// So are they when the files write the titles without their accents (3.13).
func TestTitlesWithoutAccentsAreRead(t *testing.T) {
	t.Parallel()
	w := newNamedWorld(t, 4, 4)
	w.saidTitles(t, []string{"Il pilota", "La verità", "La città", "Cenere"}, strings.NewReplacer("à", "a'").Replace)
	w.round(t, true)
	w.arrive(t)
	if wrong := w.wrongFiles(t); len(wrong) > 0 {
		t.Errorf("wrong files in the library: %s", strings.Join(wrong, "; "))
	}
	if g := w.grabOf(t, "O"); !TitlesApart(g.Note) {
		t.Errorf("the download is %s, %q", g.State, g.Note)
	}
	w.resolve(t, "O", FailedTitles)
	w.check(t)
	if wrong := w.wrongFiles(t); len(wrong) > 0 || episodeRanges(w.shown(t, 1)) != "1-4" {
		t.Errorf("after «Importa secondo i titoli»: %v, wrong %v", w.shown(t, 1), wrong)
	}
}

// The first search of a request whose season is not saved yet (SCHEDULER=false,
// or a reading that failed in the round) reads the titles too, and saves the
// season to keep them (review 571, 3.9).
func TestTheFirstSearchSavesTheSeasonItReadsTheTitlesOf(t *testing.T) {
	t.Parallel()
	w := newNamedWorld(t, 6, 6)
	w.tmdbTitled(t, true)
	if err := w.st.DeleteRequest(ctx, w.req.ID); err != nil {
		t.Fatal(err)
	}
	req, created, err := w.svc.Create(ctx, tmdb.KindShow, 8, []int{1})
	if err != nil || !created {
		t.Fatal(created, err)
	}
	w.req = req
	w.put(t, "Serie.Finta.S01E02.Il.ponte.sul.fiume.1080p.WEB-DL.x264.ITA-O", []namedFile{numbered(2, 6)}, false)
	if _, err := w.svc.Process(ctx, req.ID, false); err != nil {
		t.Fatal(err)
	}
	if got := w.groups(t); got != "" {
		t.Errorf("sent %q for the episode 2, with the title of the 6", got)
	}
	eps, err := w.st.Episodes(ctx, req.ID)
	if err != nil || len(eps) != 6 {
		t.Fatalf("%d episodes saved, %v", len(eps), err)
	}
	for _, e := range eps {
		if e.Title != tmdbTitles[e.Episode-1] || !e.TitlesRead || e.AirDate.IsZero() {
			t.Errorf("saved %+v", e)
		}
	}
	w.arrive(t)
	if wrong := w.wrongFiles(t); len(wrong) > 0 {
		t.Errorf("wrong files in the library: %v", wrong)
	}
}
