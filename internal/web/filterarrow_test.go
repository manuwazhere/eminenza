package web

import (
	"io/fs"
	"regexp"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/view"
)

// chipRowRe is a row of filters as the server writes it, with what is just
// before and after it: the two arrows that move it.
var chipRowRe = regexp.MustCompile(`(?s)<div class="rowwrap genrewrap[^"]*"><button type="button" class="rowarrow prev" data-scroll="-1" aria-controls="([a-z-]+)" aria-label="[^"]+" hidden>‹</button>\s*` +
	`<nav [^>]*>\s*<ul class="genrechips[^"]*" id="([a-z-]+)">.*?</ul>\s*</nav>\s*` +
	`<button type="button" class="rowarrow next" data-scroll="1" aria-controls="([a-z-]+)" aria-label="[^"]+" hidden>›</button></div>`)

// Message 684, 2: every row of filters has the two arrows, hidden until the
// script shows them (without a script the row scrolls, with no dead arrow).
func TestEveryRowOfFiltersHasItsArrows(t *testing.T) {
	b := newFakeBrowser(t, browseGroup{okStatus("alpha"), nil})
	b.openAll()
	pages := []struct {
		e        *env
		path, id string
	}{
		{newEnv(t), "/esplora/?tipo=film", "genre-row"},
		{dlEnv(t, &fakeDownloads{items: []view.DownloadItem{{T: download.Torrent{Hash: hash40("a"), Name: "a", State: download.StateActive}}}}), "/download", "dl-filter-row"},
		{browseEnv(t, b), "/cerca-torrent?q=prova", "ct-filter-row"},
	}
	for _, c := range pages {
		p := openPage(t, c.e, c.path, nil)
		if c.id == "ct-filter-row" { // the filters come with the results
			p = settle(t, c.e, p, pollOf(t, p))
		}
		page := p.body
		rows := chipRowRe.FindAllStringSubmatch(page, -1)
		if n := strings.Count(page, `class="genrechips`); len(rows) != n || n != 1 {
			t.Errorf("%s: %d rows of filters, %d with their arrows", c.path, n, len(rows))
			continue
		}
		if r := rows[0]; r[1] != c.id || r[2] != c.id || r[3] != c.id {
			t.Errorf("%s: the arrows are of %q and %q, the row is %q", c.path, r[1], r[3], r[2])
		}
	}
	// and there is no other row of this kind in the templates
	n := 0
	fs.WalkDir(assets, "templates", func(p string, d fs.DirEntry, _ error) error {
		if !d.IsDir() {
			s, _ := fs.ReadFile(assets, p)
			n += strings.Count(string(s), "genrechips")
		}
		return nil
	})
	if n != len(pages) {
		t.Errorf("%d rows of filters in the templates, %d in this test", n, len(pages))
	}
}

// With a finger the arrow is 44 px, always seen, at every width; the fade ends
// where it begins, so that no chip is under it. The rows of posters have none.
func TestTheFiltersHaveAnArrowForAFinger(t *testing.T) {
	e := newEnv(t)
	css := body(e.get("/static/app.css"))
	i := strings.Index(css, "@media (hover: none), (pointer: coarse) {\n  .genrewrap { --arrow: 44px; }")
	if i < 0 {
		t.Fatal("no arrow for a finger")
	}
	block := css[i : i+strings.Index(css[i:], "\n}\n")]
	for _, want := range []string{"width: var(--arrow); height: 44px", ".genrewrap .rowarrow:not([hidden]) { display: flex; }", ".rowarrow.prev { left: 0; }", ".rowarrow.next { right: 0; }",
		"--ml: transparent; --ml-start: var(--arrow); --ml-end: calc(var(--arrow) + var(--fade));",
		"--mr: transparent; --mr-start: calc(100% - var(--arrow) - var(--fade)); --mr-end: calc(100% - var(--arrow));"} {
		if !strings.Contains(block, want) {
			t.Errorf("the arrow for a finger lacks %q", want)
		}
	}
	for _, not := range []string{"opacity: 0", ".rowwrap", ".row ", "min-width"} {
		if strings.Contains(block, not) {
			t.Errorf("the arrow for a finger has %q", not)
		}
	}
	if strings.Count(css, "--arrow:") != 1 {
		t.Error("--arrow is given in more than one place")
	}
	// It comes after the look of the mouse arrows of the same rows, which has the same weight.
	if strings.LastIndex(css[:i], ".genrewrap .rowarrow {") < 0 {
		t.Error("the look of the mouse comes after that of the finger")
	}
	for _, rule := range []string{"mask-image: linear-gradient(to right, var(--ml) var(--ml-start), var(--mask-on) var(--ml-end), var(--mask-on) var(--mr-start), var(--mr) var(--mr-end))"} {
		if strings.Count(css, rule) != 2 {
			t.Errorf("the mask of the rows is not %q", rule)
		}
	}
	js := body(e.get("/static/app.js"))
	for _, want := range []string{
		`var over = scrollable && ((fine && fine.matches) || px(wrap, "--arrow") > 0);`,
		`var fadeL = arrow ? arrow + px(wrap, "--fade") : phone ? 56 : padL + 24;`,
		`var fadeR = arrow ? arrow + px(wrap, "--fade") : phone ? 56 :`,
		`chipStep(row, dir, arrow + px(b.parentNode, "--fade") / 2)`,
		`document.addEventListener("htmx:afterSwap", function () { updateAllArrows(); });`,
		`chipSizes.observe(el)`,
		`row.scrollBy({ left: by, behavior: calm ? "auto" : "smooth" })`,
	} {
		if !strings.Contains(js, want) {
			t.Errorf("app.js lacks %q", want)
		}
	}
}
