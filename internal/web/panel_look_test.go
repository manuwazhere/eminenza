package web

import (
	"regexp"
	"strings"
	"testing"
)

// The panel of a request has no background, border or padding: its text
// starts where the synopsis does (R11b, 29 November). From 701 px the
// synopsis, the lines and the bar of the panel and the box of the table and
// the buttons have one width, --colw, defined once (R20c, 1 December); the
// last button, «Elimina tutto…», is on the right edge, so that the table of
// the seasons ends with it whatever the font.
func TestPanelHasNoBoxAndFitsItsButtons(t *testing.T) {
	e := newEnv(t)
	css := regexp.MustCompile(`(?s)/\*.*?\*/`).ReplaceAllString(body(e.get("/static/app.css")), "")
	for _, prop := range []string{"background", "border", "padding", "border-radius"} {
		if v := lastDecl(css, ".panel", prop); v != "" {
			t.Errorf(".panel: %s %q, want none", prop, v)
		}
	}
	for prop, want := range map[string]string{"width": "", "max-width": ""} {
		if v := lastDecl(css, ".panel", prop); v != want {
			t.Errorf(".panel: %s %q, want %q", prop, v, want)
		}
	}
	// One width from 701 px: the synopsis, the lines and the bar, the box of
	// the table and the buttons (R20c).
	for _, sel := range []string{".overview", ".panel > p", ".pfast > p", ".pfast > .dlbar"} {
		if v := lastDecl(css, sel, "max-width"); v != "var(--colw)" {
			t.Errorf("%s: max-width %q, want var(--colw)", sel, v)
		}
	}
	for prop, want := range map[string]string{"width": "var(--colw)", "max-width": "100%"} {
		if v := lastDecl(css, ".ptail", prop); v != want {
			t.Errorf(".ptail: %s %q, want %q", prop, v, want)
		}
	}
	if v := lastDecl(css, ".panel .actions > :last-child", "margin-left"); v != "auto" {
		t.Errorf("«Elimina tutto…» not on the right edge: margin-left %q", v)
	}
	if strings.Contains(css, "70ch") {
		t.Error("a width of 70ch is still there: the width of the column is --colw")
	}
	theme := body(e.get("/static/theme.css"))
	if n := strings.Count(theme, "--colw:"); n != 1 || !strings.Contains(theme, "--colw: 40rem;") {
		t.Errorf("--colw defined %d times in theme.css, want once at 40rem", n)
	}
	if strings.Contains(css, "--colw:") {
		t.Error("--colw defined again in app.css")
	}
	for _, sel := range []string{".panel > p", ".pfast > p", ".pfast > .dlbar"} {
		if v := lastDecl(css, sel, "contain"); v != "inline-size" {
			t.Errorf("%s: contain %q, want inline-size", sel, v)
		}
	}
	if v := lastDecl(css, ".seasons", "width"); v != "100%" {
		t.Errorf(".seasons: width %q, want 100%%", v)
	}
	// What the panel has is the line of the status, with «Dettagli», and its two parts (and the note of Prowlarr): the
	// status (.pfast: the paragraphs, the bar, the notes) and the box of the
	// table and the buttons (.ptail); the table and the buttons are in that box.
	r := e.addShow()
	panel := e.panelOf(r)
	inner := panel[strings.Index(panel, ">")+1 : strings.LastIndex(panel, "</section>")]
	if !regexp.MustCompile(`(?s)<div id="richiesta-tabella" class="ptail"[^>]*>\s*<table class="seasons">.*</table>.*<div class="actions">.*</div>\s*</div>\s*$`).MatchString(strings.TrimSpace(strings.Split(inner, `<p class="note">Prowlarr`)[0])) {
		t.Errorf("the table and the buttons are not in the box .ptail:\n%s", inner)
	}
	for _, m := range regexp.MustCompile(`(?m)^  <([a-z]+)([^>]*)>`).FindAllStringSubmatch(inner, -1) {
		switch tag, attrs := m[1], m[2]; {
		case tag == "p", tag == "div" && strings.Contains(attrs, `class="pline"`), tag == "div" && strings.Contains(attrs, `class="pmore"`), tag == "div" && strings.Contains(attrs, `class="ptail"`), tag == "div" && strings.Contains(attrs, `class="pfast"`), tag == "div" && strings.Contains(attrs, "dlbar"),
			tag == "table", tag == "div" && strings.Contains(attrs, `class="actions"`): // in .pfast and .ptail, checked above
		default:
			t.Errorf("the panel has a <%s%s> of its own: it would widen the panel", tag, attrs)
		}
	}
}
