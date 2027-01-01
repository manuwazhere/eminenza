package web

import (
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"testing"
)

// R20e: the boxes of the pages of a plan and of a confirmation (and of
// every page with .notice or .planbox): a .notice has the room of a
// .planbox around it, not that of a paragraph; the first and the last line
// of a .planbox have the same room to its border; from 701 px they are as
// wide as the column of a title (--colw), not from one edge of the page to
// the other. The notice of «La voce ha già un download» starts with a
// capital letter.
func TestBoxesOfThePlansHaveOneRoomAndOneWidth(t *testing.T) {
	e := newEnv(t)
	css := regexp.MustCompile(`(?s)/\*.*?\*/`).ReplaceAllString(body(e.get("/static/app.css")), "")
	top, media := splitMedia(t, css)
	var desk string
	for _, m := range media {
		if m.query == "(min-width: 701px)" {
			desk += m.body
		}
	}
	for _, c := range []struct{ css, sel, prop, want string }{
		{top, ".notice", "margin", "var(--s3) 0"},
		{top, ".planbox", "margin", "var(--s3) 0"},
		{top, ".planbox > :first-child", "margin-top", "var(--s2)"},
		{top, ".planbox > :last-child", "margin-bottom", "var(--s2)"},
		{desk, "main .notice", "max-width", "var(--colw)"},
		{desk, "main .planbox", "max-width", "var(--colw)"},
	} {
		if v := lastDecl(c.css, c.sel, c.prop); v != c.want {
			t.Errorf("%s: %s %q, want %q", c.sel, c.prop, v, c.want)
		}
	}

	e.adopter.covered = true
	r := e.addMovie()
	e.savedSearch(r)
	w := e.post(fmt.Sprintf("/richieste/%d/release/scegli", r.ID), url.Values{"stagione": {"0"}, "episodio": {"0"}, "release": {"buona"}})
	mustStatus(t, w, http.StatusOK)
	mustContain(t, w, `<p class="notice">La voce ha già un download: Vecchio.Download (in download).</p>`)
}
