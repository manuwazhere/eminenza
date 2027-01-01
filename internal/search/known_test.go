package search

import (
	"testing"

	"github.com/manuwazhere/eminenza/internal/indexer"
)

// A release with episodes the season does not have on TMDB is left out of
// an automatic search (message 389, G1-2): the S03e11-20 of the DuckTales of
// 2017 against season 3 of the one of 1987, 18 episodes (outcome 383).
const gib = 1 << 30

func TestEpisodesTMDBDoesNotHaveAreFiltered(t *testing.T) {
	known := make([]int, 18)
	for i := range known {
		known[i] = i + 1
	}
	rels := []indexer.Release{
		{Title: "DuckTales S03e11-20 [1080p WEB-DL H264 Ita Eng] McNelly T7ST", InfoHash: "a", Size: 8 * gib},
		{Title: "DuckTales S03e01-10 [1080p WEB-DL H264 Ita Eng] McNelly T7ST", InfoHash: "b", Size: 8 * gib},
		{Title: "DuckTales.S03.ITA.1080p.WEB-DL.x264-GRP", InfoHash: "c", Size: 12 * gib},
		{Title: "DuckTales.S03E19.ITA.1080p.WEB-DL.x264-GRP", InfoHash: "d", Size: gib},
		{Title: "DuckTales.S03E18E19E21.ITA.1080p.WEB-DL.x264-GRP", InfoHash: "e", Size: 2 * gib},
	}
	opts := Options{SeasonEpisodes: 18, KnownEpisodes: known}
	for _, tc := range []struct {
		episode int
		title   string
		reason  string
	}{
		{11, rels[0].Title, "contiene E19-E20, TMDB ne ha 18"},
		{19, rels[3].Title, "contiene E19, TMDB ne ha 18"},
		{18, rels[4].Title, "contiene E19, E21, TMDB ne ha 18"},
		{1, rels[1].Title, ""},
	} {
		r := Evaluate(rels, []string{"DuckTales"}, "en", indexer.Query{TV: true, Season: 3, Episode: tc.episode}, profile(t), opts)
		if got := reasonOf(r, tc.title); got != tc.reason {
			t.Errorf("E%02d, %s: reason %q, want %q", tc.episode, tc.title, got, tc.reason)
		}
	}
	// The pack of the season names no episode: nothing to check.
	r := Evaluate(rels, []string{"DuckTales"}, "en", indexer.Query{TV: true, Season: 3}, profile(t), opts)
	if got := reasonOf(r, rels[2].Title); got != "" {
		t.Errorf("pack: reason %q", got)
	}
	// Without the episodes known nothing changes.
	r = Evaluate(rels, []string{"DuckTales"}, "en", indexer.Query{TV: true, Season: 3, Episode: 11}, profile(t), Options{})
	if got := reasonOf(r, rels[0].Title); got != "" {
		t.Errorf("no episodes known: reason %q", got)
	}
}
