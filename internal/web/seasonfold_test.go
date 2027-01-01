package web

import (
	"context"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/tmdb"
)

// seasonsShow is a show with season 1 of n episodes (the first three in the
// library, the fourth in download, the fifth not out yet) and season 2 of two,
// named «Episodio i» by TMDB.
func (e *env) seasonsShow(n int) store.Request { return e.seasonsShowIn(n, "") }

// seasonsShowIn is seasonsShow for a show whose original language is lang.
func (e *env) seasonsShowIn(n int, lang string) store.Request {
	e.t.Helper()
	ctx := context.Background()
	r, _, err := e.st.AddRequest(ctx, store.Request{Kind: "tv", TMDBID: 87108, Title: "Chernobyl", Year: 2019, OriginalLanguage: lang}, []store.Item{{Season: 1}, {Season: 2}})
	if err != nil {
		e.t.Fatal(err)
	}
	seasons := map[int]tmdb.Season{}
	for s, count := range map[int]int{1: n, 2: 2} {
		var eps []store.Episode
		var named []tmdb.Episode
		for i := 1; i <= count; i++ {
			air := e.now.AddDate(-1, 0, 0)
			if s == 1 && i == 5 {
				air = e.now.AddDate(0, 1, 0)
			}
			eps = append(eps, store.Episode{RequestID: r.ID, Season: s, Episode: i, AirDate: air})
			named = append(named, tmdb.Episode{Number: i, Name: fmt.Sprintf("Episodio %d", i), AirDate: air})
		}
		if err := e.st.ReplaceSeason(ctx, r.ID, s, time.Time{}, eps, e.now); err != nil {
			e.t.Fatal(err)
		}
		seasons[s] = tmdb.Season{Number: s, Episodes: named}
	}
	e.tmdb.seasons = map[int]map[int]tmdb.Season{87108: seasons}
	for i := 1; i <= 3; i++ {
		if err := e.st.AddImport(ctx, store.Import{RequestID: r.ID, Season: 1, Episode: i, Source: "/downloads/e.mkv",
			Dest: fmt.Sprintf("/series/Chernobyl (2019)/Season 01/Chernobyl (2019) - S01E%02d.mkv", i), Method: "hardlink"}); err != nil {
			e.t.Fatal(err)
		}
	}
	if _, err := e.st.AddGrab(ctx, store.Grab{RequestID: r.ID, Season: 1, Episode: 4, ReleaseID: "e4", InfoHash: hash40("d"), Title: "Chernobyl.S01E04.ITA.1080p", Method: "magnet"}); err != nil {
		e.t.Fatal(err)
	}
	return r
}

var (
	foldRowRe  = regexp.MustCompile(`<tr class="seasonrow" data-fold="(stagione-\d+)"><th scope="row">(?:<span class="sr">stagione </span>)?(\d+)(?:<span class="sr">,</span> <span class="syear">\d{4}</span>)?</th>`) // the year may follow the number (message 593, 2)
	foldListRe = regexp.MustCompile(`<details class="seasonfold" id="(stagione-\d+)" hx-preserve="true">\s*<summary class="sr">[^<]*</summary>\s*<div class="eplist" id="(stagione-\d+-episodi)" aria-live="polite" hx-get="([^"]+)" hx-trigger="toggle from:closest details once" hx-swap="outerHTML">`)
	epSearchRe = regexp.MustCompile(`<a class="btn small" href="(cerca-torrent\?[^"]*)">Cerca torrent<span class="sr"> (S\d\dE\d\d)</span></a>`)
)

// hasSeasonCell reports whether the table has the row of season n, with its
// year after the number or not (message 593, 2).
func hasSeasonCell(panel string, n int) bool {
	return regexp.MustCompile(fmt.Sprintf(`<th scope="row">(?:<span class="sr">stagione </span>)?%d(?:<span class="sr">,</span> <span class="syear">\d{4}</span>)?</th>`, n)).MatchString(panel)
}

