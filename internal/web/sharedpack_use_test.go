package web

import (
	"cmp"
	"context"
	"fmt"
	"html"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/tmdb"
	"github.com/manuwazhere/eminenza/internal/view"
)

const sharedPackTitle = "Chernobyl.Dove.Tutto.E.Concesso.S01-04.ITA.ENG.1080p.DLMux.x265-PACK"

// westworld is a show whose season 1 has the pack S01-04 (in state first), and
// season 2 a 2160p download of its own, paused. The search of season 2 has
// found the pack too, on two sites, when searched is true.
func westworld(t *testing.T, first store.GrabState, searched bool) (l *largerUse, pack, old store.Grab) {
	t.Helper()
	return westworldWith(t, first, searched, nil)
}

func westworldWith(t *testing.T, first store.GrabState, searched bool, mutate func(*Options)) (l *largerUse, pack, old store.Grab) {
	t.Helper()
	ctx := context.Background()
	l = newLargerUseWith(t, mutate, "x", "x.mkv")
	show := l.tmdb.shows[87108]
	show.NumberOfSeasons, show.Seasons = 4, nil
	l.tmdb.seasons = map[int]map[int]tmdb.Season{87108: {}}
	var files []download.File
	done := 1.0
	if first == store.GrabDownloading {
		done = 0.4
	}
	for n := 1; n <= 4; n++ {
		sd := tmdb.Season{Number: n, AirDate: time.Date(2015+n, 5, 6, 0, 0, 0, 0, time.UTC)}
		for e := 1; e <= 2; e++ {
			sd.Episodes = append(sd.Episodes, tmdb.Episode{Number: e, Name: fmt.Sprintf("Puntata %d di %d", e, n), AirDate: sd.AirDate})
			files = append(files, download.File{Name: fmt.Sprintf("%s/Chernobyl.S%02dE%02d.mkv", sharedPackTitle, n, e), Size: 3, Wanted: true, Progress: done})
		}
		l.tmdb.seasons[87108][n] = sd
		show.Seasons = append(show.Seasons, tmdb.SeasonSummary{Number: n, EpisodeCount: 2, AirDate: sd.AirDate})
	}
	l.tmdb.shows[87108] = show
	if _, _, err := l.st.AddRequest(ctx, store.Request{Kind: "tv", TMDBID: 87108, Title: "Chernobyl", Year: 2019}, []store.Item{{Season: 2}}); err != nil {
		t.Fatal(err)
	}
	add := func(g store.Grab, state store.GrabState) store.Grab {
		g.RequestID, g.Method, g.Indexer = l.req.ID, "torrent", "Uno"
		got, err := l.st.AddGrab(ctx, g)
		if err != nil {
			t.Fatal(err)
		}
		got.State = state
		if err := l.st.UpdateGrab(ctx, got); err != nil {
			t.Fatal(err)
		}
		if err := l.st.SetItem(ctx, l.req.ID, g.Season, 0, store.StateSent, ""); err != nil {
			t.Fatal(err)
		}
		return got
	}
	ph, oh := strings.Repeat("a", 40), strings.Repeat("b", 40)
	pack = add(store.Grab{Season: 1, ReleaseID: ph, InfoHash: ph, Title: sharedPackTitle, Quality: "WEBDL-1080p", Size: 24}, first)
	old = add(store.Grab{Season: 2, ReleaseID: oh, InfoHash: oh, Title: "Chernobyl.S02.2160p.WEB-DL.x265.ITA-OLD", Quality: "WEBDL-2160p", Size: 6}, store.GrabDownloading)
	save := l.client.SaveRoot()
	l.client.Seed(download.Torrent{Hash: ph, InfoHashV1: ph, Name: sharedPackTitle, Size: 24, Progress: done, State: download.StateActive, SavePath: save, ContentPath: filepath.Join(save, sharedPackTitle)}, true, files...)
	l.client.Seed(download.Torrent{Hash: oh, InfoHashV1: oh, Name: old.Title, Size: 6, Progress: 0.1, State: download.StatePaused, SavePath: save, ContentPath: filepath.Join(save, old.Title)}, true,
		download.File{Name: old.Title + "/Chernobyl.S02E01.mkv", Size: 3, Wanted: true}, download.File{Name: old.Title + "/Chernobyl.S02E02.mkv", Size: 3, Wanted: true})
	for _, f := range files {
		if done == 1 {
			l.write(filepath.Join(save, filepath.FromSlash(f.Name)), "NEW")
		}
	}
	if first == store.GrabImported {
		for e := 1; e <= 2; e++ {
			dest := filepath.Join(l.root, "series", "Chernobyl (2019)", "Season 01", fmt.Sprintf("Chernobyl (2019) - S01E%02d.mkv", e))
			l.write(dest, "NEW")
			if err := l.st.AddImport(ctx, store.Import{RequestID: l.req.ID, GrabID: pack.ID, Season: 1, Episode: e, Source: "/x", Dest: dest, Method: "hardlink", Size: 3}); err != nil {
				t.Fatal(err)
			}
		}
	}
	found := []store.FoundRelease{{Status: store.FoundAccepted, ReleaseID: oh, InfoHash: oh, Title: old.Title, Indexer: "Uno", Indexers: "Uno", Size: 6, Score: 100, Quality: "WEBDL-2160p", FoundAt: l.now}}
	if searched {
		found = append(found,
			store.FoundRelease{Status: store.FoundAccepted, ReleaseID: ph, InfoHash: ph, Title: sharedPackTitle, Indexer: "Uno", Indexers: "Uno", Size: 24, Score: 100, Quality: "WEBDL-1080p", FoundAt: l.now},
			store.FoundRelease{Status: store.FoundAccepted, ReleaseID: "http://due/1", Title: sharedPackTitle, Indexer: "Due", Indexers: "Due", Size: 24, Score: 100, Quality: "WEBDL-1080p", FoundAt: l.now})
	}
	if err := l.st.ReplaceFound(ctx, l.req.ID, 2, 0, found); err != nil {
		t.Fatal(err)
	}
	return l, pack, old
}

