package search

import (
	"testing"

	"github.com/manuwazhere/eminenza/internal/indexer"
)

// A release of a show with a year in its name far from the years of its
// seasons is left out (message 389, G1-3): the DuckTales of 2017 for the
// one of 1987-1990 (outcome 383 §2).
func TestShowYearInTheName(t *testing.T) {
	duck := []string{"DuckTales - Avventure di paperi", "DuckTales"}
	opts := Options{FirstYear: 1987, LastYear: 1990}
	q := indexer.Query{TV: true, Season: 1}
	for _, tc := range []struct {
		names  []string
		opts   Options
		title  string
		reason string // "" = kept
	}{
		{duck, opts, "DuckTales (2017) Season 1 (S01) 1080p x264 Phun Psyz", "anno 2017 nel nome, la serie è del 1987-1990"},
		{duck, opts, "DuckTales.2017.S01.ITA.1080p.WEB-DL.x264-GRP", "anno 2017 nel nome, la serie è del 1987-1990"},
		{duck, Options{FirstYear: 1987}, "DuckTales.2017.S01.ITA.1080p.WEB-DL.x264-GRP", "anno 2017 nel nome, la serie è del 1987"},
		{duck, opts, "DuckTales.1987.S01.ITA.DVDRip.x264-GRP", ""},
		{duck, opts, "DuckTales.1991.S01.ITA.DVDRip.x264-GRP", ""}, // one year after the last season
		{duck, opts, "DuckTales.S01.ITA.DVDRip.x264-GRP", ""},
		{duck, Options{}, "DuckTales.2017.S01.ITA.1080p.WEB-DL.x264-GRP", ""}, // years unknown: no check
		// A year that is the title.
		{[]string{"1923"}, Options{FirstYear: 2022, LastYear: 2025}, "1923.S01.ITA.1080p.WEB-DL.x264-GRP", ""},
		{[]string{"1883"}, Options{FirstYear: 2021, LastYear: 2022}, "1883.S01.ITA.1080p.WEB-DL.x264-GRP", ""},
		// A show taken up again: the year of a later season.
		{[]string{"Show"}, Options{FirstYear: 2005, LastYear: 2019}, "Show.2019.S01.ITA.1080p.WEB-DL.x264-GRP", ""},
	} {
		rels := []indexer.Release{{Title: tc.title, InfoHash: "a", Size: 8 * gib}}
		r := Evaluate(rels, tc.names, "en", q, profile(t), tc.opts)
		got := reasonOf(r, tc.title)
		if got != tc.reason {
			t.Errorf("%s (%d-%d): reason %q, want %q", tc.title, tc.opts.FirstYear, tc.opts.LastYear, got, tc.reason)
		}
	}
}
