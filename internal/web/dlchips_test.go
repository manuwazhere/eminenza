package web

import (
	"regexp"
	"strings"
	"testing"
)

// R20f: the row of the filters of the Download section scrolls, so it
// clips what is outside it: it has 4 px of room above and below, taken back
// by its margin, so that the border of a chip is never cut and the ring of
// the focus is drawn outside the chip; the ✕ of the chip of a request has a
// thin space before it.
func TestTheRowOfTheFiltersDoesNotCutTheChips(t *testing.T) {
	e := newEnv(t)
	css := regexp.MustCompile(`(?s)/\*.*?\*/`).ReplaceAllString(body(e.get("/static/app.css")), "")
	for _, c := range []struct{ sel, prop, want string }{
		{".dltools .dlfilters .genrechips", "padding-block", "4px"},
		{".dltools .dlfilters .genrechips", "margin-block", "-4px"},
		{`.reqchip > span[aria-hidden="true"]`, "margin-left", ".2em"},
	} {
		if v := lastDecl(css, c.sel, c.prop); v != c.want {
			t.Errorf("%s: %s %q, want %q", c.sel, c.prop, v, c.want)
		}
	}
	if strings.Contains(css, ".dltools .dlfilters .chip:focus-visible") {
		t.Error("the ring of the focus is still drawn inside the chip")
	}
}
