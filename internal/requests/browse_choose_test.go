package requests

import (
	"errors"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/indexer"
)

func browsedRow(title string, passes bool) BrowseRow {
	return BrowseRow{Release: indexer.Release{Indexer: "alpha", Title: title, Size: 1 << 30, InfoHash: strings.Repeat("a", 40)}, Score: 100, MinScore: 50, Passes: passes, Quality: "WEBDL-1080p"}
}

// The free search chooses a special by name: the name may say nothing, or the
// special itself; anything else it says is refused, whatever «accetta» says.
func TestChosenFromBrowseNames(t *testing.T) {
	t.Parallel()
	tg := AdoptTarget{Episodes: []int{3}, Kind: TargetSpecial}
	for _, tc := range []struct {
		name string
		said string // what the refusal says; empty: accepted
	}{
		{"Chernobyl Speciale 3 ITA 1080p", ""},
		{"Chernobyl.S00E03.ITA.1080p-GRP", ""},
		{"Chernobyl E03 ITA", ""}, // an episode with no season says no season
		{"Chernobyl - Il dietro le quinte ITA", ""},
		{"Chernobyl.S00E04.ITA", "S00E04"},
		{"Chernobyl.S00E03E04.ITA", "S00E03E04"},
		{"Chernobyl.S02E03.ITA", "S02E03"},
		{"Chernobyl S02 COMPLETE ITA", "S02"},
		{"Chernobyl S01-S03 ITA", "S01-S03"},
		{"Chernobyl S00 ITA", "S00 (la stagione 0 intera)"},
	} {
		for _, accept := range []bool{false, true} {
			c, err := ChosenFromBrowse(browsedRow(tc.name, true), tg, accept)
			if tc.said == "" {
				if err != nil || c == nil {
					t.Errorf("%s: refused: %v", tc.name, err)
				}
				continue
			}
			if !errors.Is(err, ErrBrowseWrongEpisode) || c != nil || !strings.Contains(err.Error(), "dice "+tc.said+", non S00E03") {
				t.Errorf("%s accept=%v: %v, %v", tc.name, accept, c, err)
			}
			if !IsUserError(err) {
				t.Errorf("%s: the refusal is not shown as it is", tc.name)
			}
		}
	}
}

// Below the minimum: refused with the reason, taken with accept, and the
// release says so (the plan warns that the search had refused it).
func TestChosenFromBrowseBelowTheMinimum(t *testing.T) {
	t.Parallel()
	tg := AdoptTarget{Episodes: []int{3}, Kind: TargetSpecial}
	row := browsedRow("Chernobyl Speciale 3 ENG", false)
	if c, err := ChosenFromBrowse(row, tg, false); !errors.Is(err, ErrChooseRefused) || c != nil || !strings.Contains(err.Error(), "sotto il minimo 50") {
		t.Errorf("without accept: %v, %v", c, err)
	}
	c, err := ChosenFromBrowse(row, tg, true)
	if err != nil || c == nil || c.Refused == "" || c.Method != "" || c.Indexer != "alpha" || c.Score != 100 || c.Quality != "WEBDL-1080p" || c.Size != 1<<30 || c.ReleaseID != row.Release.ID() {
		t.Errorf("with accept: %+v, %v", c, err)
	}
	ok, err := ChosenFromBrowse(browsedRow("Chernobyl Speciale 3 ITA", true), tg, false)
	if err != nil || ok.Refused != "" {
		t.Errorf("over the minimum: %+v, %v", ok, err)
	}
}

// The name of the torrent of the plan is checked as the title was: a plan
// with no name is not refused (a magnet without dn), the others as the names.
func TestCheckBrowsedPlan(t *testing.T) {
	t.Parallel()
	tg := AdoptTarget{Episodes: []int{3}, Kind: TargetSpecial}
	for name, wantErr := range map[string]bool{
		"":                           false,
		"Chernobyl Speciale 3 ITA":   false,
		"Chernobyl.S00E03.ITA-GRP":   false,
		"Chernobyl.S02E04.ITA-GRP":   true,
		"Chernobyl.S00E04.ITA-GRP":   true,
		"Chernobyl S01-S03 COMPLETE": true,
	} {
		err := CheckBrowsedPlan(AdoptPlan{Name: name}, tg)
		if (err != nil) != wantErr || err != nil && !errors.Is(err, ErrBrowseWrongEpisode) {
			t.Errorf("%q: %v", name, err)
		}
	}
}