// seasonListSrc is the address of the list of a season as the panel writes it
// (the details of its row), by the number of the season.
func seasonListSrc(t *testing.T, e *env, r store.Request, season int) string {
	t.Helper()
	for _, l := range foldListRe.FindAllStringSubmatch(e.panelOf(r), -1) {
		if l[1] == fmt.Sprintf("stagione-%d", season) {
			return "/" + html.UnescapeString(l[3])
		}
	}
	t.Fatalf("the panel has no list for season %d", season)
	return ""
}

// The cell of a season with episodes opens the list under its row: the row
// says which list is its (the details below carries the address), the cell
// stays plain text for the markup (app.js makes it a button), and a season
// whose episodes are not known has no list. The row of the specials is as it was.
func TestSeasonRowsOpenTheirList(t *testing.T) {
	e := newEnvWith(t, func(o *Options) { o.TorrentBrowser = newFakeBrowser(t) })
	r := e.seasonsShow(25)
	panel := e.panelOf(r)
	rows := foldRowRe.FindAllStringSubmatch(panel, -1)
	if len(rows) != 2 || rows[0][1] != "stagione-1" || rows[1][1] != "stagione-2" {
		t.Fatalf("rows with a list: %v\n%s", rows, panel)
	}
	if !strings.Contains(panel, `<td>3 di 25 in libreria, 1 in download</td>`) || !strings.Contains(panel, `<td>0 di 2 in libreria</td>`) {
		t.Errorf("the cells of the table:\n%s", panel)
	}
	lists := foldListRe.FindAllStringSubmatch(panel, -1)
	if len(lists) != 2 {
		t.Fatalf("lists: %v\n%s", lists, panel)
	}
	for i, l := range lists {
		if l[1] != rows[i][1] || l[2] != rows[i][1]+"-episodi" || html.UnescapeString(l[3]) != fmt.Sprintf("richieste/%d/stagione/%s/episodi", r.ID, rows[i][2]) {
			t.Errorf("list %d: %v does not belong to the row %v", i, l, rows[i])
		}
	}
	if strings.Contains(panel, "openseason") {
		t.Errorf("a row of specials where there are none:\n%s", panel)
	}

	// The first 20 episodes, with name, date and state; «Mostra tutti», at the
	// address in its own markup, gives them all.
	w := e.do(http.MethodGet, "/"+html.UnescapeString(lists[0][3]), nil, htmx)
	mustStatus(t, w, http.StatusOK)
	list := body(w)
	if n := strings.Count(list, `class="epcode"`); n != 20 {
		t.Fatalf("%d episodes, want 20:\n%s", n, list)
	}
	for _, want := range []string{
		`S01E01</span> <span class="epname">Episodio 1</span>`, `S01E20`, `class="epstate st-library">in libreria`,
		`class="epstate st-download">in download`, `class="epstate st-wait">non ancora uscito`, `Mostra tutti`,
	} {
		if !strings.Contains(list, want) {
			t.Errorf("the list lacks %q:\n%s", want, list)
		}
	}
	more := regexp.MustCompile(`href="([^"]+)" hx-get="([^"]+)" hx-target="#stagione-1-episodi"`).FindStringSubmatch(list)
	if more == nil {
		t.Fatalf("no «Mostra tutti»:\n%s", list)
	}
	all := body(e.do(http.MethodGet, "/"+html.UnescapeString(more[2]), nil, htmx))
	if n := strings.Count(all, `class="epcode"`); n != 25 || strings.Contains(all, "Mostra tutti") {
		t.Errorf("%d episodes, want 25 and no «Mostra tutti»", n)
	}

	// A season that is not in the request any more (its episodes stay saved
	// when it is deleted) has no list: «Usa questa» could not link anything to
	// it, the adoption refuses a season the request has no item for.
	var eps []store.Episode
	for i := 1; i <= 3; i++ {
		eps = append(eps, store.Episode{RequestID: r.ID, Season: 3, Episode: i, AirDate: e.now.AddDate(-1, 0, 0)})
	}
	if err := e.st.ReplaceSeason(context.Background(), r.ID, 3, time.Time{}, eps, e.now); err != nil {
		t.Fatal(err)
	}
	if p := e.panelOf(r); !hasSeasonCell(p, 3) || len(foldRowRe.FindAllStringSubmatch(p, -1)) != 2 || strings.Contains(p, `"stagione-3"`) {
		t.Errorf("a season with no item of the request has a list, or no row:\n%s", p)
	}

	// A season whose episodes are not known has no list.
	r2, _, err := e.st.AddRequest(context.Background(), store.Request{Kind: "tv", TMDBID: 1399, Title: "Serie in corso", Year: 2024}, []store.Item{{Season: 1}})
	if err != nil {
		t.Fatal(err)
	}
	if p := e.panelOf(r2); strings.Contains(p, "data-fold") || strings.Contains(p, "seasonfold") {
		t.Errorf("a season with no episodes known has a list:\n%s", p)
	}
}

