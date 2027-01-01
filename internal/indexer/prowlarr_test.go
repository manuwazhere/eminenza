package indexer

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const apiKey = "SECRETKEY"

func fixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// fakeProwlarr serves the indexer list and a Torznab feed per indexer id.
type fakeProwlarr struct {
	t     *testing.T
	caps  map[string]string // indexer id -> caps fixture
	feeds map[string]string // indexer id -> search fixture

	mu       sync.Mutex
	searches []url.Values
}

func (f *fakeProwlarr) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/api/v1/indexer" {
		if r.Header.Get("X-Api-Key") != apiKey {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write(fixture(f.t, "indexers.json"))
		return
	}
	id, ok := strings.CutSuffix(strings.TrimPrefix(r.URL.Path, "/"), "/api")
	if !ok || r.URL.Query().Get("apikey") != apiKey {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "application/rss+xml")
	if r.URL.Query().Get("t") == "caps" {
		name := f.caps[id]
		if name == "" {
			name = "caps.xml"
		}
		w.Write(fixture(f.t, name))
		return
	}
	q := r.URL.Query()
	q.Del("apikey")
	q.Set("indexer", id)
	f.mu.Lock()
	f.searches = append(f.searches, q)
	f.mu.Unlock()
	name, ok := f.feeds[id]
	if !ok {
		w.WriteHeader(http.StatusInternalServerError)
		w.Write([]byte("indexer exploded"))
		return
	}
	w.Write(fixture(f.t, name))
}

