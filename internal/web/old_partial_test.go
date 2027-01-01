package web

import (
	"context"
	"fmt"
	"html"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/store"
)

// An old grab linked to a choice that is partly in the library says the real
// reason it cannot be chosen again (requests.ErrReviveMixed), whatever its
// kind: a hand one with a hash cut short, a hand one with a full hash, and
// one that is not by hand whose release is not in the saved search. No form,
// no button, never «Aggiungi torrent».
func TestOldOneBehindPartialSaysWhy(t *testing.T) {
	const reason = "è in libreria solo in parte"
	for _, c := range []struct {
		name, hash string
		method     string
	}{
		{"hand, hash cut short", hash40("7")[:32], requests.MethodAdopted},
		{"hand, full hash", hash40("8"), requests.MethodAdopted},
		{"not by hand, not in the search", hash40("6"), requests.MethodManual},
	} {
		e, _ := newCancelEnv(t)
		ctx := context.Background()
		r := e.addMovie()
		rel := "adopted:" + c.hash
		if c.method != requests.MethodAdopted {
			rel = "gone-release"
		}
		old, err := e.st.AddGrab(ctx, store.Grab{RequestID: r.ID, ReleaseID: rel, InfoHash: c.hash, Title: oldTitle, Method: c.method})
		if err != nil {
			t.Fatal(err)
		}
		if err := e.st.SetGrabState(ctx, old.ID, store.GrabReplaced); err != nil {
			t.Fatal(err)
		}
		cur, err := e.st.AddGrab(ctx, store.Grab{RequestID: r.ID, ReleaseID: "adopted:" + hash40("9"), InfoHash: hash40("9"), Title: handTitle, Method: requests.MethodAdopted})
		if err != nil {
			t.Fatal(err)
		}
		if err := e.st.SetGrabState(ctx, cur.ID, store.GrabPartial); err != nil {
			t.Fatal(err)
		}
		if err := e.st.SaveReplacement(ctx, r.ID, cur.ID, old.ID, []string{"/movies/Rosa (1986)/Rosa (1986).mkv"}); err != nil {
			t.Fatal(err)
		}
		listPath := fmt.Sprintf("/richieste/%d/release", r.ID)
		page := body(e.get(listPath))
		cell := releaseCell(t, page, oldTitle)
		if len(formsIn(cell, listPath, page)) != 0 || len(cancelFormsIn(cell, listPath, page)) != 0 || strings.Contains(cell, "<form") ||
			!strings.Contains(cell, "non più disponibile") || !strings.Contains(cell, html.EscapeString(reason)) ||
			strings.Contains(cell, "Aggiungi torrent") || strings.Contains(cell, "dai suoi hash") || strings.Contains(cell, "sorgente non è salvata") ||
			strings.Contains(cell, "non è più nell'elenco") {
			t.Errorf("%s: the cell of the old one = %q", c.name, cell)
		}
	}
}
