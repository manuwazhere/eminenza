package view

import (
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/manuwazhere/eminenza/internal/upnp"
)

// RouterText says how the port was opened on the router (UPnP), for the
// Settings page; "" when the engine does not ask. Opened there does not mean
// reached from outside: that is told by the connections that come in
// (portLamp).
func RouterText(st upnp.Status, now time.Time) string {
	return strings.TrimSpace(routerDid(st, now) + " " + afterRouter(st, "qui sopra"))
}

// afterRouter is what follows a port that the router did not open: the one of
// the next start or, for a port somebody chose, which button finds another;
// where is the place of that button.
func afterRouter(st upnp.Status, where string) string {
	if st.Next == 0 && st.Chosen && st.Rejected() {
		return "Prova «Cambia porta» " + where + "."
	}
	return nextPortText(st)
}

// nextPortText is the port found while the engine runs on another.
func nextPortText(st upnp.Status) string {
	if st.Next == 0 {
		return ""
	}
	return fmt.Sprintf("Trovata la porta %d: vale dal prossimo avvio.", st.Next)
}

// routerDid is RouterText for the port of today alone.
func routerDid(st upnp.Status, now time.Time) string {
	switch st.State {
	case upnp.Searching:
		return "Cerco il router…"
	case upnp.NoRouter:
		return noRouterText
	case upnp.Gone:
		return "Il router non ha più risposto: la porta che aveva aperto potrebbe essersi chiusa."
	case upnp.Answered:
	default:
		return ""
	}
	tcp, udp := st.TCP, st.UDP
	if udp.Outcome == upnp.NotAsked {
		return routerSentence(st.Port, "TCP", tcp, now) + "."
	}
	same := tcp
	same.At = udp.At
	if same == udp {
		if udp.At.After(tcp.At) {
			tcp.At = udp.At
		}
		return routerSentence(st.Port, "TCP e UDP", tcp, now) + "."
	}
	// What is open first.
	if !routerOpen(tcp) && routerOpen(udp) {
		return routerSentence(st.Port, "UDP", udp, now) + "; " + routerClause(st.Port, "TCP", tcp) + "."
	}
	return routerSentence(st.Port, "TCP", tcp, now) + "; " + routerClause(st.Port, "UDP", udp) + "."
}

// routerOpen reports whether the port is open on the router, by us or not.
func routerOpen(r upnp.Result) bool { return r.Outcome == upnp.Open || r.Outcome == upnp.Already }

// routerSentence is what the router did for protos.
func routerSentence(port int, protos string, r upnp.Result, now time.Time) string {
	switch {
	case r.Outcome == upnp.Already:
		return fmt.Sprintf("La porta %d (%s) è già aperta sul router da una regola che c'era", port, protos)
	case r.Outcome == upnp.Refused && r.Free:
		return "Il router non concede questa porta: " + onlyARange
	case r.Outcome == upnp.Refused:
		return "Il router ha rifiutato: " + routerReason(r)
	case r.Outcome == upnp.Missing:
		return "Il router dice di aver aperto la porta, ma la regola non c'è"
	case r.Outcome == upnp.Silent:
		return "Il router non ha risposto"
	case r.External != port:
		return fmt.Sprintf("Il router ha aperto la %d invece della %d (%s): gli altri continuano a cercarti sulla %d", r.External, port, protos, port)
	}
	at, now := r.At.In(time.Local), now.In(time.Local)
	when := "alle " + at.Format("15:04")
	if at.Format(time.DateOnly) != now.Format(time.DateOnly) {
		when = "il " + at.Format("02/01") + " " + when
	}
	return fmt.Sprintf("Il router ha aperto la porta %d (%s), %s", port, protos, when)
}

// routerClause is the same for the other protocol, after a sentence.
func routerClause(port int, proto string, r upnp.Result) string {
	switch {
	case r.Outcome == upnp.Already:
		return "per " + proto + " era già aperta da una regola che c'era"
	case r.Outcome == upnp.Refused && r.Free:
		return "per " + proto + " il router non la concede: " + onlyARange
	case r.Outcome == upnp.Refused:
		return "per " + proto + " il router ha rifiutato: " + routerReason(r)
	case r.Outcome == upnp.Missing:
		return "per " + proto + " dice di averla aperta, ma la regola non c'è"
	case r.Outcome == upnp.Silent:
		return "per " + proto + " il router non ha risposto"
	case r.External != port:
		return fmt.Sprintf("per %s ha aperto la %d invece della %d", proto, r.External, port)
	}
	return fmt.Sprintf("per %s ha aperto la %d", proto, port)
}

const noRouterText = "Nessun router ha risposto: controlla che UPnP sia acceso nelle sue impostazioni."

// onlyARange is why a router refuses a port nobody has: a line that shares its
// address among customers has only some of the ports.
const onlyARange = "su alcune linee se ne può aprire solo un intervallo"

