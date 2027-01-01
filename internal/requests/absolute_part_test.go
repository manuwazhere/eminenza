package requests

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/tmdb"
)

// duckPart is the pack name with the files of DuckTales from one number to
// another, renamed when rename is not nil.
func duckPart(t *testing.T, name string, from, to int, rename func(n int, file string) string) *monitorEnv {
	t.Helper()
	e, _, _ := newDuckMatchEnvNamed(t, name, nil)
	files := e.qbt.files[e.grab.InfoHash]
	files = slices.DeleteFunc(slices.Clone(files), func(f download.File) bool {
		var n int
		fmt.Sscanf(f.Name[strings.LastIndex(f.Name, "/")+1:], "DuckTales %d", &n)
		return n < from || n > to
	})
	if len(files) != to-from+1 {
		t.Fatalf("%d files", len(files))
	}
	e.qbt.files[e.grab.InfoHash] = files
	return e
}

// The season 1 alone, with its real files: 65 for 66 episodes, since 051 has
// two. And a part of it, which is partial and has the rest searched (message
// 552, 4).
func TestTheSeasonOfDuckTalesAlone(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name     string
		from, to int
		state    store.GrabState
		note     string
		lacks    int
	}{
		{"the season", 1, 65, store.GrabImported, "65 file importati", 0},
		{"001-020", 1, 20, store.GrabPartial, "20 file importati", 46},
		{"041-060, with the double", 41, 60, store.GrabPartial, "20 file importati", 45},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := duckPart(t, "DuckTales S01 1080p WEB-DL ITA", c.from, c.to, nil)
			e.check(t)
			plan, err := e.svc.PlanFailed(ctx, e.req.ID, e.grab.ID, FailedMatch)
			if err != nil || plan.Problem != "" {
				t.Fatalf("plan: %v, %q", err, plan.Problem)
			}
			lacks := 0
			for _, l := range plan.Match.Lacks {
				lacks += len(l.Episodes)
				if l.Season != 1 {
					t.Errorf("lacks %+v", l)
				}
			}
			if lacks != c.lacks || plan.Match.Plan.Part != (c.lacks > 0) {
				t.Errorf("lacks %d, want %d (%+v)", lacks, c.lacks, plan.Match.Lacks)
			}
			e.svc.MatchPending(ctx)
			g := e.check(t).Checks[0].Grab
			if g.State != c.state || !strings.Contains(g.Note, c.note) {
				t.Fatalf("grab = %s %q", g.State, g.Note)
			}
			items, err := e.st.Items(ctx, e.req.ID)
			if err != nil {
				t.Fatal(err)
			}
			again := 0
			for _, it := range items {
				if it.Season == 1 && it.Episode > 0 && it.State == store.StateRequested {
					again++
				}
			}
			if again != c.lacks {
				t.Errorf("%d episodes searched again, want %d", again, c.lacks)
			}
		})
	}
}

// What is not sure is not matched by itself, and the page says why.
func TestAPartToConfirmIsNotMatched(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name   string
		rename func(n int, file string) string
	}{
		{"no titles", func(n int, _ string) string { return fmt.Sprintf("%02d.mp4", n) }},
		{"the title of another", func(n int, file string) string {
			if n == 7 {
				return "DuckTales 007 - Il mistero del fantasma.mp4"
			}
			return file
		}},
		{"two with a number", func(n int, file string) string {
			if n == 7 {
				return strings.Replace(file, "007", "008", 1)
			}
			return file
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := duckPart(t, "DuckTales S01 1080p WEB-DL ITA", 1, 20, nil)
			files := e.qbt.files[e.grab.InfoHash]
			for i, f := range files {
				at := strings.LastIndex(f.Name, "/") + 1
				var n int
				fmt.Sscanf(f.Name[at:], "DuckTales %d", &n)
				files[i].Name = f.Name[:at] + c.rename(n, f.Name[at:])
			}
			e.check(t)
			e.svc.MatchPending(ctx)
			if g := e.grabs(t)[0]; g.State != store.GrabImportFailed || !awaitsConfirmation(g.Note) {
				t.Errorf("grab = %s %q", g.State, g.Note)
			}
			if _, how := e.duckMap(t); how != "" {
				t.Errorf("matched: %q", how)
			}
		})
	}
}

