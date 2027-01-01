package web

import (
	"context"
	"fmt"
	"net/http"
	"testing"

	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/store"
)

// A choice whose import failed can be chosen again from its own row, next to
// «Annulla scelta» (message 589, 2): the note of a replacement not valid any more
// sends the person there.
func TestAFailedChoiceOffersToBeChosenAgain(t *testing.T) {
	e, client := newCancelEnv(t)
	rp := e.replacing(client)
	g := rp.new
	g.State, g.Note = store.GrabImportFailed, requests.ErrReplacementChanged.Error()
	if err := e.st.UpdateGrab(context.Background(), g); err != nil {
		t.Fatal(err)
	}
	listPath := fmt.Sprintf("/richieste/%d/release", rp.r.ID)
	w := e.get(listPath)
	mustStatus(t, w, http.StatusOK)
	page := body(w)
	cell := releaseCell(t, page, newTitle)
	f := formsIn(cell, listPath, page)
	if len(f) != 1 || f[0].label != "Usa questa" || f[0].values.Get("release") != rp.new.ReleaseID {
		t.Fatalf("the cell of the failed choice = %q, forms %+v", cell, f)
	}
	if n := len(cancelFormsIn(cell, listPath, page)); n != 1 {
		t.Errorf("%d forms to cancel, want one", n)
	}
	mustStatus(t, e.post(f[0].action, f[0].values), http.StatusOK)
}
