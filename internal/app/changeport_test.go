package app

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/embedded"
	"github.com/manuwazhere/eminenza/internal/svcerr"
	"github.com/manuwazhere/eminenza/internal/upnp"
	"github.com/manuwazhere/eminenza/internal/view"
)

// portSearch is a search of a port of fakeEngine: its outcome, and what was
// asked.
type portSearch struct {
	res     upnp.SearchResult
	err     error
	written int
	router  bool
}

// What is written in the page decides what is asked of the engine, and an
// error is said in words, never its own.
func TestChangePort(t *testing.T) {
	found := upnp.SearchResult{Outcome: upnp.Found, Port: 40055}
	for name, c := range map[string]struct {
		w       view.PortWritten
		res     upnp.SearchResult
		err     error
		written int
		router  bool
		port    int
		text    string
	}{
		"zero":         {w: view.PortWritten{Port: " 0 ", UPnP: "true", Saved: true}, res: found, router: true, text: "Trovata la porta 40055: vale dal prossimo avvio."},
		"a port":       {w: view.PortWritten{Port: "36001", UPnP: "true"}, res: found, written: 36001, router: true, port: 40055, text: "Trovata la porta 40055: premi Salva"},
		"not a port":   {w: view.PortWritten{Port: "ciao", UPnP: "true"}, res: found, written: -1, router: true, port: 40055, text: "premi Salva"},
		"UPnP off":     {w: view.PortWritten{Port: "0", UPnP: "false"}, res: upnp.SearchResult{Outcome: upnp.FreeHere, Port: 12345}, port: 12345, text: "Proposta la porta 12345"},
		"an interface": {w: view.PortWritten{Port: "0", UPnP: "true", Bind: "wg0"}, res: upnp.SearchResult{Outcome: upnp.FreeHere, Port: 12345}, port: 12345, text: "Proposta"},
		"busy":         {w: view.PortWritten{Port: "0", UPnP: "true"}, err: embedded.ErrPortSearch, router: true, text: "C'è già una ricerca in corso"},
		"down":         {w: view.PortWritten{Port: "0", UPnP: "true"}, err: svcerr.New("motore", svcerr.Unreachable, errors.New("gettone")), router: true, text: "Il motore torrent è fermo"},
		"not kept":     {w: view.PortWritten{Port: "0", UPnP: "true"}, res: found, err: errors.New("gettone"), router: true, text: "Trovata la porta 40055, ma non sono riuscito a ricordarla (vedi il log)."},
		"else":         {w: view.PortWritten{Port: "0", UPnP: "true"}, err: errors.New("gettone"), router: true, text: "Non sono riuscito a cercare una porta (vedi il log)."},
	} {
		e := &fakeEngine{port: portSearch{res: c.res, err: c.err}}
		d := &Downloads{DownloadEngine: e, Log: slog.New(slog.DiscardHandler)}
		got := d.ChangePort(context.Background(), c.w)
		if e.port.written != c.written || e.port.router != c.router || got.Port != c.port || !strings.Contains(got.Text, c.text) || strings.Contains(got.Text, "gettone") {
			t.Errorf("%s: asked %d %v, answered %+v", name, e.port.written, e.port.router, got)
		}
	}
}
