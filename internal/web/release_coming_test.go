package web

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/store"
)

const (
	runningText = "Ricerca in corso: i risultati compaiono da soli."
	dueText     = "Ricerca in arrivo con le ricerche automatiche: i risultati compaiono da soli."
	noneText    = "Nessuna ricerca salvata per questa richiesta: usa «Cerca ora» nella pagina della richiesta."
)

// Right after «Richiedi» the page of the releases says that the search runs,
// not that there is none (message 429), and asks again: when the results
// come it loads again whole, and so when the search ends with none; then it
// says there is no saved search.
func TestReleasesRightAfterRequestingSayTheSearchRuns(t *testing.T) {
	for _, results := range []bool{true, false} {
		t.Run(fmt.Sprint("results=", results), func(t *testing.T) {
			e := newEnvWith(t, schedulerOn)
			e.searcher.kickMu.Lock()
			e.searcher.kickGate = make(chan struct{})
			e.searcher.kickMu.Unlock()
			mustStatus(t, e.post("/titolo/movie/192/richiedi", url.Values{}), http.StatusSeeOther)
			e.waitKicks(1)
			r, err := e.st.RequestByTMDB(context.Background(), "movie", 192)
			if err != nil {
				t.Fatal(err)
			}
			list := fmt.Sprintf("/richieste/%d/release", r.ID)
			w := e.get(list)
			mustContain(t, w, runningText)
			mustNotContain(t, w, "Nessuna ricerca salvata")
			addr, every := tabsOf(t, body(w))
			if every != "every 10s" || !strings.Contains(addr, "attesa=corso") || !strings.Contains(addr, "vuota=1") {
				t.Fatalf("the page asks at %q, %s", addr, every)
			}
			if w := e.do(http.MethodGet, addr, nil, htmx); w.Header().Get("HX-Refresh") != "" {
				t.Fatal("loaded again while the search runs with nothing new")
			}
			if results {
				e.savedSearch(r)
			} else {
				e.searcher.kickMu.Lock()
				close(e.searcher.kickGate)
				e.searcher.kickMu.Unlock()
				waitFor(t, func() bool { return !e.srv.jobs.running(r.ID) })
			}
			if w := e.do(http.MethodGet, addr, nil, htmx); w.Header().Get("HX-Refresh") != "true" {
				t.Fatalf("HX-Refresh %q, want true", w.Header().Get("HX-Refresh"))
			}
			w = e.get(list)
			if results {
				// The list is there; the search still runs, as on any page
				// with a saved search.
				mustContain(t, w, "Il.Nome.Della.Rosa.1986.1080p.ITA-GRP", "Ricerca in corso…")
				mustNotContain(t, w, "Nessuna ricerca salvata", runningText)
				e.searcher.kickMu.Lock()
				close(e.searcher.kickGate)
				e.searcher.kickMu.Unlock()
				waitFor(t, func() bool { return !e.srv.jobs.running(r.ID) })
				return
			}
			mustContain(t, w, noneText)
			mustNotContain(t, w, runningText)
			if addr, _ := tabsOf(t, body(w)); strings.Contains(addr, "attesa=") {
				t.Errorf("the page still waits: %q", addr)
			}
		})
	}
}

