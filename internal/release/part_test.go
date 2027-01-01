package release

import (
	"slices"
	"testing"
)

// The mark of a part right after the season says that the release is not the
// whole season, and not which episodes it has (message 548, 4). A range after
// it says them; before the season it is the title of the show.
func TestAPartOfASeason(t *testing.T) {
	six := []int{1, 2, 3, 4, 5, 6}
	for name, want := range map[string]struct {
		season int
		part   string
		eps    []int
	}{
		"Cobra.Kai.S06.Part.1.ITA.ENG.1080p.NF.WEB-DL.x264-GRP": {6, "parte 1", nil},
		"Cobra Kai S06P01 ITA ENG 1080p":                        {6, "parte 1", nil},
		"Cobra Kai S06 P02 ITA 1080p":                           {6, "parte 2", nil},
		"Stranger.Things.S04.Vol.1.ITA.1080p":                   {4, "parte 1", nil},
		"Serie.S02.Act.1.ITA.1080p":                             {2, "parte 1", nil},
		"Serie Finta S03 Parte 1 ITA 1080p":                     {3, "parte 1", nil},
		"Serie Finta S03 - Parte II ITA 1080p":                  {3, "parte 2", nil},
		"Serie Finta S03 [Parte 02] ITA 1080p":                  {3, "parte 2", nil},
		"Serie Finta S03 Pt.2 ITA 1080p":                        {3, "parte 2", nil},
		"Serie Finta S03 Part2 ITA 1080p":                       {3, "parte 2", nil},
		"Serie Finta S03 Volume 1 ITA 1080p":                    {3, "parte 1", nil},
		"Serie Finta S03 Atto 3 ITA 1080p":                      {3, "parte 3", nil},
		"Serie Finta Stagione 5 Parte 1 ITA 1080p":              {5, "parte 1", nil},
		"Serie Finta Season 5 Volume II ITA 1080p":              {5, "parte 2", nil},
		"Serie Finta S01 [IN CORSO] ITA 1080p":                  {1, "in corso", nil},
		"Serie Finta Stagione 1 (in corso) ITA 1080p":           {1, "in corso", nil},
		"Serie Finta S01 Incompleta ITA 1080p":                  {1, "incompleta", nil},
		"Serie Finta S01 (06/10) ITA 1080p":                     {1, "6 di 10", nil},
		"Serie Finta S01 [02/10] ITA 1080p":                     {1, "2 di 10", nil}, // not the seasons 1 and 2
		"Serie Finta Stagione 1 [2/10] ITA 1080p":               {1, "2 di 10", nil},
		"Serie Finta S01 6 di 10 ITA 1080p":                     {1, "6 di 10", nil},
		"Serie Finta S01 6of10 ITA 1080p":                       {1, "6 di 10", nil},
		"Serie Finta S01 - 2 di 10 ITA 1080p":                   {1, "2 di 10", nil},
		"Serie Finta S06 Part 1 E01-06 ITA 1080p":               {6, "", six},
		"Serie Finta S06P01 E01-E06 ITA 1080p":                  {6, "", six},
		"Serie Finta Stagione 6 Parte 1 Ep. 1-6 ITA 1080p":      {6, "", six},
		"Serie Finta S01E01-06 di 10 ITA 1080p":                 {1, "", six},
		// The whole season.
		"Serie Finta S01 ITA 1080p":                   {1, "", nil},
		"Serie Finta S01 COMPLETA ITA 1080p":          {1, "", nil},
		"Serie Finta S01 (10/10) ITA 1080p":           {1, "", nil},
		"Serie Finta S01 [02/02] ITA 1080p":           {1, "", nil},
		"Serie Finta S01 10 di 10 ITA 1080p":          {1, "", nil},
		"Serie Finta S01 (06/10/2024) ITA 1080p":      {1, "", nil},
		"Serie Finta S01 Partenza ITA 1080p":          {1, "", nil},
		"Serie Finta S01 PT 1080p ITA":                {1, "", nil},
		"Serie Finta S01 ITA 1080p Parte 1":           {1, "", nil}, // not right after the season
		"Il Padrino Parte 2 S01 ITA 1080p":            {1, "", nil},
		"Serie Vol. 2 Stagione 1 ITA 1080p":           {1, "", nil},
		"And.Just.Like.That.S02E11.Supper.Part.Two":   {2, "", []int{11}},
		"Serie Finta S01E03 Parte 1 ITA 1080p WEB-DL": {1, "", []int{3}},
	} {
		if i := Parse(name); !i.TV || i.Season != want.season || i.Part != want.part || !slices.Equal(i.Episodes, want.eps) || i.SeasonPack() != (want.eps == nil) || i.MultiSeason() {
			t.Errorf("%s: season %d %v, part %q, episodes %v; want %+v", name, i.Season, i.Seasons, i.Part, i.Episodes, want)
		}
	}
	// Several seasons are read as before.
	for name, want := range map[string]int{"Serie Finta S01 02 ITA": 2, "Serie Finta S01-S03 ITA": 3, "Serie Finta Stagioni 1-4 ITA": 4, "Serie Finta S01 S02 Parte 1 ITA": 2,
		"Serie Finta Stagioni 1-2 di 5 ITA": 2, "Serie Finta S01-02 di 5 ITA": 2} {
		if i := Parse(name); len(i.Seasons) != want || i.Part != "" {
			t.Errorf("%s: seasons %v, part %q; want %d", name, i.Seasons, i.Part, want)
		}
	}
	if i := Parse("Cobra.Kai.S06P01.ITA.1080p"); i.Title != "Cobra Kai" || !i.HasAudio("it") || i.Quality.Resolution != 1080 {
		t.Errorf("S06P01: %+v", i)
	}
}
