package main

import (
	"bytes"
	"context"
	"path/filepath"
	"testing"

	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/store"
)

// `request search` of a title by hand sends nothing and says what there is to
// choose from, item by item (message 684).
func TestRequestSearchSaysWhatToChoose(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "eminenza.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	req, _, err := st.AddRequest(ctx, store.Request{Kind: "tv", TMDBID: 7, Title: "Serie Finta", ByHand: true}, []store.Item{{Season: 1}})
	if err != nil {
		t.Fatal(err)
	}
	svc := &requests.Service{Store: st}
	say := func() string {
		var out bytes.Buffer
		if err := printToChoose(ctx, &out, st, svc, req.ID); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	if got := say(); got != "\nScelta a mano: nessuna release adatta da scegliere, non è stato inviato niente. L'elenco, con i motivi, è nella pagina del titolo.\n" {
		t.Errorf("nothing found: %q", got)
	}
	for ep, n := range map[int]int{2: 1, 1: 2} {
		if err := st.SetItem(ctx, req.ID, 1, ep, store.StateNotFound, ""); err != nil {
			t.Fatal(err)
		}
		rows := []store.FoundRelease{{ReleaseID: "no", Status: store.FoundRejected, Title: "no"}}
		for i := range n {
			id := string(rune('a' + i))
			rows = append(rows, store.FoundRelease{ReleaseID: id, Status: store.FoundAccepted, Title: id})
		}
		if err := st.ReplaceFound(ctx, req.ID, 1, ep, rows); err != nil {
			t.Fatal(err)
		}
	}
	want := "\nS01E01, scelta a mano: 3 release trovate, 2 adatte: scegli dalla pagina del titolo.\n" +
		"S01E02, scelta a mano: 2 release trovate, 1 adatta: scegli dalla pagina del titolo.\n"
	if got := say(); got != want {
		t.Errorf("said %q, want %q", got, want)
	}
	if err := st.SetByHand(ctx, req.ID, false); err != nil {
		t.Fatal(err)
	}
	if got := say(); got != "" {
		t.Errorf("an automatic title says %q", got)
	}
}
