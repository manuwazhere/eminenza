package cardigann

import (
	"context"
	"testing"
	"time"
)

// An ISO date of a JSON answer (Internet Archive's publicdate) is read by a
// date field with no filters: jsonDate gives it as Json.NET does
// (MM/dd/yyyy HH:mm:ss), and the date is read from that as Prowlarr's
// DateTimeUtil.FromUnknown does (invariant culture, the month first).
// Before, every row of Internet Archive was dropped on its date.
func TestSearchJSONReadsAnISODate(t *testing.T) {
	e, _, _ := newJSON(t, map[string]string{"/q.php": "risultati-iso.json"}, nil)
	rs, err := e.Search(context.Background(), Query{Keywords: "Il Film 2024"})
	if err != nil {
		t.Fatal(err)
	}
	if len(rs) != 2 {
		t.Fatalf("got %d releases, want 2: %v", len(rs), titles(rs))
	}
	if want := time.Date(2021, 10, 25, 16, 44, 43, 0, time.UTC); !rs[0].Published.Equal(want) {
		t.Errorf("published = %v, want %v", rs[0].Published, want)
	}
}

func TestFuzzyTimeReadsTheDateOfJsonNET(t *testing.T) {
	got, err := fuzzyTime("10/25/2021 16:44:43", time.Date(2026, 12, 21, 0, 0, 0, 0, time.UTC))
	if err != nil || !got.Equal(time.Date(2021, 10, 25, 16, 44, 43, 0, time.UTC)) {
		t.Errorf("fuzzyTime = %v, %v", got, err)
	}
}
