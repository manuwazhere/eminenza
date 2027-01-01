package web

import (
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// The pages use the whole width: no fixed maximum width for the content, the
// side margin of the page is the gutter of the header at every width, and a
// wider screen shows more posters per row (never bigger ones). The text keeps
// its size. The only column that keeps a width is the readable line of the
// text of a title (--colw), and the space beside it is used.
func TestPagesUseTheWholeWidth(t *testing.T) {
	e := newEnv(t)
	theme := body(e.get("/static/theme.css"))
	raw := body(e.get("/static/app.css"))
	css := regexp.MustCompile(`(?s)/\*.*?\*/`).ReplaceAllString(raw, "")
	themeCSS := regexp.MustCompile(`(?s)/\*.*?\*/`).ReplaceAllString(theme, "")

	// No cap of the content survives anywhere: no token, no use of one.
	for _, name := range []string{"--wide-max", "--content-max", "--title-max"} {
		if strings.Contains(themeCSS, name) || strings.Contains(css, name) {
			t.Errorf("%s is still there: the content has no maximum width", name)
		}
	}

	// The containers of the content have no max-width.
	for _, sel := range []string{"main", "main.home", "#avvisi", ".titlegrid", ".homebody", ".setsec"} {
		top, _ := splitMedia(t, css)
		if v := lastDecl(top, sel, "max-width"); v != "" && v != "none" {
			t.Errorf("%s: max-width %q, the content has the whole width", sel, v)
		}
	}

	// The margin of the content is the gutter of the header: the same variable, at every width.
	if v := lastDecl(css, ".top", "padding"); v != "var(--s1) var(--gutter)" {
		t.Errorf(".top padding %q: the header's gutter is no longer the variable", v)
	}
	for _, c := range []struct{ sel, want string }{
		{"main", "var(--s4) var(--gutter) var(--s6)"},
		{"#avvisi", "0 var(--gutter)"},
	} {
		if v := lastDecl(css, c.sel, "padding"); v != c.want {
			t.Errorf("%s padding %q, want %q (the header's gutter)", c.sel, v, c.want)
		}
	}
	if v := lastDecl(css, ".rowwrap", "--edge"); v != "var(--gutter)" {
		t.Errorf(".rowwrap --edge %q, want var(--gutter): rows start where the logo does", v)
	}
	if v := lastDecl(css, ".hero", "--text-left"); v != "var(--gutter)" {
		t.Errorf(".hero --text-left %q, want var(--gutter)", v)
	}
	if v := lastDecl(css, ".herotext", "padding"); !strings.Contains(v, "var(--gutter)") {
		t.Errorf(".herotext padding %q lacks the gutter", v)
	}
	if !strings.Contains(themeCSS, "--gutter: clamp(16px, 3vw, 56px);") {
		t.Error("the gutter of the header changed")
	}

	// A wider screen: one more poster for every step, up to 4000 px and more; the number never goes down.
	n := map[int]int{}
	for _, m := range regexp.MustCompile(`@media \(min-width: (\d+)px\) \{ \.rowwrap \{ --n: (\d+); \} \}`).FindAllStringSubmatch(css, -1) {
		w, _ := strconv.Atoi(m[1])
		k, _ := strconv.Atoi(m[2])
		n[w] = k
	}
	last, lastW := 0, 0
	for w := 481; w <= 4100; w++ {
		if k, ok := n[w]; ok {
			if k <= last {
				t.Errorf("n = %d from %d px does not grow (was %d from %d px)", k, w, last, lastW)
			}
			last, lastW = k, w
		}
	}
	if last < 20 || lastW < 3800 {
		t.Errorf("the rows stop growing at n = %d from %d px: a 4K screen shows more posters than that", last, lastW)
	}

	// The title page: from 1400 px the text keeps its column and «Dove guardarlo» sits beside it.
	_, media := splitMedia(t, css)
	var wide string
	for _, m := range media {
		if m.query == "(min-width: 1400px)" {
			wide += m.body
		}
	}
	if v := lastDecl(wide, ".titleinfo", "grid-template-columns"); v != "var(--colw) minmax(0, 1fr)" {
		t.Errorf("from 1400 px .titleinfo has columns %q, want the text column and the rest", v)
	}
	page := body(e.get("/titolo/movie/192"))
	if !regexp.MustCompile(`(?s)<div class="titleinfo">\s*<div class="titlemain">.*</div>\s*<section class="where"`).MatchString(page) {
		t.Error("«Dove guardarlo» is not the sibling of the text of the title inside .titleinfo")
	}
}