// routerReason is the code of a refusal in words; never the words of the
// router. A conflict on a router that cannot tell its rules may also be a port
// that the line does not have.
func routerReason(r upnp.Result) string {
	if r.Unread && r.Code == upnp.CodeConflict {
		return "la porta è già di un altro dispositivo, o il router non la concede"
	}
	switch r.Code {
	case upnp.CodeNotAuthorized:
		return "non autorizza Eminenza ad aprire porte (errore 606)"
	case upnp.CodeConflict:
		return "la porta è già di un altro dispositivo"
	case upnp.CodeConflictOther:
		return "la porta è già occupata sul router (errore 729)"
	case upnp.CodeOtherRule:
		return "per questa porta c'è già un'altra regola verso questo dispositivo, spenta o per un'altra porta"
	case upnp.CodeTaken:
		return "per questa porta c'è già una regola"
	case 724:
		return "vuole la stessa porta dentro e fuori (errore 724)"
	case 727:
		return "non accetta una regola per una porta sola (errore 727)"
	case 501:
		return "non è riuscito ad aprire la porta (errore 501)"
	case 0:
		return "la sua risposta non si capisce"
	}
	return fmt.Sprintf("errore %d", r.Code)
}

// PortLamp is what the lamp of the port says: On only with the proof that the
// port is open from outside.
type PortLamp struct {
	On    bool
	Text  string // Download: what came in and what the router said
	Short string // Stato: the same, after the label of the port
}

// portLamp is the only place that judges the port. The proof is a recent
// connection over IPv4 (EngineStats.LastIncoming); without, what the router
// said comes first, so that a refusal is not at the end of a line of guesses.
func portLamp(st *EngineStats, now time.Time) PortLamp {
	router, next, ago := routerDid(st.Router, now), nextPortText(st.Router), now.Sub(st.LastIncoming)
	if !st.LastIncoming.IsZero() && ago < IncomingRecent {
		l := PortLamp{On: true, Short: " aperta", Text: fmt.Sprintf("Porta raggiungibile: l'ultima connessione in entrata è di %s fa.", agoText(ago))}
		if surelyClosed(st.Router) {
			l.Text += " Ci si arriva anche senza UPnP."
		}
		l.Text = strings.TrimSpace(strings.TrimSpace(l.Text+" "+router) + " " + next)
		return l
	}
	var l PortLamp
	switch {
	case !st.LastIncoming.IsZero():
		l.Text = fmt.Sprintf("Nessuna connessione IPv4 da fuori negli ultimi %d minuti (l'ultima %s fa): la porta potrebbe essersi chiusa.", int(IncomingRecent.Minutes()), agoText(ago))
		l.Short = fmt.Sprintf("da fuori in IPv4 nessuno negli ultimi %d minuti", int(IncomingRecent.Minutes()))
	case !st.LastIncomingV6.IsZero() && now.Sub(st.LastIncomingV6) < IncomingRecent && st.LastIncomingOther.IsZero():
		l.Text = "Entrano solo connessioni IPv6: da fuori in IPv4 non è ancora entrato nessuno, la porta potrebbe essere chiusa."
		l.Short = "entrano solo connessioni IPv6"
	case !st.LastIncomingV6.IsZero() || !st.LastIncomingOther.IsZero():
		from := "di casa o uTP"
		if st.LastIncomingOther.IsZero() {
			from = "IPv6"
		} else if !st.LastIncomingV6.IsZero() {
			from = "IPv6, " + from
		}
		l.Text = "Da fuori in IPv4 non è ancora entrato nessuno in TCP: le connessioni arrivate finora (" + from + ") non provano che la porta sia aperta."
		l.Short = "da fuori in IPv4 non è ancora entrato nessuno"
	default:
		l.Text = "Da fuori in IPv4 non è ancora entrato nessuno da quando il motore è partito: la porta potrebbe essere chiusa."
		l.Short = "da fuori in IPv4 non è ancora entrato nessuno"
	}
	short := routerShort(st.Router)
	if short != "" {
		short += "; "
	}
	l.Short = ": " + short + l.Short
	switch {
	case router == "":
	case st.Router.State == upnp.Searching:
		l.Text += " " + router
	case routerOpen(st.Router.TCP):
		first, n := utf8.DecodeRuneInString(l.Text)
		l.Text = router + " Però " + string(unicode.ToLower(first)) + l.Text[n:]
	default:
		l.Text = router + " " + l.Text
	}
	l.Text = strings.TrimSpace(l.Text + " " + afterRouter(st.Router, "in Impostazioni"))
	return l
}

// routerShort is a router that did not open the port in TCP, in a few words;
// "" when it did, or was not asked.
func routerShort(st upnp.Status) string {
	switch {
	case st.State == upnp.NoRouter, st.State == upnp.Gone, st.TCP.Outcome == upnp.Silent:
		return "il router non risponde"
	case st.TCP.Outcome == upnp.Refused && st.TCP.Free:
		return "il router non la concede"
	case st.TCP.Outcome == upnp.Refused:
		return "il router ha rifiutato"
	case st.TCP.Outcome == upnp.Missing:
		return "sul router la regola non c'è"
	}
	return ""
}

// surelyClosed reports whether the router opened nothing for certain: it
// answered, and with a refusal that is understood, for every protocol. Whoever
// comes in then does without UPnP.
func surelyClosed(st upnp.Status) bool {
	no := func(r upnp.Result) bool {
		return r.Outcome == upnp.Refused && r.Code != 0 && r.Code != upnp.CodeTaken
	}
	return st.State == upnp.Answered && no(st.TCP) && (st.UDP.Outcome == upnp.NotAsked || no(st.UDP))
}
