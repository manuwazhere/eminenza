package web

import (
	"context"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/store"
)

var reReqCard = regexp.MustCompile(`(?s)<article class="card req">.*?</article>`)

// pressSearch presses «Cerca ora» of the panel of a request as the browser
// does, and returns the panel it gets.
func pressSearch(t *testing.T, e *env, r store.Request) string {
	t.Helper()
	page := body(e.get(titlePath(r)))
	f := regexp.MustCompile(`<form method="post" action="(richieste/\d+/cerca)" hx-post="([^"]+)" hx-target="#richiesta" hx-swap="outerHTML">`).FindStringSubmatch(page)
	if f == nil {
		t.Fatalf("no «Cerca ora» in the panel:\n%s", page)
	}
	w := e.do(http.MethodPost, "/"+f[2], nil, htmx)
	mustStatus(t, w, http.StatusOK)
	return body(w)
}

// «Cerca ora» of a movie already taken (message 518): the search
// again of its entry, which only makes the list again, and never the search
// that sends. The panel and the page of the releases say it runs, the panel how
// it ended.
func TestSearchNowOfAMovieAlreadyTaken(t *testing.T) {
	e := newEnv(t)
	r := e.addMovie()
	e.addGrab(r, hash40("a"), store.GrabImported, 1)
	e.found(r, 0)
	gate := make(chan struct{})
	e.searcher.researchGate = gate
	e.searcher.researchResult = requests.ResearchResult{ListOnly: true, Found: 160, Accepted: 12}

	panel := pressSearch(t, e, r)
	if !strings.Contains(panel, "Ricerca in corso") || !strings.Contains(panel, "disabled>Cerca ora") {
		t.Errorf("the panel does not say that it searches:\n%s", panel)
	}
	mustContain(t, e.get(fmt.Sprintf("/richieste/%d/release", r.ID)), "Ricerca in corso…")
	close(gate)
	waitFor(t, func() bool { return !e.srv.jobs.running(r.ID) })
	if got := e.searcher.researchedList(); len(got) != 1 || got[0] != [3]int64{r.ID, 0, 0} || e.searcher.calls.Load() != 0 {
		t.Fatalf("searched again %v, searches that send %d; want one of the movie and none", got, e.searcher.calls.Load())
	}
	mustContain(t, e.get(titlePath(r)), "elenco aggiornato, 160 release trovate (12 accettate). Non è stato inviato né sostituito nulla.")
}

// A show with every season already sent has «Release trovate» in place of
// «Cerca ora» in its panel; with a season left to search, or sent in part, it
// has both.
func TestSearchNowOfAShowAlreadyTaken(t *testing.T) {
	for _, c := range []struct {
		name   string
		second store.State
		only   bool
	}{{"all sent", store.StateSent, true}, {"one left", store.StateRequested, false}, {"one in part", store.StatePartial, false}} {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t)
			ctx := context.Background()
			r, _, err := e.st.AddRequest(ctx, store.Request{Kind: "tv", TMDBID: 87108, Title: "Chernobyl", Year: 2019}, []store.Item{{Season: 1}, {Season: 2}})
			if err != nil {
				t.Fatal(err)
			}
			for n, st := range map[int]store.State{1: store.StateSent, 2: c.second} {
				if err := e.st.SetItem(ctx, r.ID, n, 0, st, ""); err != nil {
					t.Fatal(err)
				}
			}
			panel := body(e.get(titlePath(r)))
			link := fmt.Sprintf(`href="richieste/%d/release">Release trovate</a>`, r.ID)
			if !strings.Contains(panel, link) {
				t.Error("no «Release trovate» in the panel")
			}
			if got := strings.Contains(panel, ">Cerca ora<"); got == c.only {
				t.Errorf("«Cerca ora» in the panel: %v, want %v", got, !c.only)
			}
		})
	}
}

// A request with something to search is searched as before, with the search
// that sends.
func TestSearchNowWithSomethingToSearch(t *testing.T) {
	e := newEnv(t)
	r := e.addMovie()
	e.searcher.result = requests.Result{Outcomes: []requests.Outcome{{Picks: []requests.Pick{{Grab: &store.Grab{}}}}}}
	pressSearch(t, e, r)
	close(e.searcher.release)
	waitFor(t, func() bool { return !e.srv.jobs.running(r.ID) })
	if e.searcher.calls.Load() != 1 || len(e.searcher.researchedList()) != 0 {
		t.Error("not the search that sends")
	}
	mustContain(t, e.get(titlePath(r)), "1 release inviata.")
}