// The pack of season 1 at the top of the list of season 2 has «Usa questa»
// (message 593, 0): pressed as the browser does, up to the confirmation, season
// 2 is on that torrent, nothing is sent and its paused download goes.
func TestThePackOfAnotherSeasonHasUseThis(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name     string
		first    store.GrabState
		searched bool
	}{
		{"season 1 in the library", store.GrabImported, false},
		{"season 1 in the library, the pack found by the search too", store.GrabImported, true},
		{"season 1 still downloading", store.GrabDownloading, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			l, pack, old := westworld(t, c.first, c.searched)
			path := fmt.Sprintf("/richieste/%d/release?stagione=2&episodio=0", l.req.ID)
			page := body(l.get(path))
			_, table, _ := strings.Cut(page, "<tbody>")
			row, _, _ := strings.Cut(table, "\n  </tr>")
			if !strings.Contains(row, sharedPackTitle) || !strings.Contains(row, "già fra i download, per la stagione 1") || strings.Contains(row, "già inviata") {
				t.Fatalf("first row of season 2:\n%s", row)
			}
			forms := formsIn(row, path, page)
			if len(forms) == 0 || forms[len(forms)-1].label != "Usa questa" || forms[len(forms)-1].values.Get("release") != pack.ReleaseID {
				t.Fatalf("no «Usa questa» on the pack: %+v\n%s", forms, row)
			}
			use := forms[len(forms)-1]
			w := l.post(use.action, use.values)
			mustStatus(t, w, http.StatusOK)
			mustContain(t, w, "La voce ha già un download")
			action, form := formOf(t, body(w))
			w = l.post(action, form)
			mustStatus(t, w, http.StatusOK)
			plan := html.UnescapeString(body(w))
			for _, want := range []string{"non si scarica niente", "Assegnato a: S02", old.Title + " (in download): torrent tolto"} {
				if !strings.Contains(plan, want) {
					_, plan, _ = strings.Cut(plan, "<main")
					t.Errorf("the plan does not say %q:\n%s", want, plan)
				}
			}
			if strings.Contains(plan, "ATTENZIONE") {
				t.Errorf("a warning on the pack the request has:\n%s", plan)
			}
			action, form = formOf(t, body(w))
			mustStatus(t, l.post(action, form), http.StatusOK)

			if n := len(l.client.Added); n != 0 {
				t.Errorf("%d torrents sent, want none", n)
			}
			grabs, err := l.st.Grabs(ctx, l.req.ID)
			if err != nil {
				t.Fatal(err)
			}
			got := ""
			for _, g := range grabs {
				if g.Season == 2 && g.State != store.GrabReplaced {
					got += g.InfoHash
				}
				if g.ID == old.ID && g.State != store.GrabReplaced {
					t.Errorf("the paused download is %s, want replaced", g.State)
				}
				if g.ID == pack.ID && g.State == store.GrabReplaced {
					t.Error("season 1 lost its download")
				}
			}
			if got != pack.InfoHash {
				t.Errorf("season 2 is on %q, want the pack", got)
			}
			// On its own list now it is «già inviata», with no button.
			if page = body(l.get(path)); strings.Contains(page, "già fra i download, per la stagione 1") {
				t.Error("still offered for its own season")
			}
		})
	}
}

