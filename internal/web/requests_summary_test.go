package web

import (
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/store"
)

// Packs found and not fetched are told, with when they are tried again:
// never «Nessuna release trovata».
func TestSearchSummaryOfPacksNotFetched(t *testing.T) {
	at := time.Date(2026, 11, 24, 12, 17, 0, 0, time.Local)
	auto := summaryOf{auto: true}
	nf := requests.Outcome{Season: 5, State: store.StateChosen, NotFetched: 2, From: []string{"MagnetoDue"}, RetryAt: at}
	if got, want := searchSummary(requests.Result{Outcomes: []requests.Outcome{nf}}, auto),
		"2 pacchetti accettati, ma MagnetoDue non ha dato il file: si riprova alle 12:17."; got != want {
		t.Errorf("summary = %q\nwant %q", got, want)
	}
	grab := store.Grab{ID: 1}
	sent := requests.Outcome{Season: 4, State: store.StateSent, Picks: []requests.Pick{{Release: indexer.Release{Title: "S04"}, Grab: &grab}}}
	if got, want := searchSummary(requests.Result{Outcomes: []requests.Outcome{sent, nf}}, auto),
		"1 release inviata. 2 pacchetti accettati, ma MagnetoDue non ha dato il file: si riprova alle 12:17."; got != want {
		t.Errorf("summary = %q\nwant %q", got, want)
	}
	if got := searchSummary(requests.Result{Outcomes: []requests.Outcome{{Season: 1, State: store.StateNotFound}}}, auto); got != "Nessuna release trovata: si riprova da sola più avanti." {
		t.Errorf("nothing found: %q", got)
	}
}

// R20g: every sentence of «Cerca ora», with the automatic searches on and
// off: a search by itself is promised only when they run, otherwise the
// sentence says «Cerca ora».
func TestSearchSummaryWithTheSearchesOnAndOff(t *testing.T) {
	at := time.Date(2026, 11, 24, 12, 17, 0, 0, time.Local)
	grab := store.Grab{ID: 1}
	sent := requests.Outcome{Season: 1, State: store.StateSent, Picks: []requests.Pick{{Grab: &grab}}}
	chosen := requests.Outcome{Season: 2, State: store.StateChosen, Picks: []requests.Pick{{}}}
	none := requests.Outcome{Season: 3, State: store.StateNotFound}
	nf := requests.Outcome{Season: 5, State: store.StateChosen, NotFetched: 1, From: []string{"MagnetoDue"}, RetryAt: at}
	for _, c := range []struct {
		name     string
		outcomes []requests.Outcome
		how      summaryOf
		want     string
	}{
		{"nothing to search", nil, summaryOf{auto: true}, "Niente da cercare: tutto è già stato inviato."},
		{"nothing to search, off", nil, summaryOf{}, "Niente da cercare: tutto è già stato inviato."},
		{"nothing to search, followed", nil, summaryOf{auto: true, waitsNew: true}, "Niente da cercare ora: gli episodi nuovi si cercano quando escono."},
		{"nothing to search, followed, off", nil, summaryOf{waitsNew: true}, "Niente da cercare ora: quando escono episodi nuovi, usa «Cerca ora»."},
		{"sent and not sent", []requests.Outcome{sent, chosen}, summaryOf{auto: true}, "1 release inviata; 1 trovate e non inviate (vedi «Release trovate»)."},
		{"sent", []requests.Outcome{sent}, summaryOf{}, "1 release inviata."},
		{"not sent", []requests.Outcome{chosen}, summaryOf{auto: true}, "1 release trovata, ma l'invio non è riuscito: si riprova al prossimo giro."},
		{"not sent, off", []requests.Outcome{chosen}, summaryOf{}, "1 release trovata, ma l'invio non è riuscito: riprova con «Cerca ora»."},
		{"none", []requests.Outcome{none}, summaryOf{auto: true}, "Nessuna release trovata: si riprova da sola più avanti."},
		{"none, off", []requests.Outcome{none}, summaryOf{}, "Nessuna release trovata: riprova con «Cerca ora»."},
		{"packs not fetched", []requests.Outcome{nf}, summaryOf{auto: true}, "1 pacchetto accettato, ma MagnetoDue non ha dato il file: si riprova alle 12:17."},
		{"packs not fetched, off", []requests.Outcome{nf}, summaryOf{}, "1 pacchetto accettato, ma MagnetoDue non ha dato il file: riprova con «Cerca ora»."},
	} {
		if got := searchSummary(requests.Result{Outcomes: c.outcomes}, c.how); got != c.want {
			t.Errorf("%s: %q\nwant %q", c.name, got, c.want)
		}
	}
}