func newClient(t *testing.T, h http.Handler, ids ...int) *Prowlarr {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	p, err := NewProwlarr(ProwlarrOptions{URL: srv.URL + "/", APIKey: apiKey, Indexers: ids})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestNewProwlarr(t *testing.T) {
	if _, err := NewProwlarr(ProwlarrOptions{URL: "prowlarr:9696", APIKey: "k"}); err == nil {
		t.Error("invalid url accepted")
	}
	if _, err := NewProwlarr(ProwlarrOptions{URL: "http://prowlarr:9696"}); err == nil {
		t.Error("missing api key accepted")
	}
}

func TestIndexers(t *testing.T) {
	f := &fakeProwlarr{t: t}
	all, err := newClient(t, f).Indexers(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 2 || all[0] != (IndexerInfo{1, "Tracker A"}) || all[1] != (IndexerInfo{2, "Tracker B"}) {
		t.Errorf("all = %+v, want only enabled torrent indexers", all)
	}

	some, err := newClient(t, f, 2).Indexers(context.Background())
	if err != nil || len(some) != 1 || some[0].Name != "Tracker B" {
		t.Errorf("configured = %+v, %v", some, err)
	}
	if _, err := newClient(t, f, 99).Indexers(context.Background()); err == nil || !strings.Contains(err.Error(), "99") {
		t.Errorf("unknown id: err = %v", err)
	}
}

func TestSearchMergesIndexers(t *testing.T) {
	f := &fakeProwlarr{t: t, feeds: map[string]string{"1": "search_movie.xml", "2": "search_movie_b.xml"}}
	p := newClient(t, f)
	rs, statuses, err := p.Search(context.Background(), Query{
		Titles: []string{"il nome della rosa", "the name of the rose"},
		Year:   1986,
		IMDbID: "tt0091605",
		TMDBID: 11870,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(statuses) != 2 {
		t.Fatalf("statuses = %+v", statuses)
	}
	// Five searches per indexer: ids, two titles with the year, two without.
	// Tracker A answers 3 items each time, one without a title; Tracker B one.
	a, b := statuses[0], statuses[1]
	if !a.OK() || a.Planned != 5 || a.Done != 5 || len(a.Queries) != 5 || a.Items != 15 || a.Releases != 10 {
		t.Errorf("Tracker A status = %+v", a)
	}
	if !b.OK() || b.Items != 5 || b.Releases != 5 {
		t.Errorf("Tracker B status = %+v", b)
	}
	// Distinct releases per indexer; kept: the 1080p from B (more seeders),
	// also on A, and the 2160p from A.
	if a.Distinct != 2 || b.Distinct != 1 {
		t.Errorf("distinct A %d, B %d", a.Distinct, b.Distinct)
	}
	invalid, dup := 0, 0
	for _, d := range a.Dropped {
		switch d.Reason {
		case DropInvalid:
			invalid++
		case DropDuplicate:
			dup++
			if d.Title == "Il.Nome.Della.Rosa.1986.iTA.ENG.1080p.BluRay.x264-GRP" && d.KeptBy != d.Title+" [Tracker B]" {
				t.Errorf("kept by = %q", d.KeptBy)
			}
		}
	}
	if invalid != 5 || dup != 9 {
		t.Errorf("Tracker A dropped: %d invalid, %d duplicates", invalid, dup)
	}
	if q := a.Queries[1]; q.Params != `t=search q="il nome della rosa 1986"` || q.Items != 3 || q.Err != nil {
		t.Errorf("query status = %+v", q)
	}
	// Same info hash on both trackers: one release, the one with more seeders.
	if len(rs) != 2 {
		t.Fatalf("releases = %v", rs)
	}
	best := rs[0]
	if !slices.Equal(best.AlsoOn, []string{"Tracker A"}) || !slices.Equal(best.Indexers(), []string{"Tracker B", "Tracker A"}) {
		t.Errorf("AlsoOn = %v, Indexers = %v", best.AlsoOn, best.Indexers())
	}
	if rs[1].AlsoOn != nil {
		t.Errorf("2160p AlsoOn = %v", rs[1].AlsoOn)
	}
	if best.Title != "Il.Nome.Della.Rosa.1986.iTA.ENG.1080p.BluRay.x264-GRP" || best.Indexer != "Tracker B" || best.Seeders != 30 {
		t.Errorf("merged release = %+v", best)
	}
	if best.InfoHash != "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa" || best.MagnetURL == "" {
		t.Errorf("hash/magnet = %q %q", best.InfoHash, best.MagnetURL)
	}

	uhd := rs[1]
	if uhd.DownloadURL != "" || !strings.HasPrefix(uhd.MagnetURL, "magnet:") || uhd.Size != 21474836480 || uhd.Seeders != 40 {
		t.Errorf("magnet-only release = %+v", uhd)
	}
	// Categories from <category> elements and torznab attributes, without duplicates.
	if !slices.Equal(uhd.Categories, []int{2045, 100045}) {
		t.Errorf("categories = %v", uhd.Categories)
	}
	if uhd.Published.IsZero() {
		t.Error("pubDate not parsed")
	}

	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.searches) != 10 {
		t.Fatalf("searches = %v", f.searches)
	}
}

func TestSearchPartialFailure(t *testing.T) {
	f := &fakeProwlarr{t: t, feeds: map[string]string{"1": "search_movie.xml"}} // indexer 2 fails
	rs, statuses, err := newClient(t, f).Search(context.Background(), Query{Titles: []string{"x"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(rs) != 2 {
		t.Errorf("releases from the working indexer = %v", rs)
	}
	if b := statuses[1]; b.Indexer != "Tracker B" || b.OK() || len(b.Errors) != 1 || b.Timeout != 0 || !strings.Contains(b.Errors[0].Error(), "500") {
		t.Errorf("failing indexer status = %+v", b)
	}
	if !statuses[0].OK() {
		t.Errorf("working indexer status = %+v", statuses[0])
	}
}

func TestTorznabError(t *testing.T) {
	f := &fakeProwlarr{t: t, feeds: map[string]string{"1": "error.xml"}}
	_, statuses, err := newClient(t, f, 1).Search(context.Background(), Query{Titles: []string{"x"}})
	if err != nil {
		t.Fatal(err)
	}
	var apiErr *APIError
	if errs := statuses[0].Errors; len(errs) != 1 || !errors.As(errs[0], &apiErr) || apiErr.Code != "201" {
		t.Errorf("errors = %v, want APIError 201", errs)
	}
}

func TestPlan(t *testing.T) {
	full := caps{
		search: mode{true, map[string]bool{"q": true}},
		tv:     mode{true, map[string]bool{"q": true, "season": true, "ep": true, "imdbid": true, "tvdbid": true}},
		movie:  mode{true, map[string]bool{"q": true, "imdbid": true, "tmdbid": true}},
	}
	// Alfa through Prowlarr: no id search.
	textOnly := caps{
		search: mode{true, map[string]bool{"q": true}},
		tv:     mode{true, map[string]bool{"q": true, "season": true, "ep": true}},
		movie:  mode{true, map[string]bool{"q": true}},
	}
	noEp := caps{search: full.search, tv: mode{true, map[string]bool{"q": true, "season": true, "tvdbid": true}}}

	tests := []struct {
		name string
		q    Query
		c    caps
		want []string
	}{
		{"movie: ids, then titles with and without year", Query{Titles: []string{"heat"}, Year: 1995, IMDbID: "tt0113277", TMDBID: 949}, full, []string{
			"cat=2000&imdbid=0113277&t=movie&tmdbid=949",
			"q=heat+1995&t=search",
			"q=heat&t=search",
		}},
		{"movie without id search", Query{Titles: []string{"il nome della rosa", "the name of the rose"}, Year: 1986, IMDbID: "tt0091605", TMDBID: 192}, textOnly, []string{
			"q=il+nome+della+rosa+1986&t=search",
			"q=the+name+of+the+rose+1986&t=search",
			"q=il+nome+della+rosa&t=search",
			"q=the+name+of+the+rose&t=search",
		}},
		{"episode", Query{TV: true, Titles: []string{"the bear"}, TVDBID: 1, Season: 2, Episode: 5}, full, []string{
			"cat=5000&ep=5&season=2&t=tvsearch&tvdbid=1",
			"q=the+bear+S02E05&t=search",
		}},
		// Il Gattopardo: tvdbid first, then the Italian and the English title.
		{"show by tvdbid", Query{TV: true, Titles: []string{"il gattopardo", "the leopard"}, TVDBID: 439776, TMDBID: 225399, Season: 1, Episode: 1}, full, []string{
			"cat=5000&ep=1&season=1&t=tvsearch&tvdbid=439776",
			"q=il+gattopardo+S01E01&t=search",
			"q=the+leopard+S01E01&t=search",
		}},
		{"season", Query{TV: true, Titles: []string{"the bear"}, Season: 2, Year: 2022}, full, []string{
			"q=the+bear+S02&t=search", // no id, and no year for shows
			"q=the+bear+Season+02&t=search",
			"q=the+bear+Stagione+2&t=search",
		}},
		{"season by id and two titles: first title with all three forms, then the others", Query{TV: true, Titles: []string{"il gattopardo", "the leopard"}, TVDBID: 1, Season: 1}, full, []string{
			"cat=5000&season=1&t=tvsearch&tvdbid=1",
			"q=il+gattopardo+S01&t=search",
			"q=il+gattopardo+Season+01&t=search",
			"q=il+gattopardo+Stagione+1&t=search",
			"q=the+leopard+S01&t=search",
		}},
		{"season with three titles", Query{TV: true, Titles: []string{"a", "b", "c"}, TVDBID: 1, Season: 1}, full, []string{
			"cat=5000&season=1&t=tvsearch&tvdbid=1",
			"q=a+S01&t=search",
			"q=a+Season+01&t=search",
			"q=a+Stagione+1&t=search",
			"q=b+S01&t=search", "q=c+S01&t=search",
		}},
		{"season with four titles: all fit in the cap of 8", Query{TV: true, Titles: []string{"a", "b", "c", "d"}, TVDBID: 1, Season: 1}, full, []string{
			"cat=5000&season=1&t=tvsearch&tvdbid=1",
			"q=a+S01&t=search",
			"q=a+Season+01&t=search",
			"q=a+Stagione+1&t=search",
			"q=b+S01&t=search", "q=c+S01&t=search", "q=d+S01&t=search",
		}},
		{"episode without ep param", Query{TV: true, Titles: []string{"the bear"}, TVDBID: 1, Season: 2, Episode: 5}, noEp, []string{
			"cat=5000&season=2&t=tvsearch&tvdbid=1",
			"q=the+bear+S02E05&t=search",
		}},
		{"capped and deduplicated", Query{Titles: []string{"a", "b", "a", "", "c", "d"}, Year: 2000, TMDBID: 1}, full, []string{
			"cat=2000&t=movie&tmdbid=1",
			"q=a+2000&t=search", "q=b+2000&t=search", "q=c+2000&t=search", "q=d+2000&t=search",
			"q=a&t=search",
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var got []string
			for _, v := range plan(tt.q, tt.c) {
				got = append(got, v.Encode())
			}
			if strings.Join(got, "\n") != strings.Join(tt.want, "\n") {
				t.Errorf("plan:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(tt.want, "\n"))
			}
		})
	}
}

// A show with many alternative names (D47: Agatha All Along has ten): the
// season cap is 8, the first title gets "Season 01" and "Stagione 1", and every
// query the cap of 6 allowed before is still there.
func TestPlanSeasonManyTitles(t *testing.T) {
	full := caps{
		tv: mode{true, map[string]bool{"q": true, "season": true, "ep": true, "tvdbid": true}},
	}
	textOnly := caps{
		tv: mode{true, map[string]bool{"q": true, "season": true, "ep": true}},
	}
	titles := []string{"t0", "t1", "t2", "t3", "t4", "t5", "t6", "t7", "t8", "t9"}
	season := Query{TV: true, Titles: titles, TVDBID: 1, Season: 1}
	encode := func(q Query, c caps) []string {
		var got []string
		for _, v := range plan(q, c) {
			got = append(got, v.Encode())
		}
		return got
	}
	// Today's (cap 6) queries: id + 5 names with an id search, 6 names without.
	oldQueries := func(withID bool) []string {
		var want []string
		n := 6
		if withID {
			want = append(want, "cat=5000&season=1&t=tvsearch&tvdbid=1")
			n = 5
		}
		for _, title := range titles[:n] {
			want = append(want, "q="+title+"+S01&t=search")
		}
		return want
	}
	for _, tc := range []struct {
		name   string
		c      caps
		withID bool
	}{{"with id", full, true}, {"text only", textOnly, false}} {
		t.Run(tc.name, func(t *testing.T) {
			got := encode(season, tc.c)
			if len(got) != MaxSeasonQueries {
				t.Errorf("%d queries, want %d: %v", len(got), MaxSeasonQueries, got)
			}
			has := func(s string) bool { return slices.Contains(got, s) }
			for _, w := range []string{"q=t0+Season+01&t=search", "q=t0+Stagione+1&t=search"} {
				if !has(w) {
					t.Errorf("missing %s in %v", w, got)
				}
			}
			for _, w := range oldQueries(tc.withID) {
				if !has(w) {
					t.Errorf("query of the old plan lost: %s in %v", w, got)
				}
			}
			// Words-based queries are for the first title only.
			for _, g := range got {
				if strings.Contains(g, "Season") || strings.Contains(g, "Stagione") {
					if !strings.HasPrefix(g, "q=t0+") {
						t.Errorf("words query for another title: %s", g)
					}
				}
			}
		})
	}
	// Episodes and movies keep the cap of 6 and today's order.
	ep := Query{TV: true, Titles: titles, TVDBID: 1, Season: 1, Episode: 2}
	if got := encode(ep, full); len(got) != MaxQueries || got[1] != "q=t0+S01E02&t=search" || got[5] != "q=t4+S01E02&t=search" {
		t.Errorf("episode plan = %v", got)
	}
	movie := Query{Titles: titles, Year: 2000}
	mc := caps{movie: mode{true, map[string]bool{"q": true}}}
	if got := encode(movie, mc); len(got) != MaxQueries || got[0] != "q=t0+2000&t=search" || got[5] != "q=t5+2000&t=search" {
		t.Errorf("movie plan = %v", got)
	}
}

func TestDescribe(t *testing.T) {
	v := url.Values{"apikey": {"k"}, "t": {"tvsearch"}, "cat": {"5000"}, "season": {"1"}, "q": {"the bear"}}
	if got, want := describe(v), `t=tvsearch cat=5000 q="the bear" season=1`; got != want {
		t.Errorf("describe = %s, want %s", got, want)
	}
}

func TestCapsCached(t *testing.T) {
	calls := 0
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("t") == "caps" {
			calls++
			w.Write(fixture(t, "caps_basic.xml"))
			return
		}
		w.Write(fixture(t, "search_movie_b.xml"))
	})
	p := newClient(t, h, 7)
	for range 2 {
		if _, st := p.searchIndexer(context.Background(), IndexerInfo{7, "x"}, Query{Titles: []string{"x"}}); !st.OK() {
			t.Fatalf("status = %+v", st)
		}
	}
	if calls != 1 {
		t.Errorf("caps fetched %d times, want 1", calls)
	}
}

// The API key is part of every Torznab URL: it must never reach an error.
func TestAPIKeyNeverInErrors(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	srv.Close() // connection refused: the url.Error carries the full URL
	p, err := NewProwlarr(ProwlarrOptions{URL: srv.URL, APIKey: apiKey, Indexers: []int{1}})
	if err != nil {
		t.Fatal(err)
	}
	_, statuses, err := p.Search(context.Background(), Query{Titles: []string{"x"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(statuses) != 1 || len(statuses[0].Errors) == 0 {
		t.Fatalf("statuses = %+v", statuses)
	}
	err = statuses[0].Errors[0]
	if strings.Contains(err.Error(), apiKey) {
		t.Errorf("search error leaks the api key: %v", err)
	}
	var ue *url.Error
	if errors.As(err, &ue) && strings.Contains(ue.URL, apiKey) {
		t.Errorf("wrapped url.Error leaks the api key: %s", ue.URL)
	}

	_, err = p.Download(context.Background(), Release{Title: "x", DownloadURL: srv.URL + "/1/download?apikey=" + apiKey})
	if err == nil || strings.Contains(err.Error(), apiKey) {
		t.Errorf("download error = %v", err)
	}

	r := Release{Title: "x", DownloadURL: "http://h/?apikey=" + apiKey, MagnetURL: "magnet:?xt=urn:btih:" + apiKey}
	if strings.Contains(r.String(), apiKey) {
		t.Errorf("Release.String leaks links: %s", r)
	}
}

func TestDownload(t *testing.T) {
	torrent := []byte("d8:announce14:http://tracker4:infod4:name4:testee")
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/torrent":
			w.Header().Set("Content-Type", "application/x-bittorrent")
			w.Write(torrent)
		case "/redirect":
			http.Redirect(w, r, "/torrent", http.StatusFound)
		case "/magnet":
			w.Header().Set("Location", "magnet:?xt=urn:btih:cccc")
			w.WriteHeader(http.StatusMovedPermanently)
		case "/html":
			w.Write([]byte("<html>login</html>"))
		default:
			http.NotFound(w, r)
		}
	})
	srv := httptest.NewServer(h)
	defer srv.Close()
	p, err := NewProwlarr(ProwlarrOptions{URL: srv.URL, APIKey: apiKey, Prefer: PreferTorrent})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	for _, path := range []string{"/torrent", "/redirect"} {
		pl, err := p.Download(ctx, Release{DownloadURL: srv.URL + path, MagnetURL: "magnet:?xt=urn:btih:ffff"})
		if err != nil || string(pl.Torrent) != string(torrent) || pl.Magnet != "" {
			t.Errorf("%s: payload = %+v, err = %v", path, pl, err)
		}
	}

	pl, err := p.Download(ctx, Release{DownloadURL: srv.URL + "/magnet"})
	if err != nil || pl.Magnet != "magnet:?xt=urn:btih:cccc" || pl.Torrent != nil {
		t.Errorf("redirect to magnet: payload = %+v, err = %v", pl, err)
	}

	// Not a torrent: fall back to the magnet link and say why.
	pl, err = p.Download(ctx, Release{DownloadURL: srv.URL + "/html", MagnetURL: "magnet:?xt=urn:btih:ffff"})
	if err != nil || pl.Magnet != "magnet:?xt=urn:btih:ffff" || pl.TorrentErr == nil {
		t.Errorf("fallback: payload = %+v, err = %v", pl, err)
	}

	pl, err = p.Download(ctx, Release{MagnetURL: "magnet:?xt=urn:btih:ffff"})
	if err != nil || pl.Magnet == "" {
		t.Errorf("magnet only: payload = %+v, err = %v", pl, err)
	}

	if _, err := p.Download(ctx, Release{Title: "gone", DownloadURL: srv.URL + "/missing"}); err == nil || !strings.Contains(err.Error(), "404") {
		t.Errorf("no fallback: err = %v", err)
	}
}

// GRAB_PREFER=magnet (the default): a valid magnet link is sent without
// fetching the .torrent; without one, or with an invalid one, the .torrent
// is fetched (private indexers give only that).
func TestDownloadPreferMagnet(t *testing.T) {
	torrent := []byte("d8:announce14:http://tracker4:infod4:name4:testee")
	var fetches int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fetches++
		if r.URL.Path != "/torrent" {
			http.NotFound(w, r)
			return
		}
		w.Write(torrent)
	}))
	defer srv.Close()
	for _, prefer := range []Prefer{"", PreferMagnet} {
		p, err := NewProwlarr(ProwlarrOptions{URL: srv.URL, APIKey: apiKey, Prefer: prefer})
		if err != nil {
			t.Fatal(err)
		}
		ctx := context.Background()
		magnet := "magnet:?xt=urn:btih:" + strings.Repeat("ab", 20)
		fetches = 0

		pl, err := p.Download(ctx, Release{DownloadURL: srv.URL + "/torrent", MagnetURL: magnet})
		if err != nil || pl.Magnet != magnet || pl.Torrent != nil || fetches != 0 {
			t.Errorf("prefer %q, both links: payload = %+v, err = %v, fetches = %d", prefer, pl, err, fetches)
		}
		pl, err = p.Download(ctx, Release{DownloadURL: srv.URL + "/torrent"})
		if err != nil || string(pl.Torrent) != string(torrent) || fetches != 1 {
			t.Errorf("prefer %q, .torrent only: payload = %+v, err = %v", prefer, pl, err)
		}
		pl, err = p.Download(ctx, Release{DownloadURL: srv.URL + "/torrent", MagnetURL: "magnet:?xt=urn:btih:ffff"})
		if err != nil || string(pl.Torrent) != string(torrent) {
			t.Errorf("prefer %q, invalid magnet: payload = %+v, err = %v", prefer, pl, err)
		}
		pl, err = p.Download(ctx, Release{MagnetURL: magnet})
		if err != nil || pl.Magnet != magnet {
			t.Errorf("prefer %q, magnet only: payload = %+v, err = %v", prefer, pl, err)
		}
	}
}

// Prowlarr answers 429 for an indexer it disabled after recent failures:
// the indexer is not queried again in this search.
func TestSearchDisabledIndexer(t *testing.T) {
	for _, body := range []string{
		`<?xml version="1.0" encoding="UTF-8"?><error code="429" description="Indexer is disabled till 25/10/2026 19:00 due to recent failures." />`,
		`Indexer is disabled till 25/10/2026 19:00 due to recent failures.`,
	} {
		var searches atomic.Int32
		f := &fakeProwlarr{t: t, feeds: map[string]string{"1": "search_movie.xml"}}
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasPrefix(r.URL.Path, "/2/") && r.URL.Query().Get("t") != "caps" {
				searches.Add(1)
				w.WriteHeader(http.StatusTooManyRequests)
				w.Write([]byte(body))
				return
			}
			f.ServeHTTP(w, r)
		}))
		p, err := NewProwlarr(ProwlarrOptions{URL: srv.URL, APIKey: apiKey})
		if err != nil {
			t.Fatal(err)
		}
		_, statuses, err := p.Search(context.Background(), Query{Titles: []string{"a", "b", "c"}})
		srv.Close()
		if err != nil {
			t.Fatal(err)
		}
		st := statuses[1]
		if st.Disabled != "Indexer is disabled till 25/10/2026 19:00 due to recent failures." || st.OK() || len(st.Errors) != 0 || st.Timeout != 0 {
			t.Errorf("status = %+v", st)
		}
		if n := searches.Load(); n != 1 || len(st.Queries) != 1 {
			t.Errorf("disabled indexer queried %d times (%d query statuses), want 1", n, len(st.Queries))
		}
		if !statuses[0].OK() {
			t.Errorf("other indexer = %+v", statuses[0])
		}
	}
}

