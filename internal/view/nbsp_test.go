package view

import (
	"slices"
	"testing"
)

func TestLoadTextBreaksOnlyBetweenPieces(t *testing.T) {
	for s, want := range map[string][]string{
		"2 in download · 1 in coda (al massimo 2)": {"2 in download", "1 in coda (al massimo 2)"},
		"": {""},
	} {
		if got := LoadPieces(s); !slices.Equal(got, want) {
			t.Errorf("got %q, want %q", got, want)
		}
	}
}
