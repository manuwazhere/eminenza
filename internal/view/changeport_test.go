package view

import (
	"strings"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/config"
	"github.com/manuwazhere/eminenza/internal/upnp"
)

func TestPortFound(t *testing.T) {
	const port = 40055
	for _, c := range []struct {
		out         upnp.SearchOutcome
		zero, saved bool
		want        string
		write       bool
	}{
		{upnp.Found, true, true, "Trovata la porta 40055: vale dal prossimo avvio.", false},
		{upnp.Found, true, false, "Trovata la porta 40055: premi Salva, vale dal prossimo avvio.", false},
		{upnp.Found, false, true, "Trovata la porta 40055: premi Salva per usarla dal prossimo avvio.", true},
		{upnp.Found, false, false, "Trovata la porta 40055: premi Salva per usarla dal prossimo avvio.", true},
		{upnp.FreeHere, true, false, "Proposta la porta 40055, libera su questo computer: premi Salva per usarla dal prossimo avvio. Al router non è stato chiesto niente: se serve, aprila lì a mano.", true},
		{upnp.NoneAccepted, false, false, "Il router non ha accettato nessuna delle porte provate: non è cambiato niente.", false},
		{upnp.NoAnswer, false, false, "Nessun router ha risposto: controlla che UPnP sia acceso nelle sue impostazioni.", false},
		{upnp.NotAuthorized, false, false, "Il router non autorizza Eminenza ad aprire porte (errore 606).", false},
		{upnp.Interrupted, false, false, "La ricerca si è interrotta prima di trovare una porta: riprova.", false},
	} {
		got := PortFound(upnp.SearchResult{Outcome: c.out, Port: port}, PortWritten{Saved: c.saved}, c.zero)
		if got.Text != c.want || (got.Port == port) != c.write || !c.write && got.Port != 0 {
			t.Errorf("%s, zero %v, saved %v: %+v", c.out, c.zero, c.saved, got)
		}
	}
}

func TestEngineChoosesPort(t *testing.T) {
	env := config.Config{TorrentUPnP: true}
	for _, c := range []struct {
		db   map[string]string
		want bool
	}{
		{nil, true},
		{map[string]string{"TORRENT_PORT": "0"}, true},
		{map[string]string{"TORRENT_PORT": "36001"}, false},
		{map[string]string{"TORRENT_UPNP": "false"}, false},
		{map[string]string{"TORRENT_BIND": "wg0"}, false},
	} {
		if got := EngineChoosesPort(env, c.db); got != c.want {
			t.Errorf("%v: %v", c.db, got)
		}
	}
}

// A port somebody chose, refused by the router: the button is suggested, in
// the lamp and under UPnP; not when another port would not help, when somebody
// comes in all the same, or when the port saved is already another.
func TestTheButtonIsSuggested(t *testing.T) {
	const lamp, page = " Prova «Cambia porta» in Impostazioni.", " Prova «Cambia porta» qui sopra."
	fixed := map[string]string{"TORRENT_UPNP": "true", "TORRENT_PORT": "36001"}
	with := func(k, v string) map[string]string {
		return map[string]string{"TORRENT_UPNP": "true", "TORRENT_PORT": "36001", k: v}
	}
	for name, c := range map[string]struct {
		tcp              upnp.Result
		in               time.Time
		engines          bool // the port is of the engine
		db               map[string]string
		inLamp, inTheTab bool
	}{
		"refused":              {tcp: notForThisLine, db: fixed, inLamp: true, inTheTab: true},
		"of another device":    {tcp: refusedWith(718), db: fixed, inLamp: true, inTheTab: true},
		"opened":               {tcp: opened, db: fixed},
		"not authorized":       {tcp: refusedWith(606), db: fixed},
		"no answer":            {tcp: silent, db: fixed},
		"chosen by the engine": {tcp: notForThisLine, engines: true, db: with("TORRENT_PORT", "0")},
		"reached":              {tcp: notForThisLine, in: routerNow.Add(-time.Minute), db: fixed},
		"another saved":        {tcp: notForThisLine, db: with("TORRENT_PORT", "40055"), inLamp: true},
		"0 saved":              {tcp: notForThisLine, db: with("TORRENT_PORT", "0"), inLamp: true},
		"UPnP off saved":       {tcp: notForThisLine, db: with("TORRENT_UPNP", "false"), inLamp: true},
	} {
		st := EngineStats{Port: 36001, LastIncoming: c.in, Router: answered(c.tcp, no)}
		st.Router.Chosen = !c.engines
		p := Downloads(DownloadsInput{Now: routerNow, Stats: &st})
		if got := strings.HasSuffix(p.Totals.PortText, lamp); got != c.inLamp || !got && strings.Contains(p.Totals.PortText, "Cambia porta") {
			t.Errorf("%s: lamp %q", name, p.Totals.PortText)
		}
		if got := RouterHint(config.Config{}, c.db, SettingsRouter(&st, routerNow), routerNow); strings.HasSuffix(got, page) != c.inTheTab || !c.inTheTab && strings.Contains(got, "Cambia porta") {
			t.Errorf("%s: under UPnP %q", name, got)
		}
	}
}
