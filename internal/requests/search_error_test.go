package requests

import (
	"errors"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/svcerr"
)

// With INDEXERS=embedded a search that fails is never the fault of Prowlarr.
func TestTheIntegratedIndexersAreNotProwlarr(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name     string
		embedded bool
		err      error
		want     string
	}{
		{"every one failed", true, nil, "Nessun indexer risponde: riprova più tardi."},
		{"an error", true, errors.New("down"), "Nessun indexer risponde: riprova più tardi."},
		{"none active", true, indexer.ErrNoneActive, "Nessun indexer attivo: aggiungine uno in Indexers."},
		{"with Prowlarr", false, errors.New("down"), "Prowlarr non risponde: riprova più tardi."},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			e.svc.Embedded, e.ix.err = c.embedded, c.err
			e.ix.statuses = []indexer.Status{{Indexer: "a", Planned: 1, Timeout: time.Minute}}
			_, err := e.svc.Process(ctx, e.movieRequest(t).ID, false)
			if msg, ok := svcerr.Message(err); !ok || msg != c.want {
				t.Errorf("message = %q, %v (err %v), want %q", msg, ok, err, c.want)
			}
		})
	}
}
