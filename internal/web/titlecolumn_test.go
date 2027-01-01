package web

import (
	"regexp"
	"strings"
	"testing"
)

// The column of the title goes under the width of its content when the
// window is narrow (R22a, 1 December). A track of a grid written 1fr does
// not go under the width of what is in it, so from a window of about 960 px
// the synopsis, the table, the buttons and the boxes came out of the right
// edge, 672 px wide in a column of 570: the track is minmax(0, 1fr), and
// whatever is as wide as the column (--colw) is also at most as wide as the
// room there is. The two boxes of the form of the seasons, which asked for
// room as they were, wrap one under the other when the column is too narrow
// for both.
func TestTitleColumnShrinksWithTheWindow(t *testing.T) {
	e := newEnv(t)
	css := regexp.MustCompile(`(?s)/\*.*?\*/`).ReplaceAllString(body(e.get("/static/app.css")), "")
	top, media := splitMedia(t, css)
	var desk string
	for _, m := range media {
		if m.query == "(min-width: 701px)" {
			desk += m.body
		}
	}

	// The track of the text, outside any @media (the phone has its own rule).
	if v := lastDecl(top, ".titlegrid", "grid-template-columns"); !strings.HasSuffix(v, " minmax(0, 1fr)") {
		t.Errorf(".titlegrid: grid-template-columns %q, want the track of the text as minmax(0, 1fr)", v)
	}

	// Whatever is given the width --colw, in any block, is also given
	// max-width: 100%, in that or in another.
	rules := regexp.MustCompile(`([^{}]+)\{([^{}]*)\}`).FindAllStringSubmatch(css, -1)
	n := 0
	for _, r := range rules {
		if !regexp.MustCompile(`(?:^|[;\s])width\s*:\s*var\(--colw\)`).MatchString(r[2]) {
			continue
		}
		for _, sel := range strings.Split(r[1], ",") {
			sel = strings.Join(strings.Fields(sel), " ")
			n++
			if v := lastDecl(css, sel, "max-width"); v != "100%" {
				t.Errorf("%s: width var(--colw) with max-width %q, want 100%%: it comes out of a narrower column", sel, v)
			}
		}
	}
	if n == 0 {
		t.Error("no rule with width: var(--colw) found: the test no longer looks at anything")
	}

	// The boxes of the form: wrapped, and each one never narrower than its list of seasons.
	if v := lastDecl(desk, ".reqboxes", "flex-wrap"); v != "wrap" {
		t.Errorf("@media (min-width: 701px) .reqboxes: flex-wrap %q, want wrap", v)
	}
	if v := lastDecl(desk, ".reqboxes > fieldset", "min-width"); v != "18rem" {
		t.Errorf("@media (min-width: 701px) .reqboxes > fieldset: min-width %q, want 18rem", v)
	}
}
