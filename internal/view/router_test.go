package view

import (
	"strings"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/config"
	"github.com/manuwazhere/eminenza/internal/integrated"
	"github.com/manuwazhere/eminenza/internal/upnp"
)

var (
	routerNow = time.Date(2026, 12, 29, 18, 0, 0, 0, time.Local)
	opened    = upnp.Result{Outcome: upnp.Open, External: 36001, At: time.Date(2026, 12, 29, 15, 20, 0, 0, time.Local)}
	other     = upnp.Result{Outcome: upnp.Open, External: 40112, At: opened.At}
	already   = upnp.Result{Outcome: upnp.Already}
	no        = upnp.Result{}
	missing   = upnp.Result{Outcome: upnp.Missing}
	silent    = upnp.Result{Outcome: upnp.Silent}
)

// notForThisLine is a 718 on a port with no rule.
var notForThisLine = upnp.Result{Outcome: upnp.Refused, Code: upnp.CodeConflict, Free: true}

// perhapsTaken is a 718 of a router that cannot tell its rules.
var perhapsTaken = upnp.Result{Outcome: upnp.Refused, Code: upnp.CodeConflict, Unread: true}

func refusedWith(code int) upnp.Result { return upnp.Result{Outcome: upnp.Refused, Code: code} }

func answered(tcp, udp upnp.Result) upnp.Status {
	return upnp.Status{State: upnp.Answered, Port: 36001, TCP: tcp, UDP: udp}
}

func TestRouterText(t *testing.T) {
	later := opened
	later.At = later.At.Add(5 * time.Minute)
	before := opened
	before.At = before.At.AddDate(0, 0, -3)
	for _, c := range []struct {
		st   upnp.Status
		want string
	}{
		{upnp.Status{}, ""},
		{upnp.Status{State: upnp.Bound}, ""},
		{upnp.Status{State: upnp.Searching, Port: 36001}, "Cerco il router…"},
		{upnp.Status{State: upnp.NoRouter, Port: 36001}, "Nessun router ha risposto: controlla che UPnP sia acceso nelle sue impostazioni."},
		{upnp.Status{State: upnp.Gone, Port: 36001}, "Il router non ha più risposto: la porta che aveva aperto potrebbe essersi chiusa."},
		{answered(opened, silent), "Il router ha aperto la porta 36001 (TCP), alle 15:20; per UDP il router non ha risposto."},
		{answered(missing, no), "Il router dice di aver aperto la porta, ma la regola non c'è."},
		{answered(missing, missing), "Il router dice di aver aperto la porta, ma la regola non c'è."},
		{answered(opened, missing), "Il router ha aperto la porta 36001 (TCP), alle 15:20; per UDP dice di averla aperta, ma la regola non c'è."},
		{answered(missing, opened), "Il router ha aperto la porta 36001 (UDP), alle 15:20; per TCP dice di averla aperta, ma la regola non c'è."},
		{answered(refusedWith(upnp.CodeTaken), no), "Il router ha rifiutato: per questa porta c'è già una regola."},
		{answered(opened, opened), "Il router ha aperto la porta 36001 (TCP e UDP), alle 15:20."},
		{answered(opened, later), "Il router ha aperto la porta 36001 (TCP e UDP), alle 15:25."},
		{answered(opened, no), "Il router ha aperto la porta 36001 (TCP), alle 15:20."},
		{answered(before, no), "Il router ha aperto la porta 36001 (TCP), il 26/12 alle 15:20."},
		{answered(opened, refusedWith(501)), "Il router ha aperto la porta 36001 (TCP), alle 15:20; per UDP il router ha rifiutato: non è riuscito ad aprire la porta (errore 501)."},
		{answered(refusedWith(718), opened), "Il router ha aperto la porta 36001 (UDP), alle 15:20; per TCP il router ha rifiutato: la porta è già di un altro dispositivo."},
		{answered(opened, already), "Il router ha aperto la porta 36001 (TCP), alle 15:20; per UDP era già aperta da una regola che c'era."},
		{answered(other, no), "Il router ha aperto la 40112 invece della 36001 (TCP): gli altri continuano a cercarti sulla 36001."},
		{answered(opened, other), "Il router ha aperto la porta 36001 (TCP), alle 15:20; per UDP ha aperto la 40112 invece della 36001."},
		{answered(already, already), "La porta 36001 (TCP e UDP) è già aperta sul router da una regola che c'era."},
		{answered(refusedWith(606), refusedWith(606)), "Il router ha rifiutato: non autorizza Eminenza ad aprire porte (errore 606)."},
		{answered(refusedWith(718), no), "Il router ha rifiutato: la porta è già di un altro dispositivo."},
		{answered(perhapsTaken, no), "Il router ha rifiutato: la porta è già di un altro dispositivo, o il router non la concede."},
		{answered(opened, perhapsTaken), "Il router ha aperto la porta 36001 (TCP), alle 15:20; per UDP il router ha rifiutato: la porta è già di un altro dispositivo, o il router non la concede."},
		{answered(notForThisLine, no), "Il router non concede questa porta: su alcune linee se ne può aprire solo un intervallo."},
		{answered(notForThisLine, notForThisLine), "Il router non concede questa porta: su alcune linee se ne può aprire solo un intervallo."},
		{answered(opened, notForThisLine), "Il router ha aperto la porta 36001 (TCP), alle 15:20; per UDP il router non la concede: su alcune linee se ne può aprire solo un intervallo."},
		{answered(refusedWith(718), notForThisLine), "Il router ha rifiutato: la porta è già di un altro dispositivo; per UDP il router non la concede: su alcune linee se ne può aprire solo un intervallo."},
		{answered(refusedWith(729), no), "Il router ha rifiutato: la porta è già occupata sul router (errore 729)."},
		{answered(refusedWith(upnp.CodeOtherRule), no), "Il router ha rifiutato: per questa porta c'è già un'altra regola verso questo dispositivo, spenta o per un'altra porta."},
		{answered(refusedWith(724), no), "Il router ha rifiutato: vuole la stessa porta dentro e fuori (errore 724)."},
		{answered(refusedWith(727), no), "Il router ha rifiutato: non accetta una regola per una porta sola (errore 727)."},
		{answered(refusedWith(0), no), "Il router ha rifiutato: la sua risposta non si capisce."},
		{answered(refusedWith(899), no), "Il router ha rifiutato: errore 899."},
	} {
		if got := RouterText(c.st, routerNow); got != c.want {
			t.Errorf("%+v:\n got %q\nwant %q", c.st, got, c.want)
		}
	}
}