// An episode of a season, with or without a torrent or a file, has «Cerca
// torrent» and no «Elimina» (only the specials have it); the link carries the
// request, the season, the episode and «Titolo S01E02».
func TestSeasonListLinksToTheSearchOfTheEpisode(t *testing.T) {
	e := newEnvWith(t, func(o *Options) { o.TorrentBrowser = newFakeBrowser(t) })
	r := e.seasonsShow(5)
	list := body(e.do(http.MethodGet, seasonListSrc(t, e, r, 1), nil, htmx))
	if strings.Contains(list, "Elimina") || strings.Contains(list, "elimina") {
		t.Errorf("an «Elimina» in the list of a season:\n%s", list)
	}
	links := map[string]url.Values{}
	for _, m := range epSearchRe.FindAllStringSubmatch(list, -1) {
		u, err := url.Parse(html.UnescapeString(m[1]))
		if err != nil {
			t.Fatal(err)
		}
		links[m[2]] = u.Query()
	}
	if len(links) != 5 {
		t.Fatalf("links %v, want one for each of the five (also the ones in the library and in download):\n%s", links, list)
	}
	q := links["S01E02"]
	if q.Get("q") != "Chernobyl S01E02" || q.Get("richiesta") != fmt.Sprint(r.ID) || q.Get("stagione") != "1" || q.Get("episodio") != "2" {
		t.Errorf("link of S01E02: %v", q)
	}
	// Season 2 is its own list.
	l2 := body(e.do(http.MethodGet, seasonListSrc(t, e, r, 2), nil, htmx))
	if !strings.Contains(l2, `S02E01</span>`) || strings.Contains(l2, "S01E01") {
		t.Errorf("list of season 2:\n%s", l2)
	}
}

// useSeasonReleases are what the search for S01E02 gives: names that say
// nothing of an episode, the right one, other episodes, another season, the
// season, several seasons and the specials.
func useSeasonReleases() []indexer.Release {
	now := time.Now()
	var out []indexer.Release
	for _, title := range []string{
		"Chernobyl Episodio 2 ITA", "Chernobyl S01E02 ITA", "Chernobyl S01E04 ITA", "Chernobyl S02E02 ITA", "Chernobyl S01 ITA",
		"Chernobyl S01-S02 ITA", "Chernobyl S00E02 ITA", "Chernobyl E02 ITA", "Chernobyl E03 ITA",
	} {
		out = append(out, browseRel("alpha", title, 5, time.Hour, now, 5000))
	}
	return out
}