func TestDedup(t *testing.T) {
	rs := Dedup([]Release{
		{Title: "a", InfoHash: "h1", Seeders: 1, Indexer: "x"},
		{Title: "b", GUID: "g1", Seeders: 5},
		{Title: "a", InfoHash: "h1", Seeders: 9, Indexer: "y"},
		{Title: "c", GUID: "g1", Seeders: 2},
		{Title: "d"},
	})
	if len(rs) != 3 || rs[0].Indexer != "y" || rs[1].Title != "b" || rs[2].Title != "d" {
		t.Errorf("Dedup = %+v", rs)
	}
	if !slices.Equal(rs[0].AlsoOn, []string{"x"}) || rs[1].AlsoOn != nil {
		t.Errorf("AlsoOn = %v, %v", rs[0].AlsoOn, rs[1].AlsoOn)
	}
}

// slowProwlarr answers caps at once and searches on indexer 2 only when the
// client gives up.
func slowProwlarr(t *testing.T, searches *atomic.Int32) http.Handler {
	f := &fakeProwlarr{t: t, feeds: map[string]string{"1": "search_movie.xml", "2": "search_movie_b.xml"}}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if isSlowSearch(r) {
			searches.Add(1)
			<-r.Context().Done()
			return
		}
		f.ServeHTTP(w, r)
	})
}

