package web

import (
	"context"
	"fmt"
	"html"
	"net/http"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/tmdb"
)

// specialsShow is a show with season 1 and n specials saved (season 0), the
// first three of them in the library, the fourth in download, the fifth not
// out yet; TMDB names them «Speciale i».
func (e *env) specialsShow(n int) store.Request { return e.specialsShowWork(n, true) }

// specialsShowBare is specialsShow with no grab and no import: every special
// of its list has «Cerca torrent» (the list gives «Elimina» instead to a special
// that was sent or imported).
func (e *env) specialsShowBare(n int) store.Request { return e.specialsShowWork(n, false) }

func (e *env) specialsShowWork(n int, work bool) store.Request {
	e.t.Helper()
	ctx := context.Background()
	r := e.addShow()
	var eps []store.Episode
	var named []tmdb.Episode
	for i := 1; i <= n; i++ {
		air := e.now.AddDate(-1, 0, 0)
		if i == 5 {
			air = e.now.AddDate(0, 1, 0)
		}
		eps = append(eps, store.Episode{RequestID: r.ID, Season: 0, Episode: i, AirDate: air})
		named = append(named, tmdb.Episode{Number: i, Name: fmt.Sprintf("Speciale %d", i), AirDate: air})
	}
	if err := e.st.ReplaceSeason(ctx, r.ID, 0, time.Time{}, eps, e.now); err != nil {
		e.t.Fatal(err)
	}
	if err := e.st.ReplaceSeason(ctx, r.ID, 1, time.Time{}, []store.Episode{{RequestID: r.ID, Season: 1, Episode: 1, AirDate: e.now.AddDate(-1, 0, 0)}}, e.now); err != nil {
		e.t.Fatal(err)
	}
	e.tmdb.seasons = map[int]map[int]tmdb.Season{87108: {0: {Number: 0, Name: "Speciali", Episodes: named}}}
	if !work {
		return r
	}
	for i := 1; i <= 3; i++ {
		if err := e.st.AddImport(ctx, store.Import{RequestID: r.ID, Season: 0, Episode: i, Source: "/downloads/s.mkv",
			Dest: fmt.Sprintf("/series/Chernobyl (2019)/Season 00/Chernobyl (2019) - S00E%02d.mkv", i), Method: "hardlink"}); err != nil {
			e.t.Fatal(err)
		}
	}
	if _, err := e.st.AddGrab(ctx, store.Grab{RequestID: r.ID, Season: 0, Episode: 4, ReleaseID: "sp4", InfoHash: hash40("d"), Title: "Chernobyl.S00E04.ITA.1080p", Method: "magnet"}); err != nil {
		e.t.Fatal(err)
	}
	return r
}

var hxGet = regexp.MustCompile(`(?:<details|<a)[^>]*hx-get="([^"]+)"`)

// The panel of a show with specials has a row «Speciali» with the count,
// closed, and no list in it: the list is asked for when the row is opened.
func TestSpecialsRowIsClosedWithTheCount(t *testing.T) {
	e := newEnv(t)
	r := e.specialsShow(25)
	panel := e.panelOf(r)
	for _, want := range []string{
		`<summary>Speciali — 25 (3 in libreria)</summary>`,
		`class="openseason"`, `id="stagione-0"`, `hx-preserve="true"`,
		fmt.Sprintf(`hx-get="richieste/%d/stagione/0/episodi"`, r.ID), `hx-trigger="toggle once"`,
	} {
		if !strings.Contains(panel, want) {
			t.Errorf("panel lacks %q:\n%s", want, panel)
		}
	}
	if strings.Contains(panel, "<details open") || strings.Contains(panel, "S00E01") || strings.Contains(panel, "Speciale 1") {
		t.Errorf("the row is not closed, or the list is in the panel:\n%s", panel)
	}
	// The season table keeps its own rows: season 1, and not a «0».
	if !hasSeasonCell(panel, 1) || hasSeasonCell(panel, 0) {
		t.Errorf("rows of the seasons changed:\n%s", panel)
	}
	// The page of the title has the same row.
	page := e.get("/titolo/tv/87108")
	mustStatus(t, page, http.StatusOK)
	mustContain(t, page, `<summary>Speciali — 25 (3 in libreria)</summary>`)
}

// No specials saved: no row, as before.
func TestNoSpecialsNoRow(t *testing.T) {
	e := newEnv(t)
	r := e.addShow()
	if err := e.st.ReplaceSeason(context.Background(), r.ID, 1, time.Time{}, []store.Episode{{RequestID: r.ID, Season: 1, Episode: 1}}, e.now); err != nil {
		t.Fatal(err)
	}
	// The mark «read, no specials»: an empty season 0.
	if err := e.st.ReplaceSeason(context.Background(), r.ID, 0, time.Time{}, nil, e.now); err != nil {
		t.Fatal(err)
	}
	panel := e.panelOf(r)
	if strings.Contains(panel, "Speciali") || strings.Contains(panel, "openseason") {
		t.Errorf("a row of specials where there are none:\n%s", panel)
	}
}

