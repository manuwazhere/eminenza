package search

import (
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/indexer"
)

// A special (season 0, episode 5) takes only a name that says S00E05: S01E05
// and S00E06 are refused with their reason, as are a pack of season 0 and a
// bare "E05" (which the parser reads as season 0 as well).
func TestSpecialQueryAcceptance(t *testing.T) {
	q := indexer.Query{TV: true, Season: 0, Episode: 5}
	cases := []struct {
		title  string
		accept bool
		reason string
	}{
		{"Fake.Show.S00E05.ITA.1080p.WEB-DL.x264-GRP", true, ""},
		{"Fake Show S00.E05 ITA 1080p WEB-DL x264-GRP", true, ""},
		{"Fake.Show.S00E04E05.ITA.1080p.WEB-DL.x264-GRP", true, ""},
		{"Fake.Show.S01E05.ITA.1080p.WEB-DL.x264-GRP", false, "contiene S01E05, cercato S00E05"},
		{"Fake.Show.S00E06.ITA.1080p.WEB-DL.x264-GRP", false, "contiene S00E06, cercato S00E05"},
		{"Fake.Show.S00.ITA.1080p.WEB-DL.x264-GRP", false, "pacchetto della stagione 0"},
		{"Fake.Show.E05.ITA.1080p.WEB-DL.x264-GRP", false, "non indica la stagione 0"},
	}
	for _, c := range cases {
		rels := []indexer.Release{{Title: c.title, InfoHash: "h", Size: 6 << 30}}
		r := Evaluate(rels, []string{"Fake Show"}, "en", q, profile(t), Options{})
		got := len(acceptedTitles(r)) == 1
		if got != c.accept {
			t.Errorf("%s: accepted = %v, want %v (unmatched %+v)", c.title, got, c.accept, r.Unmatched)
			continue
		}
		if !c.accept && !strings.Contains(reasonOf(r, c.title), c.reason) {
			t.Errorf("%s: reason %q, want it to contain %q", c.title, reasonOf(r, c.title), c.reason)
		}
	}
}

// The film branch does not change: a bare episode is still «una puntata di
// una serie», whatever the special rules say.
func TestFilmSearchBranchUnchangedBySpecials(t *testing.T) {
	rels := []indexer.Release{{Title: "Fake.Show.E05.ITA.1080p.WEB-DL.x264-GRP", InfoHash: "h", Size: 6 << 30}}
	r := Evaluate(rels, []string{"Fake Show"}, "en", indexer.Query{Year: 2000}, profile(t), Options{})
	if got := reasonOf(r, rels[0].Title); !strings.Contains(got, "è una puntata di una serie (episodi") || !strings.Contains(got, "si cerca un film") {
		t.Errorf("reason = %q", got)
	}
}
