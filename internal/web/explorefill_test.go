package web

import (
	"context"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"testing"

	"github.com/manuwazhere/eminenza/internal/tmdb"
)

// wideTMDB gives every discover page 20 titles of their own, in 5 pages,
// and remembers which pages were asked.
type wideTMDB struct {
	TMDB
	mu    sync.Mutex
	pages []int
	total int
}

func (w *wideTMDB) DiscoverPage(_ context.Context, k tmdb.Kind, o tmdb.DiscoverOptions) (tmdb.Page, error) {
	p := max(o.Page, 1)
	w.mu.Lock()
	w.pages = append(w.pages, p)
	w.mu.Unlock()
	var res []tmdb.SearchResult
	for i := 0; i < 20; i++ {
		id := 10000 + (p-1)*20 + i
		res = append(res, tmdb.SearchResult{Kind: k, ID: id, Title: fmt.Sprintf("Titolo %d", id), PosterPath: "/w.jpg"})
	}
	return tmdb.Page{Page: p, TotalPages: w.total, Results: res}, nil
}

func (w *wideTMDB) reset() {
	w.mu.Lock()
	w.pages = nil
	w.mu.Unlock()
}

func wideEnv(t *testing.T, totalPages int) (*env, *wideTMDB) {
	var wide *wideTMDB
	e := newEnvWith(t, func(o *Options) { wide = &wideTMDB{TMDB: o.TMDB, total: totalPages}; o.TMDB = wide })
	return e, wide
}

var cardRe = regexp.MustCompile(`class="card"`)

func moreOf(t *testing.T, html string) string {
	t.Helper()
	m := regexp.MustCompile(`<a class="btn" href="([^"]+)" hx-get`).FindStringSubmatch(html)
	if m == nil {
		return ""
	}
	return strings.ReplaceAll(m[1], "&amp;", "&")
}

func TestReadExploreFill(t *testing.T) {
	for _, c := range []struct {
		q    string
		want exploreFill
	}{
		{"", exploreFill{}},
		{"pagine=3", exploreFill{}},
		{"titoli=0&colonne=6", exploreFill{}},
		{"titoli=20&colonne=6&righe=3", exploreFill{Titles: 24, Cols: 6, Rows: 3}},          // whole rows
		{"titoli=24&colonne=6&righe=3", exploreFill{Titles: 24, Cols: 6, Rows: 3}},          // already whole
		{"titoli=20", exploreFill{Titles: 20, Cols: 1, Rows: 1}},                            // columns and rows missing: kept within range
		{"titoli=9999&colonne=100&righe=100", exploreFill{Titles: 200, Cols: 12, Rows: 10}}, // the limit
	} {
		q, _ := url.ParseQuery(c.q)
		if got := readExploreFill(q); got != c.want {
			t.Errorf("%q = %+v, want %+v", c.q, got, c.want)
		}
	}
	f := exploreFill{Titles: 24, Cols: 6, Rows: 3}
	if n := f.next(); n.Titles != 42 || n.Cols != 6 || n.Rows != 3 {
		t.Errorf("next = %+v", n)
	}
	if n := (exploreFill{Titles: 198, Cols: 6, Rows: 3}).next(); n.Titles != 200 {
		t.Errorf("next at the limit = %+v", n)
	}
}