// titled gives the world a TMDB with the titles of the episodes, for the
// matching.
func (w *namedWorld) titled(n int) {
	f := w.svc.TMDB.(*fakeTMDB)
	sd := f.seasons[1]
	sd.Episodes = slices.Clone(sd.Episodes)
	for i := range sd.Episodes {
		sd.Episodes[i].Name = plainTitles[i]
	}
	f.seasons = map[int]tmdb.Season{1: sd}
	w.svc.TMDB = &groupsTMDB{fakeTMDB: f}
}

var plainTitles = []string{"Il pilota", "La fuga", "Il ritorno", "La resa", "Stanza 101", "Il finale"}

// A pack chosen by hand for one episode gives it by a number only when every
// file has one, and never for its size (message 554, 3).
func TestANumberCountsWhenEveryFileHasOne(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name  string
		files []string
		want  string // the file of the episode 1
	}{
		{"every file, first", []string{"01 - Il pilota.mkv", "02 - La fuga.mkv", "03 - Il ritorno.mkv"}, "01 - Il pilota.mkv"},
		{"every file, with the season", []string{"101 - Il pilota.mkv", "102 - La fuga.mkv"}, "101 - Il pilota.mkv"},
		{"a title with a number", []string{"Il pilota.mkv", "La fuga.mkv", "Stanza 101.mkv"}, ""},
		{"not in the same way", []string{"02 - La fuga.mkv", "Stanza 101.mkv"}, ""},
		{"the largest", []string{"La fuga.mkv", "~~Il finale.mkv"}, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := newNamedWorld(t, 6, 6)
			var files []namedFile
			for i, f := range c.files {
				name, big := strings.CutPrefix(f, "~~")
				files = append(files, namedFile{name, []int{i + 1}, map[bool]float64{true: 5, false: 1}[big]})
			}
			r := w.put(t, "Serie.Finta.S01.1080p.WEB-DL.x264.ITA-H", files, false)
			title := adoptTitle(w.req, r.Title, targetOf(true, 1, []int{1})) // as a choice by hand names it
			items, err := w.svc.importItems(ctx, w.req, store.Grab{RequestID: w.req.ID, Season: 1, Episode: 1, Title: title, InfoHash: r.InfoHash}, w.downloads(), w.layoutFiles(files), false)
			got := ""
			if err == nil {
				got = items[0].Source[strings.LastIndex(items[0].Source, "/")+1:]
			}
			if got != c.want {
				t.Errorf("episode 1 = %q (%v), want %q", got, err, c.want)
			}
		})
	}
}

func (w *namedWorld) layoutFiles(files []namedFile) (out []download.File) {
	for _, f := range files {
		out = append(out, download.File{Name: "Serie/" + f.name, Size: int64(f.gib * float64(gib)), Wanted: true})
	}
	return out
}

// numbered is a pack of the season 1 with the files of the episodes first to
// last named by number and title; wrong has the title of another episode in it.
func (w *namedWorld) numbered(t *testing.T, group string, first, last int, wrong, magnet bool) {
	t.Helper()
	var files []namedFile
	for e := first; e <= last; e++ {
		title := plainTitles[e-1]
		if wrong && e == first {
			title = plainTitles[(e+2)%len(plainTitles)]
		}
		files = append(files, namedFile{fmt.Sprintf("%02d - %s.mkv", e, title), []int{e}, 1})
	}
	w.put(t, "Serie.Finta.S01.1080p.WEB-DL.x264.ITA-"+group, files, magnet)
}

