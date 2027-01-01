package web

import (
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/store"
)

// The cards of the library have no buttons at all: what is done with a title is
// done on its page (message 662). What is left: the poster with the badge, the
// title with its kind and year, the bar when it downloads.
func TestLibraryCardsHaveNoButtons(t *testing.T) {
	e := newEnv(t)
	e.addShow()
	e.addGrab(e.addMovie(), hash40("a"), store.GrabDownloading, .3)
	for _, page := range []string{"/richieste", "/richieste/griglia", "/richieste?filtro=in-corso"} {
		cards := reReqCard.FindAllString(body(e.get(page)), -1)
		if len(cards) == 0 {
			t.Fatalf("%s: no cards", page)
		}
		bars := 0
		for _, c := range cards {
			for _, part := range []string{"<button", "<form", "/elimina", "/release", "Cerca ora", `class="pstate`} {
				if strings.Contains(c, part) {
					t.Errorf("%s: a card has %q:\n%s", page, part, c)
				}
			}
			if n := strings.Count(c, "<a "); n != 1 || !strings.Contains(c, `<a class="cardlink" href="titolo/`) || !strings.Contains(c, `class="badge `) || !strings.Contains(c, `class="sub">`) {
				t.Errorf("%s: a card is not the link to its title with the badge:\n%s", page, c)
			}
			bars += strings.Count(c, `role="progressbar"`)
		}
		if bars != 1 {
			t.Errorf("%s: %d bars, want the one of the movie", page, bars)
		}
	}
}
