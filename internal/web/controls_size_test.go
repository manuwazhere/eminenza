package web

import (
	"regexp"
	"strings"
	"testing"
)

// The controls are 30 px high, and those with words (the fields, the
// search, the items of the gear menu, the buttons, the tabs, the chips)
// have 10 px at the sides, from one token; the two halves of a segmented
// control keep their 16 px. On a touch screen the finger still gets 44 px or more:
// the invisible extension of a control, and the transparent border of the
// search and of the menu of the order. Before, 33.6 px, 12 px (16 the
// buttons), and Download and Settings 30 px on their own (R7, 29 November).
func TestControlsAre30PxHighWith10PxAtTheSides(t *testing.T) {
	e := newEnv(t)
	theme := body(e.get("/static/theme.css"))
	raw := body(e.get("/static/app.css"))
	css := regexp.MustCompile(`(?s)/\*.*?\*/`).ReplaceAllString(raw, "")

	h := pxOf(t, theme, "var(--ctl-h)")
	if h != 30 {
		t.Errorf("--ctl-h is %.1f px, not 30", h)
	}
	if p := pxOf(t, theme, "var(--ctl-pad)"); p != 10 {
		t.Errorf("--ctl-pad is %.1f px, not 10", p)
	}
	// One height for every page: no box of app.css sets a height of its own for the controls in it.
	if strings.Contains(css, "--ctl-h:") {
		t.Error("app.css sets --ctl-h of its own (a page with lower or higher controls)")
	}
	if strings.Contains(css, "2.1rem") {
		t.Error("app.css has the height of before, 2.1rem, written by hand")
	}

	for _, sel := range []string{fieldsRule, ".search input", `.gearmenu [role="menuitem"]`, ".btn", ".btn.act", ".btn.small", ".tabs a", ".chip"} {
		if r := ruleOf(t, css, sel); !strings.Contains(r, "padding: 0 var(--ctl-pad)") {
			t.Errorf("%s has not the side padding of the controls: %s", sel, r)
		}
	}
	// Every rule that gives the buttons a padding, the one for a phone too, keeps their 10 px at the sides.
	for _, m := range regexp.MustCompile(`([^{}]+)\{([^{}]*)\}`).FindAllStringSubmatch(css, -1) {
		for _, one := range strings.Split(m[1], ",") {
			if one = strings.TrimSpace(one); one != ".btn" && one != ".btn.act" {
				continue
			}
			if d := regexp.MustCompile(`(?:^|[;\s])padding:\s*([^;}]+)`).FindStringSubmatch(m[2]); d != nil {
				if f := strings.Fields(d[1]); f[len(f)-1] != "var(--ctl-pad)" {
					t.Errorf("a rule gives %s %s at the sides: %s", one, f[len(f)-1], strings.TrimSpace(m[0]))
				}
			}
		}
	}
	for _, sel := range []string{".segbtn", ".segmented label"} {
		if r := ruleOf(t, css, sel); !strings.Contains(r, "padding: 0 var(--s4)") {
			t.Errorf("%s lost its 16 px at the sides: %s", sel, r)
		}
	}
	// No control of the height of the controls is left with the 12 or 16 px of before.
	for _, m := range regexp.MustCompile(`([^{}]+)\{([^{}]*)\}`).FindAllStringSubmatch(css, -1) {
		sel := strings.TrimSpace(m[1])
		if sel == ".segmented label" || sel == ".genres li" { // the genres keep their 12 px: as high as the controls since R18d, their look unchanged
			continue
		}
		if strings.Contains(m[2], "height: var(--ctl-h)") && regexp.MustCompile(`padding: 0 var\(--s[34]\)`).MatchString(m[2]) {
			t.Errorf("%s: 12 or 16 px at the sides", sel)
		}
	}

	coarse := css[strings.Index(css, "@media (pointer: coarse)"):]
	coarse = coarse[:strings.Index(coarse, "\n}")]
	// The search and the menu of the order: a transparent border above and below.
	for _, sel := range []string{".search input", ".orderbar select"} {
		grow := regexp.MustCompile(`^calc\(var\(--ctl-h\)\s*\+\s*([0-9.]+rem)\)$`).FindStringSubmatch(lastDecl(coarse, sel, "height"))
		if grow == nil {
			t.Errorf("%s on a touch screen does not grow from --ctl-h", sel)
			continue
		}
		if got := h + pxOf(t, theme, grow[1]); got < 44 {
			t.Errorf("%s on a touch screen is %.1f px for the finger, under 44", sel, got)
		}
	}
	// The extension of the controls; where rows are close, at least the 24 of WCAG 2.2.
	if ext := -pxOf(t, theme, strings.Fields(lastDecl(coarse, ".btn::after", "inset"))[0]); h+2*ext < 44 {
		t.Errorf("a button on a touch screen is %.1f px for the finger, under 44", h+2*ext)
	}
	for _, sel := range []string{".tabs a::after", ".actions .btn::after"} {
		if ext := -pxOf(t, theme, strings.Fields(lastDecl(coarse, sel, "inset"))[0]); h+2*ext < 24 {
			t.Errorf("%s: %.1f px for the finger, under 24", sel, h+2*ext)
		}
	}
}

