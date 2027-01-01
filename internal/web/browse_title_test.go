package web

import (
	"context"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/tmdb"
)

// SP-2: the specials of a show with no request, on the page of the title
// (read only, from TMDB), searched in «Cerca torrent» and linked by «Usa
// questa» through the plan of a title.

var (
	// The block «Esplora le puntate» of the page: the menu (the address it asks
	// for, by the season it says) and the list that loads first.
	exploreMenuRe = regexp.MustCompile(`<select id="esplora-stagione" name="stagione" aria-labelledby="esplora-titolo" hx-get="([^"]+)" hx-trigger="change" hx-target="#esplora-lista" hx-swap="innerHTML">([\s\S]*?)</select>`)
	exploreOptRe  = regexp.MustCompile(`<option value="(\d+)"( selected)?>([^<]*)</option>`)
	exploreListRe = regexp.MustCompile(`<div id="esplora-lista" aria-live="polite" hx-get="([^"]+)" hx-trigger="load" hx-swap="innerHTML">`)
	titleMagnetFn = func(rel indexer.Release) indexer.Payload {
		return indexer.Payload{Magnet: "magnet:?xt=urn:btih:" + useHash + "&dn=" + url.QueryEscape(rel.Title)}
	}
)

// tmdbSpecials gives Chernobyl (87108, with no request) n specials on TMDB,
// «Speciale i», and says so among the seasons of the show.
func (e *env) tmdbSpecials(n int) {
	e.t.Helper()
	sh := e.tmdb.shows[87108]
	sh.Seasons = slices.Clone(sh.Seasons)
	sh.Seasons[0].EpisodeCount = n
	e.tmdb.shows[87108] = sh
	var named []tmdb.Episode
	for i := 1; i <= n; i++ {
		named = append(named, tmdb.Episode{Number: i, Name: fmt.Sprintf("Speciale %d", i), AirDate: time.Date(2019, 6, i, 0, 0, 0, 0, time.UTC)})
	}
	e.tmdb.seasons = map[int]map[int]tmdb.Season{87108: {0: {Number: 0, Name: "Speciali", Episodes: named}}}
}

// titleEnv is the web with «Cerca torrent» (the search gives the releases of
// useReleases), a client and Chernobyl with n specials on TMDB and no request.
func titleEnv(t *testing.T, n int, opt func(*Options)) (*env, *fakeBrowser) {
	t.Helper()
	b := newFakeBrowser(t, browseGroup{okStatus("alpha"), useReleases()})
	b.openAll()
	b.payload = titleMagnetFn
	e := newEnvWith(t, func(o *Options) {
		o.TorrentBrowser = b
		o.Downloads = &addClient{fakeDownloads: &fakeDownloads{}}
		if opt != nil {
			opt(o)
		}
	})
	e.tmdbSpecials(n)
	return e, b
}

// exploreAddress is the address the menu of «Esplora le puntate» asks when
// the season of the option (by its number) is chosen, as the browser writes it.
func exploreAddress(t *testing.T, page string, season string) string {
	t.Helper()
	m := exploreMenuRe.FindStringSubmatch(page)
	if m == nil {
		t.Fatalf("no menu «Esplora le puntate» in the page:\n%s", page)
	}
	for _, o := range exploreOptRe.FindAllStringSubmatch(m[2], -1) {
		if o[1] == season {
			return "/" + html.UnescapeString(m[1]) + "?stagione=" + o[1]
		}
	}
	t.Fatalf("no option for season %s in %s", season, m[2])
	return ""
}

// titleLinks are the links of the list of the specials of the page of the
// title, as the browser gets them: the specials chosen in the menu of the page.
func titleLinks(t *testing.T, e *env) (byName map[string]string) {
	t.Helper()
	page := e.get("/titolo/tv/87108")
	mustStatus(t, page, http.StatusOK)
	w := e.do(http.MethodGet, exploreAddress(t, body(page), "0"), nil, htmx)
	mustStatus(t, w, http.StatusOK)
	byName = map[string]string{}
	for _, l := range browseLinkRe.FindAllStringSubmatch(body(w), -1) {
		byName[l[2]] = html.UnescapeString(l[1])
	}
	return byName
}

