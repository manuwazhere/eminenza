package web

import (
	"regexp"
	"strings"
	"testing"
)

// A poster of a row (and a face of the cast) is as wide as one of the grids
// from 701 px, the same on the same screen; the phone keeps the scale by width.
func TestRowPostersAreAsWideAsTheGrid(t *testing.T) {
	e := newEnv(t)
	css := regexp.MustCompile(`(?s)/\*.*?\*/`).ReplaceAllString(body(e.get("/static/app.css")), "")
	top, media := splitMedia(t, css)
	var desk string
	for _, m := range media {
		if m.query == "(min-width: 701px)" {
			desk += m.body
		}
	}
	if v := lastDecl(desk, ".row > li", "width"); v != "clamp(150px, 11vw, 220px)" {
		t.Errorf("desktop .row > li: width %q, want the one of the grid", v)
	}
	if v := lastDecl(top, ".grid", "grid-template-columns"); !strings.Contains(v, "clamp(150px, 11vw, 220px)") {
		t.Errorf(".grid lost its clamp: %q", v)
	}
	if v := lastDecl(top, ".row > li", "width"); !strings.Contains(v, "var(--n)") {
		t.Errorf("the phone's .row > li: width %q, want the scale by --n", v)
	}
	// the cast is a row of the same kind
	if p := body(e.get("/titolo/movie/192")); !strings.Contains(p, `<ul class="row rowscroll" id="cast-row">`) || !strings.Contains(p, `<li class="person">`) {
		t.Error("the cast is no longer a .row of li")
	}
}
