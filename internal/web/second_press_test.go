package web

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/view"
)

// A confirmation pressed twice (a phone, where there is no window: the browser
// shows the answer to the second press) removes once, and the page the person
// reads does not say that nothing was done (review 669, D2). The fields are
// those of the page the server made.
func TestTheSecondPressOfAConfirmationDoesNotDenyTheFirst(t *testing.T) {
	t.Run("orfano", func(t *testing.T) {
		e, eng, _, hash, _ := orphanEnv(t)
		page := body(e.get("/orfani/" + hash + "/rimuovi"))
		mustContain(t, press(t, e, page, "Rimuovi"), "Orfano tolto")
		if ts, _ := eng.ListAll(t.Context()); len(ts) != 0 {
			t.Fatalf("still there: %v", ts)
		}
		if got := body(press(t, e, page, "Rimuovi")); strings.Contains(got, "niente è stato fatto") {
			t.Error("the torrent is gone and the second answer says «niente è stato fatto»")
		}
	})
	t.Run("download", func(t *testing.T) {
		f := &fakeDownloads{items: []view.DownloadItem{manual('b', "Altro.Film", "/dl/Altro", 1.5)}}
		e := dlEnv(t, f)
		page := body(e.get("/download/elimina?h=" + hashOf('b')))
		mustContain(t, press(t, e, page, "Elimina"), "Torrent eliminati")
		f.mu.Lock()
		f.items = nil // as the engine, which the fake client does not do
		f.mu.Unlock()
		if got := body(press(t, e, page, "Elimina")); strings.Contains(got, "niente è stato tolto") {
			t.Error("the torrent is gone and the second answer says «niente è stato tolto»")
		}
	})
}

// «Usa questa» confirmed twice: the release is sent once, and the second answer
// (the one a phone shows) says that it is done, not that the plan is over. Two
// presses together wait for the same outcome, and a failure is told to both.
func TestTheSecondConfirmationOfAReleaseTellsTheOutcomeOfTheFirst(t *testing.T) {
	for _, fails := range []bool{false, true} {
		e := newEnv(t)
		r := e.addMovie()
		e.savedSearch(r)
		w := e.post(fmt.Sprintf("/richieste/%d/release/scegli", r.ID), url.Values{"stagione": {"0"}, "episodio": {"0"}, "release": {"buona"}})
		mustStatus(t, w, http.StatusOK)
		page := body(w)
		if fails {
			e.adopter.adoptErr = requests.ErrAdoptChanged
		}
		answers := make(chan string, 2)
		for range 2 {
			go func() { answers <- body(press(t, e, page, "Sì, usa questa")) }()
		}
		one, two := <-answers, <-answers
		if _, _, n := e.adopter.counts(); n != 1 {
			t.Fatalf("adopted %d times", n)
		}
		for _, got := range []string{one, two} {
			if strings.Contains(got, "Il piano è scaduto") {
				t.Errorf("fails %v: the plan is said to be over:\n%s", fails, got)
			}
		}
		if all := one + two; !fails && (!strings.Contains(all, "Release inviata") || !strings.Contains(all, "Già fatto")) {
			t.Errorf("the answers:\n%s", all)
		} else if fails && strings.Contains(all, "Già fatto") {
			t.Errorf("a failure told as done:\n%s", all)
		}
		if fails { // tried again later: a new plan is needed, and the page says from where
			e.srv.plans.now = func() time.Time { return time.Now().Add(time.Minute) }
			mustContain(t, press(t, e, page, "Sì, usa questa"), "ricomincia dalla pagina della richiesta")
		}
	}
}
