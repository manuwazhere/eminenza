package web

import (
	"context"
	"html"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/store"
)

var (
	browseLinkRe  = regexp.MustCompile(`<a class="btn small" href="(cerca-torrent\?[^"]*)">Cerca torrent<span class="sr"> (S00E\d+)</span></a>`)
	scopeLineRe   = regexp.MustCompile(`<p class="ctscope">Per: ([^<]*)</p>`)
	ctFormHidden  = regexp.MustCompile(`(?s)<form class="ctform".*?</form>`)
	ctHiddenInput = regexp.MustCompile(`<input type="hidden" name="([^"]*)" value="([^"]*)">`)
)

// scopeEnv is a page of «Cerca torrent» with a client, and a show with five
// specials; the search gives two releases at once.
func scopeEnv(t *testing.T) (*env, *fakeBrowser, store.Request) {
	t.Helper()
	b := newFakeBrowser(t, browseGroup{okStatus("alpha"), []indexer.Release{
		browseRel("alpha", "Heat ITA", 5, time.Hour, time.Now(), 5000),
		browseRel("alpha", "Heat Old ITA", 1, time.Hour, time.Now(), 5000),
	}})
	b.openAll()
	e := getEnv(t, b, &addClient{fakeDownloads: &fakeDownloads{}})
	return e, b, e.specialsShowBare(5)
}

// specialsLinks are the links «Cerca torrent» of the list of the specials of
// a request, as the panel's own list gives them, by the code of the episode.
func specialsLinks(t *testing.T, e *env, r store.Request) map[string]string {
	t.Helper()
	src := html.UnescapeString(hxGet.FindStringSubmatch(e.panelOf(r))[1])
	w := e.do(http.MethodGet, "/"+src, nil, htmx)
	mustStatus(t, w, http.StatusOK)
	out := map[string]string{}
	for _, m := range browseLinkRe.FindAllStringSubmatch(body(w), -1) {
		out[m[2]] = html.UnescapeString(m[1])
	}
	return out
}

// scopeHidden are the hidden fields of the form of the field, as the browser
// sends them with the text.
func scopeHidden(body string) url.Values {
	v := url.Values{}
	for _, m := range ctHiddenInput.FindAllStringSubmatch(ctFormHidden.FindString(body), -1) {
		v.Add(m[1], html.UnescapeString(m[2]))
	}
	return v
}

// The link of a special in the panel opens the page with the search started
// by the name, the field filled and the special named; the search keeps it:
// sorting, filtering and a new text typed in the field never lose it, and
// «Scarica» still sends only the search and the release.
func TestBrowseScopeFromTheLinkOfASpecial(t *testing.T) {
	e, b, r := scopeEnv(t)
	links := specialsLinks(t, e, r)
	if len(links) != 5 {
		t.Fatalf("links of the list: %v", links)
	}
	link := links["S00E02"]
	u, _ := url.Parse(link)
	if q := u.Query(); q.Get("q") != "Chernobyl Speciale 2" || q.Get("richiesta") != strconv.FormatInt(r.ID, 10) || q.Get("stagione") != "0" || q.Get("episodio") != "2" {
		t.Fatalf("link %q", link)
	}
	first := openPage(t, e, "/"+link, nil) // the whole page: the form of the field is in it
	pg := settle(t, e, first, pollOf(t, first))
	if m := scopeLineRe.FindStringSubmatch(pg.body); m == nil || html.UnescapeString(m[1]) != "Chernobyl — S00E02 (speciale)" {
		t.Errorf("the special is not named:\n%s", pg.body)
	}
	if got := b.searched(); !slices.Equal(got, []string{"Chernobyl Speciale 2"}) {
		t.Errorf("searched %v", got)
	}
	if m := fieldRe.FindStringSubmatch(first.body); m == nil || m[2] != "Chernobyl Speciale 2" {
		t.Errorf("the field is not filled:\n%s", pg.body)
	}
	hidden := scopeHidden(first.body)
	if hidden.Get("richiesta") != strconv.FormatInt(r.ID, 10) || hidden.Get("stagione") != "0" || hidden.Get("episodio") != "2" {
		t.Errorf("the form of the field lost the special: %v", hidden)
	}

	// Sort and filter links go through the token: the special stays, and the
	// addresses do not carry it (nothing the browser can change).
	for _, m := range headRe.FindAllStringSubmatch(pg.body, -1) {
		if strings.Contains(m[1], "richiesta") || strings.Contains(m[1], "episodio") {
			t.Errorf("sort link carries the special: %s", m[1])
		}
		sorted := openPage(t, e, "/"+html.UnescapeString(m[1]), nil)
		if !scopeLineRe.MatchString(sorted.body) {
			t.Errorf("sorted by %s lost the special", m[2])
		}
	}
	for _, m := range filterRe.FindAllStringSubmatch(pg.body, -1) {
		if f := openPage(t, e, "/"+html.UnescapeString(m[1]), nil); !scopeLineRe.MatchString(f.body) {
			t.Errorf("filter %s lost the special", m[2])
		}
	}

	// A new text in the field, sent as the browser sends the form: the
	// hidden fields come with it, and the new search is for the same special.
	hidden.Set("q", "Chernobyl S00E02")
	w := e.do(http.MethodGet, "/cerca-torrent?"+hidden.Encode(), nil, nil)
	mustStatus(t, w, http.StatusOK)
	if !scopeLineRe.MatchString(body(w)) {
		t.Errorf("the refined search lost the special:\n%s", body(w))
	}
	// The page answers while the search runs in the background: the fake has
	// the text when it is called, which under load can be after the answer.
	eventually(t, "the refined search reaches the indexers", func() bool { return len(b.searched()) >= 2 })
	if got := b.searched(); len(got) != 2 || got[1] != "Chernobyl S00E02" {
		t.Errorf("searched %v", got)
	}

	// With the special named there is one action on a row, «Usa questa» (8
	// December): no «Scarica» beside it, and its form sends only the search and
	// the release, as «Scarica» does (the special is in the search).
	if n := len(scaricaForms(t, pg.body)); n != 0 {
		t.Errorf("%d forms of «Scarica» in the results of a special, want none", n)
	}
	uses := usaForms(t, pg.body)
	if len(uses) == 0 {
		t.Fatal("no «Usa questa»")
	}
	for _, f := range uses {
		if f.fields.Get("lavoro") == "" || f.fields.Get("release") == "" || strings.Contains(f.tag, "richiesta") || strings.Contains(f.tag, "episodio") {
			t.Errorf("the form of «Usa questa» carries the special: %s", f.tag)
		}
	}
}