// isSlowSearch reports whether r is a search on indexer 2 of slowProwlarr.
func isSlowSearch(r *http.Request) bool {
	return strings.HasPrefix(r.URL.Path, "/2/") && r.URL.Query().Get("t") != "caps"
}

// slowSearchDeadlineOnly keeps the request deadline only on the searches of
// indexer 2: the other requests (indexer list, caps, the fast indexer) go
// without it, so a loaded machine cannot make them hit the short limit the
// test measures on the slow indexer.
type slowSearchDeadlineOnly struct{}

func (slowSearchDeadlineOnly) RoundTrip(r *http.Request) (*http.Response, error) {
	if !isSlowSearch(r) {
		r = r.WithContext(context.WithoutCancel(r.Context()))
	}
	return http.DefaultTransport.RoundTrip(r)
}

func TestSearchRequestTimeout(t *testing.T) {
	var searches atomic.Int32
	srv := httptest.NewServer(slowProwlarr(t, &searches))
	defer srv.Close()
	p, err := NewProwlarr(ProwlarrOptions{
		URL: srv.URL, APIKey: apiKey, RequestTimeout: 50 * time.Millisecond, SearchTimeout: 10 * time.Second,
		HTTPClient: &http.Client{Transport: slowSearchDeadlineOnly{}},
	})
	if err != nil {
		t.Fatal(err)
	}
	rs, statuses, err := p.Search(context.Background(), Query{Titles: []string{"a", "b", "c"}})
	if err != nil {
		t.Fatal(err)
	}
	slow := statuses[1]
	if slow.Indexer != "Tracker B" || slow.Timeout != 50*time.Millisecond || slow.SearchTimedOut || slow.Done != 0 || slow.Planned != 3 {
		t.Errorf("slow indexer status = %+v", slow)
	}
	if n := searches.Load(); n != 1 {
		t.Errorf("slow indexer queried %d times after timing out, want 1", n)
	}
	if !statuses[0].OK() || len(rs) != 2 {
		t.Errorf("fast indexer: status %+v, releases %d", statuses[0], len(rs))
	}
}