// The page of a show with no request has the block «Esplora le puntate»: a
// menu of the seasons TMDB lists with episodes (in order, the specials first,
// the first one chosen) and the list of that season, loaded when the page
// opens; the lists are not in the page. Not there without «Cerca torrent», for
// a movie or a show that has a request (its panel has its own rows).
func TestTitleExploreBlock(t *testing.T) {
	e, _ := titleEnv(t, 12, nil)
	page := body(e.get("/titolo/tv/87108"))
	m := exploreMenuRe.FindStringSubmatch(page)
	if m == nil || strings.Count(page, `id="esplora-puntate"`) != 1 {
		t.Fatalf("page lacks the block:\n%s", page)
	}
	if m[1] != "titolo/tv/87108/esplora" {
		t.Errorf("the menu asks %q", m[1])
	}
	var opts []string
	for _, o := range exploreOptRe.FindAllStringSubmatch(m[2], -1) {
		opts = append(opts, o[1]+o[2]+":"+o[3])
	}
	want := []string{"0:Speciali — 12 puntate", "1:Stagione 1 — 5 puntate", "2:Stagione 2 — 3 puntate"}
	if !slices.Equal(opts, want) {
		t.Errorf("options %q, want %q", opts, want)
	}
	// The menu starts on «Scegli una stagione», with no list under it (8 December).
	if !strings.Contains(m[2], `<option value="" selected>Scegli una stagione</option>`) || strings.Count(m[2], " selected") != 1 {
		t.Errorf("the menu does not start on «Scegli una stagione»:\n%s", m[2])
	}
	if !strings.Contains(page, `<div id="esplora-lista" aria-live="polite"></div>`) || exploreListRe.MatchString(page) {
		t.Errorf("a list is asked for when the page opens, or the place of the list is not empty:\n%s", page)
	}
	// Choosing the first entry again closes the list: an empty answer.
	if w := e.do(http.MethodGet, "/titolo/tv/87108/esplora?stagione=", nil, htmx); w.Code != http.StatusOK || strings.TrimSpace(body(w)) != "" {
		t.Errorf("the first entry of the menu: %d %q, want 200 and nothing", w.Code, body(w))
	}
	if strings.Contains(page, "Speciale 1") || strings.Contains(page, "S00E01") || strings.Contains(page, "openseason") {
		t.Error("a list is in the page, or the old row of the specials")
	}

	one, _ := titleEnv(t, 1, nil)
	mustContain(t, one.get("/titolo/tv/87108"), `>Speciali — 1 puntata</option>`)

	none, _ := titleEnv(t, 0, nil)
	if pg := body(none.get("/titolo/tv/87108")); strings.Contains(pg, "Speciali —") || !strings.Contains(pg, "Stagione 1 — 5 puntate") {
		t.Errorf("a show with no specials:\n%s", pg)
	}
	off := newEnvWith(t, nil)
	off.tmdbSpecials(12)
	if strings.Contains(body(off.get("/titolo/tv/87108")), "esplora-puntate") {
		t.Error("without «Cerca torrent» there is the block")
	}
	if w := off.get("/titolo/tv/87108/speciali"); w.Code != http.StatusNotFound {
		t.Errorf("the list without «Cerca torrent»: %d", w.Code)
	}
	if strings.Contains(body(e.get("/titolo/movie/192")), "esplora-puntate") {
		t.Error("a movie has the block")
	}

	// A show with a request has the rows of its panel, not this block.
	req, _ := titleEnv(t, 5, nil)
	req.specialsShow(5)
	req.tmdbSpecials(5)
	pg := body(req.get("/titolo/tv/87108"))
	if strings.Contains(pg, "esplora-puntate") || strings.Count(pg, `class="openseason"`) != 1 || !strings.Contains(pg, "richieste/") {
		t.Errorf("the page of a show with a request:\n%s", pg)
	}
}

