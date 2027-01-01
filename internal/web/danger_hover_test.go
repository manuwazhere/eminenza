package web

import (
	"regexp"
	"strings"
	"testing"
)

// The border of a red button lights up under the mouse. .btn.danger-outline weighs as much as
// .btn:hover and comes after it, so at rest it won always: here the cascade is worked out, by
// weight and then by order, over every rule that gives a border to a button with these classes.
func TestDangerButtonsLightUpUnderTheMouse(t *testing.T) {
	e := newEnv(t)
	css := regexp.MustCompile(`(?s)/\*.*?\*/`).ReplaceAllString(body(e.get("/static/app.css")), "")
	rules := regexp.MustCompile(`([^{}]+)\{([^{}]*)\}`).FindAllStringSubmatch(css, -1)
	border := regexp.MustCompile(`(?:^|;)\s*border-color:\s*([^;]+?)\s*(?:;|$)`)
	part := regexp.MustCompile(`:not\([^)]*\)|\.[\w-]+|:[\w-]+|\[[^\]]*\]`)
	won := func(class string, hover, disabled bool) string {
		best, out := -1, ""
		for _, r := range rules {
			b := border.FindStringSubmatch(r[2])
			if b == nil {
				continue
			}
		selectors:
			for _, sel := range strings.Split(r[1], ",") {
				sel = strings.TrimSpace(sel)
				if !strings.HasPrefix(sel, ".btn") || strings.ContainsAny(sel, " >+~") {
					continue
				}
				parts := part.FindAllString(sel, -1)
				for _, p := range parts {
					switch {
					case p == ".btn", p == "."+class, p == ":hover" && hover, p == "[disabled]" && disabled, p == ":not([disabled])" && !disabled:
					default:
						continue selectors
					}
				}
				if len(parts) >= best {
					best, out = len(parts), b[1]
				}
			}
		}
		return out
	}
	for class, want := range map[string]string{"danger-outline": "var(--bad)", "danger": "var(--text)"} {
		rest := won(class, false, false)
		if rest == "" || rest == want {
			t.Errorf(".%s at rest has the border %q", class, rest)
		}
		if got := won(class, true, false); got != want {
			t.Errorf(".%s under the mouse has the border %q, want %q", class, got, want)
		}
		if got := won(class, true, true); got != rest {
			t.Errorf(".%s switched off lights up: %q, at rest %q", class, got, rest)
		}
	}
	// Only with a mouse: a finger leaves the hover on the button it touched.
	for _, class := range []string{"danger-outline", "danger"} {
		if !regexp.MustCompile(`@media \(hover: hover\) \{[^@]*\.btn\.` + class + `:hover:not\(\[disabled\]\) \{`).MatchString(css) {
			t.Errorf(".%s:hover is not inside @media (hover: hover)", class)
		}
	}
}
