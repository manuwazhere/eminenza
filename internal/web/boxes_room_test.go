package web

import (
	"regexp"
	"strings"
	"testing"
)

// Less room in the boxes and in the form of the seasons (R11c, 30 November):
// the boxes 4 px above and below and 12 at the sides, the form and its
// blocks 12 px apart, the rows of «Aggiungi altre stagioni» closer; on the
// page of a title, on a computer, the seasons to add and their summary as
// wide as what they say.
func TestBoxesAndTheFormOfTheSeasonsAreCompact(t *testing.T) {
	e := newEnv(t)
	css := regexp.MustCompile(`(?s)/\*.*?\*/`).ReplaceAllString(body(e.get("/static/app.css")), "")
	top, media := splitMedia(t, css)
	for _, c := range []struct{ sel, prop, want string }{
		{".notice", "padding", "calc(var(--ctl-drop) + var(--notice-gap)) var(--ctl-pad) calc(var(--ctl-lift) + var(--notice-gap))"}, // as high as a control with one line
		{".summary", "padding", "var(--s1) var(--s3)"},
		{".planbox", "padding", "var(--s1) var(--s3)"},
		{".planbox", "margin", "var(--s3) 0"},
		{".planbox", "padding-bottom", ""},
		{".planbox p", "margin-block", "var(--s3)"},
		{".planbox h3", "margin-block", "var(--s3)"},
		{".planbox h2", "margin-block", "var(--s3)"},
		{".summary", "margin", "0 0 var(--s3)"},
		{".reqform", "margin", "var(--s3) 0"},
		{".reqform fieldset", "padding", "var(--s2) var(--s3)"},
		{".reqform fieldset", "margin", "0 0 var(--s3)"},
		{".reqform .follow", "margin", "0"},
		{".seasonlist", "margin", "var(--s1) 0 0 1.4rem"},
		{".seasonlist > summary", "padding", "0"},
		{".seasonpick", "margin", "0 0 var(--s1) 1.4rem"},
	} {
		if v := lastDecl(top, c.sel, c.prop); v != c.want {
			t.Errorf("%s: %s %q, want %q", c.sel, c.prop, v, c.want)
		}
	}
	var desk string
	for _, m := range media {
		if m.query == "(min-width: 701px)" {
			desk += m.body
		}
	}
	_ = desk // the width of the form of the seasons is R18c's (TestFormOfTheSeasonsInTwoBoxes)
	// The form of the seasons is the one of the page of a title.
	page := body(e.get("/titolo/tv/87108"))
	if !strings.Contains(page, `<form class="reqform" id="stagioni"`) || !regexp.MustCompile(`(?s)id="stagioni".*?<fieldset class="seasonsbox">.*?<p id="riepilogo" class="summary"`).MatchString(page) {
		t.Error("the form of the seasons is not #stagioni with its fieldset and its summary")
	}
}