// The list the row asks for: the address is the one in the markup, with
// htmx's header; the first 20 episodes with name, date and state, then
// «Mostra tutti» at the address in its own markup, which gives them all.
func TestSpecialsListFirst20ThenAll(t *testing.T) {
	e := newEnvWith(t, func(o *Options) { o.TorrentBrowser = newFakeBrowser(t) })
	r := e.specialsShow(25)
	src := html.UnescapeString(hxGet.FindStringSubmatch(e.panelOf(r))[1])
	w := e.do(http.MethodGet, "/"+src, nil, htmx)
	mustStatus(t, w, http.StatusOK)
	list := body(w)
	if n := strings.Count(list, `class="epcode"`); n != 20 {
		t.Fatalf("%d episodes, want 20:\n%s", n, list)
	}
	for _, want := range []string{
		`S00E01</span> <span class="epname">Speciale 1</span>`, `S00E20`, `in libreria`,
		`class="epstate st-download">in download`, `class="epstate st-wait">non ancora uscito`,
		`id="stagione-0-episodi"`, e.now.AddDate(-1, 0, 0).Format("02/01/2006"), `Mostra tutti`,
	} {
		if !strings.Contains(list, want) {
			t.Errorf("list lacks %q:\n%s", want, list)
		}
	}
	if strings.Contains(list, "S00E21") {
		t.Error("more than 20 episodes at first")
	}
	if strings.Contains(list, "da cercare a mano") || strings.Contains(list, "prova come") {
		t.Errorf("a state that says nothing, or the second link:\n%s", list)
	}
	// Every shown episode has one action on the right: «Elimina» when it was
	// sent or imported (S00E01-04), else «Cerca torrent» (S2, the form, is gone).
	if n, d := strings.Count(list, `>Cerca torrent<span`), strings.Count(list, `>Elimina<span`); n != 16 || d != 4 {
		t.Errorf("%d searches and %d deletes for 20 episodes, want 16 and 4:\n%s", n, d, list)
	}
	more := html.UnescapeString(hxGet.FindStringSubmatch(list)[1])
	w = e.do(http.MethodGet, "/"+more, nil, htmx)
	mustStatus(t, w, http.StatusOK)
	all := body(w)
	if n := strings.Count(all, `class="epcode"`); n != 25 || !strings.Contains(all, "S00E25") || strings.Contains(all, "Mostra tutti") || strings.Count(all, `>Cerca torrent<span`) != 21 {
		t.Errorf("the whole list: %d episodes:\n%s", n, all)
	}
}

// With 20 episodes or fewer there is no «Mostra tutti»; without TMDB the
// list is still there, with the numbers and no names.
func TestSpecialsListShortAndWithoutNames(t *testing.T) {
	e := newEnv(t)
	r := e.specialsShow(7)
	e.tmdb.seasons = nil
	w := e.get(fmt.Sprintf("/richieste/%d/stagione/0/episodi", r.ID))
	mustStatus(t, w, http.StatusOK)
	if n := strings.Count(body(w), `class="epcode"`); n != 7 || strings.Contains(body(w), "Mostra tutti") || strings.Contains(body(w), "Speciale 1") {
		t.Errorf("list:\n%s", body(w))
	}
}

// A season that is not there, a movie and a request that does not exist
// answer not found; a season of the show has its list (D50).
func TestSpecialsListNotFound(t *testing.T) {
	e := newEnv(t)
	r := e.specialsShow(3)
	m := e.addMovie()
	for _, target := range []string{
		fmt.Sprintf("/richieste/%d/stagione/7/episodi", r.ID),
		fmt.Sprintf("/richieste/%d/stagione/x/episodi", r.ID),
		fmt.Sprintf("/richieste/%d/stagione/0/episodi", m.ID),
		"/richieste/999/stagione/0/episodi",
	} {
		if w := e.get(target); w.Code != http.StatusNotFound {
			t.Errorf("%s: status %d, want 404", target, w.Code)
		}
	}
	// A show with no specials saved has no list either.
	r2, _, err := e.st.AddRequest(context.Background(), store.Request{Kind: "tv", TMDBID: 1399, Title: "Serie in corso", Year: 2024}, []store.Item{{Season: 1}})
	if err != nil {
		t.Fatal(err)
	}
	if w := e.get(fmt.Sprintf("/richieste/%d/stagione/0/episodi", r2.ID)); w.Code != http.StatusNotFound {
		t.Errorf("show without specials: status %d, want 404", w.Code)
	}
}
