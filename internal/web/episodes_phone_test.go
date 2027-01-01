package web

import (
	"regexp"
	"testing"
)

// On a phone the episodes of every season have a line for the title and one
// for the date and the button, with files or without: beside them a title was
// broken inside its words. The card of a show is never wider than the page
// (message 687; the browser checks are s687d.mjs).
func TestTheEpisodesOfAPhoneHaveALineForTheTitle(t *testing.T) {
	e := newEnv(t)
	css := regexp.MustCompile(`(?s)/\*.*?\*/`).ReplaceAllString(body(e.get("/static/app.css")), "")
	top, media := splitMedia(t, css)
	phone, narrow := "", ""
	for _, m := range media {
		switch m.query {
		case "(max-width: 700px)":
			phone += m.body
		case "(max-width: 340px)":
			narrow += m.body
		}
	}
	for _, c := range []struct{ where, css, sel, prop, want string }{
		{"wide", top, ".eps li", "grid-template-columns", "minmax(0, 1fr) 6.5rem var(--epact, var(--epsearch, 7.5rem))"},
		{"phone", phone, ".eps li", "grid-template-columns", "minmax(0, 1fr) auto"},
		{"phone", phone, ".eps .epwho", "grid-column", "1 / -1"},
		{"phone", phone, ".eps .epwho", "flex-wrap", "wrap"}, // the state goes under a title that needs the line
		{"phone", phone, ".eps .epwho > .epname", "flex", "1 1 27ch"},
		{"phone", phone, ".eps .epwho > .epgo", "flex", "1 1 37ch"},
		{"phone", phone, ".seasonrow .del:has(.btn + .btn) .btn", "margin-block", "var(--s1)"}, // «Elimina» under «Scegli…», not against it
		{"phone", phone, ".titlegrid", "grid-template-columns", "minmax(0, 1fr)"},              // a table never widens the card
		{"narrow", narrow, `html[data-theme="terminale"] .seasons`, "font-size", ".75rem"},
	} {
		if v := lastDecl(c.css, c.sel, c.prop); v != c.want {
			t.Errorf("%s: %s { %s: %q }, want %q", c.where, c.sel, c.prop, v, c.want)
		}
	}
}