// A pack whose files have a number and no season is matched as soon as they
// are known: a part counts for the episodes it has, and one that TMDB does not
// say leaves the place, as names that say nothing (message 554, 3).
func TestNumbersWithNoSeasonOnTheWay(t *testing.T) {
	t.Parallel()
	alone := func(t *testing.T, w *namedWorld, first int) {
		for e := first; e <= 6; e++ {
			w.season(t, fmt.Sprintf("E%02d", e), "720p", "S", e, e)
		}
	}
	for _, magnet := range []bool{true, false} {
		for _, c := range []struct {
			name  string
			offer func(t *testing.T, w *namedWorld)
			sent  string
			gives string
			has   string
		}{
			{"the season", func(t *testing.T, w *namedWorld) { w.numbered(t, "N", 1, 6, false, magnet) }, "N", "1-6", "1-6"},
			{"a part, and the rest alone", func(t *testing.T, w *namedWorld) {
				w.numbered(t, "N", 1, 4, false, magnet)
				alone(t, w, 1)
			}, "N S S", "1-4", "1-6"},
			{"a part from the middle", func(t *testing.T, w *namedWorld) { w.numbered(t, "N", 3, 5, false, magnet) }, "N", "3-5", "3-5"},
			{"not sure: another pack", func(t *testing.T, w *namedWorld) {
				w.numbered(t, "N", 1, 6, true, magnet)
				w.season(t, "", "720p", "P", 1, 6)
			}, "N P", "", "1-6"},
			{"not sure, and nothing else: it stays", func(t *testing.T, w *namedWorld) { w.numbered(t, "N", 1, 6, true, magnet) }, "N N", "", ""},
		} {
			t.Run(fmt.Sprintf("%s, magnet %v", c.name, magnet), func(t *testing.T) {
				w := newNamedWorld(t, 6, 6)
				w.titled(6)
				c.offer(t, w)
				rounds := func(n int) {
					for range n {
						w.round(t, true)
						w.svc.MatchPending(ctx)
						w.check(t)
						w.check(t) // a torrent left goes
					}
				}
				rounds(4)
				if got := w.groups(t); got != c.sent {
					t.Errorf("sent %q, want %q", got, c.sent)
				}
				n := w.grabOf(t, "N")
				if got := episodeRanges(n.Gives); len(n.Gives) > 0 && got != c.gives || len(n.Gives) == 0 && c.gives != "" {
					t.Errorf("gives %v (%s %q), want %q", n.Gives, n.State, n.Note, c.gives)
				}
				if c.has == "" {
					left := w.magnetLeft(t, n.InfoHash)
					w.restarted()
					rounds(2)
					if g := w.grabOf(t, "N"); g.State != store.GrabDownloading || left != 1 || w.magnetLeft(t, n.InfoHash) != 1 {
						t.Errorf("the last choice after a restart: %s %q, left %d and %d times", g.State, g.Note, left, w.magnetLeft(t, n.InfoHash))
					}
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

// One chosen by hand stays, whatever TMDB says, and asks when it is complete.
func TestNumbersByHandAreAsked(t *testing.T) {
	t.Parallel()
	w := newNamedWorld(t, 6, 6)
	w.titled(6)
	if _, ok := w.linked(t, "Serie.Finta.S01.1080p.WEB-DL.x264.ITA-H", []namedFile{{"01 - Il finale.mkv", []int{1}, 1}, {"02 - La fuga.mkv", []int{2}, 1}}); !ok {
		t.Fatal("not linked")
	}
	w.season(t, "", "2160p", "P", 1, 6)
	for range 3 {
		w.round(t, true)
		w.svc.MatchPending(ctx)
	}
	if g := w.grabOf(t, "H"); g.State != store.GrabDownloading || w.groups(t) != "" {
		t.Errorf("%s (%s), sent %q", g.State, g.Note, w.groups(t))
	}
	w.arrive(t)
	w.svc.MatchPending(ctx)
	if g := w.grabOf(t, "H"); g.State != store.GrabImportFailed || !awaitsConfirmation(g.Note) {
		t.Errorf("complete: %s (%s)", g.State, g.Note)
	}
}
