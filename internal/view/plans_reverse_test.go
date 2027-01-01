package view

import (
	"fmt"
	"testing"

	"github.com/manuwazhere/eminenza/internal/requests"
)

// D54: the refusals of «Usa questa» over a release already in the library
// say what is mixed and what to do.
func TestAdoptErrorTextForTheRefusalsOverTheLibrary(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		err    error
		detail string
		want   string
	}{
		{requests.ErrReviveMixed, "«B» è in libreria solo in parte (alcune puntate della stagione sono di altre release): decidi prima su quella dalla pagina della richiesta, poi riprova",
			"Non si può tornare a questa release: in libreria ci sono file di più release mescolati: «B» è in libreria solo in parte (alcune puntate della stagione sono di altre release): decidi prima su quella dalla pagina della richiesta, poi riprova."},
		{requests.ErrRevivePack, "«A» copre meno di «B», che in libreria è il pacchetto di tutta la stagione: per tornare indietro elimina la stagione, rifai la ricerca e scegli un'altra release",
			"Non si può tornare a questa release: quella in libreria copre più puntate: «A» copre meno di «B», che in libreria è il pacchetto di tutta la stagione: per tornare indietro elimina la stagione, rifai la ricerca e scegli un'altra release."},
		{requests.ErrReviveWaiting, "«B» aspetta l'import di «U»: riprova quando la sostituzione è chiusa, cioè quando «U» è importata o scartata",
			"Per questa voce c'è già una sostituzione in attesa: «B» aspetta l'import di «U»: riprova quando la sostituzione è chiusa, cioè quando «U» è importata o scartata."},
	} {
		err := fmt.Errorf("%w: %s", c.err, c.detail)
		if got := AdoptErrorText(err); got != c.want {
			t.Errorf("AdoptErrorText(%v) = %q, want %q", c.err, got, c.want)
		}
	}
}
