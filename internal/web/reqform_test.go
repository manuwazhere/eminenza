package web

import (
	"regexp"
	"strings"
	"testing"
)

// The form of the seasons on the page of a title (R18c, 30 November): the
// seasons to add and «Segui la serie» in two boxes of one style, side by
// side and as wide as each other from 701 px, together as wide as the panel
// (--colw, R20c), one alone as wide too; under 701 px one under the
// other. Then «Richiedi» and, in the same line, the summary as plain grey
// words; the summary of the other pages keeps its box.
func TestFormOfTheSeasonsInTwoBoxes(t *testing.T) {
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
		{top, ".reqboxes", "display", "flex"},
		{top, ".reqboxes", "flex-direction", "column"},
		{top, ".reqboxes > fieldset", "margin", "0"},
		{desk, ".reqboxes", "flex-direction", "row"},
		{desk, ".reqboxes", "max-width", "var(--colw)"},
		{desk, ".reqboxes > fieldset", "flex", "1 1 0"},
		{desk, ".reqboxes > fieldset:only-child", "flex", ""}, // one box alone is as wide as two (R20c)
		{top, ".reqsend", "display", "flex"},
		{top, ".reqsend", "flex-wrap", "wrap"},
		{top, ".reqsend", "align-items", "center"},
		{top, "#stagioni .summary", "border", "0"},
		{top, "#stagioni .summary", "background", "none"},
		{top, "#stagioni .summary", "padding", "0"},
		{top, "#stagioni .summary", "color", "var(--muted)"},
		{top, ".summary", "margin", "0 0 var(--s3)"},         // the other pages: as R11c
		{top, ".reqform fieldset.seasonsbox", "border", "0"}, // «Quali stagioni vuoi?» on the left, with no box around it
		{top, ".reqform fieldset.seasonsbox", "padding", "0"},
		{top, ".seasonsbox .selectall", "margin-left", "0"},
	} {
		if v := lastDecl(c.css, c.sel, c.prop); v != c.want {
			t.Errorf("%s: %s %q, want %q", c.sel, c.prop, v, c.want)
		}
	}
	if v := lastDecl(top, ".notice", "padding"); v != "calc(var(--ctl-drop) + var(--notice-gap)) var(--ctl-pad) calc(var(--ctl-lift) + var(--notice-gap))" {
		t.Errorf("the notices changed: padding %q", v)
	}
	if v := lastDecl(top, ".summary", "padding"); v != "var(--s1) var(--s3)" {
		t.Errorf(".summary and the boxes of the other pages changed: padding %q", v)
	}

	// The markup: the two boxes in .reqboxes, the seasons first (the script
	// takes the first fieldset for the list), the button «Segui le future
	// stagioni» after them, then «Richiedi» before the summary.
	e.overSeason1()
	e.twoSeasonsOut()
	page := body(e.get("/titolo/tv/1400"))
	form := page[strings.Index(page, `id="stagioni"`):]
	form = form[:strings.Index(form, "</form>")]
	re := regexp.MustCompile(`(?s)<div class="reqboxes">\s*<fieldset class="seasonsbox">\s*<legend>[^<]*</legend>.*?</fieldset>\s*<div class="follow">\s*<p class="followacts"><button class="btn followtoggle" type="button"[^>]*>Segui le future stagioni</button></p>.*?</div>\s*</div>\s*\s*<div class="reqsend">\s*<button class="btn primary big" type="submit">Richiedi</button>\s*<p id="riepilogo" class="summary" aria-live="polite">`)
	if !re.MatchString(form) {
		t.Errorf("the form of the seasons:\n%s", form)
	}
	if strings.Contains(form, `<fieldset class="follow`) {
		t.Error("«Segui la serie» is still a box of its own")
	}
}

// R20i: from 701 px the line of «Richiedi» (the button, the summary and
// «Hai già il torrent?») stops at --colw, the edge of the synopsis, the
// panel and the boxes; under 701 px the rule of the phone stays.
func TestLineOfRichiediStopsAtTheColumn(t *testing.T) {
	e := newEnv(t)
	css := regexp.MustCompile(`(?s)/\*.*?\*/`).ReplaceAllString(body(e.get("/static/app.css")), "")
	top, media := splitMedia(t, css)
	var desk string
	for _, m := range media {
		if m.query == "(min-width: 701px)" {
			desk += m.body
		}
	}
	if v := lastDecl(desk, ".reqsend", "max-width"); v != "var(--colw)" {
		t.Errorf("@media (min-width: 701px) .reqsend: max-width %q, want var(--colw)", v)
	}
	for _, sel := range []string{".reqsend", "#stagioni .summary", ".reqsend .torrentnote"} {
		for _, prop := range []string{"width", "max-width", "white-space"} {
			if v := lastDecl(top, sel, prop); v != "" {
				t.Errorf("%s: %s %q outside @media (min-width: 701px): the phone keeps its rule", sel, prop, v)
			}
		}
	}
	if v := lastDecl(top, ".reqsend", "flex-wrap"); v != "wrap" {
		t.Errorf(".reqsend: flex-wrap %q, want wrap: a long summary goes to a line of its own", v)
	}
	// The markup: the summary and the line of the torrent in .reqsend.
	page := body(e.get("/titolo/tv/1399"))
	send := page[strings.Index(page, `<div class="reqsend">`):]
	send = send[:strings.Index(send, "</div>")]
	for _, want := range []string{`<p id="riepilogo" class="summary"`, `<p class="note torrentnote">`} {
		if !strings.Contains(send, want) {
			t.Errorf("no %s in the line of «Richiedi»:\n%s", want, send)
		}
	}
}

// The grid of the posters (9 December): the minimum column grows with the
// width of the screen, so a big screen gets bigger posters and not only more
// of them; the phone keeps its 120 px.
func TestPosterGridScalesWithTheScreen(t *testing.T) {
	e := newEnv(t)
	css := regexp.MustCompile(`(?s)/\*.*?\*/`).ReplaceAllString(body(e.get("/static/app.css")), "")
	top, media := splitMedia(t, css)
	if v := lastDecl(top, ".grid", "grid-template-columns"); v != "repeat(auto-fill, minmax(clamp(150px, 11vw, 220px), 1fr))" {
		t.Errorf(".grid: grid-template-columns %q, want a minimum column of clamp(150px, 11vw, 220px)", v)
	}
	var phone string
	for _, m := range media {
		if m.query == "(max-width: 700px)" {
			phone += m.body
		}
	}
	if v := lastDecl(phone, ".grid", "grid-template-columns"); v != "repeat(auto-fill, minmax(120px, 1fr))" {
		t.Errorf("phone .grid: grid-template-columns %q, want repeat(auto-fill, minmax(120px, 1fr))", v)
	}
}