func TestSearchOverallTimeout(t *testing.T) {
	var searches atomic.Int32
	srv := httptest.NewServer(slowProwlarr(t, &searches))
	defer srv.Close()
	p, err := NewProwlarr(ProwlarrOptions{URL: srv.URL, APIKey: apiKey, RequestTimeout: 10 * time.Second, SearchTimeout: 300 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	_, statuses, err := p.Search(context.Background(), Query{Titles: []string{"a"}})
	if err != nil {
		t.Fatal(err)
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Errorf("search took %s, want the search timeout to stop it", elapsed)
	}
	if slow := statuses[1]; !slow.SearchTimedOut || slow.Timeout != 300*time.Millisecond {
		t.Errorf("slow indexer status = %+v", slow)
	}
	if !statuses[0].OK() {
		t.Errorf("fast indexer status = %+v", statuses[0])
	}
}

func TestTimeoutDefaults(t *testing.T) {
	p, err := NewProwlarr(ProwlarrOptions{URL: "http://prowlarr:9696", APIKey: "k"})
	if err != nil {
		t.Fatal(err)
	}
	if p.requestTimeout != 60*time.Second || p.searchTimeout != 180*time.Second {
		t.Errorf("timeouts = %s, %s", p.requestTimeout, p.searchTimeout)
	}
}

func TestStorableLinkRoundTrip(t *testing.T) {
	var got []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = append(got, r.URL.Query().Get("apikey"))
		w.Header().Set("Content-Type", "application/x-bittorrent")
		w.Write([]byte("d4:infod4:name1:xee"))
	}))
	defer srv.Close()
	p, err := NewProwlarr(ProwlarrOptions{URL: srv.URL, APIKey: apiKey})
	if err != nil {
		t.Fatal(err)
	}

	link := srv.URL + "/1/download?apikey=" + apiKey + "&link=abc&file=Il.Nome.Della.Rosa"
	stored := StorableLink(link)
	if strings.Contains(stored, apiKey) || !strings.Contains(stored, "link=abc") || !strings.Contains(stored, "file=Il.Nome.Della.Rosa") {
		t.Fatalf("StorableLink = %q", stored)
	}
	for _, l := range []string{"magnet:?xt=urn:btih:aaaa&tr=x", "http://tracker/dl/1.torrent", ""} {
		if StorableLink(l) != l {
			t.Errorf("StorableLink(%q) = %q, want it unchanged", l, StorableLink(l))
		}
	}

	if _, err := p.Download(context.Background(), Release{Title: "x", DownloadURL: stored}); err != nil {
		t.Fatal(err)
	}
	// Another host never gets the key.
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = append(got, "other:"+r.URL.Query().Get("apikey"))
		w.Header().Set("Content-Type", "application/x-bittorrent")
		w.Write([]byte("d4:infod4:name1:xee"))
	}))
	defer other.Close()
	if _, err := p.Download(context.Background(), Release{Title: "x", DownloadURL: other.URL + "/1/download?link=abc"}); err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0] != apiKey || got[1] != "other:" {
		t.Errorf("api keys sent = %q, want the key to Prowlarr only", got)
	}
}
