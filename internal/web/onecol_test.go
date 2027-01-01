package web

import (
	"fmt"
	"io/fs"
	"regexp"
	"strings"
	"testing"
)

// R21b: from 701 px the pages of a plan and of a confirmation are one
// column, as wide as the column of a title: everything they have (title,
// words, choices, boxes, buttons) is in a <div class="onecol"> that stops at
// --colw. The other pages keep the whole width.
func TestConfirmPagesAreOneColumn(t *testing.T) {
	e := newEnv(t)
	css := regexp.MustCompile(`(?s)/\*.*?\*/`).ReplaceAllString(body(e.get("/static/app.css")), "")
	top, media := splitMedia(t, css)
	var desk string
	for _, m := range media {
		if m.query == "(min-width: 701px)" {
			desk += m.body
		}
	}
	if v := lastDecl(desk, ".onecol", "max-width"); v != "var(--colw)" {
		t.Errorf("@media (min-width: 701px) .onecol: max-width %q, want var(--colw)", v)
	}
	if v := lastDecl(top, ".onecol", "max-width"); v != "" {
		t.Errorf(".onecol: max-width %q outside the media: the phone keeps the whole width", v)
	}

	// Every template of a plan or a confirmation opens the column first and
	// closes it last, around all of its content.
	confirm := []string{"link", "delete", "dlremove", "dlcollega", "dladd", "orphanremove", "torrent"}
	for _, name := range confirm {
		raw, err := fs.ReadFile(assets, "templates/"+name+".html")
		if err != nil {
			t.Fatal(err)
		}
		content := string(raw)
		if i := strings.Index(content, `{{define "followplan"}}`); i >= 0 {
			content = content[:i]
		}
		content = strings.TrimSpace(content)
		if !strings.HasPrefix(content, "{{define \"content\"}}\n<div class=\"onecol\">\n") || !strings.HasSuffix(content, "</div>\n{{end}}") {
			t.Errorf("%s.html: the content is not all in <div class=\"onecol\">", name)
		}
	}

	// The pages the server makes: the delete of a request and of a season,
	// «Aggiungi un torrent…» of a request.
	show := e.twoSeasons(true, 1)
	for _, target := range []string{
		fmt.Sprintf("/richieste/%d/elimina", show.ID),
		fmt.Sprintf("/richieste/%d/elimina?stagione=2", show.ID),
		fmt.Sprintf("/richieste/%d/torrent", show.ID),
	} {
		page := body(e.get(target))
		main := page[strings.Index(page, `<main id="contenuto"`):]
		main = strings.TrimSpace(main[strings.Index(main, ">")+1:])
		if !strings.HasPrefix(main, `<div class="onecol">`) {
			t.Errorf("%s: <main> does not start with the column:\n%.300s", target, main)
		}
	}
	// Not the other pages.
	for _, target := range []string{"/richieste", "/esplora", "/titolo/tv/87108"} {
		if page := body(e.get(target)); strings.Contains(page, `class="onecol"`) {
			t.Errorf("%s has the column of a confirmation", target)
		}
	}
}
