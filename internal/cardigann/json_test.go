package cardigann

import (
	"context"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/config"
	"go.yaml.in/yaml/v3"
)

func loadDef(t *testing.T, file string) *Definition {
	t.Helper()
	data, err := os.ReadFile("testdata/" + file)
	if err != nil {
		t.Fatal(err)
	}
	d, err := Parse(data)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

// newJSON is the JSON tracker with its API (api-finto.example, the default
// of the apiurl setting) answered by the fake site.
func newJSON(t *testing.T, pages map[string]string, settings map[string]string) (*Engine, *[]string, string) {
	t.Helper()
	return newJSONOpts(t, pages, Options{Settings: settings})
}

// newJSONOpts is newJSON with more options; the client and the clock are
// its own.
func newJSONOpts(t *testing.T, pages map[string]string, opts Options) (*Engine, *[]string, string) {
	t.Helper()
	srv, seen := fakeSite(t, pages)
	to, _ := url.Parse(srv.URL)
	api := doerFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != "api-finto.example" {
			t.Errorf("request to %s", r.URL.Host)
		}
		out := r.Clone(r.Context())
		out.URL.Scheme, out.URL.Host, out.Host = to.Scheme, to.Host, ""
		resp, err := http.DefaultClient.Do(out)
		if err == nil {
			resp.Request = r
		}
		return resp, err
	})
	opts.Client, opts.Now = api, func() time.Time { return testNow }
	e, err := New(loadDef(t, "json.yml"), opts)
	if err != nil {
		t.Fatal(err)
	}
	return e, seen, srv.URL
}

func TestJSONDefinitionsAreSupported(t *testing.T) {
	for _, f := range []string{"json.yml", "json-gruppi.yml"} {
		if got := loadDef(t, f).Check(); len(got) > 0 {
			t.Errorf("%s: Check = %q, want nothing", f, got)
		}
	}
}

func TestSearchJSON(t *testing.T) {
	e, seen, _ := newJSON(t, map[string]string{"/q.php": "risultati.json"}, nil)
	rs, err := e.Search(context.Background(), Query{Keywords: "Il Film 2024"})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"GET /q.php?q=Il+Film+2024"}; !slices.Equal(*seen, want) {
		t.Errorf("requests = %q, want %q (on the host of apiurl)", *seen, want)
	}
	// Row 3 is refused by :not(nascosto), row 4 has a null title.
	if got, want := titles(rs), []string{"Il Film 2024 1080p iTA [web,ita|si]", "Il Film 2024 DVDRip ITA [|no]"}; !slices.Equal(got, want) {
		t.Fatalf("titles = %q, want %q", got, want)
	}
	a, b := rs[0], rs[1]
	if a.Details != "https://json-finto.example/t/1" || a.InfoHash != "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa" ||
		a.MagnetURL != "magnet:?xt=urn:btih:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa&dn=Il+Film+2024+1080p+iTA+%5Bweb%2Cita%7Csi%5D" {
		t.Errorf("first: details %q hash %q magnet %q", a.Details, a.InfoHash, a.MagnetURL)
	}
	if a.Size != 1610612736 || a.Seeders != 10 || a.Leechers == nil || *a.Leechers != 2 || a.Grabs == nil || *a.Grabs != 7 ||
		!a.Published.Equal(time.Unix(1765000000, 0)) || !slices.Equal(a.Categories, []int{2040}) {
		t.Errorf("first: size %d seeders %d leechers %v grabs %v published %v categories %v", a.Size, a.Seeders, a.Leechers, a.Grabs, a.Published, a.Categories)
	}
	// No imdb in row 2: an imdbid that fails never drops the row.
	if b.Size != 700<<20 || b.Seeders != 3 || !b.Published.Equal(time.Unix(1765000000, 0)) || !slices.Equal(b.Categories, []int{2030}) {
		t.Errorf("second: size %d seeders %d published %v categories %v", b.Size, b.Seeders, b.Published, b.Categories)
	}
}

