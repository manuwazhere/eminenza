package web

import (
	"regexp"
	"strings"
	"testing"
)

// appCSS is the stylesheet of the app without its comments, split into the
// rules at the top level and the @media blocks.
func appCSS(t *testing.T) (string, []mediaBlock) {
	t.Helper()
	e := newEnv(t)
	css := regexp.MustCompile(`(?s)/\*.*?\*/`).ReplaceAllString(body(e.get("/static/app.css")), "")
	return splitMedia(t, css)
}

// The list of the episodes under a season of the table ends where the table
// ends, at the right edge of the «Elimina» of the rows above, so the buttons of
// the episodes and those of the seasons are in one column on the right; and it
// has no room under its last episode (the line of the row below ends it, as
// between the rows of the table), the same space for every row (8 December).
func TestEpisodeListUnderASeasonSharesTheEdgeOfTheTable(t *testing.T) {
	top, _ := appCSS(t)
	if v := lastDecl(top, ".seasons .openrow .eplist", "padding"); v != "0 0 0 var(--s2)" {
		t.Errorf(".seasons .openrow .eplist: padding %q, want «0 0 0 var(--s2)» (no room on the right and below)", v)
	}
	if v := lastDecl(top, ".seasons .openrow .eps", "margin"); v != "0" {
		t.Errorf(".seasons .openrow .eps: margin %q, want 0 (no room under the last episode)", v)
	}
	if v := lastDecl(top, ".eps .epact", "text-align"); v != "right" {
		t.Errorf(".eps .epact: text-align %q, want right", v)
	}
}

// «Esplora le puntate» has the width of the column of the text from 701 px,
// like the synopsis and the panel, not that of the page (8 December).
func TestExploreBlockKeepsTheColumnOfTheText(t *testing.T) {
	_, media := appCSS(t)
	found := false
	for _, m := range media {
		if strings.Contains(m.query, "min-width: 701px") && lastDecl(m.body, ".explore", "max-width") == "var(--colw)" {
			found = true
		}
	}
	if !found {
		t.Error("no «.explore { max-width: var(--colw) }» from 701 px")
	}
}

// «Un momento…» of «Usa questa» shows only while its request runs, as the
// «Scarico…» of «Scarica»: it was always on show beside the button (8 December).
func TestUseButtonBusyWordShowsOnlyWhileTheRequestRuns(t *testing.T) {
	top, _ := appCSS(t)
	for _, form := range []string{"scarica", "usa"} {
		if v := lastDecl(top, ".cttable ."+form+" .busy", "display"); v != "none" {
			t.Errorf("the busy word of «%s» is %q, want none", form, v)
		}
		if v := lastDecl(top, ".cttable ."+form+".htmx-request .idle", "display"); v != "none" {
			t.Errorf("the idle word of «%s» while the request runs: %q, want none", form, v)
		}
		if v := lastDecl(top, ".cttable ."+form+".htmx-request .busy", "display"); v != "inline" {
			t.Errorf("the busy word of «%s» while the request runs: %q, want inline", form, v)
		}
	}
}