// The menu asks the list of the season it says: a season of the show has its
// list, with «Titolo S01E02» to search by, the link to «Cerca torrent» for the
// title (season and episode) and no state; one that TMDB has not answers 404.
func TestTitleExploreOtherSeason(t *testing.T) {
	e, _ := titleEnv(t, 3, nil)
	e.tmdb.seasons[87108][1] = tmdb.Season{Number: 1, Episodes: []tmdb.Episode{{Number: 1, Name: "Uno"}, {Number: 2, Name: "Due"}}}
	page := body(e.get("/titolo/tv/87108"))
	w := e.do(http.MethodGet, exploreAddress(t, page, "1"), nil, htmx)
	mustStatus(t, w, http.StatusOK)
	mustContain(t, w, `<span class="epcode">S01E02</span>`, "Due<")
	if strings.Contains(body(w), "epstate") || strings.Contains(body(w), "Elimina") {
		t.Errorf("a state or an «Elimina»:\n%s", body(w))
	}
	var link string
	for _, l := range regexp.MustCompile(`<a class="btn small" href="(cerca-torrent\?[^"]*)">Cerca torrent<span class="sr"> S01E02</span></a>`).FindAllStringSubmatch(body(w), -1) {
		link = html.UnescapeString(l[1])
	}
	u, err := url.Parse(link)
	if err != nil || link == "" {
		t.Fatalf("no link for S01E02:\n%s", body(w))
	}
	if q := u.Query(); q.Get("q") != "Chernobyl S01E02" || q.Get("titolo") != "tv:87108" || q.Get("stagione") != "1" || q.Get("episodio") != "2" || q.Get("richiesta") != "" {
		t.Errorf("link %q", link)
	}
	if w := e.do(http.MethodGet, "/titolo/tv/87108/esplora?stagione=x", nil, htmx); w.Code != http.StatusNotFound {
		t.Errorf("a season that is not a number: %d", w.Code)
	}
	// The address of the season of the show is the same list.
	mustContain(t, e.do(http.MethodGet, "/titolo/tv/87108/stagione/1/episodi", nil, htmx), `<span class="epcode">S01E01</span>`)
}

// The list: the names of TMDB, the link of each special to «Cerca
// torrent» for the title, no state; the first 20 and «Mostra tutti».
func TestTitleSpecialsList(t *testing.T) {
	e, _ := titleEnv(t, 25, nil)
	byName := titleLinks(t, e)
	if len(byName) != 20 {
		t.Fatalf("%d links by name, want 20", len(byName))
	}
	u, _ := url.Parse(byName["S00E02"])
	if u.Path != "cerca-torrent" {
		t.Errorf("link %q", byName["S00E02"])
	}
	if q := u.Query(); q.Get("q") != "Chernobyl Speciale 2" || q.Get("titolo") != "tv:87108" || q.Get("stagione") != "0" || q.Get("episodio") != "2" || q.Get("richiesta") != "" {
		t.Errorf("link by name %q", byName["S00E02"])
	}

	w := e.do(http.MethodGet, "/titolo/tv/87108/speciali", nil, htmx)
	mustStatus(t, w, http.StatusOK)
	mustContain(t, w, "Speciale 1<", "Speciale 20<", `<span class="epcode">S00E01</span>`, "Mostra tutti")
	if strings.Contains(body(w), "Speciale 21") || strings.Contains(body(w), "epstate") || strings.Contains(body(w), "in libreria") {
		t.Errorf("more than the first 20, or a state:\n%s", body(w))
	}
	all := html.UnescapeString(regexp.MustCompile(`href="([^"]*tutti=1)"`).FindStringSubmatch(body(w))[1])
	if all != "titolo/tv/87108/speciali?tutti=1" {
		t.Errorf("all = %q", all)
	}
	mustContain(t, e.do(http.MethodGet, "/"+all, nil, htmx), "Speciale 25<")

	// The same through the general route.
	mustContain(t, e.do(http.MethodGet, "/titolo/tv/87108/stagione/0/episodi", nil, htmx), "Speciale 1<")
	for _, path := range []string{"/titolo/tv/87108/stagione/x/episodi", "/titolo/movie/192/speciali", "/titolo/tv/0/speciali"} {
		if w := e.do(http.MethodGet, path, nil, htmx); w.Code != http.StatusNotFound {
			t.Errorf("GET %s: %d, want 404", path, w.Code)
		}
	}
}

// A show whose season 0 has no episode on TMDB (the page is lazy and says so
// when the list is opened), and a special with no name (searched by its code).
func TestTitleSpecialsListEmptyAndWithoutName(t *testing.T) {
	e, _ := titleEnv(t, 3, nil)
	e.tmdb.seasons[87108][0] = tmdb.Season{Number: 0, Episodes: []tmdb.Episode{{Number: 2}}}
	byName := titleLinks(t, e)
	if q, _ := url.Parse(byName["S00E02"]); q.Query().Get("q") != "Chernobyl S00E02" {
		t.Errorf("special with no name: %q", byName["S00E02"])
	}
	e.tmdb.seasons[87108][0] = tmdb.Season{Number: 0}
	w := e.do(http.MethodGet, "/titolo/tv/87108/speciali", nil, htmx)
	mustStatus(t, w, http.StatusOK)
	if !strings.Contains(body(w), "Nessuno speciale.") || strings.Contains(body(w), "<ul") {
		t.Errorf("empty list:\n%s", body(w))
	}
}

