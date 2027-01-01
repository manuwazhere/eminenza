package web

import (
	"context"
	"html"
	"net/http"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/store"
)

var reTabs = regexp.MustCompile(`<div id="schede" hx-get="([^"]+)" hx-trigger="(every \d+s)" hx-swap="outerHTML">`)

// tabsOf reads the address the tabs ask for themselves at, and how often,
// from a page or a fragment.
func tabsOf(t *testing.T, markup string) (addr, every string) {
	t.Helper()
	m := reTabs.FindStringSubmatch(markup)
	if m == nil {
		t.Fatalf("no tabs that ask for themselves in:\n%s", markup)
	}
	return "/" + html.UnescapeString(m[1]), m[2]
}

func (e *env) found(r store.Request, season int) {
	e.t.Helper()
	err := e.st.ReplaceFound(context.Background(), r.ID, season, 0, []store.FoundRelease{
		{ReleaseID: "rel" + string(rune('0'+season)), Status: store.FoundAccepted, Title: "Show.S0" + string(rune('0'+season)) + ".ITA.1080p", Indexer: "TrackerUno", Indexers: "TrackerUno", Score: 100, FoundAt: e.now},
	})
	if err != nil {
		e.t.Fatal(err)
	}
}

// A season added while the page of the releases is open: its tab comes by
// itself, without loading the page again, and says «nuova» for a minute.
// The tabs ask every 30 s, every 10 s while a search may add one (a season
// asked for with no saved search yet); the table is never asked again.
// Before, the tab came only when the page was loaded again by
// hand.
func TestReleaseTabsComeByThemselves(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	r, _, err := e.st.AddRequest(ctx, store.Request{Kind: "tv", TMDBID: 105, Title: "Sex and the City", Year: 1998}, []store.Item{{Season: 3}, {Season: 4}})
	if err != nil {
		t.Fatal(err)
	}
	e.found(r, 3)
	e.found(r, 4)
	page := body(e.get("/richieste/1/release?stagione=3&episodio=0"))
	if strings.Contains(page, "nuova") {
		t.Error("a tab of the page as loaded says «nuova»")
	}
	addr, every := tabsOf(t, page)
	if every != "every 30s" || !strings.HasPrefix(addr, "/richieste/1/release/schede?stagione=3&episodio=0&visti=3-0,4-0") {
		t.Fatalf("tabs ask at %q, %s", addr, every)
	}

	// The season is asked for: no tab yet, but the tabs ask more often.
	if err := e.st.SetItem(ctx, r.ID, 5, 0, store.StateRequested, ""); err != nil {
		t.Fatal(err)
	}
	w := e.do(http.MethodGet, addr, nil, htmx)
	mustStatus(t, w, http.StatusOK)
	addr, every = tabsOf(t, body(w))
	if every != "every 10s" || strings.Contains(body(w), "Stagione 5") {
		t.Fatalf("a season asked for, not searched yet: %s\n%s", every, body(w))
	}

	// Its search comes: the tab, «nuova», and back to every 30 s.
	e.found(r, 5)
	w = e.do(http.MethodGet, addr, nil, htmx)
	mustContain(t, w, "Stagione 5 (pacchetto)", `<span class="tag new">nuova</span>`, `aria-current="page">Stagione 3 (pacchetto)`)
	if strings.Count(body(w), "nuova") != 1 {
		t.Errorf("more than the new tab says «nuova»:\n%s", body(w))
	}
	addr, every = tabsOf(t, body(w))
	if every != "every 30s" || !strings.Contains(addr, "&nuove=5-0@") {
		t.Fatalf("after the search: %q, %s", addr, every)
	}
	e.now = e.now.Add(30 * time.Second)
	w = e.do(http.MethodGet, addr, nil, htmx)
	mustContain(t, w, `<span class="tag new">nuova</span>`)
	addr, _ = tabsOf(t, body(w))
	e.now = e.now.Add(31 * time.Second)
	w = e.do(http.MethodGet, addr, nil, htmx)
	mustContain(t, w, "Stagione 5 (pacchetto)")
	mustNotContain(t, w, "nuova")
	if addr, _ = tabsOf(t, body(w)); !strings.Contains(addr, "visti=3-0,4-0,5-0") {
		t.Errorf("a minute later the tab is not among the seen: %q", addr)
	}
	mustNotContain(t, w, `<table class="releases">`)

	// Asked for by hand, without htmx: the page.
	w = e.get(addr)
	mustStatus(t, w, http.StatusSeeOther)
}

// A page with no saved search at all waits too, and is loaded again whole
// when the first search comes: it has no table to keep.
func TestReleasePageWithNoSearchLoadsAgainWhenOneComes(t *testing.T) {
	e := newEnv(t)
	r := e.addShow()
	page := body(e.get("/richieste/1/release"))
	if !strings.Contains(page, "Nessuna ricerca salvata") {
		t.Fatal("not the empty page")
	}
	addr, every := tabsOf(t, page)
	if every != "every 10s" || !strings.Contains(addr, "vuota=1") {
		t.Fatalf("empty page asks at %q, %s", addr, every)
	}
	if w := e.do(http.MethodGet, addr, nil, htmx); w.Header().Get("HX-Refresh") != "" {
		t.Error("loaded again with nothing new")
	}
	e.found(r, 1)
	if w := e.do(http.MethodGet, addr, nil, htmx); w.Header().Get("HX-Refresh") != "true" {
		t.Errorf("the first search came: HX-Refresh %q, want true", w.Header().Get("HX-Refresh"))
	}
}
