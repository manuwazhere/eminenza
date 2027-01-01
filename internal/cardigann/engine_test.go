package cardigann

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

var testNow = time.Date(2026, 12, 18, 15, 0, 0, 0, time.UTC)

func loadFake(t *testing.T) *Definition {
	t.Helper()
	data, err := os.ReadFile("testdata/fake.yml")
	if err != nil {
		t.Fatal(err)
	}
	d, err := Parse(data)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

// fakeSite serves the pages of testdata and records the requests.
func fakeSite(t *testing.T, pages map[string]string) (*httptest.Server, *[]string) {
	t.Helper()
	var seen []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.Method+" "+r.URL.RequestURI())
		file, ok := pages[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		if strings.HasPrefix(file, "redirect:") {
			http.Redirect(w, r, strings.TrimPrefix(file, "redirect:"), http.StatusFound)
			return
		}
		data, err := os.ReadFile("testdata/" + file)
		if err != nil {
			t.Error(err)
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write(data)
	}))
	t.Cleanup(srv.Close)
	return srv, &seen
}

func newFake(t *testing.T, srv *httptest.Server, settings map[string]string) *Engine {
	t.Helper()
	e, err := New(loadFake(t), Options{BaseURL: srv.URL, Settings: settings, Now: func() time.Time { return testNow }})
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func TestFakeDefinitionIsSupported(t *testing.T) {
	if f := loadFake(t).Check(); len(f) > 0 {
		t.Fatalf("Check = %q, want nothing", f)
	}
}

func TestSearchReadsTheRows(t *testing.T) {
	srv, seen := fakeSite(t, map[string]string{"/cerca/il-film-2024/seeders/": "search.html"})
	e := newFake(t, srv, nil)
	rs, err := e.Search(context.Background(), Query{Keywords: "Il Film 2024", Categories: []int{2000}})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"GET /cerca/il-film-2024/seeders/?cat=10%2C11&verificati=0"}; !slices.Equal(*seen, want) {
		t.Errorf("requests = %q, want %q", *seen, want)
	}
	if len(rs) != 3 || rs[2].Title != "Riga senza semi" || rs[2].Seeders != 0 {
		t.Fatalf("got %d releases, want 3 (the row with seeders \"-\" kept with 0, as Prowlarr; message 483): %v", len(rs), rs)
	}
	a, b := rs[0], rs[1]
	if a.Indexer != "Tracker finto" || a.Title != "Il Film 2024 1080p WEB-DL iTA (GRUPPO)" {
		t.Errorf("first = %q on %q", a.Title, a.Indexer)
	}
	page := srv.URL + "/torrent/1/Il-Film-2024"
	if a.Details != page || a.DownloadURL != page || a.GUID != page || a.MagnetURL != "" {
		t.Errorf("first links: details %q download %q guid %q magnet %q", a.Details, a.DownloadURL, a.GUID, a.MagnetURL)
	}
	if a.Size != 1610612736 || a.Seeders != 1204 || a.Leechers == nil || *a.Leechers != 37 || a.Peers != 1241 || a.Grabs == nil || *a.Grabs != 5 {
		t.Errorf("first numbers: size %d seeders %d leechers %v peers %d grabs %v", a.Size, a.Seeders, a.Leechers, a.Peers, a.Grabs)
	}
	if !a.Published.Equal(testNow.Add(-2*time.Hour)) || !slices.Equal(a.Categories, []int{2040}) {
		t.Errorf("first published %v categories %v", a.Published, a.Categories)
	}
	if b.Title != "Il Film 2024 DVDRip ITA" || b.Details != "https://finto.example/torrent/2/Il-Film-2024-SD" || b.Size != 700<<20 {
		t.Errorf("second = %q %q %d", b.Title, b.Details, b.Size)
	}
	if b.Leechers != nil || b.Grabs == nil || *b.Grabs != 0 || !b.Published.IsZero() || !slices.Equal(b.Categories, []int{2030}) {
		t.Errorf("second: leechers %v grabs %v published %v categories %v (optional, default, no date)", b.Leechers, b.Grabs, b.Published, b.Categories)
	}
}

func TestSearchChoosesThePathByCategory(t *testing.T) {
	srv, seen := fakeSite(t, map[string]string{})
	e := newFake(t, srv, map[string]string{"solo_verificati": "true"})
	_, _ = e.Search(context.Background(), Query{Keywords: "La Serie", TV: true, Season: 1, Episode: 2, Categories: []int{5000}})
	_, _ = e.Search(context.Background(), Query{Keywords: "Il Film", Categories: []int{2040}})
	want := []string{"GET /serie/la-serie-s01e02", "GET /cerca/il-film/seeders/?cat=10&verificati=1"}
	if !slices.Equal(*seen, want) {
		t.Errorf("requests = %q, want %q", *seen, want)
	}
	if _, err := e.Search(context.Background(), Query{Keywords: "x", Categories: []int{3000}}); err == nil {
		t.Error("search without a path for the categories: no error")
	}
}