// openTitleSearch opens the page with the search of the special of the
// title, as the link gives it, and waits for the results.
func openTitleSearch(t *testing.T, e *env, link string) (browserPage, browserPage) {
	t.Helper()
	first := openPage(t, e, "/"+link, nil)
	return first, settle(t, e, first, pollOf(t, first))
}

// The link of the list starts the search for the special of the title: the
// label, the field and the hidden fields (the title, not a request) that keep
// it when the text is changed by hand, the sort and filter links through the
// token; «Scarica» is the same form as always.
func TestBrowseScopeOfATitleSpecial(t *testing.T) {
	e, b := titleEnv(t, 5, nil)
	byName := titleLinks(t, e)
	first, pg := openTitleSearch(t, e, byName["S00E02"])
	if m := scopeLineRe.FindStringSubmatch(pg.body); m == nil || html.UnescapeString(m[1]) != "Chernobyl — S00E02 (speciale)" {
		t.Fatalf("the special is not named:\n%s", pg.body)
	}
	if got := b.searched(); !slices.Equal(got, []string{"Chernobyl Speciale 2"}) {
		t.Errorf("searched %v", got)
	}
	hidden := scopeHidden(first.body)
	if hidden.Get("titolo") != "tv:87108" || hidden.Get("stagione") != "0" || hidden.Get("episodio") != "2" || hidden.Has("richiesta") || len(hidden) != 3 {
		t.Errorf("hidden fields of the form of the field: %v", hidden)
	}
	for _, m := range headRe.FindAllStringSubmatch(pg.body, -1) {
		if strings.Contains(m[1], "titolo") || strings.Contains(m[1], "episodio") {
			t.Errorf("sort link carries the special: %s", m[1])
		}
		if sorted := openPage(t, e, "/"+html.UnescapeString(m[1]), nil); !scopeLineRe.MatchString(sorted.body) {
			t.Errorf("sorted by %s lost the special", m[2])
		}
	}

	// A new text, sent as the browser sends the form: the same special.
	hidden.Set("q", "Chernobyl S00E02")
	w := e.do(http.MethodGet, "/cerca-torrent?"+hidden.Encode(), nil, nil)
	mustStatus(t, w, http.StatusOK)
	if !scopeLineRe.MatchString(body(w)) || scopeHidden(body(w)).Get("titolo") != "tv:87108" {
		t.Errorf("the refined search lost the special:\n%s", body(w))
	}
	for _, f := range scaricaForms(t, pg.body) {
		if len(f.fields) != 2 || strings.Contains(f.tag, "titolo") || strings.Contains(f.tag, "episodio") {
			t.Errorf("the form of «Scarica» changed: %s", f.tag)
		}
	}
	if forms := usaForms(t, pg.body); len(forms) != len(useReleases()) {
		t.Errorf("%d forms of «Usa questa»", len(forms))
	}
	for _, f := range usaForms(t, pg.body) {
		if len(f.fields) > 3 || strings.Contains(f.tag, "titolo") || strings.Contains(f.tag, "episodio") {
			t.Errorf("the form of «Usa questa» says more than the search and the release: %s", f.tag)
		}
	}
}

