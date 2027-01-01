package web

import (
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// On a computer every service of «Dove guardarlo in Italia» has its name
// above its offers, both beside the logo and within its 36 px, so that more
// services fit in a row; from 1188 px up the services go in the rows of
// view.LayOutWhere (TestServicesInRowsOf4And3FromTheLimit); on a phone (up to
// 700 px) nothing changes: name and offers side by side, no rule of
// .providers for it. The space between the services stays the same (R8, 29
// November).
func TestProvidersStackNameAndOffersOnAComputer(t *testing.T) {
	e := newEnv(t)
	theme := body(e.get("/static/theme.css"))
	css := regexp.MustCompile(`(?s)/\*.*?\*/`).ReplaceAllString(body(e.get("/static/app.css")), "")
	top, media := splitMedia(t, css)

	// The logo is 36 px high and comes first, then the name, then the offers.
	page := body(e.get("/titolo/movie/192"))
	if !regexp.MustCompile(`<ul class="providers"><li[^>]*><img [^>]*width="36" height="36"[^>]*><span class="ptext"><span class="pname2">[^<]*</span> <span class="offers">[^<]*</span></span></li>`).MatchString(page) {
		t.Fatal("the markup of a service is not a logo of 36 px, the name and the offers")
	}

	// A phone: the rules outside any @media are those of before.
	if v := lastDecl(top, ".providers li", "display"); v != "flex" {
		t.Errorf(".providers li outside @media: display %q, want flex (side by side)", v)
	}
	if v := lastDecl(top, ".providers", "gap"); v != "var(--s3) var(--s5)" {
		t.Errorf(".providers: gap %q, want var(--s3) var(--s5)", v)
	}
	var desk string
	for _, m := range media {
		if !strings.Contains(m.body, ".providers") {
			continue
		}
		switch m.query {
		case "(min-width: 701px)":
			desk += m.body
		case rowsQuery:
		default:
			t.Errorf("a rule of .providers inside @media %s: only (min-width: 701px) and %s may have one", m.query, rowsQuery)
		}
	}
	if desk == "" {
		t.Fatal("no rule of .providers inside @media (min-width: 701px)")
	}

	// A computer: a grid, the logo over two rows, name and offers in the second column, the name at the bottom of its row, the offers at the top.
	for _, c := range []struct{ sel, prop, want string }{
		{".providers li", "display", "grid"},
		{".providers li", "grid-template-columns", "auto auto"},
		{".providers li", "column-gap", "var(--s2)"}, // the gap of before between the logo and the text
		{".providers li", "row-gap", "0"},
		{".providers li img", "grid-row", "1 / span 2"},
		{".providers .pname2", "grid-column", "2"},
		{".providers .pname2", "align-self", "end"},
		{".providers .offers", "grid-column", "2"},
		{".providers .offers", "align-self", "start"},
	} {
		if v := lastDecl(desk, c.sel, c.prop); v != c.want {
			t.Errorf("@media (min-width: 701px) %s: %s %q, want %q", c.sel, c.prop, v, c.want)
		}
	}
	if v := lastDecl(desk, ".providers", "gap"); v != "" {
		t.Errorf("@media (min-width: 701px) .providers: gap %q, the space between the services must stay that of the phone", v)
	}

	// The two lines stay within the 36 px of the logo: the name at the size of the text, the offers at theirs.
	lh, err := strconv.ParseFloat(lastDecl(desk, ".providers li", "line-height"), 64)
	if err != nil {
		t.Fatalf("@media (min-width: 701px) .providers li: line-height not a number: %v", err)
	}
	name := 16.0
	if v := lastDecl(top, ".providers .pname2", "font-size"); v != "" {
		name = pxOf(t, theme, v)
	}
	offers := pxOf(t, theme, lastDecl(top, ".providers .offers", "font-size"))
	if h := (name + offers) * lh; h > 36 {
		t.Errorf("name %.1f px and offers %.1f px at line-height %g: %.1f px, more than the 36 px of the logo", name, offers, lh, h)
	}
}

// rowsQuery is where the rows of view.LayOutWhere begin: the width of the
// window from which four services as wide as «Amazon Prime Video» with two
// offers fit in a row of the title page, measured in Chromium with Roboto (29
// November: 195.2 px each, a list of 852.7 px; 852.75 at 1188 px, 851.8 at
// 1187). With another font the limit moves; a text that does not fit ends with
// «…».
const rowsQuery = "(min-width: 1188px)"

// From the limit up the services are in a grid of 12 equal columns: a service
// of a row of 4 takes 3 of them, one of a row of 3 takes 4, the first of a row
// goes back to the first column; so rows with the same number of columns are
// aligned, a row of 4 and one of 3 are not. A name or offers that do not fit
// end with «…», on one line: the service stays within its 36 px, and the
// whole text is in the page (for a screen reader) and in the title. Below the
// limit the rules of before (R8, 29 November).
func TestServicesInRowsOf4And3FromTheLimit(t *testing.T) {
	e := newEnv(t)
	css := regexp.MustCompile(`(?s)/\*.*?\*/`).ReplaceAllString(body(e.get("/static/app.css")), "")
	_, media := splitMedia(t, css)
	var rows string
	for _, m := range media {
		if m.query == rowsQuery {
			rows += m.body
		}
	}
	if rows == "" {
		t.Fatalf("no @media %s", rowsQuery)
	}
	for _, c := range []struct{ sel, prop, want string }{
		{".providers", "display", "grid"},
		{".providers", "grid-template-columns", "repeat(12, minmax(0, 1fr))"},
		{".providers li", "min-width", "0"},
		{".providers li", "grid-template-columns", "auto minmax(0, 1fr)"},
		{".providers li.c4", "grid-column", "auto / span 3"},
		{".providers li.c3", "grid-column", "auto / span 4"},
		{".providers li.c4.first", "grid-column", "1 / span 3"},
		{".providers li.c3.first", "grid-column", "1 / span 4"},
	} {
		if v := lastDecl(rows, c.sel, c.prop); v != c.want {
			t.Errorf("@media %s %s: %s %q, want %q", rowsQuery, c.sel, c.prop, v, c.want)
		}
	}
	for _, sel := range []string{".providers .pname2", ".providers .offers"} {
		for prop, want := range map[string]string{"min-width": "0", "overflow": "hidden", "text-overflow": "ellipsis", "white-space": "nowrap"} {
			if v := lastDecl(rows, sel, prop); v != want {
				t.Errorf("@media %s %s: %s %q, want %q", rowsQuery, sel, prop, v, want)
			}
		}
	}
	for _, prop := range []string{"gap", "column-gap", "row-gap"} {
		if v := lastDecl(rows, ".providers", prop); v != "" {
			t.Errorf("@media %s .providers: %s %q, the space between the services must stay that of before", rowsQuery, prop, v)
		}
	}

	// The page: every service with the columns of its row, the first of a row
	// marked, the whole name and offers in the text and in the title.
	page := body(e.get("/titolo/movie/192"))
	want := `<ul class="providers"><li class="c4 first" title="Netflix: Abbonamento"><img src="https://image.tmdb.org/t/p/w92/n.jpg" alt="" width="36" height="36" loading="lazy"><span class="ptext"><span class="pname2">Netflix</span> <span class="offers">Abbonamento</span></span></li>` +
		`<li class="c4" title="Apple TV: Noleggio"><span class="ptext"><span class="pname2">Apple TV</span> <span class="offers">Noleggio</span></span></li></ul>`
	if !strings.Contains(page, want) {
		i := strings.Index(page, `<ul class="providers">`)
		t.Errorf("the services of the page:\n got  %.400s\n want %s", page[max(i, 0):], want)
	}
}

type mediaBlock struct{ query, body string }

// splitMedia splits a style sheet without comments into the rules outside
// any @media and the @media blocks, with their query.
func splitMedia(t *testing.T, css string) (top string, blocks []mediaBlock) {
	t.Helper()
	var b strings.Builder
	for {
		i := strings.Index(css, "@media")
		if i < 0 {
			b.WriteString(css)
			break
		}
		b.WriteString(css[:i])
		open := strings.Index(css[i:], "{")
		if open < 0 {
			t.Fatal("an @media without a block")
		}
		query := strings.TrimSpace(css[i+len("@media") : i+open])
		depth, j := 0, i+open
		for ; j < len(css); j++ {
			if css[j] == '{' {
				depth++
			} else if css[j] == '}' {
				if depth--; depth == 0 {
					break
				}
			}
		}
		if j == len(css) {
			t.Fatalf("@media %s: no end of the block", query)
		}
		blocks = append(blocks, mediaBlock{query, css[i+open+1 : j]})
		css = css[j+1:]
	}
	return b.String(), blocks
}

// On a phone a name that wraps keeps the offers under it, aligned at its
// left, and not at the end of the row: name and offers are in a box that
// wraps (.ptext); side by side when they fit. From 701 px the box is not
// there for the layout (display: contents), and the grid of R8 is the same
// (R15, 30 November).
func TestAServiceNameThatWrapsKeepsItsOffersUnderIt(t *testing.T) {
	e := newEnv(t)
	css := regexp.MustCompile(`(?s)/\*.*?\*/`).ReplaceAllString(body(e.get("/static/app.css")), "")
	top, media := splitMedia(t, css)
	for _, c := range []struct{ prop, want string }{
		{"display", "flex"},
		{"flex-wrap", "wrap"},
		{"column-gap", "var(--s2)"}, // the gap of before between the name and the offers
		{"min-width", "0"},
	} {
		if v := lastDecl(top, ".providers .ptext", c.prop); v != c.want {
			t.Errorf(".providers .ptext outside @media: %s %q, want %q", c.prop, v, c.want)
		}
	}
	var desk string
	for _, m := range media {
		if m.query == "(min-width: 701px)" {
			desk += m.body
		}
	}
	if v := lastDecl(desk, ".providers .ptext", "display"); v != "contents" {
		t.Errorf("@media (min-width: 701px) .providers .ptext: display %q, want contents", v)
	}
	page := body(e.get("/titolo/movie/192"))
	if n, m := strings.Count(page, `<span class="ptext">`), strings.Count(page, `<span class="pname2">`); n == 0 || n != m {
		t.Errorf("%d boxes of name and offers for %d services", n, m)
	}
}
