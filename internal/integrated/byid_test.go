package integrated

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/manuwazhere/eminenza/internal/indexer"
)

// idDef is a made-up tracker with a JSON API that takes IDs; %s are the modes
// and the inputs of its search.
const idDef = `
id: finto-id
name: Con ID
language: it-IT
type: public
links: [https://id-finto.example/]
caps:
  categorymappings:
    - {id: 1, cat: Movies, desc: "Film"}
    - {id: 2, cat: TV, desc: "Serie"}
  modes:
    search: [q]
%s
search:
  paths:
    - path: "%s"
      response: {type: json}
  inputs:
%s
  keywordsfilters:
    - name: re_replace
      args: ["\\b([SE]\\d{1,4}){1,2}\\b", ""]
  rows: {selector: data}
  fields:
    title: {selector: nome}
    category: {selector: cat}
    infohash: {selector: hash}
    size: {selector: dim}
    seeders: {selector: semi}
    leechers: {selector: semi}
    download: {selector: link}
`

const (
	allModes = "    tv-search: [q, season, ep, imdbid, tvdbid, tmdbid]\n    movie-search: [q, imdbid, tmdbid]"
	idInputs = `    name: "{{ .Keywords }}"
    seasonNumber: "{{ .Query.Season }}"
    episodeNumber: "{{ .Query.Ep }}"
    imdbId: "{{ .Query.IMDBIDShort }}"
    tmdbId: "{{ .Query.TMDBID }}"
    tvdbId: "{{ .Query.TVDBID }}"
    perPage: 100`
)

// idSite answers a search with an ID with byID rows, one with a season too with
// its pack, one with a name with a release of its own.
func idSite(t *testing.T, byID int) (srv *httptest.Server, asked func() []string) {
	t.Helper()
	var mu sync.Mutex
	var got []string
	row := func(name string, n int) map[string]any {
		return map[string]any{"nome": name, "cat": "2", "hash": fmt.Sprintf("%040x", n), "dim": "1000000000", "semi": "5", "link": fmt.Sprintf("https://id-finto.example/%d", n)}
	}
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		q.Del("perPage")
		q.Del("sito")
		mu.Lock()
		got = append(got, q.Encode())
		mu.Unlock()
		data := []any{}
		switch id := q.Get("tmdbId") + q.Get("imdbId") + q.Get("tvdbId"); {
		case id != "" && q.Get("seasonNumber") != "":
			data = append(data, row("Serie Finta S02 1080p ITA-STAGIONE", 9000))
		case id != "":
			for i := range byID {
				data = append(data, row(fmt.Sprintf("Serie Finta S01-04 1080p ITA-P%d", i), i+1))
			}
		default:
			data = append(data, row("Serie Finta S02 720p ITA-TESTO", 9001))
		}
		json.NewEncoder(w).Encode(map[string]any{"data": data})
	}))
	t.Cleanup(srv.Close)
	return srv, func() []string { mu.Lock(); defer mu.Unlock(); return slices.Clone(got) }
}

// searchIDs runs q on a made-up tracker with these modes, path and inputs.
func searchIDs(t *testing.T, q indexer.Query, byID int, modes, path, inputs string) (asked []string, rels []indexer.Release, st indexer.Status) {
	t.Helper()
	srv, got := idSite(t, byID)
	db := openStore(t)
	add(t, db, &site{srv: srv}, "finto-id", []byte(fmt.Sprintf(idDef, modes, path, inputs)), nil)
	rels, sts, err := New(Options{Store: db}).Search(context.Background(), q)
	if err != nil || len(sts) != 1 || !sts[0].OK() || sts[0].Done != sts[0].Planned || len(sts[0].Queries) != len(got()) {
		t.Fatalf("search: %v %+v", err, sts)
	}
	return got(), rels, sts[0]
}

var idShow = indexer.Query{TV: true, Titles: []string{"Serie Finta", "Fake Show"}, Year: 2016, IMDbID: "tt0475784", TMDBID: 63247, TVDBID: 296762, Season: 2}

