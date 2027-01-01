package web

import (
	"regexp"
	"strings"
	"testing"
)

// R21c: the picture of the page of a title starts from its top (the heads),
// on a phone too. From 701 px it fills the window and stays still, the page
// scrolling over it (an element fixed behind the page, not
// background-attachment), with a veil darker where the words are: .35 at the
// top, .70 from 32% of the height, .75 from 60%, the picture at .5. Under
// 701 px the band of before, at the top of the page.
func TestBackdropStaysStillFromTheColumnWidth(t *testing.T) {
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
		{top, ".backdrop img", "object-position", "center top"},
		{top, ".backdrop img", "opacity", ".28"},
		{top, ".backdrop", "position", "absolute"},
		{desk, ".backdrop", "position", "fixed"},
		{desk, ".backdrop", "inset", "0"},
		{desk, ".backdrop", "height", "auto"},
		{desk, ".backdrop", "pointer-events", "none"},
		{desk, ".backdrop img", "opacity", ".5"},
	} {
		if v := lastDecl(c.css, c.sel, c.prop); v != c.want {
			t.Errorf("%s: %s %q, want %q", c.sel, c.prop, v, c.want)
		}
	}
	veil := strings.Join(strings.Fields(lastDecl(desk, ".backdrop::after", "background")), " ")
	for _, stop := range []string{"var(--bg) 35%, transparent) 0", "var(--bg) 70%, transparent) 32%", "var(--bg) 75%, transparent) 60%", "var(--bg) 75%, transparent) 100%"} {
		if !strings.Contains(veil, stop) {
			t.Errorf("the veil %q has no stop %q", veil, stop)
		}
	}
	if strings.Contains(css, "background-attachment") {
		t.Error("background-attachment: the picture stays still as an element fixed behind the page")
	}
	for _, m := range media {
		if m.query != "(min-width: 701px)" && strings.Contains(m.body, "fixed") && strings.Contains(m.body, ".backdrop") {
			t.Errorf("@media %s: the picture fixed outside (min-width: 701px)", m.query)
		}
	}
}
