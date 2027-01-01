package view

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/svcerr"
)

// Why «Usa questa» could not have the file, in Italian, naming Prowlarr only
// when it is the problem.
func TestFetchMessage(t *testing.T) {
	t.Parallel()
	fe := func(ix string, err error) error {
		return fmt.Errorf("plan: %w", &requests.FetchError{Indexer: ix, Err: fmt.Errorf("download torrent: %w", err)})
	}
	for _, c := range []struct {
		err  error
		want string
	}{
		{fe("MagnetoDue", &indexer.TimeoutError{Limit: time.Minute}), "MagnetoDue non ha dato il file del torrent entro 60 s."},
		{fe("MagnetoDue", &indexer.StatusError{Code: 500}), "MagnetoDue non ha dato il file del torrent (errore 500)."},
		{fe("MagnetoDue", context.DeadlineExceeded), "MagnetoDue non ha dato il file del torrent in tempo."},
		{fe("Lento", fmt.Errorf("%w: %w", requests.ErrSiteBusy, context.DeadlineExceeded)), "Lento sta ancora rispondendo a un'altra richiesta di Eminenza: riprova fra poco."},
		{fe("MagnetoDue", svcerr.New("Prowlarr", svcerr.Unreachable, errors.New("connection refused"))), "Prowlarr non risponde: riprova più tardi."},
		{fe("MagnetoDue", errors.New("download torrent: response is not a .torrent file")), "MagnetoDue non ha dato un file del torrent valido."},
		{fe("Tracker", indexer.ErrOtherSource), "Il link salvato di questa release è di Prowlarr, che adesso non è in uso: rifai la ricerca."},
		{fe("Tracker", indexer.ErrSealedLink), "Il link salvato di questa release non si legge più: rifai la ricerca."},
		{fe("", &indexer.StatusError{Code: 502}), "L'indexer non ha dato il file del torrent (errore 502)."},
	} {
		if got, ok := FetchMessage(c.err); !ok || got != c.want {
			t.Errorf("%v: %q, %v; want %q", c.err, got, ok, c.want)
		}
	}
	if _, ok := FetchMessage(errors.New("altro")); ok {
		t.Error("an error that is no FetchError is told as one")
	}
}