// A row of the automatic searches due now is a search about to start: the
// page says so; one due later, a suspended one, a row of the library or the
// automatic searches off are not.
func TestReleasesSayASearchIsDue(t *testing.T) {
	cases := []struct {
		name      string
		scheduler bool
		row       func(now time.Time) store.Schedule
		want      string
	}{
		{"due", true, func(now time.Time) store.Schedule {
			return store.Schedule{NextAt: now.Add(-time.Minute), State: store.ScheduleActive}
		}, dueText},
		{"later", true, func(now time.Time) store.Schedule {
			return store.Schedule{NextAt: now.Add(time.Hour), State: store.ScheduleActive}
		}, noneText},
		{"suspended", true, func(now time.Time) store.Schedule {
			return store.Schedule{NextAt: now.Add(-time.Minute), State: store.ScheduleSuspended}
		}, noneText},
		{"library", true, func(now time.Time) store.Schedule {
			return store.Schedule{NextAt: now.Add(-time.Minute), State: store.ScheduleActive, Kind: store.ScheduleLibrary}
		}, noneText},
		{"scheduler off", false, func(now time.Time) store.Schedule {
			return store.Schedule{NextAt: now.Add(-time.Minute), State: store.ScheduleActive}
		}, noneText},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := newEnvWith(t, func(o *Options) {
				if c.scheduler {
					schedulerOn(o)
				}
			})
			r := e.addShow()
			row := c.row(e.now)
			row.RequestID, row.Season, row.AnchorAt = r.ID, 1, e.now.Add(-time.Hour)
			if err := e.st.SaveSchedule(context.Background(), row); err != nil {
				t.Fatal(err)
			}
			w := e.get(fmt.Sprintf("/richieste/%d/release", r.ID))
			mustContain(t, w, c.want)
			addr, _ := tabsOf(t, body(w))
			if waits := strings.Contains(addr, "attesa=arrivo"); waits != (c.want == dueText) {
				t.Fatalf("asks at %q", addr)
			}
			if c.want != dueText {
				return
			}
			if w := e.do(http.MethodGet, addr, nil, htmx); w.Header().Get("HX-Refresh") != "" {
				t.Fatal("loaded again with the row still due")
			}
			// The round searched it, nothing found: the row is due later.
			row.LastAt, row.NextAt = e.now, e.now.Add(6*time.Hour)
			if err := e.st.SaveSchedule(context.Background(), row); err != nil {
				t.Fatal(err)
			}
			if w := e.do(http.MethodGet, addr, nil, htmx); w.Header().Get("HX-Refresh") != "true" {
				t.Fatalf("HX-Refresh %q after the round, want true", w.Header().Get("HX-Refresh"))
			}
			mustContain(t, e.get(fmt.Sprintf("/richieste/%d/release", r.ID)), noneText)
		})
	}
}

// The tab of an item with no saved search, only a torrent added by hand,
// says the same while a search of the request runs; the page loads again
// when the item has its search.
func TestTabWithNoSearchSaysTheSearchRuns(t *testing.T) {
	e, client := newCancelEnv(t)
	rp := e.handReplacing(client, false)
	list := fmt.Sprintf("/richieste/%d/release", rp.r.ID)
	mustContain(t, e.get(list), "non c'è una ricerca salvata, qui ci sono solo i download scelti per lei")
	mustNotContain(t, e.get(list), runningText)

	if !e.srv.jobs.begin(rp.r.ID) {
		t.Fatal("a search already runs")
	}
	w := e.get(list)
	mustContain(t, w, runningText, "la ricerca di questa voce non è ancora salvata, per ora qui ci sono solo i download scelti per lei")
	mustNotContain(t, w, "non c'è una ricerca salvata", "Ricerca in corso…")
	addr, every := tabsOf(t, body(w))
	if every != "every 10s" || !strings.Contains(addr, "attesa=corso") {
		t.Fatalf("asks at %q, %s", addr, every)
	}
	if w := e.do(http.MethodGet, addr, nil, htmx); w.Header().Get("HX-Refresh") != "" {
		t.Fatal("loaded again with nothing new")
	}
	e.savedSearch(rp.r)
	if w := e.do(http.MethodGet, addr, nil, htmx); w.Header().Get("HX-Refresh") != "true" {
		t.Fatalf("the search of the item came: HX-Refresh %q, want true", w.Header().Get("HX-Refresh"))
	}
	e.srv.jobs.finish(rp.r.ID, true, "fatto")
}

// The search again of another entry (D51) is not a search of the open one.
func TestSearchAgainOfAnotherEntryIsNotComing(t *testing.T) {
	e := newEnv(t)
	if !e.srv.jobs.beginFor(1, &itemKey{3, 0}) {
		t.Fatal("a search already runs")
	}
	got, err := e.srv.searchComing(context.Background(), 1, itemKey{4, 0})
	if err != nil || got != "" {
		t.Errorf("another entry: %q, %v", got, err)
	}
	for _, k := range []itemKey{{3, 0}, {-1, -1}} {
		if got, _ := e.srv.searchComing(context.Background(), 1, k); got != comingRunning {
			t.Errorf("%v: %q, want %q", k, got, comingRunning)
		}
	}
	e.srv.jobs.finish(1, true, "fatto")
}
