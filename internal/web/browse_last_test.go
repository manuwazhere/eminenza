package web

import (
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/indexer"
)

var (
	clearBtnRe = regexp.MustCompile(`<button class="btn" type="submit" formaction="([^"]*)" formmethod="post"[^>]*>Pulisci</button>`)
	fieldRe    = regexp.MustCompile(`<input id="ct-q"[^>]*name="([^"]*)" value="([^"]*)"`)
)

// lastEnv is a page with a client (so «Scarica» is there) and a search that
// has two films and a show; the search is over and its page is returned.
func lastEnv(t *testing.T) (*env, *fakeBrowser, *addClient, browserPage) {
	t.Helper()
	e0 := time.Now()
	b := newFakeBrowser(t, browseGroup{okStatus("alpha"), []indexer.Release{
		browseRel("alpha", "Heat ITA", 5, time.Hour, e0, 2000),
		browseRel("alpha", "Heat Old ITA", 1, time.Hour, e0, 2000),
		browseRel("alpha", "Heat Show ITA", 9, time.Hour, e0, 5000),
	}})
	b.openAll()
	c := &addClient{fakeDownloads: &fakeDownloads{}}
	e := getEnv(t, b, c)
	e.now = e0
	pg := openPage(t, e, "/cerca-torrent?q=heat", nil)
	pg = settle(t, e, pg, pollOf(t, pg))
	return e, b, c, pg
}

// The page of the menu shows the last search again, with no new search.
func TestBrowseLastSearchIsShownAgainWithoutSearching(t *testing.T) {
	e, b, _, first := lastEnv(t)
	want := relTitles(first.body)
	if len(want) != 3 {
		t.Fatalf("setup: %v", want)
	}
	pg := openPage(t, e, "/cerca-torrent", nil)
	if got := relTitles(pg.body); !slices.Equal(got, want) {
		t.Errorf("titles %v, want %v", got, want)
	}
	if m := fieldRe.FindStringSubmatch(pg.body); m == nil || m[2] != "heat" {
		t.Errorf("the field is not filled:\n%s", pg.body)
	}
	if !strings.Contains(pg.body, "alpha: 3 risultati") {
		t.Errorf("no chips:\n%s", pg.body)
	}
	if n := len(b.searched()); n != 1 {
		t.Errorf("%d searches: re-entering must not search", n)
	}
}

// A last search that is still going on is shown going on, and polled.
func TestBrowseLastSearchInProgressKeepsPolling(t *testing.T) {
	b := newFakeBrowser(t, browseGroup{okStatus("alpha"), nil})
	e := browseEnv(t, b)
	openPage(t, e, "/cerca-torrent?q=heat", nil)
	pg := openPage(t, e, "/cerca-torrent", nil)
	if !strings.Contains(pg.body, "Ricerca in corso") || !pollRe.MatchString(pg.body) {
		t.Errorf("not shown in progress:\n%s", pg.body)
	}
	b.openAll()
	settle(t, e, pg, pollOf(t, pg))
	if n := len(b.searched()); n != 1 { // it starts beside the page: counted once it is over
		t.Errorf("%d searches", n)
	}
}

// With no search the page is the empty form.
func TestBrowseNoLastSearchIsTheEmptyForm(t *testing.T) {
	e := browseEnv(t, newFakeBrowser(t, browseGroup{okStatus("alpha"), nil}))
	pg := openPage(t, e, "/cerca-torrent", nil)
	if strings.Contains(pg.body, `id="trovati"`) || clearBtnRe.MatchString(pg.body) {
		t.Errorf("not empty:\n%s", pg.body)
	}
}

