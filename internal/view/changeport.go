package view

import (
	"fmt"

	"github.com/manuwazhere/eminenza/internal/config"
	"github.com/manuwazhere/eminenza/internal/upnp"
)

// «Cambia porta» of the Settings page: what the page has written now, and what
// is said of the port found. What was saved counts only for the words.

// PortWritten is the port and what goes with it as the page has them now.
type PortWritten struct {
	Port, UPnP, Bind string
	// Saved: the settings saved already let the engine choose its port, so
	// that one kept is good with no save.
	Saved bool
}

// PortAnswer is the outcome of «Cambia porta».
type PortAnswer struct {
	Text string `json:"text"`
	// Port is to be written in the field, for the person to save; 0: the field
	// stays as it is.
	Port int `json:"port,omitempty"`
	// Router is the line under UPnP as it is now.
	Router string `json:"router,omitempty"`
}

// EngineChoosesPort reports whether with the settings db over the environment
// the engine will choose its port with the router.
func EngineChoosesPort(env config.Config, db map[string]string) bool {
	return savedUPnP(env, db) && savedPort(env, db) == 0 && boundWith(env, db) == ""
}

// PortFound is the outcome of a search; zero: the port written is 0, and the
// one found on a router is kept by the engine.
func PortFound(res upnp.SearchResult, w PortWritten, zero bool) PortAnswer {
	switch res.Outcome {
	case upnp.Found:
		switch {
		case zero && w.Saved:
			return PortAnswer{Text: nextPortText(upnp.Status{Next: res.Port})}
		case zero:
			return PortAnswer{Text: fmt.Sprintf("Trovata la porta %d: premi Salva, vale dal prossimo avvio.", res.Port)}
		}
		return PortAnswer{Port: res.Port, Text: fmt.Sprintf("Trovata la porta %d: premi Salva per usarla dal prossimo avvio.", res.Port)}
	case upnp.FreeHere:
		return PortAnswer{Port: res.Port, Text: fmt.Sprintf("Proposta la porta %d, libera su questo computer: premi Salva per usarla dal prossimo avvio. Al router non è stato chiesto niente: se serve, aprila lì a mano.", res.Port)}
	case upnp.NoneAccepted:
		return PortAnswer{Text: "Il router non ha accettato nessuna delle porte provate: non è cambiato niente."}
	case upnp.NoAnswer:
		return PortAnswer{Text: noRouterText}
	case upnp.NotAuthorized:
		return PortAnswer{Text: "Il router " + routerReason(upnp.Result{Code: upnp.CodeNotAuthorized}) + "."}
	case upnp.Interrupted:
		return PortAnswer{Text: "La ricerca si è interrotta prima di trovare una porta: riprova."}
	}
	return PortSearchFailed()
}

// PortSearchBusy is the answer while another search runs.
func PortSearchBusy() PortAnswer {
	return PortAnswer{Text: "C'è già una ricerca in corso: riprova fra qualche secondo."}
}

// PortEngineDown is the answer of an engine that does not run.
func PortEngineDown() PortAnswer {
	return PortAnswer{Text: "Il motore torrent è fermo: scrivi una porta a mano, oppure riprova quando è partito."}
}

// PortNotKept is a port found for the next start that could not be written.
func PortNotKept(port int) PortAnswer {
	return PortAnswer{Text: fmt.Sprintf("Trovata la porta %d, ma non sono riuscito a ricordarla (vedi il log).", port)}
}

// PortSearchFailed is the answer to anything else.
func PortSearchFailed() PortAnswer {
	return PortAnswer{Text: "Non sono riuscito a cercare una porta (vedi il log)."}
}