// The lamp of the port: what came in from outside and what the router said
// read together.
func TestPortTextWithTheRouter(t *testing.T) {
	recent := routerNow.Add(-3 * time.Minute)
	const reached = "Porta raggiungibile: l'ultima connessione in entrata è di 3 min fa."
	for _, c := range []struct {
		in   time.Time
		st   upnp.Status
		want string
	}{
		{recent, upnp.Status{}, reached},
		{recent, answered(opened, no), reached + " Il router ha aperto la porta 36001 (TCP), alle 15:20."},
		{recent, answered(refusedWith(718), no), reached + " Ci si arriva anche senza UPnP. Il router ha rifiutato: la porta è già di un altro dispositivo."},
		// Without UPnP only when it is certain.
		{recent, answered(refusedWith(0), no), reached + " Il router ha rifiutato: la sua risposta non si capisce."},
		{recent, answered(refusedWith(718), silent), reached + " Il router ha rifiutato: la porta è già di un altro dispositivo; per UDP il router non ha risposto."},
		{recent, upnp.Status{State: upnp.NoRouter}, reached + " Nessun router ha risposto: controlla che UPnP sia acceso nelle sue impostazioni."},
		{recent, upnp.Status{State: upnp.Gone}, reached + " Il router non ha più risposto: la porta che aveva aperto potrebbe essersi chiusa."},
		{time.Time{}, answered(opened, no), "Il router ha aperto la porta 36001 (TCP), alle 15:20. Però da fuori in IPv4 non è ancora entrato nessuno da quando il motore è partito: la porta potrebbe essere chiusa."},
		{time.Time{}, upnp.Status{State: upnp.Searching}, "Da fuori in IPv4 non è ancora entrato nessuno da quando il motore è partito: la porta potrebbe essere chiusa. Cerco il router…"},
	} {
		p := Downloads(DownloadsInput{Now: routerNow, Stats: &EngineStats{LastIncoming: c.in, Port: 36001, Router: c.st}})
		if p.Totals.PortText != c.want {
			t.Errorf("%+v:\n got %q\nwant %q", c.st, p.Totals.PortText, c.want)
		}
	}
}

