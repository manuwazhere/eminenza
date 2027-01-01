package requests

import (
	"fmt"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/store"
)

// The whole show in absolute numbering, chosen by hand for one season: the title
// of the download says that season, and the name of the release does not. Its
// files are matched to every season, that one is imported and the others stay
// out of the request (message 556, 1).
func TestTheWholeShowChosenForASeason(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"DuckTales Serie Completa ITA", "DuckTales COMPLETE SERIES ITA 1080p", "DuckTales 001-100 ITA"} {
		for _, coming := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s, on its way %v", name, coming), func(t *testing.T) {
				title := adoptTitle(store.Request{Kind: "tv", Title: "Serie Finta"}, name, targetOf(true, 1, nil))
				if !strings.HasPrefix(title, "Serie Finta S01 - ") {
					t.Fatalf("title %q", title)
				}
				e, _, _ := newDuckMatchEnvNamed(t, title, nil)
				if coming {
					e.torrent(e.grab.InfoHash).Progress = 0.5
					e.svc.MatchPending(ctx)
					e.torrent(e.grab.InfoHash).Progress = 1
				} else {
					e.check(t)
					e.svc.MatchPending(ctx) // the other seasons are not asked for: a person says so (K4a)
					g := e.grabs(t)[0]
					if !OutsideSeasons(g.Note) {
						t.Fatalf("grab = %s %q", g.State, g.Note)
					}
					plan, err := e.svc.PlanFailed(ctx, e.req.ID, g.ID, FailedMatch)
					if err != nil || plan.Problem != "" {
						t.Fatalf("plan: %v, %q", err, plan.Problem)
					}
					if _, err := e.svc.DoFailed(ctx, plan); err != nil {
						t.Fatal(err)
					}
				}
				if rows, _ := e.duckMap(t); len(rows) != 100 {
					t.Fatalf("%d rows", len(rows))
				}
				if g := e.check(t).Checks[0].Grab; g.State != store.GrabImported || !strings.Contains(g.Note, "65 file importati") {
					t.Fatalf("grab = %s %q", g.State, g.Note)
				}
				items, err := e.st.Items(ctx, e.req.ID)
				if err != nil {
					t.Fatal(err)
				}
				for _, it := range items {
					if it.Season != 1 {
						t.Errorf("asked for %+v", it)
					}
				}
			})
		}
	}
}

// The name of the release says the seasons; otherwise they are the one it was
// chosen for, then the whole show.
func TestSeasonsToMatch(t *testing.T) {
	t.Parallel()
	req := store.Request{Kind: "tv", Title: "Serie Finta"}
	for _, c := range []struct {
		name   string
		season int
		want   string
	}{
		{"Serie Finta S02 ITA 1080p", 2, "[[2]]"},
		{"Serie Finta S01-S03 ITA 1080p", 2, "[[1 2 3]]"},
		{"Serie Finta Serie Completa ITA", 2, "[[2] []]"},
		{"Serie Finta COMPLETE SERIES ITA", 2, "[[2] []]"},
		{"Serie Finta S01 ITA 1080p", 2, "[[2] []]"},
		{"Serie Finta S01E01-06 ITA 1080p", 1, "[[1]]"},
	} {
		g := store.Grab{Season: c.season, Title: adoptTitle(req, c.name, targetOf(true, c.season, nil))}
		if got := fmt.Sprint(seasonsToMatch(req, g)); got != c.want {
			t.Errorf("%s for S%02d: %s, want %s", c.name, c.season, got, c.want)
		}
	}
}

// Files with a number and nothing else, from the search to the library: the whole
// season, a range that the title says, and the first ones of a season on its way
// (message 556, 1).
func TestNumbersAloneFromTheSearchToTheLibrary(t *testing.T) {
	t.Parallel()
	for _, magnet := range []bool{true, false} {
		for _, c := range []struct {
			name     string
			tag      string
			episodes int
			files    int
			has      string
		}{
			{"the season", "", 6, 6, "1-6"},
			{"a range", "E01-06", 8, 6, "1-6"},
			{"6 of 8", ".(06/08)", 8, 6, "1-6"},
			{"6 of 8, with 5 files", ".(06/08)", 8, 5, ""},
			{"5 of 6, and nothing says it", "", 6, 5, ""},
		} {
			t.Run(fmt.Sprintf("%s, magnet %v", c.name, magnet), func(t *testing.T) {
				w := newNamedWorld(t, c.episodes, c.episodes)
				w.svc.TMDB = &groupsTMDB{fakeTMDB: w.svc.TMDB.(*fakeTMDB)}
				var files []namedFile
				for e := 1; e <= c.files; e++ {
					files = append(files, namedFile{fmt.Sprintf("%02d.mkv", e), []int{e}, 1})
				}
				w.put(t, "Serie.Finta.S01"+c.tag+".1080p.WEB-DL.x264.ITA-N", files, magnet)
				for range 3 {
					w.round(t, true)
					w.svc.MatchPending(ctx)
					w.check(t)
				}
				w.arrive(t)
				w.svc.MatchPending(ctx)
				w.check(t)
				w.all(t, c.has)
				if g := w.grabOf(t, "N"); c.has == "" && (g.State != store.GrabImportFailed || !awaitsConfirmation(g.Note)) {
					t.Errorf("complete: %s %q", g.State, g.Note)
				}
				if bad := w.wrongFiles(t); len(bad) > 0 {
					t.Errorf("wrong files %v", bad)
				}
			})
		}
	}
}

// The number alone is not enough when the folder says that a file is something
// else: the numbers begin again in each season, and an extra has its own.
func TestNumbersInTheFoldersOfOthers(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name   string
		folder string // of the files 2 to 5
		first  string // the file with the number 1
		has    string
	}{
		{"one season", "Stagione 1/", "Stagione 1/01.mkv", "1-5"},
		{"another season", "Stagione 1/", "Stagione 2/01.mkv", ""},
		{"another season, the others in none", "", "Stagione 2/01.mkv", ""},
		{"an extra", "", "Speciali/01.mkv", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := newNamedWorld(t, 5, 5)
			w.svc.TMDB = &groupsTMDB{fakeTMDB: w.svc.TMDB.(*fakeTMDB)}
			files := []namedFile{{c.first, nil, 1}}
			if c.has != "" {
				files[0].eps = []int{1}
			}
			for e := 2; e <= 5; e++ {
				files = append(files, namedFile{fmt.Sprintf("%s%02d.mkv", c.folder, e), []int{e}, 1})
			}
			if _, ok := w.linked(t, "Serie.Finta.S01.1080p.WEB-DL.x264.ITA-H", files); !ok {
				t.Fatal("not linked")
			}
			w.known(t, true)
			w.svc.MatchPending(ctx)
			w.arrive(t)
			w.svc.MatchPending(ctx)
			w.check(t)
			w.all(t, c.has)
			if g := w.grabOf(t, "H"); c.has == "" && (g.State != store.GrabImportFailed || !strings.Contains(g.Note, "cartella di un'altra stagione, o degli extra")) {
				t.Errorf("complete: %s %q", g.State, g.Note)
			}
		})
	}
}
