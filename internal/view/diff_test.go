package view

import (
	"fmt"
	"strings"
	"testing"
)

// The diff of two definitions: the changed lines with their numbers, three
// equal lines around each change, the others left out with how many.
func TestTextDiff(t *testing.T) {
	var a, b []string
	for i := 1; i <= 20; i++ {
		a = append(a, fmt.Sprintf("riga %d", i))
	}
	b = append(b, a...)
	b[9] = "riga dieci"                                         // changed
	b = append(b[:15], append([]string{"nuova"}, b[15:]...)...) // added after 15
	got := TextDiff(strings.Join(a, "\n")+"\n", strings.Join(b, "\n")+"\n")
	var lines []string
	for _, l := range got {
		lines = append(lines, fmt.Sprintf("%s %d %d %s", l.Op, l.Old, l.New, l.Text))
	}
	want := []string{
		"… 0 0 6 righe uguali",
		"  7 7 riga 7", "  8 8 riga 8", "  9 9 riga 9",
		"- 10 0 riga 10", "+ 0 10 riga dieci",
		"  11 11 riga 11", "  12 12 riga 12", "  13 13 riga 13", "  14 14 riga 14", "  15 15 riga 15",
		"+ 0 16 nuova",
		"  16 17 riga 16", "  17 18 riga 17", "  18 19 riga 18",
		"… 0 0 2 righe uguali",
	}
	if strings.Join(lines, "\n") != strings.Join(want, "\n") {
		t.Errorf("diff:\n%s\nwant:\n%s", strings.Join(lines, "\n"), strings.Join(want, "\n"))
	}
	if d := TextDiff("uno\n", "uno\n"); len(d) != 1 || d[0].Op != "…" {
		t.Errorf("equal texts: %+v", d)
	}
	if d := TextDiff("", "a\nb"); len(d) != 2 || d[0].Op != "+" || d[1].New != 2 {
		t.Errorf("from nothing: %+v", d)
	}
}
