package web

import (
	"context"
	"html"
	"strings"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/scheduler"
	"github.com/manuwazhere/eminenza/internal/store"
)

// The page of a title says who a release waits for and what is searched again.
func TestTheTitlePageSaysWhoIsWaitedFor(t *testing.T) {
	e := newEnv(t)
	film := e.addMovie()
	const waits = "Trovata solo sopra il limite. MagnetoDue non ha risposto: riprovo alle 21:40. Per prenderla subito scegli da «Release trovate»."
	ctx := context.Background()
	if err := e.st.SetItem(ctx, film.ID, 0, 0, store.StateNotFound, waits); err != nil {
		t.Fatal(err)
	}
	if err := e.st.SaveSchedule(ctx, store.Schedule{RequestID: film.ID, AnchorAt: time.Now(), LastAt: time.Now(), NextAt: time.Now().Add(48 * time.Hour), State: store.ScheduleActive,
		Kind: store.ScheduleLibrary, LastResult: scheduler.ResultLibraryRetry, LastNote: "In libreria in 2160p: cerco una versione più leggera"}); err != nil {
		t.Fatal(err)
	}
	body := html.UnescapeString(e.get("/titolo/movie/192").Body.String())
	for _, want := range []string{`<details class="details" id="dettagli">`, "<h3>Trovata solo sopra il limite</h3><p>MagnetoDue non ha risposto: riprovo alle 21:40. Per prenderla subito: <a href=\"richieste/1/release\">Release trovate</a>.</p>",
		"<h3>Cerco una versione più leggera</h3>", `<span class="waitdot" aria-hidden="true"></span><span class="sr">, qualcosa è in attesa</span>`, "In libreria in 2160p: cerco una versione più leggera il "} {
		if !strings.Contains(body, want) {
			t.Errorf("the page does not say %q", want)
		}
	}
}