// On a touch screen the search and the menu of the order have a transparent
// border above and below, for the finger: with the focus it stays
// transparent and the ring is a line inside, 2 px as on a computer (1 of
// border and 1 of shadow), not the border coloured, a halo of 7.2 px above
// and below (R14, 30 November).
func TestFieldsWithAFingerKeepTheirRingInside(t *testing.T) {
	e := newEnv(t)
	css := regexp.MustCompile(`(?s)/\*.*?\*/`).ReplaceAllString(body(e.get("/static/app.css")), "")
	coarse := css[strings.Index(css, "@media (pointer: coarse)"):]
	coarse = coarse[:strings.Index(coarse, "\n}")]
	for _, sel := range []string{".search input:focus-visible", ".orderbar select:focus-visible"} {
		if v := lastDecl(coarse, sel, "border-color"); v != "transparent" {
			t.Errorf("%s on a touch screen: border-color %q, want transparent", sel, v)
		}
		if v := lastDecl(coarse, sel, "box-shadow"); v != "inset 0 0 0 2px var(--accent-text)" {
			t.Errorf("%s on a touch screen: box-shadow %q, want inset 0 0 0 2px var(--accent-text)", sel, v)
		}
	}
	// The rule of the fields with the focus is the general one, before the
	// block for a finger: the block wins with the same specificity.
	general := strings.Index(css, `:is(select, input[type="text"]`)
	if general < 0 || general > strings.Index(css, "@media (pointer: coarse)") {
		t.Error("the general rule of the focus of the fields is not before the block for a finger")
	}
}

// The text of every control is half a pixel up within its 30 px (R13, 30
// November: Safari drew it about 1 px low after R7): 1 px of padding at the
// bottom (--ctl-lift), the height fixed. Every rule that gives a control a
// padding gives it the lift after it, so that no later rule takes it away;
// the box of a file is centred by its line height and has none. The heights
// are those of TestControlsAre30PxHighWith10PxAtTheSides.
func TestControlTextIsLiftedHalfAPixel(t *testing.T) {
	e := newEnv(t)
	theme := body(e.get("/static/theme.css"))
	css := regexp.MustCompile(`(?s)/\*.*?\*/`).ReplaceAllString(body(e.get("/static/app.css")), "")
	if p := pxOf(t, theme, "var(--ctl-lift)"); p != 1 {
		t.Errorf("--ctl-lift is %.1f px, not 1", p)
	}
	control := regexp.MustCompile(`(^|[\s>])(\.btn(\.[a-z-]+)*|\.chip|\.tabs a|\.dltabs a|\.menu a|\.segbtn|\.segmented label|\.gearmenu \[role="menuitem"\]|input(\[type="(text|number|search|url)"\])?|select)$`)
	short := regexp.MustCompile(`(?:^|[;\s])padding\s*:`)
	lift := regexp.MustCompile(`(?:^|[;\s])padding-bottom\s*:\s*([^;]+)`)
	seen := map[string]bool{}
	for _, m := range regexp.MustCompile(`([^{}]+)\{([^{}]*)\}`).FindAllStringSubmatch(css, -1) {
		sel, decl := strings.Join(strings.Fields(m[1]), " "), m[2]
		loc := short.FindStringIndex(decl)
		if loc == nil {
			continue
		}
		var controls []string
		for _, one := range strings.Split(sel, ",") {
			if one = strings.TrimSpace(one); control.MatchString(one) {
				controls = append(controls, one)
			}
		}
		if len(controls) == 0 {
			continue
		}
		for _, c := range controls {
			seen[c] = true
		}
		l := lift.FindStringSubmatchIndex(decl)
		if l == nil || l[0] < loc[0] || !strings.Contains(decl[l[2]:l[3]], "var(--ctl-lift)") {
			t.Errorf("%s: a padding without the lift of the text after it", sel)
		}
	}
	for _, want := range []string{".btn", ".btn.small", ".btn.big", ".btn.act", ".chip", ".tabs a", ".menu a", ".segbtn", ".segmented label", `.gearmenu [role="menuitem"]`, ".search input", "select"} {
		if !seen[want] {
			t.Errorf("no rule with a padding for %s: the test does not see it", want)
		}
	}
	// The box of a file keeps no padding: its line height centres it.
	if v := lastDecl(css, `input[type="file"]`, "padding"); v != "0" {
		t.Errorf(`input[type="file"]: padding %q, want 0`, v)
	}
}

