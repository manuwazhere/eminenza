package release

import (
	"reflect"
	"testing"
)

// "S01 04" is the seasons 1 to 4 only in a name that says it holds several in
// another way too (message 606, 3); without that sign, and with an episode, a
// count or the audio after it, a name is read as before.
func TestSpacedSeasonsOnlyWithASign(t *testing.T) {
	four := []int{1, 2, 3, 4}
	for _, c := range []struct {
		name    string
		seasons []int // nil: one season, or an episode
	}{
		{"Westworld Dove Tutto E Concesso S01 04 2016 2022 ITA ENG FULL SERIES Pir8", four},
		{"Westworld S01 04 (2016 2022) 1080p H265 AC3 5.1 ITA.ENG sub ita.eng MONCrew", four},
		{"Serie Finta S1 4 FULL SERIES ITA 1080p", four},
		{"Serie.Finta.S01.04.Complete.Series.ITA.1080p.WEB-DL-GRP", four},
		{"Serie Finta S01 04 Serie Completa ITA", four},
		{"Serie Finta (Serie TV completa) S01 04 ITA", four},
		{"Serie Finta tutte le stagioni S01 04 ITA", four},
		{"Serie Finta S01 04 stagioni complete ITA", four},
		{"Serie Finta 2016-2022 S01 04 ITA", four},
		{"Serie Finta S01 04 ITA 1080p x265 2016-2022", four}, // the last year is the group, for Parse
		{"Serie Finta FULL SERIES S01 04", four},
		{"Serie Finta S02 05 2017 2020 ITA", []int{2, 3, 4, 5}},
		// Without a sign, or with one that can be of a season.
		{"Serie Finta S01 04 ITA 1080p", nil},
		{"Serie Finta S01 04 COMPLETA ITA 1080p", nil},
		{"Serie Finta S01 04 COMPLETE ITA 1080p", nil},
		{"Serie Finta S01 04 miniserie completa ITA", nil},
		{"Serie Finta S01 04 serie incompleta ITA", nil},
		{"Serie Finta 2016 S01 04 ITA", nil},
		{"Serie Finta 2022 2016 S01 04 ITA", nil},
		{"Serie Finta 2016 2016 S01 04 ITA", nil},
		{"1923 2022 S01 04 ITA", nil}, // the first is the title
		// An episode, a count, a part, the audio.
		{"Serie Finta S01 04 E05 FULL SERIES ITA", nil},
		{"Serie Finta S01 04 Episodi FULL SERIES ITA", nil},
		{"Serie Finta S01 04 di 10 FULL SERIES ITA", nil},
		{"Serie Finta S01 04/10 FULL SERIES ITA", nil},
		{"Serie Finta S01 5 1 FULL SERIES ITA", nil},
		{"Serie Finta S01 5.1 FULL SERIES ITA", nil},
		{"Serie Finta S01 04 05 FULL SERIES ITA", nil},
		{"Serie Finta S01 10bit FULL SERIES ITA", nil},
		{"Serie Finta S01 720p FULL SERIES ITA", nil},
		{"Serie Finta S01E04 FULL SERIES ITA", nil},
		{"Serie Finta S04 01 FULL SERIES ITA", nil},
	} {
		got := Parse(c.name)
		if !got.TV || !reflect.DeepEqual(got.Seasons, c.seasons) || got.MultiSeason() != (c.seasons != nil) {
			t.Errorf("%q: seasons %v, episodes %v; want %v", c.name, got.Seasons, got.Episodes, c.seasons)
		}
		if got.Name != c.name {
			t.Errorf("%q: name %q", c.name, got.Name)
		}
		if _, _, ok := SpacedSeasons(c.name); ok != (c.seasons != nil) {
			t.Errorf("%q: SpacedSeasons %v", c.name, ok)
		}
	}
}
