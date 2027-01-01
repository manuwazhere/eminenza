package search

import (
	"bufio"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/indexer"
)

// duck87 are the regular seasons of DuckTales (1987) on TMDB, duck17 those
// of DuckTales (2017).
var (
	duck87 = map[int]int{1: 65, 2: 10, 3: 18, 4: 7}
	duck17 = Namesake{Title: "DuckTales", Year: 2017, Episodes: map[int]int{1: 23, 2: 24, 3: 22}}
)

// duckOptions are the options of the search of season s of DuckTales (1987)
// for a request of that season alone.
func duckOptions(s int, namesakes ...Namesake) Options {
	opts := Options{FirstYear: 1987, LastYear: 1990, SeasonEpisodes: duck87[s], Namesakes: namesakes,
		Series: &Series{Episodes: duck87, Free: map[int]bool{s: true}, Asked: map[int]bool{s: true}}}
	for e := 1; e <= duck87[s]; e++ {
		opts.KnownEpisodes = append(opts.KnownEpisodes, e)
	}
	return opts
}

// A release of a show with no year in its name whose numbers its namesake
// on TMDB has too is left out (message 420, K3): the McNelly episodes of the
// DuckTales of 2017 taken for the one of 1987; the pack S01-S04 and the
// numbers the namesake does not have stay (testdata/namesakes.tsv).
func TestNamesakeWithTheSameNumbers(t *testing.T) {
	f, err := os.Open("testdata/namesakes.tsv")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	duck := []string{"DuckTales - Avventure di paperi", "DuckTales"}
	n := 0
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := sc.Text()
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		cols := strings.Split(line, "\t")
		if len(cols) != 4 {
			t.Fatalf("line %q: %d columns", line, len(cols))
		}
		s, _ := strconv.Atoi(cols[0])
		e, _ := strconv.Atoi(cols[1])
		title, want := cols[2], cols[3]
		q := indexer.Query{TV: true, Season: s, Episode: e}
		rels := []indexer.Release{{Title: title, InfoHash: "a", Size: 8 * gib, Seeders: 20}}
		r := Evaluate(rels, duck, "en", q, profile(t), duckOptions(s, duck17))
		if got := reasonOf(r, title); got != want {
			t.Errorf("%s (S%02dE%02d): reason %q, want %q", title, s, e, got, want)
		}
		if want == "" && len(r.Decisions) != 1 {
			t.Errorf("%s (S%02dE%02d): not among the ranked releases", title, s, e)
		}
		// Without the namesakes (TMDB not answering) it is decided as before.
		r = Evaluate(rels, duck, "en", q, profile(t), duckOptions(s))
		if got := reasonOf(r, title); strings.HasPrefix(got, "nome senza anno") {
			t.Errorf("%s without namesakes: reason %q", title, got)
		}
		n++
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	if n < 9 {
		t.Fatalf("%d releases read", n)
	}
}

// Two namesakes are both named; a "COMPLETE SERIES" that names no season
// may be any of them.
func TestNamesakesNamed(t *testing.T) {
	other := Namesake{Title: "DuckTales", Year: 2030, Episodes: map[int]int{1: 10}}
	duck := []string{"DuckTales"}
	for _, tc := range []struct {
		s, e   int
		title  string
		reason string
	}{
		{1, 5, "DuckTales S01E05 ITA 1080p WEB-DL x264", "nome senza anno, può essere DuckTales (2017) o DuckTales (2030)"},
		{1, 15, "DuckTales S01E15 ITA 1080p WEB-DL x264", "nome senza anno, può essere DuckTales (2017)"},
		{1, 0, "DuckTales COMPLETE SERIES ITA 1080p WEB-DL x264", "nome senza anno, può essere DuckTales (2017) o DuckTales (2030)"},
	} {
		q := indexer.Query{TV: true, Season: tc.s, Episode: tc.e}
		opts := duckOptions(tc.s, duck17, other)
		opts.Series.Free, opts.Series.Asked = map[int]bool{1: true, 2: true, 3: true, 4: true}, nil
		r := Evaluate([]indexer.Release{{Title: tc.title, InfoHash: "a", Size: 30 * gib}}, duck, "en", q, profile(t), opts)
		if got := reasonOf(r, tc.title); got != tc.reason {
			t.Errorf("%s: reason %q, want %q", tc.title, got, tc.reason)
		}
	}
}
