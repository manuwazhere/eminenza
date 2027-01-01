package release

import (
	"slices"
	"testing"
)

// The episodes written in words after S01 are read as after «Stagione 1», with
// their range (message 544): such a release was read as the whole season.
func TestEpisodesInWordsAfterTheSeason(t *testing.T) {
	six := []int{1, 2, 3, 4, 5, 6}
	for name, want := range map[string][]int{
		"Serie Finta S01 Ep03 ITA 1080p WEB-DL":        {3},
		"Serie Finta S01 Ep.03 ITA 1080p WEB-DL":       {3},
		"Serie Finta S01 Ep 03 ITA 1080p WEB-DL":       {3},
		"Serie Finta S01 - Episodio 3 ITA 1080p":       {3},
		"Serie Finta S01 E03 ITA 1080p":                {3},
		"Serie Finta S01 Ep01-06 ITA 1080p":            six,
		"Serie Finta S01 Ep. 1-6 di 10 ITA 1080p":      six,
		"Serie Finta S01 Episodi 1-6 ITA 1080p":        six,
		"Serie Finta S01 E01-E06 ITA 1080p":            six,
		"Serie Finta Stagione 1 Ep. 01-06 ITA 1080p":   six,
		"Serie Finta Stagione 1 Puntate 1-6 ITA 1080p": six,
		"Serie Finta Stagione 1 Episodio 3 ITA 1080p":  {3},
		"Serie Finta S01 COMPLETA ITA 1080p":           nil,
		"Serie Finta S01 ITA 1080p WEB-DL x265":        nil,
		"Serie Finta Stagione 1 [COMPLETA] ITA 1080p":  nil,
		"Serie Finta S01 1080p Ep ITA":                 nil,
		"Serie Finta S01 Episodi 10 ITA 1080p":         nil, // how many they are, not the tenth
		"Serie Finta Stagione 1 Puntate 8 ITA 1080p":   nil,
	} {
		if i := Parse(name); !i.TV || i.Season != 1 || !slices.Equal(i.Episodes, want) || i.SeasonPack() != (want == nil) || i.MultiSeason() {
			t.Errorf("%s: season %d, episodes %v, pack %v; want %v", name, i.Season, i.Episodes, i.SeasonPack(), want)
		}
	}
}

// A range that says its season again, in the title of a release: its tags are
// read, and are no group, and another season is no range.
func TestARangeWithTheSeasonAgain(t *testing.T) {
	six := []int{1, 2, 3, 4, 5, 6}
	for name, want := range map[string][]int{
		"Serie.Finta.S01E01-S01E06.ITA.1080p.WEB-DL.x264-GRP": six,
		"Serie.Finta.S01E01-S01E06.ITA.1080p":                 six,
		"Serie.Finta.1x01-1x06.ITA.1080p":                     six,
		"Serie.Finta.1x01-06.ITA.1080p":                       six,
		"Serie Finta S01E01 - S01E06 ITA 1080p":               six,
		"Serie Finta S01E01 S01E02 ITA 1080p":                 {1, 2},
		"Serie Finta S01E01+S01E02 ITA 1080p":                 {1, 2},
		"Serie Finta S01E01 S01E06 ITA 1080p":                 {1},
		"Serie Finta S01E05 - S02E06 ITA 1080p":               {5},
	} {
		if i := Parse(name); i.Season != 1 || !slices.Equal(i.Episodes, want) || i.Quality.Resolution != 1080 || !i.HasAudio("it") || i.Title != "Serie Finta" {
			t.Errorf("%s: %+v, want the episodes %v", name, i, want)
		}
	}
}

// The name of a file gets a word before it only when that makes it say its
// episode, and a number that begins the title of the episode is no range.
func TestFileName(t *testing.T) {
	for name, want := range map[string]struct {
		eps []int
		led bool
	}{
		"S01E03 - Titolo":             {[]int{3}, true},
		"1x03 Titolo":                 {[]int{3}, true},
		"Episodio 3":                  {[]int{3}, true},
		"S00E05":                      {[]int{5}, true},
		"S01E03 - 24 ore":             {[]int{3}, true},
		"[1x03] - 24 ore":             {[]int{3}, true},
		"Ep. 3 - 24 ore":              {[]int{3}, true},
		"S01E03 - 04 Titolo":          {[]int{3, 4}, true},
		"S01E03-05 Titolo":            {[]int{3, 4, 5}, true},
		"Ep. 03-04 - Titolo":          {[]int{3, 4}, true},
		"S01E01-E02 - Pilota":         {[]int{1, 2}, true},
		"E01-E02 - Pilota":            {[]int{1, 2}, true},
		"S01E01-S01E02 Pilota":        {[]int{1, 2}, true},
		"1x01-1x02 Pilota":            {[]int{1, 2}, true},
		"S01E03 - 2x01 di nuovo":      {[]int{3}, true},
		"Serie S01E01-S01E02 Pilota":  {[]int{1, 2}, false},
		"Serie 1x01-1x02 Pilota":      {[]int{1, 2}, false},
		"Serie 1x24-2x01 Doppia":      {[]int{24}, false},
		"S01E01-S01E02":               {[]int{1, 2}, true},
		"S01E03 - S01E04 - 7":         {[]int{3, 4}, true},
		"S01E03 - 7":                  {[]int{3}, true},
		"S01E03 - 007 [1080p]":        {[]int{3}, true},
		"S01E03 - 4 matrimoni":        {[]int{3}, true},
		"Ep. 3 - 4 Tre e quattro":     {[]int{3, 4}, true},
		"S01E03 - 05":                 {[]int{3, 4, 5}, true},
		"24 ore 1x03":                 {[]int{3}, false},
		"1992 S01E03":                 {[]int{3}, false},
		"1x01-1x02":                   {[]int{1, 2}, true},
		"1x01-02":                     {[]int{1, 2}, true},
		"Ep01-02":                     {[]int{1, 2}, true},
		"Ep. 01-02":                   {[]int{1, 2}, true},
		"S00E05 - 1x03 di nuovo":      {[]int{5}, true},
		"Ep. 3 - S01E03 Titolo":       {[]int{3}, false},
		"Ep. 3 - S02E04 Titolo":       {[]int{4}, false},
		"S01E03-GRP":                  {[]int{3}, true},
		"Serie.1x01-1x02":             {[]int{1, 2}, false},
		"Serie.1x01-02":               {[]int{1, 2}, false},
		"Serie.S01E01-S01E02":         {[]int{1, 2}, false},
		"Serie.S01E01-S02E02":         {[]int{1}, false},
		"Serie.1x03-GRP":              {[]int{3}, false},
		"Serie.1x03-264":              {[]int{3}, false},
		"Serie.1x03-02":               {[]int{3}, false},
		"Serie.S01E03":                {[]int{3}, false},
		"Serie 1x03":                  {[]int{3}, false},
		"Serie - S01E03 - 24 ore":     {[]int{3}, false},
		"Serie S01E03 - 05 [1080p]":   {[]int{3, 4, 5}, false},
		"03 - Titolo":                 {},
		"103":                         {},
		"Titolo":                      {},
		"DuckTales 051 - Titolo":      {},
		"Serie S01":                   {},
		"Serie S01 - 10 Titoli Finti": {},
	} {
		got, led := FileName(name)
		if eps := Parse(got).Episodes; !slices.Equal(eps, want.eps) || led != want.led || !led && len(eps) == 0 && got != name {
			t.Errorf("FileName(%q) = %q, %v: episodes %v, want %v", name, got, led, eps, want)
		}
	}
}
