package web

import (
	"regexp"
	"testing"
)

// R20a: the legends of the boxes of the form of the seasons are one line
// high, with the box to tick or without, so that the top borders of the two
// boxes side by side are in one line (Safari at 1920, 30 November).
func TestLegendsOfTheBoxesAreOneHeight(t *testing.T) {
	e := newEnv(t)
	css := regexp.MustCompile(`(?s)/\*.*?\*/`).ReplaceAllString(body(e.get("/static/app.css")), "")
	for _, c := range []struct{ sel, prop, want string }{
		{".reqboxes > fieldset > legend", "display", "flex"},
		{".reqboxes > fieldset > legend", "align-items", "center"},
		{".reqboxes > fieldset > legend", "height", "1.5rem"},
	} {
		if v := lastDecl(css, c.sel, c.prop); v != c.want {
			t.Errorf("%s: %s %q, want %q", c.sel, c.prop, v, c.want)
		}
	}
}
