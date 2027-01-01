package web

import (
	"context"
	"fmt"
	"html"
	"net/http"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/store"
)

// releaseCell is the cell of the action of the row of a release, as the page
// writes it: from its title to the end of its row.
func releaseCell(t *testing.T, page, title string) string {
	t.Helper()
	i := strings.Index(page, `<span class="reltitle">`+title+`</span>`)
	if i < 0 {
		t.Fatalf("no row for %q in:\n%s", title, page)
	}
	rest := page[i:]
	j := strings.Index(rest, "</tr>")
	row := rest[:j]
	k := strings.LastIndex(row, "<td>")
	return row[k:]
}

// D40: a release whose grab was replaced (by hand or by the monitor) says so
// and still offers «Usa questa»; one whose grab is active only says so.
func TestReleasesPageOffersAReplacedRelease(t *testing.T) {
	e := newEnv(t)
	r := e.addMovie()
	e.savedSearch(r)
	ctx := context.Background()
	replaced, err := e.st.AddGrab(ctx, store.Grab{RequestID: r.ID, ReleaseID: "buona", InfoHash: hash40("b"), Title: "x", Method: "manual"})
	if err != nil {
		t.Fatal(err)
	}
	replaced.State = store.GrabReplaced
	if err := e.st.UpdateGrab(ctx, replaced); err != nil {
		t.Fatal(err)
	}
	active, err := e.st.AddGrab(ctx, store.Grab{RequestID: r.ID, ReleaseID: "grande", InfoHash: hash40("c"), Title: "y", Method: "manual"})
	if err != nil {
		t.Fatal(err)
	}
	_ = active

	listPath := fmt.Sprintf("/richieste/%d/release", r.ID)
	w := e.get(listPath)
	mustStatus(t, w, http.StatusOK)
	page := body(w)

	cell := releaseCell(t, page, "Il.Nome.Della.Rosa.1986.1080p.ITA-GRP")
	forms := formsIn(cell, listPath, page)
	if !strings.Contains(cell, "già inviata: sostituito") || len(forms) != 1 || forms[0].label != "Usa questa" || forms[0].values.Get("release") != "buona" {
		t.Errorf("the cell of the replaced release = %q, forms %+v: want «già inviata: sostituito» and the form", cell, forms)
	}
	cell = releaseCell(t, page, "Il.Nome.Della.Rosa.2160p")
	if !saysInUse(cell, "in download") || len(formsIn(cell, listPath, page)) != 0 {
		t.Errorf("the cell of the active release = %q: want «in uso», «in download» and no form", cell)
	}

	// The form is sent as the browser sends it, and reaches the choice of that release.
	w = e.post(forms[0].action, forms[0].values)
	mustStatus(t, w, http.StatusOK)
	if len(e.adopter.chosen) != 1 || e.adopter.chosen[0].ReleaseID != "buona" || e.adopter.chosen[0].RequestID != r.ID {
		t.Errorf("chosen = %+v", e.adopter.chosen)
	}
}

// The refusals of the choice of a replaced release are shown, as a conflict,
// with their words and not the generic message. The form is the one the page
// writes for the replaced release, sent as the browser sends it.
func TestChoosingAReplacedReleaseRefusedSaysWhy(t *testing.T) {
	for _, c := range []struct {
		err  error
		want string
	}{
		{requests.ErrReviveRetiring, "Il torrent di questa release sta seminando fino al minimo prima di andare via: riprova quando è finito"},
		{requests.ErrReviveReplacerActive, "Annulla prima la scelta di Titolo (in download), che ha sostituito questa release"},
		{requests.ErrReviveSwap, "scambio in corso"},
	} {
		t.Run(c.err.Error(), func(t *testing.T) {
			e := newEnv(t)
			r := e.addMovie()
			e.savedSearch(r)
			g, err := e.st.AddGrab(context.Background(), store.Grab{RequestID: r.ID, ReleaseID: "buona", InfoHash: hash40("b"), Title: "x", Method: "manual"})
			if err != nil {
				t.Fatal(err)
			}
			g.State = store.GrabReplaced
			if err := e.st.UpdateGrab(context.Background(), g); err != nil {
				t.Fatal(err)
			}
			e.adopter.fetchErr = map[string]error{"buona": fmt.Errorf("%w: Titolo (in download)", c.err)}
			listPath := fmt.Sprintf("/richieste/%d/release", r.ID)
			page := body(e.get(listPath))
			cell := releaseCell(t, page, "Il.Nome.Della.Rosa.1986.1080p.ITA-GRP")
			forms := formsIn(cell, listPath, page)
			if len(forms) != 1 {
				t.Fatalf("forms of the replaced release = %+v", forms)
			}
			w := e.post(forms[0].action, forms[0].values)
			mustStatus(t, w, http.StatusConflict)
			mustContain(t, w, html.EscapeString(c.want))
			mustNotContain(t, w, "Errore imprevisto")
			if !requests.IsUserError(c.err) {
				t.Errorf("%v is not a user error", c.err)
			}
		})
	}
}