// What the address says that is not true is dropped: a free search, no error.
func TestBrowseScopeOfATitleThatIsNotTrue(t *testing.T) {
	e, b := titleEnv(t, 5, nil)
	cases := map[string]url.Values{
		"episode not on TMDB": {"titolo": {"tv:87108"}, "stagione": {"0"}, "episodio": {"9"}},
		"a season":            {"titolo": {"tv:87108"}, "stagione": {"1"}, "episodio": {"1"}},
		"no episode":          {"titolo": {"tv:87108"}, "stagione": {"0"}},
		"a movie":             {"titolo": {"movie:87108"}, "stagione": {"0"}, "episodio": {"2"}},
		"not a number":        {"titolo": {"tv:abc"}, "stagione": {"0"}, "episodio": {"2"}},
		"no kind":             {"titolo": {"87108"}, "stagione": {"0"}, "episodio": {"2"}},
		"a show TMDB lacks":   {"titolo": {"tv:5"}, "stagione": {"0"}, "episodio": {"2"}},
		"episode zero":        {"titolo": {"tv:87108"}, "stagione": {"0"}, "episodio": {"0"}},
	}
	for name, q := range cases {
		q.Set("q", "heat "+name)
		first := openPage(t, e, "/cerca-torrent?"+q.Encode(), nil)
		pg := settle(t, e, first, pollOf(t, first))
		if scopeLineRe.MatchString(first.body) || scopeLineRe.MatchString(pg.body) || len(scopeHidden(first.body)) != 0 || len(usaForms(t, pg.body)) != 0 {
			t.Errorf("%s: the page has a special:\n%s", name, pg.body)
		}
	}
	if n := len(b.searched()); n != len(cases) {
		t.Errorf("%d searches, want %d", n, len(cases))
	}
}

// A title that has a request by now: the special is the request's when it is
// one of its saved episodes, else the search is a free one.
func TestBrowseScopeOfATitleThatHasARequest(t *testing.T) {
	e, _ := titleEnv(t, 5, nil)
	r := e.specialsShow(5)
	e.tmdbSpecials(7) // TMDB has two more than the request saved
	q := func(ep string) string {
		return "/cerca-torrent?" + url.Values{"q": {"heat"}, "titolo": {"tv:87108"}, "stagione": {"0"}, "episodio": {ep}}.Encode()
	}
	first := openPage(t, e, q("2"), nil)
	settle(t, e, first, pollOf(t, first))
	hidden := scopeHidden(first.body)
	if hidden.Get("richiesta") != fmt.Sprint(r.ID) || hidden.Has("titolo") || hidden.Get("episodio") != "2" {
		t.Errorf("a title with a request: %v", hidden)
	}
	free := openPage(t, e, q("7"), nil)
	if scopeLineRe.MatchString(free.body) || len(scopeHidden(free.body)) != 0 {
		t.Errorf("a special the request has not saved:\n%s", free.body)
	}
}

// The page of the menu shows the last search with its title special and
// «Pulisci» forgets both: the field has no hidden fields after.
func TestBrowseScopeOfATitleIsPartOfTheLastSearch(t *testing.T) {
	e, _ := titleEnv(t, 5, nil)
	byName := titleLinks(t, e)
	openTitleSearch(t, e, byName["S00E03"])
	again := openPage(t, e, "/cerca-torrent", nil)
	if m := scopeLineRe.FindStringSubmatch(again.body); m == nil || html.UnescapeString(m[1]) != "Chernobyl — S00E03 (speciale)" {
		t.Errorf("the last search lost its special:\n%s", again.body)
	}
	if h := scopeHidden(again.body); h.Get("titolo") != "tv:87108" || h.Get("episodio") != "3" {
		t.Errorf("hidden fields %v", h)
	}
	m := clearBtnRe.FindStringSubmatch(again.body)
	if m == nil {
		t.Fatalf("no «Pulisci»:\n%s", again.body)
	}
	if w := e.do(http.MethodPost, "/"+html.UnescapeString(m[1]), nil, nil); w.Code != http.StatusSeeOther && w.Code != http.StatusFound {
		t.Fatalf("clear answered %d", w.Code)
	}
	empty := openPage(t, e, "/cerca-torrent", nil)
	if scopeLineRe.MatchString(empty.body) || len(scopeHidden(empty.body)) != 0 {
		t.Errorf("«Pulisci» left the special:\n%s", empty.body)
	}
	// A search from the menu (the field alone, no hidden fields) is free.
	free := openPage(t, e, "/cerca-torrent?"+url.Values{"q": {"heat"}}.Encode(), nil)
	if scopeLineRe.MatchString(free.body) || len(scopeHidden(free.body)) != 0 {
		t.Errorf("a search of the menu has the special:\n%s", free.body)
	}
}

