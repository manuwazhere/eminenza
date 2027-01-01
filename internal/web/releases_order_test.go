package web

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/store"
)

// In every row of the list of the releases the button comes first and the
// note «già inviata: …» under it (message 389, 3): before, a release whose
// grab was replaced had «Usa questa» under its note, the others above
// (seen in use).
func TestReleasesPageButtonAboveTheNote(t *testing.T) {
	e := newEnv(t)
	r := e.addMovie()
	e.savedSearch(r)
	ctx := context.Background()
	g, err := e.st.AddGrab(ctx, store.Grab{RequestID: r.ID, ReleaseID: "buona", InfoHash: hash40("b"), Title: oldTitle, Method: requests.MethodManual})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.st.SetGrabState(ctx, g.ID, store.GrabReplaced); err != nil {
		t.Fatal(err)
	}
	listPath := fmt.Sprintf("/richieste/%d/release", r.ID)
	w := e.get(listPath)
	mustStatus(t, w, http.StatusOK)
	page := body(w)
	cell := releaseCell(t, page, oldTitle)
	forms := formsIn(cell, listPath, page)
	button, note := strings.Index(cell, `<form class="scegli"`), strings.Index(cell, "già inviata: sostituito")
	if len(forms) != 1 || forms[0].label != "Usa questa" || note < 0 || button > note {
		t.Errorf("cell = %q: want «Usa questa» above «già inviata: sostituito»", cell)
	}
	// A row never sent: the button alone, as before.
	if f := formsIn(releaseCell(t, page, "Il.Nome.Della.Rosa.2160p"), listPath, page); len(f) != 1 {
		t.Errorf("the other row = %+v", f)
	}
}