func TestSearchJSONRowsTemplateAndNoResults(t *testing.T) {
	e, _, _ := newJSON(t, map[string]string{"/q.php": "risultati.json"}, map[string]string{"autore": "luigi rossi"})
	rs, err := e.Search(context.Background(), Query{Keywords: "x"})
	if got, want := titles(rs), []string{"Il Film 2024 DVDRip ITA [|no]"}; err != nil || !slices.Equal(got, want) {
		t.Errorf("titles = %q, %v; want %q", got, err, want)
	}
	for _, page := range []string{"vuoto.json", "nessuno.txt"} {
		e, _, _ := newJSON(t, map[string]string{"/q.php": page}, nil)
		if rs, err := e.Search(context.Background(), Query{Keywords: "x"}); err != nil || len(rs) != 0 {
			t.Errorf("%s: %d releases, %v; want none and no error (count 0, noResultsMessage)", page, len(rs), err)
		}
	}
}

func TestSearchJSONRowsAttributeMultiple(t *testing.T) {
	srv, _ := fakeSite(t, map[string]string{"/cerca": "gruppi.json"})
	d := loadDef(t, "json-gruppi.yml")
	e, err := New(d, Options{BaseURL: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	rs, err := e.Search(context.Background(), Query{Keywords: "x"})
	if got, want := titles(rs), []string{"La Serie S01 iTA (La Serie)", "La Serie S02 iTA (La Serie)"}; err != nil || !slices.Equal(got, want) {
		t.Fatalf("titles = %q, %v; want %q (a row per torrent, .. reads the group)", got, err, want)
	}
	if rs[1].MagnetURL != "magnet:?xt=urn:btih:2222222222222222222222222222222222222222" || rs[1].Seeders != 2 {
		t.Errorf("second: magnet %q seeders %d", rs[1].MagnetURL, rs[1].Seeders)
	}
	d.Search.Rows.MissingAttributeEqualsNoResults = true
	e, _ = New(d, Options{BaseURL: srv.URL})
	if rs, err := e.Search(context.Background(), Query{Keywords: "x"}); err != nil || len(rs) != 0 {
		t.Errorf("missingAttributeEqualsNoResults: %d releases, %v; want none", len(rs), err)
	}
}

func TestDownloadBeforeAndInfohash(t *testing.T) {
	srv, seen := fakeSite(t, map[string]string{"/api/info": "info.json", "/info/77": "details.html"})
	d := loadDef(t, "json.yml")
	e, err := New(d, Options{BaseURL: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	got, err := e.Download(context.Background(), srv.URL+"/info/77")
	if want := "magnet:?xt=urn:btih:cccccccccccccccccccccccccccccccccccccccc&dn=Il+Film+2024"; err != nil || got != want {
		t.Errorf("Download = %q, %v; want %q", got, err, want)
	}
	if want := []string{"GET /api/info?id=77"}; !slices.Equal(*seen, want) {
		t.Errorf("requests = %q, want %q (the request before, its answer used)", *seen, want)
	}
	// Without the request before, the hash is read from the page of the link.
	d.Download.Before = nil
	d.Download.Infohash = &Infohash{
		Hash:  Selector{Selector: `a[href^="magnet:"]`, Attribute: "href", Filters: []Filter{{Name: "regexp", Args: Args{"([a-fA-F0-9]{40})"}}}},
		Title: Selector{Selector: "p"},
	}
	e, _ = New(d, Options{BaseURL: srv.URL})
	got, err = e.Download(context.Background(), srv.URL+"/info/77")
	if want := "magnet:?xt=urn:btih:0123456789abcdef0123456789abcdef01234567&dn=Pagina+del+torrent"; err != nil || got != want {
		t.Errorf("Download from the page = %q, %v; want %q", got, err, want)
	}
}

func TestCheckJSON(t *testing.T) {
	d := loadDef(t, "json.yml")
	d.Search.Fields[0].Selector.Selector = "lista[*].id"
	d.Search.Rows.Selector = "risultati.lista:first(x)"
	d.Download.Before.PathSelector = &yaml.Node{}
	want := []string{"selector in rows", "selector in field _id", "download before pathselector"}
	if got := d.Check(); !slices.Equal(got, want) {
		t.Errorf("Check = %q, want %q", got, want)
	}
	// The same selectors in an HTML definition are CSS.
	d = loadDef(t, "json.yml")
	d.Search.Paths[0].Response.Type = ""
	got := d.Check()
	for _, w := range []string{"rows count", "selector in field grabs"} {
		if !slices.Contains(got, w) {
			t.Errorf("HTML: Check = %q, want %q in it", got, w)
		}
	}
}

func TestHTMLFieldsAlwaysOptional(t *testing.T) {
	srv, _ := fakeSite(t, map[string]string{"/cerca/x/seeders/": "search.html"})
	d := loadFake(t)
	d.Search.Fields = append(d.Search.Fields, Field{Key: "imdbid", Name: "imdbid", Selector: Selector{Selector: "td.imdb"}})
	e, err := New(d, Options{BaseURL: srv.URL, Now: func() time.Time { return testNow }})
	if err != nil {
		t.Fatal(err)
	}
	if rs, err := e.Search(context.Background(), Query{Keywords: "x", Categories: []int{2000}}); err != nil || len(rs) != 3 {
		t.Errorf("%d releases, %v; want 3: a missing imdbid does not drop the row", len(rs), err)
	}
}

// The magnets built from an info hash carry the trackers of the options, in
// their order, as Prowlarr adds its own; a magnet of the site stays as it is.
func TestInfohashMagnetsCarryTrackers(t *testing.T) {
	trs := []string{"udp://tracker.example:1337/announce", "https://altro.example/announce?k=1"}
	tail := "&tr=udp%3A%2F%2Ftracker.example%3A1337%2Fannounce&tr=https%3A%2F%2Faltro.example%2Fannounce%3Fk%3D1"
	e, _, _ := newJSONOpts(t, map[string]string{"/q.php": "risultati.json"}, Options{Trackers: trs})
	rs, err := e.Search(context.Background(), Query{Keywords: "Il Film 2024"})
	if err != nil || len(rs) == 0 {
		t.Fatalf("Search = %d releases, %v", len(rs), err)
	}
	if want := "magnet:?xt=urn:btih:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa&dn=Il+Film+2024+1080p+iTA+%5Bweb%2Cita%7Csi%5D" + tail; rs[0].MagnetURL != want {
		t.Errorf("search magnet = %q, want %q", rs[0].MagnetURL, want)
	}
	srv, _ := fakeSite(t, map[string]string{"/api/info": "info.json"})
	e, err = New(loadDef(t, "json.yml"), Options{BaseURL: srv.URL, Trackers: trs})
	if err != nil {
		t.Fatal(err)
	}
	got, err := e.Download(context.Background(), srv.URL+"/info/77")
	if want := "magnet:?xt=urn:btih:cccccccccccccccccccccccccccccccccccccccc&dn=Il+Film+2024" + tail; err != nil || got != want {
		t.Errorf("Download = %q, %v; want %q", got, err, want)
	}
	if m := "magnet:?xt=urn:btih:aa"; mustDownload(t, e, m) != m {
		t.Errorf("a magnet of the site changed")
	}
}

// MAGNET_TRACKERS as indexer try passes it: empty gives the 20 trackers of
// Prowlarr in their order in the magnet built from an info hash, none no
// tracker, a list of its own replaces them.
func TestInfohashMagnetsWithMagnetTrackers(t *testing.T) {
	hash := "magnet:?xt=urn:btih:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa&dn=Il+Film+2024+1080p+iTA+%5Bweb%2Cita%7Csi%5D"
	trs := func(list ...string) string {
		var s string
		for _, t := range list {
			s += "&tr=" + url.QueryEscape(t)
		}
		return s
	}
	for in, want := range map[string]string{
		"":                                hash + trs(config.DefaultMagnetTrackers...),
		"none":                            hash,
		"udp://mio.example:6969/announce": hash + trs("udp://mio.example:6969/announce"),
	} {
		cfg, err := config.Load(func(k string) string { return map[string]string{"MAGNET_TRACKERS": in}[k] })
		if err != nil {
			t.Fatal(err)
		}
		e, _, _ := newJSONOpts(t, map[string]string{"/q.php": "risultati.json"}, Options{Trackers: cfg.MagnetTrackers})
		rs, err := e.Search(context.Background(), Query{Keywords: "Il Film 2024"})
		if err != nil || len(rs) == 0 {
			t.Fatalf("Search = %d releases, %v", len(rs), err)
		}
		if rs[0].MagnetURL != want {
			t.Errorf("MAGNET_TRACKERS=%q: magnet = %q, want %q", in, rs[0].MagnetURL, want)
		}
		if in == "" && strings.Count(rs[0].MagnetURL, "&tr=") != 20 {
			t.Errorf("magnet with %d trackers, want the 20 of Prowlarr", strings.Count(rs[0].MagnetURL, "&tr="))
		}
	}
}