func TestSearchStatusAndErrorBlock(t *testing.T) {
	srv, _ := fakeSite(t, map[string]string{"/cerca/x/seeders/": "error.html"})
	e := newFake(t, srv, nil)
	_, err := e.Search(context.Background(), Query{Keywords: "x"})
	var se *SearchError
	if !errors.As(err, &se) || se.Message != "Troppe ricerche" {
		t.Errorf("error = %v, want the error block", err)
	}
	_, err = e.Search(context.Background(), Query{Keywords: "assente"})
	var st *StatusError
	if !errors.As(err, &st) || st.Code != 404 {
		t.Errorf("error = %v, want status 404", err)
	}
}

func TestDownloadReadsTheDetailsPage(t *testing.T) {
	srv, _ := fakeSite(t, map[string]string{"/torrent/1/Il-Film-2024": "details.html"})
	e := newFake(t, srv, nil)
	got, err := e.Download(context.Background(), srv.URL+"/torrent/1/Il-Film-2024")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(got, "magnet:?xt=urn:btih:0123456789ABCDEF") {
		t.Errorf("Download = %q, want the magnet (first selector)", got)
	}
	if m := "magnet:?xt=urn:btih:aa"; mustDownload(t, e, m) != m {
		t.Error("a magnet is not given back as it is")
	}
}

func mustDownload(t *testing.T, e *Engine, link string) string {
	t.Helper()
	got, err := e.Download(context.Background(), link)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func TestRequestsStayOnTheHostsOfTheDefinition(t *testing.T) {
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("request to another host: %s", r.URL)
	}))
	defer other.Close()
	srv, _ := fakeSite(t, map[string]string{"/cerca/x/seeders/": "redirect:" + other.URL + "/fuori"})
	e := newFake(t, srv, nil)
	if _, err := e.Search(context.Background(), Query{Keywords: "x"}); err == nil {
		t.Error("redirect to another host: no error")
	}
	if _, err := e.Download(context.Background(), other.URL+"/torrent/1"); err == nil {
		t.Error("download page on another host: no error")
	}
}

func TestCheckListsWhatIsNotImplemented(t *testing.T) {
	d := loadFake(t)
	d.Login = &Login{Method: "oneurl"}
	d.Search.Paths[0].Response.Type = "xml"
	d.Search.KeywordsFilters = append(d.Search.KeywordsFilters, Filter{Name: "jsonjoinarray"}, Filter{Name: "re_replace", Args: Args{`a(`, ""}})
	d.Search.Rows.After = 1
	d.Search.Fields[1].Selector.Selector = "td:::"
	got := d.Check()
	want := []string{"login oneurl", "response xml", "filter jsonjoinarray", "filter re_replace: pattern", "rows after", "selector in field title_raw"}
	if !slices.Equal(got, want) {
		t.Errorf("Check = %q, want %q", got, want)
	}
	if _, err := New(d, Options{}); !errors.As(err, new(*UnsupportedError)) {
		t.Errorf("New = %v, want UnsupportedError", err)
	}
}

// doerFunc is a Doer made of a function.
type doerFunc func(*http.Request) (*http.Response, error)

func (f doerFunc) Do(r *http.Request) (*http.Response, error) { return f(r) }

func TestWrapAndTheAddressOfTheAnswer(t *testing.T) {
	srv, _ := fakeSite(t, map[string]string{"/cerca/x/seeders/": "search.html"})
	final := ""
	wrap := func(base Doer) Doer {
		return doerFunc(func(r *http.Request) (*http.Response, error) {
			resp, err := base.Do(r)
			if err == nil && final != "" {
				resp.Request.URL, _ = url.Parse(final)
			}
			return resp, err
		})
	}
	e, err := New(loadFake(t), Options{BaseURL: srv.URL, Wrap: wrap, Now: func() time.Time { return testNow }})
	if err != nil {
		t.Fatal(err)
	}
	if rs, err := e.Search(context.Background(), Query{Keywords: "x", Categories: []int{2000}}); err != nil || len(rs) != 3 {
		t.Fatalf("through the wrapped client: %d releases, %v", len(rs), err)
	}
	final = "https://vecchio-finto.example/cerca/x/seeders/"
	rs, err := e.Search(context.Background(), Query{Keywords: "x", Categories: []int{2000}})
	if err != nil || len(rs) != 3 || rs[0].Details != "https://vecchio-finto.example/torrent/1/Il-Film-2024" {
		t.Errorf("answer from a legacy link: %v, %v; want the links resolved on it", rs, err)
	}
	final = "https://altrove.example/cerca"
	if _, err := e.Search(context.Background(), Query{Keywords: "x", Categories: []int{2000}}); err == nil {
		t.Error("answer from a host outside the links: no error")
	}
}
