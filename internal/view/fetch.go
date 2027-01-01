package view

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/svcerr"
)

// FetchMessage says in Italian why «Usa questa» could not have the file of a
// release (requests.FetchError), naming Prowlarr only when it is the problem
// (off, or not answering): ok is false for any other error. Before, a
// timeout and a status 500 were «Errore imprevisto (vedi il log)»
// too.
func FetchMessage(err error) (msg string, ok bool) {
	var fe *requests.FetchError
	if !errors.As(err, &fe) {
		return "", false
	}
	ix := fe.Indexer
	if ix == "" {
		ix = "L'indexer"
	}
	var te *indexer.TimeoutError
	var se *indexer.StatusError
	switch {
	case errors.Is(err, requests.ErrSiteBusy):
		return fmt.Sprintf("%s sta ancora rispondendo a un'altra richiesta di Eminenza: riprova fra poco.", ix), true
	case errors.Is(err, indexer.ErrOtherSource):
		return "Il link salvato di questa release è di Prowlarr, che adesso non è in uso: rifai la ricerca.", true
	case errors.Is(err, indexer.ErrSealedLink):
		return "Il link salvato di questa release non si legge più: rifai la ricerca.", true
	case errors.As(err, &te):
		return fmt.Sprintf("%s non ha dato il file del torrent entro %s.", ix, Seconds(te.Limit)), true
	case errors.As(err, &se):
		return fmt.Sprintf("%s non ha dato il file del torrent (errore %d).", ix, se.Code), true
	case errors.Is(err, context.DeadlineExceeded):
		return fmt.Sprintf("%s non ha dato il file del torrent in tempo.", ix), true
	}
	if m, isSvc := svcerr.Message(err); isSvc {
		return m, true // Prowlarr off or refusing the key
	}
	return fmt.Sprintf("%s non ha dato un file del torrent valido.", ix), true
}

// Seconds writes a duration in whole seconds: "60 s".
func Seconds(d time.Duration) string {
	return fmt.Sprintf("%d s", int(d.Round(time.Second)/time.Second))
}
