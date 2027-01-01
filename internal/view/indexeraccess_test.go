package view

import (
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/catalog"
)

// The column «Accesso» says in words what a definition asks, never the
// tiers of the engine, and why one is not supported in Italian.
func TestCatalogAccess(t *testing.T) {
	for _, tc := range []struct {
		it   catalog.Item
		want string
	}{
		{catalog.Item{Verdict: catalog.Verdict{Tier: catalog.TierG1}}, "libero"},
		{catalog.Item{Verdict: catalog.Verdict{Tier: catalog.TierG2}}, "libero"},
		{catalog.Item{Verdict: catalog.Verdict{Tier: catalog.TierG3}}, "serve un account"},
		{catalog.Item{Verdict: catalog.Verdict{Tier: catalog.TierCaptcha, Reason: "login con captcha"}}, "serve un account (captcha): non ancora"},
		{catalog.Item{Verdict: catalog.Verdict{Tier: catalog.TierOut, Reason: "response xml"}}, "non supportato: risponde in XML"},
		{catalog.Item{Verdict: catalog.Verdict{Tier: catalog.TierOut, Reason: "encoding windows-1251"}},
			"non supportato: codifica dei caratteri non supportata (windows-1251)"},
		{catalog.Item{Verdict: catalog.Verdict{Tier: catalog.TierOut, Reason: "login captcha, template in login inputs"}},
			"non supportato: login con captcha; usa costrutti della definizione non ancora supportati (template in login inputs)"},
		{catalog.Item{Verdict: catalog.Verdict{Tier: catalog.TierOut, Reason: "encoding iso-8859-1, rows after, filter validate"}},
			"non supportato: codifica dei caratteri non supportata (iso-8859-1); usa costrutti della definizione non ancora supportati (rows after, filter validate)"},
		{catalog.Item{Verdict: catalog.Verdict{Tier: catalog.TierOut, Reason: "definizione illeggibile: yaml: line 3"}},
			"non supportato: la definizione non si legge (YAML non valido)"},
	} {
		if got := CatalogAccess(tc.it); got != tc.want {
			t.Errorf("%+v: %q, want %q", tc.it.Verdict, got, tc.want)
		}
	}
}

// The description of a definition is shown as text: tags dropped (a line
// tag leaves a space, an inline one nothing), entities read, spaces made
// one; the site is the first link without the scheme and the last slash
// (message 468).
func TestCatalogDescriptionAndSite(t *testing.T) {
	for in, want := range map[string]string{
		"":                                     "",
		"A Private Torrent Tracker for MOVIES": "A Private Torrent Tracker for MOVIES",
		"books, movies &amp; music":            "books, movies & music",
		"HEVC & AV1-encoded MOVIES / TV":       "HEVC & AV1-encoded MOVIES / TV",
		`See <a href="https://x.example/" target="_blank">the site</a>, <b>API</b>s<br>and more`: "See the site, APIs and more",
		"one<br/>two\n\n  three":    "one two three",
		"<p>first</p><p>second</p>": "first second",
		"2 < 3 and done":            "2 < 3 and done",
	} {
		if got := PlainText(in); got != want {
			t.Errorf("PlainText(%q) = %q, want %q", in, got, want)
		}
	}
	for _, c := range []struct {
		links []string
		want  string
	}{
		{nil, ""},
		{[]string{"https://alfa.example/"}, "alfa.example"},
		{[]string{"http://www.lagotorrents.example/", "https://other.example/"}, "www.lagotorrents.example"},
		{[]string{"https://site.example/path/"}, "site.example/path"},
		{[]string{"HTTPS://Up.example"}, "Up.example"},
	} {
		if got := SiteText(c.links); got != c.want {
			t.Errorf("SiteText(%v) = %q, want %q", c.links, got, c.want)
		}
	}
}

// The column «Categorie» (message 475): the main categories in Italian, in
// a fixed order and each once, Console and PC both «Giochi/App».
func TestCatalogCategories(t *testing.T) {
	for _, tc := range []struct {
		in   []int
		want string
	}{
		{nil, ""},
		{[]int{5000, 2000}, "Film Serie"},
		{[]int{8000, 6000, 4000, 1000, 7000, 3000, 5000, 2000}, "Film Serie Musica Libri Giochi/App Adulti Altro"},
		{[]int{4000}, "Giochi/App"},
		{[]int{1000}, "Giochi/App"},
	} {
		if got := strings.Join(CatalogCategories(tc.in), " "); got != tc.want {
			t.Errorf("CatalogCategories(%v) = %q, want %q", tc.in, got, tc.want)
		}
	}
	rows := CatalogRows([]catalog.Item{{Entry: catalog.Entry{ID: "a", Name: "A"}, Verdict: catalog.Verdict{Tier: catalog.TierG1, Categories: []int{5000, 2000}}}}, CatalogFilter{}, nil)
	if len(rows) != 1 || strings.Join(rows[0].Categories, " ") != "Film Serie" {
		t.Errorf("rows %+v", rows)
	}
}

// On one line in the wide catalog (message 475): what comes before «: »,
// the whole in the title; the short ones as they are.
func TestCatalogAccessShort(t *testing.T) {
	for _, tc := range []struct{ in, short, long string }{
		{"libero", "libero", ""},
		{"serve un account", "serve un account", ""},
		{"serve un account (captcha): non ancora", "serve un account (captcha)", "serve un account (captcha): non ancora"},
		{"non supportato: risponde in XML", "non supportato", "non supportato: risponde in XML"},
	} {
		if s, l := CatalogAccessShort(tc.in); s != tc.short || l != tc.long {
			t.Errorf("CatalogAccessShort(%q) = %q, %q; want %q, %q", tc.in, s, l, tc.short, tc.long)
		}
	}
}