// A search by ID comes before the texts, alone, with one ID the mode declares,
// and for a show with no season (message 593, 3).
func TestTheIDIsSearchedFirst(t *testing.T) {
	texts := len(indexer.TextQueries(idShow))
	ep := idShow
	ep.Episode = 3
	movie := indexer.Query{Titles: []string{"Il Film"}, Year: 2024, IMDbID: "tt0091605", TMDBID: 123, TVDBID: 7}
	for _, c := range []struct {
		name, modes string
		q           indexer.Query
		first       string // the first request
		label       string
	}{
		{"season", allModes, idShow, "tmdbId=63247", "tmdbid=63247"},
		{"episode", allModes, ep, "tmdbId=63247", "tmdbid=63247"},
		{"movie", allModes, movie, "tmdbId=123", "tmdbid=123"},
		{"only the IMDb ID", "    tv-search: [q, season, ep, imdbid]", idShow, "imdbId=0475784", "imdbid=tt0475784"},
		{"only the TVDB ID", "    tv-search: [q, tvdbid]", idShow, "tvdbId=296762", "tvdbid=296762"},
	} {
		t.Run(c.name, func(t *testing.T) {
			asked, rels, st := searchIDs(t, c.q, 2, c.modes, "cerca", idInputs)
			if asked[0] != c.first || st.Queries[0].Params != c.label || st.Queries[0].Items != 2 {
				t.Errorf("first request %q, told as %+v", asked[0], st.Queries[0])
			}
			if want := len(indexer.TextQueries(c.q)) + 1; len(asked) != want {
				t.Errorf("%d requests, want %d: %q", len(asked), want, asked)
			}
			for _, a := range asked[1:] {
				if v, _ := url.ParseQuery(a); v.Get("name") == "" || strings.Contains(a, "Id=") {
					t.Errorf("a text search is %q", a)
				}
			}
			if !strings.HasSuffix(rels[0].Title, "ITA-P0") {
				t.Errorf("the releases found by ID are not there: %+v", rels)
			}
		})
	}
	// A full answer: the season too, in the place of the last text.
	asked, rels, st := searchIDs(t, idShow, 100, allModes, "cerca", idInputs)
	if len(asked) != texts+1 || asked[1] != "seasonNumber=2&tmdbId=63247" || st.Queries[1].Params != "tmdbid=63247 season=2" {
		t.Errorf("a full answer: %q", asked)
	}
	if !slices.ContainsFunc(rels, func(r indexer.Release) bool { return strings.HasSuffix(r.Title, "ITA-STAGIONE") }) {
		t.Error("the pack of the season is not there")
	}
	if asked, _, _ = searchIDs(t, idShow, 99, allModes, "cerca", idInputs); strings.Contains(asked[1], "seasonNumber") {
		t.Errorf("an answer not full: %q", asked)
	}
}

// The search says how many releases only the ID brought (message 601, 2): told
// by their identity, so one with the same name and another hash counts, and one
// the texts bring too does not.
func TestHowManyOnlyTheIDBrought(t *testing.T) {
	for _, c := range []struct {
		name       string
		ids, texts []int // the hashes of each answer, every row with one name
		status     int   // of the search by ID
		q          indexer.Query
		want       string
	}{
		{"some", []int{1, 2, 3}, []int{3, 4}, 200, idShow, "2"},
		{"the same ones", []int{1, 2}, []int{2, 1, 5}, 200, idShow, "0"},
		{"no rows", nil, []int{1}, 200, idShow, "0"},
		{"the ID not answered", []int{1}, []int{2}, 500, idShow, "none"},
		{"no search by ID", []int{1}, []int{2}, 200, indexer.Query{TV: true, Text: "serie finta s02"}, "none"},
	} {
		t.Run(c.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				rows := c.texts
				if r.URL.Query().Get("tmdbId") != "" {
					if rows = c.ids; c.status != 200 {
						http.Error(w, "no", c.status)
						return
					}
				}
				data := []any{}
				for _, n := range rows {
					data = append(data, map[string]any{"nome": "Serie Finta S02 1080p ITA", "cat": "2", "hash": fmt.Sprintf("%040x", n), "dim": "1000000000", "semi": "5", "link": fmt.Sprintf("https://id-finto.example/%d", n)})
				}
				json.NewEncoder(w).Encode(map[string]any{"data": data})
			}))
			t.Cleanup(srv.Close)
			db := openStore(t)
			add(t, db, &site{srv: srv}, "finto-id", []byte(fmt.Sprintf(idDef, allModes, "cerca", idInputs)), nil)
			_, sts, err := New(Options{Store: db}).Search(context.Background(), c.q)
			if err != nil || len(sts) != 1 {
				t.Fatalf("search: %v %+v", err, sts)
			}
			got := "none"
			if n := sts[0].OnlyByID; n != nil {
				got = fmt.Sprint(*n)
			}
			if got != c.want {
				t.Errorf("only by ID: %s, want %s (%+v)", got, c.want, sts[0].Queries)
			}
		})
	}
}

// No search by ID when the mode does not declare one, the templates do not use
// it, the address needs a keyword, for a special and for a text typed by hand.
func TestNoSearchByID(t *testing.T) {
	special, typed := idShow, idShow
	special.Season, special.Episode = 0, 4
	typed.Text = "serie finta s02"
	for _, c := range []struct {
		name                string
		q                   indexer.Query
		modes, path, inputs string
	}{
		{"not declared", idShow, "    tv-search: [q, season, ep]\n    movie-search: [q, tmdbid]", "cerca", idInputs},
		{"not used", idShow, allModes, "cerca", `    name: "{{ .Keywords }}"`},
		{"the address needs a keyword", idShow, allModes, "cerca/{{ .Keywords }}/1", idInputs},
		{"special", special, allModes, "cerca", idInputs},
		{"typed", typed, allModes, "cerca", idInputs},
	} {
		t.Run(c.name, func(t *testing.T) {
			asked, _, _ := searchIDs(t, c.q, 2, c.modes, c.path, c.inputs)
			if len(asked) != len(indexer.TextQueries(c.q)) || strings.Contains(strings.Join(asked, " "), "Id=") {
				t.Errorf("requests: %q", asked)
			}
		})
	}
}
