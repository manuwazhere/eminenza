package cardigann

import (
	"context"
	"slices"
	"testing"
	"time"
)

// The text of an element is only trimmed, as in Prowlarr: a regexp of the
// definition may count on two spaces inside it. The no-break spaces of a
// page are spaces for the sizes, the relative dates and the counts (the \s
// of .NET); the title stays on one line.
func TestSearchKeepsTheSpacesOfTheText(t *testing.T) {
	srv, _ := fakeSite(t, map[string]string{"/cerca/x/": "spazi.html"})
	e, err := New(loadDef(t, "spazi.yml"), Options{BaseURL: srv.URL, Now: func() time.Time { return testNow }})
	if err != nil {
		t.Fatal(err)
	}
	rs, err := e.Search(context.Background(), Query{Keywords: "x"})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := titles(rs), []string{"Il Film 2024 1080p iTA", "Altro film 2023 720p ITA"}; !slices.Equal(got, want) {
		t.Fatalf("titles = %q, want %q", got, want)
	}
	a, b := rs[0], rs[1]
	if a.Size != 3006477107 || b.Size != 700<<20 {
		t.Errorf("sizes = %d, %d; want 2.8 GiB and 700 MiB", a.Size, b.Size)
	}
	if want := testNow.Add(-18*time.Hour - 14*time.Minute); !a.Published.Equal(want) {
		t.Errorf("date = %v, want %v", a.Published, want)
	}
	if want := testNow.AddDate(0, -1, -14); !b.Published.Equal(want) {
		t.Errorf("date = %v, want %v", b.Published, want)
	}
	if a.Grabs == nil || *a.Grabs != 7 || a.Leechers == nil || *a.Leechers != 1204 {
		t.Errorf("grabs %v leechers %v, want 7 and 1204", a.Grabs, a.Leechers)
	}
}

func TestParsersTakeNoBreakSpaces(t *testing.T) {
	if n, err := parseSize("2.8 GB"); err != nil || n != 3006477107 {
		t.Errorf("parseSize = %d, %v", n, err)
	}
	if got, err := timeAgo("2 hours ago", testNow); err != nil || !got.Equal(testNow.Add(-2*time.Hour)) {
		t.Errorf("timeAgo = %v, %v", got, err)
	}
	if got, err := fuzzyTime("Yesterday 10:30", testNow); err != nil || !got.Equal(time.Date(2026, 12, 17, 10, 30, 0, 0, time.UTC)) {
		t.Errorf("fuzzyTime = %v, %v", got, err)
	}
}