// The line under UPnP is of the engine that runs; a change saved and not yet
// in force is said as such, and an engine with UPnP off says nothing.
func TestSettingsRouterLine(t *testing.T) {
	const said = "Il router ha aperto la porta 36001 (TCP), alle 15:20."
	for _, c := range []struct {
		st       upnp.Status
		on, bind string
		want     string
	}{
		{answered(opened, no), "true", "", said},
		{answered(opened, no), "false", "", said + " Dal prossimo avvio sarà spento."},
		{answered(opened, no), "true", "wg0", said + " Dal prossimo avvio sarà spento: è scelta un'interfaccia di rete qui sopra."},
		{upnp.Status{}, "true", "", ""},
		{upnp.Status{State: upnp.Bound}, "true", "", ""},
		{upnp.Status{State: upnp.Bound}, "true", "wg0", upnpBoundText},
	} {
		db := map[string]string{"TORRENT_UPNP": c.on, "TORRENT_BIND": c.bind}
		for _, s := range SettingsForm(SettingsInput{Env: config.Config{}, DB: db, Router: c.st, Now: routerNow}) {
			for _, f := range s.Fields {
				if f.Key == "TORRENT_UPNP" && f.Hint != c.want {
					t.Errorf("%+v:\n got %q\nwant %q", c, f.Hint, c.want)
				}
				if f.Key != "TORRENT_UPNP" && strings.Contains(f.Hint, "router") {
					t.Errorf("%s speaks of the router: %q", f.Key, f.Hint)
				}
			}
		}
	}
}

