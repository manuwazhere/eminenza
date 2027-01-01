package web

import (
	"testing"

	"github.com/manuwazhere/eminenza/internal/store"
)

// A second «Prova» while the first is running does not start, and the page says
// so: the outcome that comes is of the first, with the values it had (review
// of message 548, 6).
func TestASecondTryIsNotDroppedInSilence(t *testing.T) {
	f := &fakeAdmin{gate: make(chan struct{}), rows: []store.Indexer{{ID: 1, Name: "Tracker", DefID: "tracker", Enabled: true, Solver: store.SolverAuto}}}
	e := ixEnv(t, f, "both")
	const said = "La prova di «Tracker» non è partita: quella di prima è ancora in corso"
	pg := ixSend(t, e, openPage(t, e, "/indexers", nil), ">Prova<", nil)
	ixLacks(t, pg.body, said)
	pg = ixSend(t, e, pg, ">Prova<", nil)
	ixHas(t, pg.body, said)
	close(f.gate)
	pg = ixDone(t, e, pg)
	ixHas(t, pg.body, said, "Prova di «Tracker»")
	// Tried again, it says no more that it did not start.
	pg = ixDone(t, e, ixSend(t, e, pg, ">Prova<", nil))
	ixLacks(t, pg.body, said)
}
