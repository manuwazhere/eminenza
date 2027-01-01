package web

import (
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

var (
	tabRe      = regexp.MustCompile(`<a class="cttablink" href="([^"]*)"( aria-current="page")?>(?:<span class="cttabscope">([^<]*)</span> )?<span class="cttablabel">([^<]*)</span>(?: <span class="count">(\d+)</span>)?</a>`)
	tabCloseRe = regexp.MustCompile(`<form class="cttabclose" method="post" action="([^"]*)"><input type="hidden" name="lavoro" value="([^"]*)"><input type="hidden" name="corrente" value="([^"]*)"><button class="ctx" type="submit" aria-label="([^"]*)">`)
)

// tabLabels are the labels of the tabs of a page, in the order it shows them,
// and the one that is the current one ("" when none).
func tabLabels(body string) (labels []string, cur string) {
	for _, m := range tabRe.FindAllStringSubmatch(body, -1) {
		labels = append(labels, html.UnescapeString(m[4]))
		if m[2] != "" {
			cur = html.UnescapeString(m[4])
		}
	}
	return labels, cur
}

// search opens the page of a search by text and waits for its end.
func tabSearch(t *testing.T, e *env, text string) browserPage {
	t.Helper()
	pg := openPage(t, e, "/cerca-torrent?q="+url.QueryEscape(text), nil)
	settle(t, e, pg, pollOf(t, pg))
	return openPage(t, e, "/cerca-torrent", nil) // the whole page again, with the count of the tab
}

// closeForm is the form of the × of the tab with this label, as the markup
// has it: the address and what the browser sends.
func closeForm(t *testing.T, pg browserPage, label string) (*url.URL, url.Values) {
	t.Helper()
	for _, m := range tabCloseRe.FindAllStringSubmatch(pg.body, -1) {
		if strings.Contains(html.UnescapeString(m[4]), "«"+label+"»") {
			return pg.resolve(t, html.UnescapeString(m[1]), pg.base(t)), url.Values{"lavoro": {m[2]}, "corrente": {m[3]}}
		}
	}
	t.Fatalf("no × for %q:\n%s", label, pg.body)
	return nil, nil
}

func tabEnv(t *testing.T) (*env, *fakeBrowser) {
	t.Helper()
	e, b, _, _ := lastEnv(t)
	return e, b
}

// Every search that is there is a tab, the oldest first; the one the page
// shows is the current one, and a tab opens its search with no new search.
// The tab looked at is the one the menu shows again.
func TestBrowseTabsOneForEachSearch(t *testing.T) {
	e, b := tabEnv(t) // the first search, «heat», is over
	second := tabSearch(t, e, "other")
	labels, cur := tabLabels(second.body)
	if !slices.Equal(labels, []string{"heat", "other"}) || cur != "other" {
		t.Fatalf("tabs %v, current %q:\n%s", labels, cur, second.body)
	}
	// The results are counted once the search is over.
	if m := tabRe.FindAllStringSubmatch(second.body, -1); m[0][5] != "3" {
		t.Errorf("the count of the first tab: %q", m[0][5])
	}
	// The link of the first tab, as the browser follows it.
	first := openPage(t, e, "/"+html.UnescapeString(tabRe.FindAllStringSubmatch(second.body, -1)[0][1]), nil)
	if _, cur := tabLabels(first.body); cur != "heat" {
		t.Errorf("current tab %q after opening the first", cur)
	}
	if got := relTitles(first.body); len(got) != 3 {
		t.Errorf("the first search is not shown: %v", got)
	}
	if m := fieldRe.FindStringSubmatch(first.body); m == nil || m[2] != "heat" {
		t.Errorf("the field: %v", m)
	}
	if n := len(b.searched()); n != 2 {
		t.Errorf("%d searches: a tab must not search again", n)
	}
	// What the menu shows again is the one looked at last.
	menu := openPage(t, e, "/cerca-torrent", nil)
	if _, cur := tabLabels(menu.body); cur != "heat" {
		t.Errorf("the menu shows %q, want heat", cur)
	}
}

// No search, no row of tabs.
func TestBrowseNoSearchNoTabs(t *testing.T) {
	e := browseEnv(t, newFakeBrowser(t, browseGroup{okStatus("alpha"), nil}))
	pg := openPage(t, e, "/cerca-torrent", nil)
	if strings.Contains(pg.body, "cttabs") {
		t.Errorf("tabs with no search:\n%s", pg.body)
	}
}

// The × of a tab, as the browser sends it, cancels and forgets that search at
// once; the page goes on with the search it was on, or with the one that
// remains; nothing is closed by a request that is not the page's own.
func TestBrowseTabClose(t *testing.T) {
	e, _ := tabEnv(t)
	tabSearch(t, e, "other")
	pg := tabSearch(t, e, "third") // heat, other, third; third is the current one
	if labels, _ := tabLabels(pg.body); !slices.Equal(labels, []string{"heat", "other", "third"}) {
		t.Fatalf("tabs %v", labels)
	}
	u, form := closeForm(t, pg, "other")
	if u.Path != "/cerca-torrent/chiudi" {
		t.Fatalf("the × goes to %s", u)
	}
	// Guarded like the other POST of the page: nothing is closed.
	for name, tc := range map[string]struct {
		host   string
		header map[string]string
		want   int
	}{
		"other origin": {"arr.lan:8787", map[string]string{"Origin": "http://evil.example"}, http.StatusForbidden},
		"other host":   {"evil.example", map[string]string{"Origin": "http://evil.example"}, http.StatusMisdirectedRequest},
		"cross-site":   {"arr.lan:8787", map[string]string{"Sec-Fetch-Site": "cross-site"}, http.StatusForbidden},
	} {
		r := httptest.NewRequest(http.MethodPost, u.RequestURI(), strings.NewReader(form.Encode()))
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
	if labels, _ := tabLabels(openPage(t, e, "/cerca-torrent", nil).body); len(labels) != 3 {
		t.Fatalf("a refused request closed a tab: %v", labels)
	}
	// A GET changes nothing.
	mustStatus(t, e.do(http.MethodGet, u.RequestURI(), nil, nil), http.StatusNotFound)

	// Close a tab that is not the one the page shows: the page stays on its search.
	w := e.do(http.MethodPost, u.RequestURI(), form, nil)
	mustStatus(t, w, http.StatusSeeOther)
	loc := pg.resolve(t, w.Header().Get("Location"), pg.base(t))
	if !strings.Contains(loc.RawQuery, "lavoro="+form.Get("corrente")) {
		t.Fatalf("Location %q", w.Header().Get("Location"))
	}
	after := openPage(t, e, loc.RequestURI(), nil)
	if labels, cur := tabLabels(after.body); !slices.Equal(labels, []string{"heat", "third"}) || cur != "third" {
		t.Errorf("tabs %v, current %q", labels, cur)
	}
	e.srv.browse.mu.Lock()
	_, there := e.srv.browse.jobs[form.Get("lavoro")]
	e.srv.browse.mu.Unlock()
	if there {
		t.Error("the closed search is still in memory")
	}
	if got := body(e.get("/cerca-torrent/risultati?lavoro=" + form.Get("lavoro"))); !strings.Contains(got, "La ricerca è scaduta, rifalla") {
		t.Errorf("the closed search answers:\n%s", got)
	}

	// Close the current one: the page goes to the last one that is left.
	u, form = closeForm(t, after, "third")
	w = e.do(http.MethodPost, u.RequestURI(), form, nil)
	mustStatus(t, w, http.StatusSeeOther)
	loc = after.resolve(t, w.Header().Get("Location"), after.base(t))
	if loc.Path != "/cerca-torrent" || loc.RawQuery != "" {
		t.Fatalf("Location %q", w.Header().Get("Location"))
	}
	left := openPage(t, e, loc.RequestURI(), nil)
	if labels, cur := tabLabels(left.body); !slices.Equal(labels, []string{"heat"}) || cur != "heat" {
		t.Errorf("tabs %v, current %q", labels, cur)
	}

	// Close the only one: the empty form, no tabs.
	u, form = closeForm(t, left, "heat")
	mustStatus(t, e.do(http.MethodPost, u.RequestURI(), form, nil), http.StatusSeeOther)
	empty := openPage(t, e, "/cerca-torrent", nil)
	if strings.Contains(empty.body, "cttabs") || strings.Contains(empty.body, `id="trovati"`) {
		t.Errorf("not empty:\n%s", empty.body)
	}
	// Closing again, or something that was never there, is nothing.
	mustStatus(t, e.do(http.MethodPost, u.RequestURI(), form, nil), http.StatusSeeOther)
	mustStatus(t, e.do(http.MethodPost, "/cerca-torrent/chiudi", url.Values{}, nil), http.StatusBadRequest)
}

// A search closed while it goes on is cancelled.
func TestBrowseTabCloseCancelsTheSearch(t *testing.T) {
	b := newFakeBrowser(t, browseGroup{okStatus("alpha"), nil}) // never opens
	e := browseEnv(t, b)
	pg := openPage(t, e, "/cerca-torrent?q=slow", nil)
	e.srv.browse.mu.Lock()
	var j *browseJob
	for _, x := range e.srv.browse.jobs {
		j = x
	}
	e.srv.browse.mu.Unlock()
	u, form := closeForm(t, pg, "slow")
	mustStatus(t, e.do(http.MethodPost, u.RequestURI(), form, nil), http.StatusSeeOther)
	eventually(t, "the search is cancelled", func() bool {
		j.mu.Lock()
		defer j.mu.Unlock()
		return j.done && j.failed == "La ricerca è stata interrotta."
	})
}

// «Pulisci» takes away the search the page shows from the tabs too, and the
// other searches stay.
func TestBrowseClearTakesTheCurrentTabAway(t *testing.T) {
	e, _ := tabEnv(t)
	pg := tabSearch(t, e, "other")
	m := clearBtnRe.FindStringSubmatch(pg.body)
	f := fieldRe.FindStringSubmatch(pg.body)
	if m == nil || f == nil {
		t.Fatal("no «Pulisci»")
	}
	u := pg.resolve(t, html.UnescapeString(m[1]), pg.base(t))
	mustStatus(t, e.do(http.MethodPost, u.RequestURI(), url.Values{f[1]: {"other"}}, nil), http.StatusSeeOther)
	got := openPage(t, e, "/cerca-torrent", nil)
	if labels, cur := tabLabels(got.body); !slices.Equal(labels, []string{"heat"}) || cur != "" {
		t.Errorf("tabs %v, current %q", labels, cur)
	}
	if strings.Contains(got.body, `id="trovati"`) {
		t.Error("the page shows a search after «Pulisci»")
	}
}

// Nine searches: eight tabs, the oldest is gone, the last is there.
func TestBrowseTabsAreFew(t *testing.T) {
	b := newFakeBrowser(t, browseGroup{okStatus("alpha"), nil})
	e := browseEnv(t, b)
	e0 := time.Now()
	var pg browserPage
	for i := range 9 {
		e.now = e0.Add(time.Duration(i) * time.Second)
		pg = openPage(t, e, "/cerca-torrent?q=text"+string(rune('a'+i)), nil)
	}
	labels, cur := tabLabels(pg.body)
	if len(labels) != browseMaxJobs || slices.Contains(labels, "texta") || cur != "texti" || labels[len(labels)-1] != "texti" {
		t.Errorf("tabs %v, current %q", labels, cur)
	}
	b.openAll()
}

// A tab not looked at for the time of a search is gone; the one the page
// shows is not, however long.
func TestBrowseTabsExpire(t *testing.T) {
	e, _ := tabEnv(t)
	tabSearch(t, e, "other")
	e.now = e.now.Add(browseTTL + time.Minute)
	pg := openPage(t, e, "/cerca-torrent", nil)
	if labels, cur := tabLabels(pg.body); !slices.Equal(labels, []string{"other"}) || cur != "other" {
		t.Errorf("tabs %v, current %q", labels, cur)
	}
	e.now = e.now.Add(5 * time.Hour)
	if labels, _ := tabLabels(openPage(t, e, "/cerca-torrent", nil).body); !slices.Equal(labels, []string{"other"}) {
		t.Errorf("the last tab expired: %v", labels)
	}
}

// The search of a special has its code in the tab, and the long text is cut.
func TestBrowseTabOfASpecial(t *testing.T) {
	e, _, r := scopeEnv(t)
	link := specialsLinks(t, e, r)["S00E02"]
	first := openPage(t, e, "/"+link, nil)
	settle(t, e, first, pollOf(t, first))
	pg := openPage(t, e, "/cerca-torrent", nil)
	m := tabRe.FindAllStringSubmatch(pg.body, -1)
	if len(m) != 1 || m[0][3] != "S00E02" || m[0][4] != "Chernobyl Speciale 2" || m[0][2] == "" {
		t.Errorf("the tab: %q\n%s", m, pg.body)
	}
	long := tabSearch(t, e, strings.Repeat("abcdefghij ", 8))
	_, cur := tabLabels(long.body)
	if n := len([]rune(cur)); n > 28 || !strings.HasSuffix(cur, "…") {
		t.Errorf("label %q (%d characters)", cur, n)
	}
}

// The row of tabs scrolls by itself on a narrow screen: the page does not.
func TestBrowseTabsStyle(t *testing.T) {
	css, err := os.ReadFile("static/app.css")
	if err != nil {
		t.Fatal(err)
	}
	section := string(css)[strings.Index(string(css), "«Cerca torrent» (D49)"):]
	nav := regexp.MustCompile(`(?m)^\.cttabsnav \{([^}]*)\}`).FindStringSubmatch(section)
	if nav == nil || !strings.Contains(nav[1], "overflow-x: auto") || !strings.Contains(nav[1], "max-width: 100%") {
		t.Errorf("the row of tabs does not scroll by itself: %v", nav)
	}
	if strings.Contains(section, ":has(") {
		t.Error("the style of the page uses :has")
	}
}