// With a finger the text of the controls is 1 px lower than with a mouse
// (R18f, 30 November: on Brave and Internet Samsung it sat about 1 px high
// after R13): the pixel of padding moves from the bottom to the top, the
// height stays. Every rule that lifts the text with --ctl-lift drops it with
// --ctl-drop, so that the two variables of the theme decide it.
func TestControlTextDropsWithAFinger(t *testing.T) {
	e := newEnv(t)
	theme := regexp.MustCompile(`(?s)/\*.*?\*/`).ReplaceAllString(body(e.get("/static/theme.css")), "")
	css := regexp.MustCompile(`(?s)/\*.*?\*/`).ReplaceAllString(body(e.get("/static/app.css")), "")
	if p := pxOf(t, theme, "var(--ctl-drop)"); p != 0 {
		t.Errorf("--ctl-drop is %.1f px with a mouse, not 0", p)
	}
	i := strings.Index(theme, "@media (pointer: coarse)")
	if i < 0 {
		t.Fatal("no @media (pointer: coarse) in theme.css")
	}
	coarse := theme[i:]
	if !regexp.MustCompile(`:root\s*\{\s*--ctl-lift:\s*0px;\s*--ctl-drop:\s*1px;\s*\}`).MatchString(coarse) {
		t.Errorf("with a finger --ctl-lift is not 0 and --ctl-drop not 1px:\n%s", coarse)
	}
	lifts, drops := 0, 0
	for _, m := range regexp.MustCompile(`([^{}]+)\{([^{}]*)\}`).FindAllStringSubmatch(css, -1) {
		sel, decl := strings.TrimSpace(m[1]), m[2]
		l := strings.Index(decl, "var(--ctl-lift)")
		if l < 0 {
			continue
		}
		lifts++
		d := strings.Index(decl, "var(--ctl-drop)")
		if d < l {
			t.Errorf("%s: the lift without the drop after it", sel)
			continue
		}
		drops++
		if strings.Contains(decl, "calc(.65rem + var(--ctl-lift))") && !strings.Contains(decl, "padding-top: calc(.65rem + var(--ctl-drop))") {
			t.Errorf("%s: the drop of the buttons of a phone is not .65rem + --ctl-drop", sel)
		}
	}
	if lifts < 17 || drops != lifts {
		t.Errorf("%d rules lift the text and %d drop it, want the 17 of the controls, the genres and the frame of the status", lifts, drops)
	}
	for _, sel := range []string{".btn.small", ".genres li", ".genres a", ".chip", ".search input"} {
		if v := lastDecl(css, sel, "padding-top"); v != "var(--ctl-drop)" {
			t.Errorf("%s: padding-top %q, want var(--ctl-drop)", sel, v)
		}
	}
}
