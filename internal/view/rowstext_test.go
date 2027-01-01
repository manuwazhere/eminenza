package view

import (
	"testing"

	"github.com/manuwazhere/eminenza/internal/cardigann"
)

func TestRowsText(t *testing.T) {
	type m = map[string]int
	for want, c := range map[string]cardigann.RowCount{
		"":                         {},
		"1 riga senza dimensione":  {Unread: m{"size": 1}},
		"3 righe senza dimensione": {Unread: m{"size": 3}},
		"1 riga persa (titolo)":    {Dropped: m{"title": 1}},
		"2 righe senza data, 3 senza dimensione; 3 righe perse (link)": {Unread: m{"size": 3, "date": 2}, Dropped: m{"download": 1, "magnet": 2}},
	} {
		if got := RowsText(c); got != want {
			t.Errorf("RowsText(%+v) = %q, want %q", c, got, want)
		}
	}
}
