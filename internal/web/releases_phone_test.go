package web

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/store"
)

// «Release trovate» on a phone (message 500, paragraph 4): the columns of the
// numbers are hidden there, so the line under the name has all of them, and
// nothing that is not known.
func TestReleaseLineOfAPhoneHasTheHiddenColumns(t *testing.T) {
	e := newEnv(t)
	r := e.addMovie()
	leechers := 0
	err := e.st.ReplaceFound(context.Background(), r.ID, 0, 0, []store.FoundRelease{
		{ReleaseID: "a", Status: store.FoundAccepted, Title: "Rosa 1986 ITA 2160p AAA", Indexer: "Alfa", Indexers: "Alfa", Quality: "WEBDL-2160p",
			Size: 22_430_466_703, Seeders: 173, Leechers: &leechers, Score: 100, OverLimit: true, FoundAt: e.now},
		{ReleaseID: "b", Status: store.FoundAccepted, Title: "Rosa 1986 ITA BBB", Indexer: "Alfa", Indexers: "Alfa", Size: 4_000_000_000, Seeders: 30, Score: 100, FoundAt: e.now},
	})
	if err != nil {
		t.Fatal(err)
	}
	g, err := e.st.AddGrab(context.Background(), store.Grab{RequestID: r.ID, ReleaseID: "z", InfoHash: hash40("c"), Title: "Rosa 1986 ITA CCC", Size: 1 << 30, Method: "manual"})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.st.SetGrabState(context.Background(), g.ID, store.GrabImportFailed); err != nil { // a row of its own (message 389)
		t.Fatal(err)
	}
	page := body(e.get(fmt.Sprintf("/richieste/%d/release", r.ID)))
	lines := map[string]string{}
	for _, row := range relRows(page) {
		m := regexp.MustCompile(`(?s)<span class="sub relline">(.*?)</span>\s*(?:<details|</th>)`).FindStringSubmatch(row)
		if m == nil {
			t.Fatalf("a row without the line of a phone:\n%s", row)
		}
		lines[relRowTitle(row)] = m[1]
	}
	for title, want := range map[string]string{
		"Rosa 1986 ITA 2160p AAA": `WEBDL-2160p · 20,9 GiB <span class="tag warn">sopra il limite</span> · 173&nbsp;seeder · 0&nbsp;leecher · 100&nbsp;punti`,
		"Rosa 1986 ITA BBB":       `3,7 GiB · 30&nbsp;seeder · 100&nbsp;punti`,
	} {
		if lines[title] != want {
			t.Errorf("%s: %q, want %q", title, lines[title], want)
		}
	}
	if l, ok := lines["Rosa 1986 ITA CCC"]; !ok || strings.Contains(l, "seeder") {
		t.Errorf("a grab that is not in the search: %q (%v)", l, ok)
	}
}

// Under 701 px the rows are entries as wide as the page, with the copies last
// and every sorting link; above it the line of the phone is hidden.
func TestReleasesOnAPhoneAreEntries(t *testing.T) {
	e := newEnv(t)
	css := regexp.MustCompile(`(?s)/\*.*?\*/`).ReplaceAllString(body(e.get("/static/app.css")), "")
	before, phone, ok := strings.Cut(css, ".relline { display: none; }\n@media (max-width: 700px) {")
	if !ok {
		t.Fatal("the line of the phone is not hidden by default")
	}
	if strings.Contains(before, ".relline") {
		t.Error("a rule of .relline before the one that hides it")
	}
	phone, _, _ = strings.Cut(phone, "\n}")
	for _, rule := range []string{
		".relsorted tbody th { display: contents; }",
		".relsorted tbody td:nth-child(n+2):nth-child(-n+6) { display: none; }",
		".relline { display: block; }",
		".relsorted thead, .relorder { display: none; }", // the sort is the menu
		".relsortbar { display: flex;",
		".relcopies { order: 1;",
	} {
		if !strings.Contains(phone, rule) {
			t.Errorf("the phone lacks %q", rule)
		}
	}
	// On a computer the other way round: the headings, no menu.
	if !strings.Contains(before, ".relsortbar { display: none; }") || strings.Contains(before, ".relsorted thead") || strings.Contains(before, ".relorder { display") {
		t.Error("on a computer the menu is shown, or the headings are not")
	}
}

// The list asked again keeps the first row in sight where it was (message
// 504): the top of the row and not of its last cell, which on a phone is
// lower, and with the notice above the list already gone.
func TestRefreshedListKeepsTheTopOfTheRow(t *testing.T) {
	e := newEnv(t)
	js := body(e.get("/static/app.js"))
	i := strings.Index(js, "function refreshList()")
	if i < 0 {
		t.Fatal("no refreshList in app.js")
	}
	fn := js[i:]
	gone, put := strings.Index(fn, `querySelectorAll(".copienuove")`), strings.Index(fn, "window.scrollBy(")
	if gone < 0 || put < 0 || gone > put {
		t.Errorf("the notice goes at %d, the position is put back at %d", gone, put)
	}
	if row := strings.Index(fn, `now.closest("tr")`); row < 0 || row > put {
		t.Error("the position is not measured on the row")
	}
}
