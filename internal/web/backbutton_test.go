package web

import (
	"fmt"
	"regexp"
	"strings"
	"testing"
)

// In «Release trovate» the way back to the request is a secondary button,
// «← Torna alla richiesta», on the line of the name of the title (R18h, 30
// November); the address it has is the page of the title.
func TestReleasesHaveAButtonBackToTheRequest(t *testing.T) {
	e := newEnv(t)
	r := e.addMovie()
	page := body(e.get(fmt.Sprintf("/richieste/%d/release", r.ID)))
	m := regexp.MustCompile(`<p class="lead backrow">Il nome della rosa \(1986\) <a class="btn act" href="([^"]+)">← Torna alla richiesta</a></p>`).FindStringSubmatch(page)
	if m == nil {
		t.Fatalf("no button back to the request on the line of the name:\n%s", page)
	}
	mustStatus(t, e.get("/"+m[1]), 200)
	if !strings.Contains(m[1], "titolo/movie/192") {
		t.Errorf("the button goes to %q, want the page of the title", m[1])
	}
	if strings.Contains(page, ">torna alla richiesta<") {
		t.Error("the link of words is still there")
	}
	css := regexp.MustCompile(`(?s)/\*.*?\*/`).ReplaceAllString(body(e.get("/static/app.css")), "")
	for prop, want := range map[string]string{"display": "flex", "flex-wrap": "wrap", "align-items": "center"} {
		if v := lastDecl(css, ".backrow", prop); v != want {
			t.Errorf(".backrow: %s %q, want %q", prop, v, want)
		}
	}
}
