package requests

import "testing"

// The name of a release against the episode of a season the search is for
// (D50): it must say that season and exactly those episodes, or nothing.
func TestEpisodeNameSays(t *testing.T) {
	t.Parallel()
	tg := AdoptTarget{Season: 1, Episodes: []int{2}}
	for _, c := range []struct {
		name string
		said string // empty: it goes
	}{
		{"Show S01E02 ITA 1080p", ""},
		{"Show.S01E02.ITA-GRP", ""},
		{"Show Episodio 2 ITA", ""},
		{"Show E02 ITA", ""},
		{"Show 1080p ITA", ""},
		{"Show E03 ITA", "S01E03"},
		{"Show S01E03 ITA", "S01E03"},
		{"Show S01E02E03 ITA", "S01E02E03"},
		{"Show S02E02 ITA", "S02E02"},
		{"Show S01 ITA", "S01"},
		{"Show S01-S03 ITA", "S01-S03"},
		{"Show S00E02 ITA", "S00E02"},
	} {
		said, ok := browsedNameSays(c.name, tg)
		if ok != (c.said == "") || said != c.said {
			t.Errorf("%q: said %q ok %v, want %q", c.name, said, ok, c.said)
		}
	}
	// For a special the rules are the old ones.
	sp := AdoptTarget{Episodes: []int{2}, Kind: TargetSpecial}
	if _, ok := browsedNameSays("Show S01E02 ITA", sp); ok {
		t.Error("a special accepts the name of an episode of season 1")
	}
}