// «Pulisci» as the browser sends it (the button's address and the field of
// the form) forgets the search; the page after it, and the next one, are empty.
func TestBrowseClearForgetsTheLastSearch(t *testing.T) {
	e, b, _, _ := lastEnv(t)
	pg := openPage(t, e, "/cerca-torrent", nil)
	m := clearBtnRe.FindStringSubmatch(pg.body)
	f := fieldRe.FindStringSubmatch(pg.body)
	if m == nil || f == nil {
		t.Fatalf("no «Pulisci» next to «Cerca»:\n%s", pg.body)
	}
	if strings.Index(pg.body, ">Cerca</button>") > strings.Index(pg.body, ">Pulisci</button>") {
		t.Error("«Pulisci» is not after «Cerca»")
	}
	u := pg.resolve(t, html.UnescapeString(m[1]), pg.base(t))
	// Guarded like the other POST of the page: nothing is cleared.
	for name, tc := range map[string]struct {
		host   string
		header map[string]string
		want   int
	}{
		"other origin": {"arr.lan:8787", map[string]string{"Origin": "http://evil.example"}, http.StatusForbidden},
		"other host":   {"evil.example", map[string]string{"Origin": "http://evil.example"}, http.StatusMisdirectedRequest},
		"cross-site":   {"arr.lan:8787", map[string]string{"Sec-Fetch-Site": "cross-site"}, http.StatusForbidden},
	} {
		r := httptest.NewRequest(http.MethodPost, u.RequestURI(), strings.NewReader(""))
		r.Host = tc.host
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		for k, v := range tc.header {
			r.Header.Set(k, v)
		}
		w := httptest.NewRecorder()
		e.h.ServeHTTP(w, r)
		if w.Code != tc.want {
			t.Errorf("%s: status %d, want %d", name, w.Code, tc.want)
		}
	}
	if got := relTitles(openPage(t, e, "/cerca-torrent", nil).body); len(got) != 3 {
		t.Errorf("a refused request cleared the search: %v", got)
	}
	w := e.do(http.MethodPost, u.RequestURI(), url.Values{f[1]: {html.UnescapeString(f[2])}}, nil)
	mustStatus(t, w, http.StatusSeeOther)
	// The address as the browser resolves it, from the page of the button.
	loc := pg.resolve(t, w.Header().Get("Location"), pg.base(t))
	if loc.Path != "/cerca-torrent" || loc.RawQuery != "" {
		t.Fatalf("Location %q", w.Header().Get("Location"))
	}
	for range 2 {
		got := openPage(t, e, loc.RequestURI(), nil)
		if len(relTitles(got.body)) != 0 || strings.Contains(got.body, `id="trovati"`) || strings.Contains(got.body, `value="heat"`) || clearBtnRe.MatchString(got.body) {
			t.Errorf("not empty after «Pulisci»:\n%s", got.body)
		}
	}
	if n := len(b.searched()); n != 1 {
		t.Errorf("%d searches", n)
	}
}

// A new search is the remembered one; the old one is an ordinary job.
func TestBrowseNewSearchReplacesTheLastOne(t *testing.T) {
	e, b, _, first := lastEnv(t)
	e.srv.opt.TorrentBrowser = newFakeBrowser(t, browseGroup{okStatus("beta"), []indexer.Release{
		browseRel("beta", "Other ITA", 3, time.Hour, e.now, 2000),
	}})
	e.srv.opt.TorrentBrowser.(*fakeBrowser).openAll()
	pg := openPage(t, e, "/cerca-torrent?q=other", nil)
	settle(t, e, pg, pollOf(t, pg))
	got := openPage(t, e, "/cerca-torrent", nil)
	if titles := relTitles(got.body); !slices.Equal(titles, []string{"Other ITA"}) {
		t.Errorf("titles %v", titles)
	}
	if m := fieldRe.FindStringSubmatch(got.body); m == nil || m[2] != "other" {
		t.Errorf("field: %v", m)
	}
	// The old one expires as any other.
	e.now = e.now.Add(browseTTL + time.Minute)
	if len(b.searched()) != 1 {
		t.Fatal("setup")
	}
	if tok := regexp.MustCompile(`name="lavoro" value="([0-9a-f]+)"`).FindStringSubmatch(first.body); tok == nil {
		t.Fatal("no token in the first page")
	} else if body := body(e.get("/cerca-torrent/risultati?lavoro=" + tok[1])); !strings.Contains(body, "La ricerca è scaduta, rifalla") {
		t.Errorf("the old search is still there:\n%s", body)
	}
	if titles := relTitles(openPage(t, e, "/cerca-torrent", nil).body); !slices.Equal(titles, []string{"Other ITA"}) {
		t.Errorf("the last one expired: %v", titles)
	}
}

