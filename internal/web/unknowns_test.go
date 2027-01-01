package web

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/cardigann"
	"github.com/manuwazhere/eminenza/internal/store"
)

// What an indexer did not let read is said as not known: «dimensione
// sconosciuta» and a dash for the seeders, never a zero; the release can
// still be chosen by hand (message 518, 2).
func TestReleaseWithUnknownSizeAndSeeders(t *testing.T) {
	e := newEnv(t)
	r := e.addMovie()
	if err := e.st.ReplaceFound(context.Background(), r.ID, 0, 0, []store.FoundRelease{
		{ReleaseID: "uno", Status: store.FoundFiltered, Reason: "dimensione sconosciuta (0 MiB)", ReasonCode: "size_unknown", Title: "Rosa 1986 ITA 1080p", Indexers: "Finto", NoSeeders: true, FoundAt: e.now},
		{ReleaseID: "due", Status: store.FoundAccepted, Title: "Rosa 1986 ITA 720p", Indexers: "Finto", Size: 4_000_000_000, FoundAt: e.now},
	}); err != nil {
		t.Fatal(err)
	}
	rows := relRows(body(e.get(fmt.Sprintf("/richieste/%d/release", r.ID))))
	if len(rows) != 2 {
		t.Fatalf("%d rows", len(rows))
	}
	for _, row := range rows {
		unknown := strings.Contains(row, "1080p")
		if got := strings.Contains(row, "<td>dimensione sconosciuta</td>"); got != unknown {
			t.Errorf("size unknown said: %v, want %v\n%s", got, unknown, row)
		}
		if strings.Contains(row, "<td>—</td>") != unknown || strings.Contains(row, "<td>0 MiB") {
			t.Errorf("seeders or size:\n%s", row)
		}
		if !strings.Contains(row, `name="release"`) {
			t.Errorf("cannot be chosen by hand:\n%s", row)
		}
	}
}

// The page says the rows not whole of the last search, and nothing when
// there are none.
func TestIndexersPageSaysTheRowsNotWhole(t *testing.T) {
	f := &fakeAdmin{rows: []store.Indexer{{ID: 1, DefID: "finto", Name: "Finto", Enabled: true}, {ID: 2, DefID: "altro", Name: "Altro"}}}
	e := ixEnv(t, f, "both")
	f.rowCounts = map[int64]cardigann.RowCount{1: {Unread: map[string]int{"size": 3}}}
	if page := body(e.get("/indexers")); strings.Count(page, "3 righe senza dimensione") != 1 {
		t.Error("the page does not say the rows without a size, once")
	}
	f.rowCounts = nil
	if page := body(e.get("/indexers")); strings.Contains(page, "righe senza") {
		t.Error("the page says rows not whole, and there are none")
	}
}