// rowOfTitle is the row of a release in the list of a season, "" when none, and
// whether it is the first.
func rowOfTitle(l *largerUse, season int, title string) (row string, first bool) {
	page := html.UnescapeString(body(l.get(fmt.Sprintf("/richieste/%d/release?stagione=%d&episodio=0", l.req.ID, season))))
	_, table, _ := strings.Cut(page, "<tbody>")
	table, _, _ = strings.Cut(table, "</tbody>")
	for i, r := range strings.Split(table, "\n  </tr>") {
		if _, name, ok := strings.Cut(r, `<span class="reltitle">`); ok && strings.HasPrefix(name, title) {
			return r, i == 0
		}
	}
	return "", false
}

// The download a season uses always has its row (message 595, 0): the pack
// linked by hand or by the scheduler, before and after its import, with no
// search saved and after one that does not find it. Its note says who uses it
// now, the same on every season.
func TestTheDownloadInUseHasItsRow(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	for _, hand := range []bool{true, false} {
		t.Run(map[bool]string{true: "by hand", false: "by the scheduler"}[hand], func(t *testing.T) {
			t.Parallel()
			l, pack, _ := westworld(t, store.GrabImported, false)
			season := 2
			if hand {
				path := fmt.Sprintf("/richieste/%d/release?stagione=2&episodio=0", l.req.ID)
				page := body(l.get(path))
				_, table, _ := strings.Cut(page, "<tbody>")
				row, _, _ := strings.Cut(table, "\n  </tr>")
				forms := formsIn(row, path, page)
				use := forms[len(forms)-1]
				action, form := formOf(t, body(l.post(use.action, use.values)))
				action, form = formOf(t, body(l.post(action, form)))
				mustStatus(t, l.post(action, form), http.StatusOK)
			} else {
				season = 3
				if _, _, err := l.st.AddRequest(ctx, store.Request{Kind: "tv", TMDBID: 87108, Title: "Chernobyl", Year: 2019}, []store.Item{{Season: 3}}); err != nil {
					t.Fatal(err)
				}
				if _, err := l.svc.ProcessItem(ctx, l.req.ID, 3, 0, false); err != nil {
					t.Fatal(err)
				}
			}
			mine := func() store.Grab {
				t.Helper()
				grabs, err := l.st.Grabs(ctx, l.req.ID)
				if err != nil {
					t.Fatal(err)
				}
				for _, g := range grabs {
					if g.Season == season && g.InfoHash == pack.InfoHash && g.State != store.GrabReplaced {
						return g
					}
				}
				t.Fatalf("season %d is not on the pack", season)
				return store.Grab{}
			}
			note := fmt.Sprintf("pacchetto con le stagioni da 1 a 4: in uso per la 1 e la %d", season)
			check := func(when string) {
				t.Helper()
				now := mine().State
				state := cmp.Or(view.GrabUseLabel(now), "già inviata: "+view.GrabStateLabel(now))
				row, first := rowOfTitle(l, season, sharedPackTitle)
				if !first || !strings.Contains(row, note) || !saysInUse(row, state) || strings.Contains(row, "Usa questa") {
					t.Errorf("%s: first %v, row of season %d:\n%s", when, first, season, row)
				}
				if row, _ := rowOfTitle(l, 1, sharedPackTitle); !strings.Contains(row, note) {
					t.Errorf("%s: row of season 1:\n%s", when, row)
				}
			}
			check("in download")
			other := store.FoundRelease{Status: store.FoundAccepted, ReleaseID: "http://uno/9", Title: "Chernobyl.ITA.1080p-OTHER", Indexer: "Uno", Indexers: "Uno", Size: 6, Score: 100, Quality: "WEBDL-1080p", FoundAt: l.now}
			for _, st := range []store.GrabState{store.GrabDownloading, store.GrabImported, store.GrabPartial, store.GrabHeld, store.GrabImportFailed} {
				g := mine()
				g.State = st
				if err := l.st.UpdateGrab(ctx, g); err != nil {
					t.Fatal(err)
				}
				for _, found := range [][]store.FoundRelease{nil, {other}} {
					if err := l.st.ReplaceFound(ctx, l.req.ID, season, 0, found); err != nil {
						t.Fatal(err)
					}
					if st != store.GrabImportFailed { // it has «Usa questa» again (message 589)
						check(fmt.Sprintf("%s, %d found", st, len(found)))
					} else if row, first := rowOfTitle(l, season, sharedPackTitle); !first || !strings.Contains(row, note) {
						t.Errorf("import failed:\n%s", row)
					}
				}
			}
			// Found by the search: its row is that one, at its place, and what
			// the search said of its use gives way to the downloads.
			mineFound := store.FoundRelease{Status: store.FoundAccepted, ReleaseID: pack.ReleaseID, InfoHash: pack.InfoHash, Title: sharedPackTitle, Indexer: "Uno", Indexers: "Uno", Size: 24, Score: 90, Quality: "WEBDL-1080p", FoundAt: l.now, Note: "pacchetto con le stagioni da 1 a 4: si usa solo per la 1, l'unica richiesta"}
			g := mine()
			g.State = store.GrabImported
			if err := l.st.UpdateGrab(ctx, g); err != nil {
				t.Fatal(err)
			}
			for _, n := range []int{1, season} {
				if err := l.st.ReplaceFound(ctx, l.req.ID, n, 0, []store.FoundRelease{other, mineFound}); err != nil {
					t.Fatal(err)
				}
				row, first := rowOfTitle(l, n, sharedPackTitle)
				if first || !strings.Contains(row, note) || strings.Contains(row, "si usa solo") {
					t.Errorf("found by the search, season %d: first %v\n%s", n, first, row)
				}
			}
		})
	}
}

