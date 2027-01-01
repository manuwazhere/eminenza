package integrated

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/release"
	"github.com/manuwazhere/eminenza/internal/scoring"
	"github.com/manuwazhere/eminenza/internal/search"
)

// packDef wants the words searched in the title (andmatch) and turns the
// punctuation of the title into spaces, dashes included.
const packDef = `id: finto-pacchetti
name: Tracker finto pacchetti
language: it-IT
type: public
encoding: UTF-8
links: [https://pacchetti.example/]
search:
  paths:
    - path: cerca
  inputs:
    q: "{{ .Keywords }}"
  rows:
    selector: tr.riga
    filters:
      - name: andmatch
  fields:
    title:
      selector: a.nome
      filters:
        - name: re_replace
          args: ["[\\[!\"#$%&'()*+,\\-.\\/:;<=>?@[\\]^_` + "`" + `{|}~]", " "]
        - name: re_replace
          args: ["[ ]{2,}", " "]
        - name: re_replace
          args: ["(?i)\\bStagion[ei]\\s?(\\d{1})\\b", "S0$1"]
    details: {selector: a.nome, attribute: href}
    magnet: {selector: a.magnet, attribute: href}
    size: {selector: td.dim}
    seeders: {selector: td.semi}
    leechers: {selector: td.semi}
`

// From the row of the site to the decision of the search (message 603, 1 and
// 2): looking for the season 2, a pack of the seasons 1 to 4 is among the rows
// and is read as such; what the site wrote with no dash and the episodes are
// not. A text typed by hand still wants every word.
func TestAPackOfSeveralSeasonsReachesTheSearchOfOne(t *testing.T) {
	names := []string{
		"Serie Finta - Sottotitolo [S01-04] (2016-2022) ITA ENG 1080p WEB-DL FULL SERIES",
		"Serie Finta Stagioni 1-4 ITA 720p WEB-DL",
		"Serie Finta S01 04 ITA 720p WEB-DL",
		"Serie Finta S01E04-05 ITA 720p WEB-DL",
		"Serie Finta S01 - 04 ITA 720p WEB-DL",
		"Serie Finta S02 ITA 720p WEB-DL",
		"Un'altra Serie S02 ITA 720p WEB-DL",
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "<html><table>")
		for i, n := range names {
			fmt.Fprintf(w, `<tr class="riga"><td><a class="nome" href="/t/%d">%s</a></td><td><a class="magnet" href="magnet:?xt=urn:btih:%040x">m</a></td><td class="dim">9 GB</td><td class="semi">5</td></tr>`, i, n, i+1)
		}
		fmt.Fprint(w, "</table></html>")
	}))
	t.Cleanup(srv.Close)
	db := openStore(t)
	add(t, db, &site{srv: srv}, "finto-pacchetti", []byte(packDef), nil)
	set := New(Options{Store: db})
	find := func(q indexer.Query) (titles []string, rels []indexer.Release) {
		t.Helper()
		rels, sts, err := set.Search(context.Background(), q)
		if err != nil || len(sts) != 1 || !sts[0].OK() {
			t.Fatalf("search: %v %+v", err, sts)
		}
		for _, r := range rels {
			titles = append(titles, r.Title)
		}
		slices.Sort(titles)
		return slices.Compact(titles), rels
	}

	const pack, words, spaced = "Serie Finta Sottotitolo S01-04 2016 2022 ITA ENG 1080p WEB DL FULL SERIES", "Serie Finta S01-4 ITA 720p WEB DL", "Serie Finta S01 04 ITA 720p WEB DL"
	q := indexer.Query{TV: true, Titles: []string{"Serie Finta"}, Season: 2}
	got, rels := find(q)
	want := []string{"Serie Finta S01 04 ITA 720p WEB DL", words, "Serie Finta S01E04 05 ITA 720p WEB DL", "Serie Finta S02 ITA 720p WEB DL", pack}
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Fatalf("titles %q\nwant %q", got, want)
	}

	p, err := scoring.Load("", 1)
	if err != nil {
		t.Fatal(err)
	}
	r := search.Evaluate(rels, []string{"Serie Finta"}, "en", q, p, search.Options{SeasonEpisodes: 10, Runtime: 50, FirstYear: 2016, LastYear: 2022,
		Series: &search.Series{Episodes: map[int]int{1: 10, 2: 10, 3: 8, 4: 8}, Free: map[int]bool{1: true, 2: true, 3: true, 4: true}}})
	codes := map[string]search.Code{}
	for _, u := range r.Unmatched {
		codes[u.Title] = u.Code
	}
	for title, code := range map[string]search.Code{pack: "", words: "", spaced: search.CodeWrongEpisode, "Serie Finta S01E04 05 ITA 720p WEB DL": search.CodeWrongEpisode} {
		if codes[title] != code {
			t.Errorf("%q: code %q, want %q", title, codes[title], code)
		}
	}
	// The season taken already: the rules of the packs are the ones of before.
	codes = map[string]search.Code{}
	r = search.Evaluate(rels, []string{"Serie Finta"}, "en", q, p, search.Options{SeasonEpisodes: 10, Runtime: 50,
		Series: &search.Series{Episodes: map[int]int{1: 10, 2: 10, 3: 8, 4: 8}, Free: map[int]bool{1: true, 3: true, 4: true}}})
	for _, u := range r.Unmatched {
		codes[u.Title] = u.Code
	}
	if codes[pack] != search.CodePackTaken {
		t.Errorf("season 2 taken: code %q, want %q", codes[pack], search.CodePackTaken)
	}

	if got, _ := find(indexer.Query{TV: true, Titles: []string{"Serie Finta"}, Season: 1, Episode: 9}); !slices.Contains(got, pack) {
		t.Errorf("search of an episode: %q", got)
	}
	if got, _ := find(indexer.Query{TV: true, Titles: []string{"Serie Finta"}, Season: 2, Text: "Serie Finta S02"}); !slices.Equal(got, []string{"Serie Finta S02 ITA 720p WEB DL"}) {
		t.Errorf("text typed by hand: %q, want every word in the title", got)
	}
}