// Esplora with titoli: the pages of TMDB that are needed, the first titles
// that are asked for (whole rows), the next load a screen of rows more, and
// the old addresses by pages still work.
func TestExploreFillsByTitles(t *testing.T) {
	e, wide := wideEnv(t, 5)
	w := e.get("/esplora/?tipo=film&genere=35&ordine=popolari&titoli=45&colonne=9&righe=3")
	html := body(w)
	mustStatus(t, w, 200)
	if n := len(cardRe.FindAllString(html, -1)); n != 45 {
		t.Fatalf("%d cards, want 45", n)
	}
	if got := fmt.Sprint(wide.pages); got != "[1 2 3]" {
		t.Errorf("pages read %s, want [1 2 3]", got)
	}
	mustContain(t, w, "45 titoli caricati.")
	more := moreOf(t, html)
	if !strings.Contains(more, "titoli=72") || !strings.Contains(more, "colonne=9") || !strings.Contains(more, "righe=3") || !strings.Contains(more, "genere=35") {
		t.Errorf("more = %q, want 45 + 9×3 = 72 titles", more)
	}
	mustContain(t, w, `data-fill="esplora/?tipo=film&amp;genere=35&amp;ordine=popolari"`, `data-asked="45"`, `data-loaded="45"`, `data-more="1"`)

	// The next load: the pages already read, and the new ones, shown up to 72.
	wide.reset()
	w = e.get("/" + more)
	if n := len(cardRe.FindAllString(body(w), -1)); n != 72 {
		t.Errorf("next load: %d cards, want 72", n)
	}

	// The end of the list: 5 pages of 20 are 100 titles, nothing more is offered.
	w = e.get("/esplora/?tipo=film&genere=35&ordine=popolari&titoli=150&colonne=10&righe=3")
	html = body(w)
	if n := len(cardRe.FindAllString(html, -1)); n != 100 {
		t.Errorf("end of the list: %d cards, want 100", n)
	}
	mustContain(t, w, "100 titoli caricati. Non ce ne sono altri.")
	if moreOf(t, html) != "" {
		t.Error("a Carica altri at the end of the list")
	}

	// By pages, as before: no titoli, one page of 20 and a link by pages.
	w = e.get("/esplora/?tipo=film&genere=35&ordine=popolari")
	html = body(w)
	if n := len(cardRe.FindAllString(html, -1)); n != 20 {
		t.Errorf("by pages: %d cards, want 20", n)
	}
	if more := moreOf(t, html); !strings.Contains(more, "pagine=2") || strings.Contains(more, "titoli") {
		t.Errorf("by pages: more = %q", more)
	}
	mustContain(t, w, `data-asked="0"`)
}

// The limit of 10 pages (200 titles) holds, and says so.
func TestExploreFillLimit(t *testing.T) {
	e, wide := wideEnv(t, 50)
	w := e.get("/esplora/?tipo=film&genere=35&ordine=popolari&titoli=999&colonne=8&righe=3")
	html := body(w)
	if n := len(cardRe.FindAllString(html, -1)); n != 200 {
		t.Errorf("%d cards, want 200", n)
	}
	if len(wide.pages) != 10 {
		t.Errorf("pages read = %v, want 10", wide.pages)
	}
	mustContain(t, w, "limite di titoli")
	if moreOf(t, html) != "" {
		t.Error("a Carica altri over the limit")
	}
}

// The page of a row (esplora/{key}) fills by titles too: here the news in
// streaming, a page of each kind (40 titles) at a time.
func TestExploreRowFillsByTitles(t *testing.T) {
	e, wide := wideEnv(t, 5)
	w := e.get("/esplora/novita-streaming?ordine=tmdb&titoli=30&colonne=5&righe=2")
	html := body(w)
	mustStatus(t, w, 200)
	if n := len(cardRe.FindAllString(html, -1)); n != 30 {
		t.Fatalf("%d cards, want 30", n)
	}
	if got := fmt.Sprint(wide.pages); got != "[1 1]" { // one page of each kind
		t.Errorf("pages read %s", got)
	}
	more := moreOf(t, html)
	if !strings.Contains(more, "esplora/novita-streaming?ordine=tmdb") || !strings.Contains(more, "titoli=40") {
		t.Errorf("more = %q, want 30 + 5×2 = 40 titles", more)
	}
	mustContain(t, w, `data-fill="esplora/novita-streaming?ordine=tmdb"`, `data-asked="30"`)
}

// The script that asks for the rows: it reads what the server wrote on the
// box of the results, and sends the columns, the rows of a screen and the
// titles in the names the server reads (checked in a real browser: the
// grid of 8 columns in a window of 800 px got 32 titles, 48 in one of
// 1500 px, and a window made smaller removed none).
func TestScriptFillsTheGrid(t *testing.T) {
	e := newEnv(t)
	js := body(e.get("/static/app.js"))
	for _, want := range []string{`"data-fill"`, `"data-more"`, `"data-loaded"`, `"data-asked"`, `"colonne="`, `"&righe="`, `"&titoli="`, `"resize"`, `"htmx:afterSettle", fillExplore`} {
		if !strings.Contains(js, want) {
			t.Errorf("app.js lacks %s", want)
		}
	}
}