// Without the proof the lamp is off and never says that the port is reached,
// here and in Stato; what a router that opened nothing said comes first.
func TestPortLampWithoutTheProof(t *testing.T) {
	const (
		none = "Da fuori in IPv4 non è ancora entrato nessuno da quando il motore è partito: la porta potrebbe essere chiusa."
		v6   = "Entrano solo connessioni IPv6: da fuori in IPv4 non è ancora entrato nessuno, la porta potrebbe essere chiusa."
		home = "Da fuori in IPv4 non è ancora entrato nessuno in TCP: le connessioni arrivate finora (di casa o uTP) non provano che la porta sia aperta."
		both = "Da fuori in IPv4 non è ancora entrato nessuno in TCP: le connessioni arrivate finora (IPv6, di casa o uTP) non provano che la porta sia aperta."
		old  = "Nessuna connessione IPv4 da fuori negli ultimi 10 minuti (l'ultima 2 h fa): la porta potrebbe essersi chiusa."
		line = "Il router non concede questa porta: su alcune linee se ne può aprire solo un intervallo. "
	)
	now := routerNow.Add(-time.Second)
	for _, c := range []struct {
		st          EngineStats
		text, short string
	}{
		{EngineStats{}, none, "da fuori in IPv4 non è ancora entrato nessuno"},
		{EngineStats{LastIncomingV6: now}, v6, "entrano solo connessioni IPv6"},
		{EngineStats{LastIncomingV6: routerNow.Add(-24 * time.Hour)}, "Da fuori in IPv4 non è ancora entrato nessuno in TCP: le connessioni arrivate finora (IPv6) non provano che la porta sia aperta.", "da fuori in IPv4 non è ancora entrato nessuno"},
		{EngineStats{LastIncomingV6: now, LastIncomingOther: now}, both, "da fuori in IPv4 non è ancora entrato nessuno"},
		{EngineStats{LastIncomingOther: now}, home, "da fuori in IPv4 non è ancora entrato nessuno"},
		{EngineStats{LastIncoming: routerNow.Add(-2 * time.Hour), LastIncomingV6: now, LastIncomingOther: now}, old, "da fuori in IPv4 nessuno negli ultimi 10 minuti"},
		{EngineStats{Router: answered(notForThisLine, no)}, line + none, "il router non la concede; da fuori in IPv4 non è ancora entrato nessuno"},
		{EngineStats{LastIncomingV6: now, Router: answered(refusedWith(718), no)}, "Il router ha rifiutato: la porta è già di un altro dispositivo. " + v6, "il router ha rifiutato; entrano solo connessioni IPv6"},
		{EngineStats{LastIncomingOther: now, Router: upnp.Status{State: upnp.NoRouter}}, "Nessun router ha risposto: controlla che UPnP sia acceso nelle sue impostazioni. " + home, "il router non risponde; da fuori in IPv4 non è ancora entrato nessuno"},
		{EngineStats{Router: answered(missing, no)}, "Il router dice di aver aperto la porta, ma la regola non c'è. " + none, "sul router la regola non c'è; da fuori in IPv4 non è ancora entrato nessuno"},
		{EngineStats{LastIncomingV6: now, Router: answered(opened, no)}, "Il router ha aperto la porta 36001 (TCP), alle 15:20. Però entrano solo connessioni IPv6: da fuori in IPv4 non è ancora entrato nessuno, la porta potrebbe essere chiusa.", "entrano solo connessioni IPv6"},
	} {
		c.st.Port = 36001
		p := Downloads(DownloadsInput{Now: routerNow, Stats: &c.st})
		if p.Totals.PortOn || p.Totals.PortText != c.text || strings.Contains(p.Totals.PortText, "raggiungibile") {
			t.Errorf("on %v\n got %q\nwant %q", p.Totals.PortOn, p.Totals.PortText, c.text)
		}
		if got, want := PortState(&c.st, routerNow), "porta 36001 (TCP): "+c.short; got != want {
			t.Errorf("Stato\n got %q\nwant %q", got, want)
		}
	}
}

// The error of a check of the catalog can carry an address or a token: the page
// Indexers says it as Stato does.
func TestTheCatalogErrorIsNotShown(t *testing.T) {
	st := integrated.CatalogState{CheckedAt: routerNow, Error: `Get "http://pippo:pluto@192.0.2.7/gettone": giù`}
	if got, failed := CatalogCheckText(st, 3); !failed || got != CatalogFailedText(st) || strings.Contains(got, "gettone") {
		t.Errorf("%v %q", failed, got)
	}
}

// A port found while the engine runs on another: said under UPnP and at the
// end of the lamp; not when the next start will not take it.
func TestThePortOfTheNextStart(t *testing.T) {
	const next = "Trovata la porta 40055: vale dal prossimo avvio."
	st := answered(notForThisLine, no)
	st.Next = 40055
	p := Downloads(DownloadsInput{Now: routerNow, Stats: &EngineStats{Port: 36001, Router: st}})
	if !strings.HasPrefix(p.Totals.PortText, "Il router non concede questa porta") || !strings.HasSuffix(p.Totals.PortText, " "+next) {
		t.Errorf("lamp %q", p.Totals.PortText)
	}
	for _, c := range []struct {
		db   map[string]string
		said bool
	}{
		{map[string]string{"TORRENT_UPNP": "true"}, true},
		{map[string]string{"TORRENT_UPNP": "true", "TORRENT_PORT": "0"}, true},
		{map[string]string{"TORRENT_UPNP": "true", "TORRENT_PORT": "36001"}, false},
		{map[string]string{"TORRENT_UPNP": "true", "TORRENT_BIND": "wg0"}, false},
		{map[string]string{"TORRENT_UPNP": "false"}, false},
	} {
		for _, s := range SettingsForm(SettingsInput{DB: c.db, Router: st, Now: routerNow}) {
			for _, f := range s.Fields {
				if f.Key == "TORRENT_UPNP" && strings.HasSuffix(f.Hint, next) != c.said {
					t.Errorf("%v: %q", c.db, f.Hint)
				}
			}
		}
	}
}