// «Usa questa» for a special of a title with no request: the plan of the title
// (a request of specials only, made by the confirmation), with the release.
func TestBrowseUseForATitleSpecialPlansTheTitle(t *testing.T) {
	e, b := titleEnv(t, 5, nil)
	byName := titleLinks(t, e)
	_, pg := openTitleSearch(t, e, byName["S00E02"])
	f := useFormOf(t, pg, "Chernobyl Speciale 2 ITA")
	w := sendForm(t, e, pg, f, true)
	mustStatus(t, w, http.StatusOK)
	if got := w.Header().Get("HX-Push-Url"); !strings.HasPrefix(got, "cerca-torrent?lavoro="+f.fields.Get("lavoro")) {
		t.Errorf("the plan is pushed under %q", got)
	}
	confirm, _ := formWithAction(t, body(w), "/collega/conferma")
	if confirm != "/titolo/tv/87108/collega/conferma" {
		t.Errorf("the confirmation posts to %q", confirm)
	}
	if requestCount(t, e.st) != 0 {
		t.Fatal("the plan made a request")
	}
	e.adopter.mu.Lock()
	defer e.adopter.mu.Unlock()
	if len(e.adopter.planned) != 1 || len(e.adopter.adopted) != 0 {
		t.Fatalf("planned %d, adopted %d", len(e.adopter.planned), len(e.adopter.adopted))
	}
	ar := e.adopter.planned[0]
	if ar.RequestID != 0 || ar.ForTitle == nil || ar.ForTitle.TMDBID != 87108 || ar.ForTitle.Kind != tmdb.KindShow || len(ar.ForTitle.Seasons) != 0 {
		t.Errorf("planned %+v, title %+v", ar, ar.ForTitle)
	}
	if ar.Target == nil || ar.Target.Season != 0 || !slices.Equal(ar.Target.Episodes, []int{2}) || !ar.Target.IsSpecial() || ar.Payload == nil {
		t.Errorf("target %+v", ar.Target)
	}
	if c := ar.Chosen; c == nil || c.Indexer != "alpha" || c.Refused != "" || c.ReleaseID != indexer.Release(useReleases()[0]).ID() {
		t.Errorf("chosen %+v", c)
	}
	if got := b.fetchedCopy(); len(got) != 1 {
		t.Errorf("fetched %v", got)
	}
}

// The refusals are the ones of the request: below the minimum, a name that
// says another episode, nothing planned; a failed fetch keeps the choices.
func TestBrowseUseForATitleSpecialRefusals(t *testing.T) {
	e, b := titleEnv(t, 5, nil)
	byName := titleLinks(t, e)
	_, pg := openTitleSearch(t, e, byName["S00E02"])
	under := useFormOf(t, pg, "Chernobyl Speciale 2 ENG")
	under.fields.Del("accetta")
	if w := sendForm(t, e, pg, under, false); w.Code != http.StatusConflict || !strings.Contains(body(w), "sotto il minimo") {
		t.Errorf("below the minimum: %d\n%s", w.Code, body(w))
	}
	for _, accept := range []string{"", "1"} {
		f := useFormOf(t, pg, "Chernobyl S00E04 ITA")
		f.fields.Set("accetta", accept)
		if w := sendForm(t, e, pg, f, false); w.Code != http.StatusConflict || !strings.Contains(body(w), "dice S00E04, non S00E02") {
			t.Errorf("another episode, accetta=%q: %d\n%s", accept, w.Code, body(w))
		}
	}
	b.fetchErr = &requests.FetchError{Indexer: "alpha", Err: fmt.Errorf("boom")}
	if w := sendForm(t, e, pg, useFormOf(t, pg, "Chernobyl Speciale 2 ITA"), false); w.Code != http.StatusBadGateway || len(usaForms(t, body(w))) != len(useReleases()) {
		t.Errorf("fetch failure: %d\n%s", w.Code, body(w))
	}
	if len(e.adopter.planned) != 0 || requestCount(t, e.st) != 0 {
		t.Error("a refusal planned or made something")
	}
}