// What the address says that is not true is dropped: the search is a free
// one, with no error and nothing said.
func TestBrowseScopeThatIsNotTrueIsIgnored(t *testing.T) {
	e, b, r := scopeEnv(t)
	film, _, err := e.st.AddRequest(context.Background(), store.Request{Kind: "movie", TMDBID: 603, Title: "Matrix", Year: 1999}, []store.Item{{}})
	if err != nil {
		t.Fatal(err)
	}
	rid, fid := strconv.FormatInt(r.ID, 10), strconv.FormatInt(film.ID, 10)
	cases := map[string]url.Values{
		"no such request":                  {"richiesta": {"9999"}, "stagione": {"0"}, "episodio": {"2"}},
		"a movie":                          {"richiesta": {fid}, "stagione": {"0"}, "episodio": {"2"}},
		"special not saved":                {"richiesta": {rid}, "stagione": {"0"}, "episodio": {"99"}},
		"an episode not saved of a season": {"richiesta": {rid}, "stagione": {"1"}, "episodio": {"99"}},
		"no episode":                       {"richiesta": {rid}, "stagione": {"0"}},
		"junk":                             {"richiesta": {"abc"}, "stagione": {"x"}, "episodio": {"-1"}},
	}
	for name, q := range cases {
		q.Set("q", "heat "+name)
		first := openPage(t, e, "/cerca-torrent?"+q.Encode(), nil)
		pg := settle(t, e, first, pollOf(t, first))
		if scopeLineRe.MatchString(first.body) || scopeLineRe.MatchString(pg.body) || len(scopeHidden(first.body)) != 0 {
			t.Errorf("%s: the page has a special:\n%s", name, pg.body)
		}
		if titles := relTitles(pg.body); len(titles) != 2 {
			t.Errorf("%s: the search did not run as a free one: %v", name, titles)
		}
	}
	if n := len(b.searched()); n != len(cases) {
		t.Errorf("%d searches, want %d", n, len(cases))
	}
}

// The page of the menu shows the last search with its special, and
// «Pulisci» forgets both.
func TestBrowseScopeIsPartOfTheLastSearch(t *testing.T) {
	e, _, r := scopeEnv(t)
	link := specialsLinks(t, e, r)["S00E03"]
	pg := openPage(t, e, "/"+link, nil)
	settle(t, e, pg, pollOf(t, pg))

	again := openPage(t, e, "/cerca-torrent", nil)
	if m := scopeLineRe.FindStringSubmatch(again.body); m == nil || html.UnescapeString(m[1]) != "Chernobyl — S00E03 (speciale)" {
		t.Errorf("the last search lost its special:\n%s", again.body)
	}
	if h := scopeHidden(again.body); h.Get("episodio") != "3" {
		t.Errorf("hidden fields %v", h)
	}
	m := clearBtnRe.FindStringSubmatch(again.body)
	if m == nil {
		t.Fatalf("no «Pulisci»:\n%s", again.body)
	}
	w := e.do(http.MethodPost, "/"+html.UnescapeString(m[1]), nil, nil)
	if w.Code != http.StatusSeeOther && w.Code != http.StatusFound {
		t.Fatalf("clear answered %d", w.Code)
	}
	empty := openPage(t, e, "/cerca-torrent", nil)
	if scopeLineRe.MatchString(empty.body) || len(scopeHidden(empty.body)) != 0 {
		t.Errorf("«Pulisci» left the special:\n%s", empty.body)
	}
	_ = r
}

// A special without a name on TMDB is searched by its code: the link never
// has an empty text (that would show the last search, not start one).
func TestBrowseScopeLinkOfASpecialWithoutName(t *testing.T) {
	e, _, r := scopeEnv(t)
	e.tmdb.seasons = nil
	link := specialsLinks(t, e, r)["S00E04"]
	if u, _ := url.Parse(link); u.Query().Get("q") != "Chernobyl S00E04" {
		t.Errorf("link %q", link)
	}
}

// With the free search off (no Prowlarr) there is no link, as there is no page.
func TestBrowseLinkOfASpecialIsOnlyWhereThePageIs(t *testing.T) {
	e := newEnv(t)
	r := e.specialsShow(3)
	if links := specialsLinks(t, e, r); len(links) != 0 {
		t.Errorf("links without the page: %v", links)
	}
	src := html.UnescapeString(hxGet.FindStringSubmatch(e.panelOf(r))[1])
	if w := e.do(http.MethodGet, "/"+src, nil, htmx); strings.Contains(body(w), "Cerca torrent") {
		t.Error("the list has «Cerca torrent» with no page")
	}
}
