package web

import (
	"os"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/view"
)

// A column head of the Download table is aligned like its values: numbers
// right, text left, from ONE list of the stylesheet that selects the cells
// and the heads (the real one and the detached one) together. The list is
// the columns whose cells are numbers (class num) and the bar's percentage.
func TestDownloadHeadsAreAlignedLikeTheirValues(t *testing.T) {
	e := dlEnv(t, &fakeDownloads{})
	css := regexp.MustCompile(`(?s)/\*.*?\*/`).ReplaceAllString(body(e.get("/static/app.css")), "")
	rule := regexp.MustCompile(`\.dltable :is\(th, td\):is\(([^)]*)\) \{ text-align: right; \}`).FindStringSubmatch(css)
	if rule == nil {
		t.Fatal("no single rule right-aligns the cells and the heads of the columns together")
	}
	var listed []string
	for _, c := range strings.Split(rule[1], ",") {
		listed = append(listed, strings.TrimPrefix(strings.TrimSpace(c), ".c-"))
	}
	want := []string{"avanzamento"}
	parts, err := os.ReadFile("templates/dlparts.html")
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range view.DownloadSorts {
		if strings.Contains(string(parts), `<td class="c-`+s.Key+` num"`) {
			want = append(want, s.Key)
		}
	}
	sort.Strings(listed)
	sort.Strings(want)
	if strings.Join(listed, ",") != strings.Join(want, ",") {
		t.Errorf("right-aligned columns %v, the number cells and the bar are %v", listed, want)
	}
	// The arrow of the sort follows the alignment, with the same list.
	arrow := regexp.MustCompile(`\.dltable thead th:is\(([^)]*)\) a \{ justify-content: flex-end; \}`).FindStringSubmatch(css)
	if arrow == nil || arrow[1] != rule[1] {
		t.Errorf("the link of the head does not follow the same list of columns: %v", arrow)
	}
	// With all its columns the list has them in the middle, titles and values,
	// less the name and the day; of the bar only the title (message 644).
	middle := regexp.MustCompile(`@container dltable \(width >= 69\.35rem\) \{\s*\.dltable :is\(th, td\):is\(([^)]*)\), \.dltable thead th\.c-avanzamento \{ text-align: center; \}`).FindStringSubmatch(css)
	if middle == nil {
		t.Fatal("the wide list has nothing in the middle")
	}
	var all []string
	for _, s := range view.DownloadSorts {
		if s.Key != "nome" && s.Key != "aggiunto" && s.Key != "avanzamento" {
			all = append(all, ".c-"+s.Key)
		}
	}
	if middle[1] != strings.Join(all, ", ") {
		t.Errorf("in the middle %q, want %v", middle[1], all)
	}
}

// A value is cut in two for the wide list, and is whole for who hears it.
func TestTheValuesOfTheListInTwoPieces(t *testing.T) {
	for _, c := range [][4]string{{"size", "18,42 GiB", "18,42", " GiB"}, {"size", "—", "—", ""}, {"down", "", "", ""}, {"up", "340 KiB/s", "340", " KiB/s"},
		{"eta", "2 h 14 min", "2 h 14", " min"}, {"eta", "∞", "∞", ""}, {"peers", "128 / 41", "128", " / 41"}, {"ratio", "12,05", "12", ",05"}, {"ratio", "0", "0", ""}} {
		if got := view.CutValue(c[0], c[1]); got != (view.Cut{Key: c[0], A: c[2], B: c[3]}) {
			t.Errorf("%s %q: %+v", c[0], c[1], got)
		}
	}
	f := &fakeDownloads{items: []view.DownloadItem{{T: download.Torrent{Hash: strings.Repeat("a", 40), Name: "x", Size: 3 << 30, State: download.StateActive, DLSpeed: 5 << 20}}}}
	want := `<td class="c-giu num" data-label="↓"><span class="sr" data-k="down">5,0 MiB/s</span><span class="dlv" data-v="down" aria-hidden="true"><span>5,0</span><span> MiB/s</span></span></td>`
	if !strings.Contains(body(dlEnv(t, f).get("/download")), want) {
		t.Error("the cell of the speed is not " + want)
	}
}