// The whole way with the real service: the confirmation of the plan makes the
// request of specials only, with the special 2 and the grab chosen by hand.
func TestBrowseUseForATitleSpecialConfirmMakesARequestOfSpecialsOnly(t *testing.T) {
	client := newUseClient("Chernobyl.Speciale.2.ITA.1080p-GRP")
	e, _ := titleEnv(t, 5, realUse(client))
	byName := titleLinks(t, e)
	_, pg := openTitleSearch(t, e, byName["S00E02"])
	w := sendForm(t, e, pg, useFormOf(t, pg, "Chernobyl Speciale 2 ITA"), false)
	mustStatus(t, w, http.StatusOK)
	confirm, form := formWithAction(t, body(w), "/collega/conferma")
	if requestCount(t, e.st) != 0 {
		t.Fatal("the plan made a request")
	}
	mustStatus(t, e.post(confirm, form), http.StatusOK)
	ctx := context.Background()
	req, err := e.st.RequestByTMDB(ctx, "tv", 87108)
	if err != nil {
		t.Fatalf("no request after the confirmation: %v", err)
	}
	items, _ := e.st.Items(ctx, req.ID)
	if len(items) != 1 || items[0].Season != 0 || items[0].Episode != 2 || items[0].State != store.StateSent {
		t.Errorf("items %+v, want only the special 2, sent", items)
	}
	eps, _ := e.st.Episodes(ctx, req.ID)
	if len(eps) != 5 || eps[0].Season != 0 {
		t.Errorf("episodes %+v, want the 5 specials of TMDB", eps)
	}
	gs, _ := e.st.Grabs(ctx, req.ID)
	if len(gs) != 1 || gs[0].Season != 0 || gs[0].Episode != 2 || gs[0].InfoHash != useHash || gs[0].ReleaseID != indexer.Release(useReleases()[0]).ID() {
		t.Fatalf("grabs %+v", gs)
	}
	if !hasChosenEvent(t, e, req.ID, gs[0].ID) {
		t.Error("no event «chosen» for the grab")
	}
	mustStatus(t, e.post(confirm, form), http.StatusGone)
	if requestCount(t, e.st) != 1 {
		t.Errorf("%d requests", requestCount(t, e.st))
	}
}

// The title got a request after the search: the special is the request's when
// it is one of its saved episodes (planned against the request), otherwise a
// clear error and nothing is fetched or planned.
func TestBrowseUseForATitleThatGotARequest(t *testing.T) {
	for _, saved := range []bool{true, false} {
		t.Run(fmt.Sprint("saved=", saved), func(t *testing.T) {
			e, b := titleEnv(t, 5, nil)
			byName := titleLinks(t, e)
			_, pg := openTitleSearch(t, e, byName["S00E02"])
			f := useFormOf(t, pg, "Chernobyl Speciale 2 ITA")

			ctx := context.Background()
			r, _, err := e.st.AddRequest(ctx, store.Request{Kind: "tv", TMDBID: 87108, Title: "Chernobyl", Year: 2019}, []store.Item{{Season: 1}})
			if err != nil {
				t.Fatal(err)
			}
			if saved {
				eps := []store.Episode{{RequestID: r.ID, Season: 0, Episode: 2, AirDate: e.now.AddDate(-1, 0, 0)}}
				if err := e.st.ReplaceSeason(ctx, r.ID, 0, time.Time{}, eps, e.now); err != nil {
					t.Fatal(err)
				}
			}
			w := sendForm(t, e, pg, f, false)
			e.adopter.mu.Lock()
			defer e.adopter.mu.Unlock()
			if saved {
				mustStatus(t, w, http.StatusOK)
				if len(e.adopter.planned) != 1 || e.adopter.planned[0].RequestID != r.ID || e.adopter.planned[0].ForTitle != nil ||
					e.adopter.planned[0].Target == nil || !slices.Equal(e.adopter.planned[0].Target.Episodes, []int{2}) || e.adopter.planned[0].Chosen == nil {
					t.Fatalf("planned %+v", e.adopter.planned)
				}
				if confirm, _ := formWithAction(t, body(w), "/collega/conferma"); confirm != fmt.Sprintf("/richieste/%d/collega/conferma", r.ID) {
					t.Errorf("the confirmation posts to %q", confirm)
				}
				return
			}
			mustStatus(t, w, http.StatusConflict)
			if !strings.Contains(body(w), "Il titolo ora ha una richiesta") || !strings.Contains(body(w), "riparti dalla pagina del titolo") {
				t.Errorf("answer:\n%s", body(w))
			}
			if len(usaForms(t, body(w))) != len(useReleases()) {
				t.Error("the choices are gone")
			}
			if len(e.adopter.planned) != 0 || len(b.fetchedCopy()) != 0 {
				t.Errorf("planned %d, fetched %d", len(e.adopter.planned), len(b.fetchedCopy()))
			}
		})
	}
}