// A pack that the site writes «S01 04 … Serie completa», with a definition that
// takes those words out (message 606, 3): it is of the seasons 1 to 4 also in
// the search of the season 1, where it was read as of that season alone, and in
// the one of the season 2, where it was another episode.
func TestASpacedPackIsOfItsSeasons(t *testing.T) {
	def := strings.Replace(packDef, "    details: {", `        - name: re_replace
          args: ["(?i)(Serie completa|Completat?a?)", ""]
    details: {`, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, `<html><table><tr class="riga"><td><a class="nome" href="/t/1">Serie Finta - Sottotitolo S01 04 [Serie completa] ITA ENG 1080p WEB-DL</a></td><td><a class="magnet" href="magnet:?xt=urn:btih:%040x">m</a></td><td class="dim">9 GB</td><td class="semi">5</td></tr></table></html>`, 1)
	}))
	t.Cleanup(srv.Close)
	db := openStore(t)
	add(t, db, &site{srv: srv}, "finto-pacchetti", []byte(def), nil)
	set := New(Options{Store: db})
	p, err := scoring.Load("", 1)
	if err != nil {
		t.Fatal(err)
	}
	for _, season := range []int{1, 2} {
		q := indexer.Query{TV: true, Titles: []string{"Serie Finta"}, Season: season}
		rels, _, err := set.Search(context.Background(), q)
		if err != nil || len(rels) == 0 {
			t.Fatalf("season %d: %d releases, %v", season, len(rels), err)
		}
		r := search.Evaluate(rels, []string{"Serie Finta"}, "en", q, p, search.Options{SeasonEpisodes: 10, Runtime: 50, FirstYear: 2016, LastYear: 2022,
			Series: &search.Series{Episodes: map[int]int{1: 10, 2: 10, 3: 8, 4: 8}, Free: map[int]bool{season: true}, Asked: map[int]bool{season: true}}})
		if len(r.Unmatched) != 0 || len(r.Decisions) != 1 || !r.Decisions[0].Accepted() {
			t.Fatalf("season %d: %+v %+v", season, r.Unmatched, r.Decisions)
		}
		if info := release.Parse(r.Releases[r.Decisions[0].ID].Title); info.SeasonsLabel() != "S01-S04" {
			t.Errorf("season %d: %q is of %s", season, info.Name, info.SeasonsLabel())
		}
	}
}
