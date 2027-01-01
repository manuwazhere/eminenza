package web

import (
	"math"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// The rows of the tabs (the filters of «Richieste», the choices of
// «Elimina», the tabs of the releases) are as far apart as the tabs in a
// row, on a computer and on a touch screen; on a touch screen the invisible
// extensions for the finger of two rows do not overlap. The same for the
// buttons that stack (.actions). Before, the rows were 12 px apart on a
// computer and 24 on a phone, the tabs 8 (R5, 29 November).
func TestRowsOfTabsAreAsFarApartAsTheTabs(t *testing.T) {
	e := newEnv(t)
	theme := body(e.get("/static/theme.css"))
	css := regexp.MustCompile(`(?s)/\*.*?\*/`).ReplaceAllString(body(e.get("/static/app.css")), "")
	coarse := css[strings.Index(css, "@media (pointer: coarse)"):]
	coarse = coarse[:strings.Index(coarse, "\n}")]

	for _, c := range []struct{ box, finger string }{{".tabs", ".tabs a::after"}, {".actions", ".actions .btn::after"}} {
		row, col := gapOf(t, theme, ruleOf(t, css, c.box))
		if v := lastDecl(coarse, c.box, "row-gap"); v != "" {
			row = pxOf(t, theme, v)
		}
		inset := lastDecl(coarse, c.finger, "inset")
		if inset == "" {
			t.Errorf("%s: no extension for the finger on a touch screen", c.finger)
			continue
		}
		ext := -pxOf(t, theme, strings.Fields(inset)[0])
		if ext <= 0 {
			t.Errorf("%s: the extension goes inwards: %s", c.finger, inset)
		}
		if 2*ext > row+0.01 {
			t.Errorf("%s: rows %.1f px apart, extensions of %.1f px each: the areas of two rows overlap", c.box, row, ext)
		}
		if c.box == ".tabs" && math.Abs(row-col) > 0.01 {
			t.Errorf(".tabs: rows %.1f px apart on a touch screen, tabs %.1f: not the same", row, col)
		}
	}
	// On a computer too: the gap of .tabs is one value, for the rows and the tabs.
	if row, col := gapOf(t, theme, ruleOf(t, css, ".tabs")); math.Abs(row-col) > 0.01 {
		t.Errorf(".tabs: rows %.1f px apart, tabs %.1f: not the same", row, col)
	}
}

// gapOf reads the gap of a rule, in px: rows and columns.
func gapOf(t *testing.T, theme, rule string) (row, col float64) {
	t.Helper()
	m := regexp.MustCompile(`(?:^|[;{\s])gap:\s*([^;}]+)`).FindStringSubmatch(rule)
	if m == nil {
		t.Fatalf("no gap in %s", rule)
	}
	f := strings.Fields(m[1])
	row = pxOf(t, theme, f[0])
	col = row
	if len(f) > 1 {
		col = pxOf(t, theme, f[1])
	}
	return row, col
}

// lastDecl is the value of prop in the last rule of css whose list of
// selectors has selector, "" when none sets it.
func lastDecl(css, selector, prop string) string {
	set := regexp.MustCompile(`(?:^|[;\s])` + regexp.QuoteMeta(prop) + `\s*:\s*([^;]+)`)
	v := ""
	for _, m := range regexp.MustCompile(`([^{}]+)\{([^{}]*)\}`).FindAllStringSubmatch(css, -1) {
		for _, one := range strings.Split(m[1], ",") {
			if strings.Join(strings.Fields(one), " ") != selector {
				continue
			}
			if d := set.FindStringSubmatch(m[2]); d != nil {
				v = strings.TrimSpace(d[1])
			}
		}
	}
	return v
}

// pxOf is a length in px (1rem = 16 px), a var(--name) taken from the theme.
func pxOf(t *testing.T, theme, v string) float64 {
	t.Helper()
	neg := strings.HasPrefix(v, "-")
	v = strings.TrimPrefix(v, "-")
	if m := regexp.MustCompile(`^var\((--[a-z0-9-]+)\)$`).FindStringSubmatch(v); m != nil {
		d := regexp.MustCompile(regexp.QuoteMeta(m[1]) + `:\s*([^;]+);`).FindStringSubmatch(theme)
		if d == nil {
			t.Fatalf("no %s in theme.css", m[1])
		}
		v = strings.TrimSpace(d[1])
	}
	var n float64
	var err error
	switch {
	case strings.HasSuffix(v, "rem"):
		n, err = strconv.ParseFloat(strings.TrimSuffix(v, "rem"), 64)
		n *= 16
	case strings.HasSuffix(v, "px"):
		n, err = strconv.ParseFloat(strings.TrimSuffix(v, "px"), 64)
	default:
		t.Fatalf("not a length in rem or px: %q", v)
	}
	if err != nil {
		t.Fatalf("length %q: %v", v, err)
	}
	if neg {
		n = -n
	}
	return n
}