// A release of its own the search does not find any more keeps its row, with no
// note of a pack; the pack in use for every season says so.
func TestAnyDownloadInUseHasItsRow(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	l, pack, old := westworld(t, store.GrabImported, false)
	if err := l.st.ReplaceFound(ctx, l.req.ID, 2, 0, nil); err != nil {
		t.Fatal(err)
	}
	row, _ := rowOfTitle(l, 2, old.Title)
	if !saysInUse(row, "in download") || strings.Contains(row, "in uso per") {
		t.Errorf("the download of season 2:\n%s", row)
	}
	for n := 3; n <= 4; n++ {
		g, err := l.st.AddGrab(ctx, store.Grab{RequestID: l.req.ID, Season: n, ReleaseID: pack.ReleaseID, InfoHash: pack.InfoHash, Title: pack.Title, Method: "existing"})
		if err != nil {
			t.Fatal(err)
		}
		g.State = store.GrabImported
		if err := l.st.UpdateGrab(ctx, g); err != nil {
			t.Fatal(err)
		}
	}
	if row, _ := rowOfTitle(l, 4, pack.Title); !strings.Contains(row, "in uso per la 1, la 3 e la 4") {
		t.Errorf("three seasons:\n%s", row)
	}
	old.State = store.GrabReplaced
	if err := l.st.UpdateGrab(ctx, old); err != nil {
		t.Fatal(err)
	}
	if _, err := l.st.AddGrab(ctx, store.Grab{RequestID: l.req.ID, Season: 2, ReleaseID: pack.ReleaseID, InfoHash: pack.InfoHash, Title: pack.Title, Method: "existing", State: store.GrabDownloading}); err != nil {
		t.Fatal(err)
	}
	for n := 1; n <= 4; n++ {
		if row, _ := rowOfTitle(l, n, pack.Title); !strings.Contains(row, "pacchetto con le stagioni da 1 a 4: in uso per tutte e 4") {
			t.Errorf("season %d:\n%s", n, row)
		}
	}
}

// What is not the live pack of another season stays «già inviata».
func TestGrabsForKeepsWhatIsOfTheItem(t *testing.T) {
	t.Parallel()
	g := func(season int, title, hash string, state store.GrabState) store.Grab {
		return store.Grab{Season: season, Title: title, InfoHash: hash, ReleaseID: hash, State: state}
	}
	grabs := []store.Grab{
		g(1, sharedPackTitle, "p", store.GrabReplaced), g(3, sharedPackTitle, "p", store.GrabImported), // live for the 3
		g(1, "Serie.S01-04.ITA-GONE", "q", store.GrabReplaced), g(2, "Serie.S01-04.ITA-MINE", "r", store.GrabImported),
		g(1, "Serie.S01.ITA-ONE", "s", store.GrabImported),
	}
	names := func(cur itemKey) (out string) {
		for _, g := range grabsFor(grabs, cur) {
			out += g.InfoHash
		}
		return out
	}
	for cur, want := range map[itemKey]string{{2, 0}: "qrs", {1, 0}: "pqs", {2, 1}: "ppqrs", {0, 0}: "ppqrs"} {
		if got := names(cur); got != want {
			t.Errorf("grabs for %v = %s, want %s", cur, got, want)
		}
	}
	if len(grabs) != 5 || grabs[0].InfoHash != "p" {
		t.Error("the grabs of the caller changed")
	}
}
