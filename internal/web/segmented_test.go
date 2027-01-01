package web

import (
	"regexp"
	"testing"
)

// The ring of the checked button of «Tutti · Film · Serie» follows the
// rounded corner of the box: the first and the last take the inner radius.
func TestSegmentedRingFollowsTheCorner(t *testing.T) {
	e := newEnv(t)
	css := regexp.MustCompile(`(?s)/\*.*?\*/`).ReplaceAllString(body(e.get("/static/app.css")), "")
	top, _ := splitMedia(t, css)
	inner := "calc(var(--radius-ctl) - 1px)"
	for _, c := range []struct{ sel, prop string }{
		{".segmented label:first-of-type", "border-top-left-radius"}, {".segmented label:first-of-type", "border-bottom-left-radius"},
		{".segmented label:last-of-type", "border-top-right-radius"}, {".segmented label:last-of-type", "border-bottom-right-radius"},
	} {
		if v := lastDecl(top, c.sel, c.prop); v != inner {
			t.Errorf("%s: %s %q, want %q", c.sel, c.prop, v, inner)
		}
	}
	if v := lastDecl(top, ".segmented", "overflow"); v != "hidden" {
		t.Errorf(".segmented overflow %q", v)
	}
}