// The last search does not expire, any number of minutes; the others do.
func TestBrowseLastSearchDoesNotExpire(t *testing.T) {
	e, _, _, first := lastEnv(t)
	want := relTitles(first.body)
	e.now = e.now.Add(3 * time.Hour)
	if got := relTitles(openPage(t, e, "/cerca-torrent", nil).body); !slices.Equal(got, want) {
		t.Errorf("after 3 hours: %v, want %v", got, want)
	}
	e.now = e.now.Add(3 * time.Hour) // looked at, or not: still there
	if got := relTitles(openPage(t, e, "/cerca-torrent", nil).body); !slices.Equal(got, want) {
		t.Errorf("after 6 hours: %v", got)
	}
}

// Eight searches are kept, the last among them: a ninth makes room by
// dropping the oldest of the others.
func TestBrowseLastSearchCountsAndIsNeverEvicted(t *testing.T) {
	b := newFakeBrowser(t, browseGroup{okStatus("alpha"), nil})
	e := browseEnv(t, b)
	e0 := time.Now()
	for i := range 20 {
		e.now = e0.Add(time.Duration(i) * time.Second)
		openPage(t, e, "/cerca-torrent?q=t"+string(rune('a'+i)), nil)
	}
	e.srv.browse.mu.Lock()
	n, last := len(e.srv.browse.jobs), e.srv.browse.jobs[e.srv.browse.last]
	e.srv.browse.mu.Unlock()
	if n != browseMaxJobs || last == nil || last.text != "tt" {
		t.Errorf("%d jobs, last %v", n, last)
	}
}

// «Scarica» on the remembered search, from the page of the menu, even after
// the 15 minutes.
func TestBrowseLastSearchCanBeDownloaded(t *testing.T) {
	e, _, c, _ := lastEnv(t)
	e.now = e.now.Add(browseTTL + 10*time.Minute)
	pg := openPage(t, e, "/cerca-torrent", nil)
	f := dlFormOf(t, scaricaForms(t, pg.body), pg, "Heat ITA")
	if f.fields.Get("lavoro") == "" || f.fields.Get("release") == "" {
		t.Fatalf("form %v", f)
	}
	w := sendForm(t, e, pg, f, false)
	mustStatus(t, w, http.StatusSeeOther)
	if len(c.adds()) != 1 {
		t.Errorf("%d adds", len(c.adds()))
	}
}

// The category and the sort last chosen are shown again on re-entry.
func TestBrowseLastSearchKeepsCategoryAndSort(t *testing.T) {
	e, _, _, pg := lastEnv(t)
	var film, seeder string
	for _, m := range filterRe.FindAllStringSubmatch(pg.body, -1) {
		if m[2] == "Film" {
			film = m[1]
		}
	}
	if film == "" {
		t.Fatalf("no Film link:\n%s", pg.body)
	}
	pg = getRef(t, e, pg, film, nil).page
	for _, m := range headRe.FindAllStringSubmatch(pg.body, -1) {
		if m[2] == "seeder" {
			seeder = m[1]
		}
	}
	if seeder == "" {
		t.Fatalf("no seeder link:\n%s", pg.body)
	}
	// First click on «Seeder» is the largest first; a second one turns it round.
	pg = getRef(t, e, pg, seeder, nil).page
	for _, m := range headRe.FindAllStringSubmatch(pg.body, -1) {
		if m[2] == "seeder" {
			seeder = m[1]
		}
	}
	pg = getRef(t, e, pg, seeder, nil).page
	want := []string{"Heat Old ITA", "Heat ITA"}
	if got := relTitles(pg.body); !slices.Equal(got, want) {
		t.Fatalf("setup: %v", got)
	}
	got := openPage(t, e, "/cerca-torrent", nil)
	if titles := relTitles(got.body); !slices.Equal(titles, want) {
		t.Errorf("titles %v, want %v", titles, want)
	}
	if !strings.Contains(got.body, `aria-sort="ascending"`) || !regexp.MustCompile(`aria-current="true">Film `).MatchString(got.body) {
		t.Errorf("the choices are not shown:\n%s", got.body)
	}
}
