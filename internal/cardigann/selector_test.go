package cardigann

import (
	"context"
	"errors"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/indexer"
)

func loadSelectors(t *testing.T) *Definition {
	t.Helper()
	data, err := os.ReadFile("testdata/selettori.yml")
	if err != nil {
		t.Fatal(err)
	}
	d, err := Parse(data)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func newSelectors(t *testing.T, pages map[string]string, settings map[string]string) (*Engine, *[]string, string) {
	t.Helper()
	srv, seen := fakeSite(t, pages)
	e, err := New(loadSelectors(t), Options{BaseURL: srv.URL, Settings: settings, Now: func() time.Time { return testNow }})
	if err != nil {
		t.Fatal(err)
	}
	return e, seen, srv.URL
}

func titles(rs []indexer.Release) []string {
	var out []string
	for _, r := range rs {
		out = append(out, r.Title)
	}
	return out
}

func TestSelectorsDefinitionIsSupported(t *testing.T) {
	if f := loadSelectors(t).Check(); len(f) > 0 {
		t.Fatalf("Check = %q, want nothing", f)
	}
}

// The case block: first match in the order of the definition, on the
// element or inside it, after remove (whose selector is a template).
func TestSearchCaseRemoveAndBareContains(t *testing.T) {
	e, seen, base := newSelectors(t, map[string]string{"/cerca": "selettori.html"}, nil)
	rs, err := e.Search(context.Background(), Query{Keywords: "Città più è"})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"GET /cerca?q=Citta+piu+e"}; !slices.Equal(*seen, want) {
		t.Errorf("requests = %q, want %q (diacritics on the keywords)", *seen, want)
	}
	want := []string{"Il Film [verificato]", "Il Film nuovo [nuovo]", "Altro film [altro]"}
	if got := titles(rs); !slices.Equal(got, want) {
		t.Fatalf("titles = %q, want %q", got, want)
	}
	if rs[0].Details != base+"/t/1" || !rs[0].Published.Equal(testNow.Add(-2*time.Hour)) || !rs[1].Published.IsZero() {
		t.Errorf("details %q, dates %v %v: want :contains(ago) on the first row only", rs[0].Details, rs[0].Published, rs[1].Published)
	}
}

// The rows selector is a template on the settings, and the value it puts in
// :contains( has no quotes.
func TestSearchRowsSelectorTemplate(t *testing.T) {
	e, _, _ := newSelectors(t, map[string]string{"/cerca": "selettori.html"}, map[string]string{"autore": "Luigi Rossi"})
	rs, err := e.Search(context.Background(), Query{Keywords: "x"})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := titles(rs), []string{"Il Film nuovo [nuovo]", "Altro film [altro]"}; !slices.Equal(got, want) {
		t.Errorf("titles = %q, want %q", got, want)
	}
}

func TestSearchErrorSelectorTemplate(t *testing.T) {
	e, _, _ := newSelectors(t, map[string]string{"/cerca": "selettori-errore.html"}, nil)
	_, err := e.Search(context.Background(), Query{Keywords: "x"})
	var se *SearchError
	if !errors.As(err, &se) || se.Message != "Servizio sospeso" {
		t.Errorf("error = %v, want the error block of div.avviso", err)
	}
}

func TestDownloadSelectorTemplate(t *testing.T) {
	e, _, base := newSelectors(t, map[string]string{"/t/1": "selettori-dettagli.html"}, nil)
	got, err := e.Download(context.Background(), base+"/t/1")
	if err != nil || got != "magnet:?xt=urn:btih:89abcdef0123456789abcdef0123456789abcdef" {
		t.Errorf("Download = %q, %v; want the magnet of a.magnete", got, err)
	}
	e, _, base = newSelectors(t, map[string]string{"/t/1": "selettori-dettagli.html"}, map[string]string{"link": "altro"})
	if got, err := e.Download(context.Background(), base+"/t/1"); err != nil || got != base+"/altro.torrent" {
		t.Errorf("Download with link=altro = %q, %v", got, err)
	}
}

func TestCheckSelectorTemplatesAndCase(t *testing.T) {
	d := loadSelectors(t)
	d.Search.Rows.Selector = "tr{{ if .Config.togli }}:::{{ end }}"
	d.Search.Fields[1].Case = append(Cases{{Key: "td[", Value: "x"}}, d.Search.Fields[1].Case...)
	d.Download.Selectors[0].Selector = "a.{{ .Config.link "
	d.Search.KeywordsFilters[0].Args = nil
	want := []string{"filter diacritics: arguments", "selector in rows", "selector in field _stato case", "template in download"}
	if got := d.Check(); !slices.Equal(got, want) {
		t.Errorf("Check = %q, want %q", got, want)
	}
}

// Groups of selectors (`a, b`), as AngleSharp takes them: in rows, in
// remove (from a setting), in the keys of case, and in a field, where the
// first element in document order wins.
func TestSearchSelectorGroups(t *testing.T) {
	e, _, _ := newSelectors(t, map[string]string{"/cerca": "selettori.html"}, map[string]string{"togli": "span.nota, b"})
	d := e.def
	d.Search.Rows.Selector = "tr:has(td.autore:contains(Mario)), tr:has(td.data:contains(2024))"
	d.Search.Fields[0].Selector.Selector = "td.autore, td.nome a"
	d.Search.Fields[1].Case = Cases{{Key: "i.x, b", Value: "b"}, {Key: "i.y, a[href='/t/2']", Value: "secondo"}, {Key: "*", Value: "altro"}}
	if f := d.Check(); len(f) > 0 {
		t.Fatalf("Check = %q, want nothing", f)
	}
	rs, err := e.Search(context.Background(), Query{Keywords: "x"})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := titles(rs), []string{"Il Film [altro]", "Il Film nuovo [secondo]"}; !slices.Equal(got, want) {
		t.Errorf("titles = %q, want %q", got, want)
	}
}