// «Usa questa» of the search of an episode of a season plans the link of the
// torrent to that episode (not a special), with the release it came from; a
// name that says another episode, another season, the whole season or the
// specials is refused with what it says, «accetta» or not; one that says
// nothing, or the same episode, goes through.
func TestBrowseUseOnAnEpisodeOfASeason(t *testing.T) {
	b := newFakeBrowser(t, browseGroup{okStatus("alpha"), useSeasonReleases()})
	b.openAll()
	b.payload = func(rel indexer.Release) indexer.Payload {
		return indexer.Payload{Magnet: "magnet:?xt=urn:btih:" + useHash + "&dn=" + url.QueryEscape(rel.Title)}
	}
	e := newEnvWith(t, func(o *Options) {
		o.TorrentBrowser = b
		o.Downloads = &addClient{fakeDownloads: &fakeDownloads{}}
	})
	r := e.seasonsShow(5)
	list := body(e.do(http.MethodGet, seasonListSrc(t, e, r, 1), nil, htmx))
	var link string
	for _, m := range epSearchRe.FindAllStringSubmatch(list, -1) {
		if m[2] == "S01E02" {
			link = html.UnescapeString(m[1])
		}
	}
	first := openPage(t, e, "/"+link, nil)
	pg := settle(t, e, first, pollOf(t, first))
	if m := scopeLineRe.FindStringSubmatch(pg.body); m == nil || html.UnescapeString(m[1]) != "Chernobyl — S01E02" {
		t.Fatalf("the page does not say the episode:\n%s", pg.body)
	}
	if len(usaForms(t, pg.body)) == 0 {
		t.Fatal("no «Usa questa»")
	}
	for title, said := range map[string]string{
		"Chernobyl S01E04 ITA":  "S01E04",
		"Chernobyl S02E02 ITA":  "S02E02",
		"Chernobyl S01 ITA":     "S01",
		"Chernobyl S01-S02 ITA": "S01-S02",
		"Chernobyl S00E02 ITA":  "S00E02",
		"Chernobyl E03 ITA":     "S01E03",
	} {
		f := useFormOf(t, pg, title)
		for _, accept := range []string{"", "1"} {
			f.fields.Set("accetta", accept)
			w := sendForm(t, e, pg, f, false)
			if w.Code != http.StatusConflict {
				t.Errorf("%s accetta=%q: status %d, want 409", title, accept, w.Code)
				continue
			}
			if bd := body(w); !strings.Contains(bd, "dice "+said+", non S01E02") {
				t.Errorf("%s accetta=%q:\n%s", title, accept, bd)
			}
		}
	}
	if len(b.fetchedCopy()) != 0 || len(e.adopter.planned) != 0 {
		t.Fatalf("a refusal fetched %d or planned %d", len(b.fetchedCopy()), len(e.adopter.planned))
	}
	for _, title := range []string{"Chernobyl Episodio 2 ITA", "Chernobyl S01E02 ITA", "Chernobyl E02 ITA"} {
		mustStatus(t, sendForm(t, e, pg, useFormOf(t, pg, title), false), http.StatusOK)
	}
	e.adopter.mu.Lock()
	defer e.adopter.mu.Unlock()
	if len(e.adopter.planned) != 3 {
		t.Fatalf("planned %d, want 3", len(e.adopter.planned))
	}
	for _, ar := range e.adopter.planned {
		if ar.RequestID != r.ID || ar.Target == nil || ar.Target.Season != 1 || len(ar.Target.Episodes) != 1 || ar.Target.Episodes[0] != 2 || ar.Target.IsSpecial() {
			t.Errorf("target %+v, want the episode S01E02", ar.Target)
		}
		if ar.Chosen == nil || ar.Chosen.Indexer != "alpha" {
			t.Errorf("chosen %+v", ar.Chosen)
		}
	}
}

// An address that names an episode the request has not saved is a free search.
func TestBrowseScopeOfAnEpisodeIsTrueOnlyIfSaved(t *testing.T) {
	b := newFakeBrowser(t, browseGroup{okStatus("alpha"), []indexer.Release{browseRel("alpha", "Heat ITA", 5, time.Hour, time.Now(), 5000)}})
	b.openAll()
	e := newEnvWith(t, func(o *Options) { o.TorrentBrowser = b })
	r := e.seasonsShow(5)
	for name, q := range map[string]url.Values{
		"season not saved":  {"richiesta": {fmt.Sprint(r.ID)}, "stagione": {"3"}, "episodio": {"1"}},
		"episode not saved": {"richiesta": {fmt.Sprint(r.ID)}, "stagione": {"1"}, "episodio": {"9"}},
	} {
		q.Set("q", "heat "+name)
		first := openPage(t, e, "/cerca-torrent?"+q.Encode(), nil)
		pg := settle(t, e, first, pollOf(t, first))
		if scopeLineRe.MatchString(first.body) || scopeLineRe.MatchString(pg.body) || len(scopeHidden(first.body)) != 0 {
			t.Errorf("%s: the page has an episode:\n%s", name, pg.body)
		}
	}
}