// The title of the indexer says nothing, the torrent says another episode (a
// magnet with its name): refused for a title as for a request, no plan kept
// for a confirmation, nothing made, and «accetta» changes nothing.
func TestBrowseUseForATitleSpecialNameOfTheTorrentSaysAnotherEpisode(t *testing.T) {
	client := newUseClient("x")
	e, b := titleEnv(t, 5, realUse(client))
	b.payload = func(indexer.Release) indexer.Payload {
		return indexer.Payload{Magnet: "magnet:?xt=urn:btih:" + useHash + "&dn=Chernobyl.S02E04.ITA.1080p-GRP"}
	}
	byName := titleLinks(t, e)
	_, pg := openTitleSearch(t, e, byName["S00E02"])
	f := useFormOf(t, pg, "Chernobyl Speciale 2 ITA")
	for _, accept := range []string{"", "1"} {
		f.fields.Set("accetta", accept)
		for _, htmx := range []bool{false, true} {
			w := sendForm(t, e, pg, f, htmx)
			mustStatus(t, w, http.StatusConflict)
			if !strings.Contains(body(w), "dice S02E04, non S00E02") || strings.Contains(body(w), "/collega/conferma") {
				t.Errorf("accetta=%q htmx=%v:\n%s", accept, htmx, body(w))
			}
		}
	}
	if requestCount(t, e.st) != 0 || client.n != 0 {
		t.Errorf("something was made: %d requests, %d sent", requestCount(t, e.st), client.n)
	}
}

// An episode of a season of a show with no request, the whole way with the real
// service (D50): the menu of «Esplora le puntate» gives the link, the search
// has the episode as its scope (the label, no request), «Usa questa» plans the
// title and its confirmation makes the request of episodes only: the item of
// the episode (no item of the season), the season saved, the grab chosen by hand.
func TestBrowseUseForAnEpisodeOfATitleMakesARequestOfEpisodesOnly(t *testing.T) {
	client := newUseClient("Chernobyl.S01E02.ITA.1080p-GRP")
	b := newFakeBrowser(t, browseGroup{okStatus("alpha"), useSeasonReleases()})
	b.openAll()
	b.payload = titleMagnetFn
	e := newEnvWith(t, func(o *Options) {
		o.TorrentBrowser = b
		realUse(client)(o)
	})
	e.tmdbSpecials(3)
	e.tmdb.seasons[87108][1] = tmdb.Season{Number: 1, Episodes: []tmdb.Episode{{Number: 1, Name: "Uno"}, {Number: 2, Name: "Due"}, {Number: 3, Name: "Tre"}}}
	list := body(e.do(http.MethodGet, exploreAddress(t, body(e.get("/titolo/tv/87108")), "1"), nil, htmx))
	var link string
	for _, m := range regexp.MustCompile(`<a class="btn small" href="(cerca-torrent\?[^"]*)">Cerca torrent<span class="sr"> (S01E\d\d)</span></a>`).FindAllStringSubmatch(list, -1) {
		if m[2] == "S01E02" {
			link = html.UnescapeString(m[1])
		}
	}
	if link == "" {
		t.Fatalf("no link for S01E02:\n%s", list)
	}
	_, pg := openTitleSearch(t, e, link)
	if m := scopeLineRe.FindStringSubmatch(pg.body); m == nil || html.UnescapeString(m[1]) != "Chernobyl — S01E02" {
		t.Fatalf("the page does not say the episode:\n%s", pg.body)
	}
	w := sendForm(t, e, pg, useFormOf(t, pg, "Chernobyl S01E02 ITA"), false)
	mustStatus(t, w, http.StatusOK)
	confirm, form := formWithAction(t, body(w), "/collega/conferma")
	if requestCount(t, e.st) != 0 {
		t.Fatal("the plan made a request")
	}
	mustStatus(t, e.post(confirm, form), http.StatusOK)
	ctx := context.Background()
	req, err := e.st.RequestByTMDB(ctx, "tv", 87108)
	if err != nil {
		t.Fatalf("no request after the confirmation: %v", err)
	}
	items, _ := e.st.Items(ctx, req.ID)
	if len(items) != 1 || items[0].Season != 1 || items[0].Episode != 2 || items[0].State != store.StateSent {
		t.Errorf("items %+v, want only the episode (1, 2), sent", items)
	}
	if seasons, _ := e.st.Seasons(ctx, req.ID); len(seasons) != 1 || seasons[0].Season != 1 {
		t.Errorf("seasons %+v, want season 1 saved", seasons)
	}
}
