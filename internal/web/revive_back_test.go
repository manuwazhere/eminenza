package web

import (
	"context"
	"fmt"
	"html"
	"net/http"
	"testing"

	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/store"
)

// D54: the refusals of «Usa questa» when the release that replaced it is in
// the library are shown as a conflict, with their words (the names of the
// releases and what to do) and not the generic message. The form is the one
// the page writes for the replaced release, sent as the browser sends it.
func TestChoosingAReplacedReleaseOverTheLibraryRefusedSaysWhat(t *testing.T) {
	for _, c := range []struct {
		err    error
		detail string
		want   string
	}{
		{requests.ErrReviveMixed, "«B» è in libreria solo in parte (alcune puntate della stagione sono di altre release): decidi prima su quella dalla pagina della richiesta, poi riprova",
			"Non si può tornare a questa release: in libreria ci sono file di più release mescolati: «B» è in libreria solo in parte"},
		{requests.ErrRevivePack, "«A» copre meno di «B», che in libreria è il pacchetto di tutta la stagione: per tornare indietro elimina la stagione, rifai la ricerca e scegli un'altra release",
			"elimina la stagione, rifai la ricerca e scegli un'altra release"},
		{requests.ErrReviveWaiting, "«B» aspetta l'import di «U»: riprova quando la sostituzione è chiusa, cioè quando «U» è importata o scartata",
			"Per questa voce c'è già una sostituzione in attesa: «B» aspetta l'import di «U»"},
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
			e.adopter.fetchErr = map[string]error{"buona": fmt.Errorf("%w: %s", c.err, c.detail)}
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
