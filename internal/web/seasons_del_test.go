package web

import (
	"context"
	"regexp"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/store"
)

// The «Elimina» of each season stands at the right edge of the table, under
// «Elimina tutto…» (R18a, 30 November): its column, header included, aligned
// to the right with no room after it, on every screen.
func TestSeasonDeleteAtTheRightEdge(t *testing.T) {
	e := newEnv(t)
	css := regexp.MustCompile(`(?s)/\*.*?\*/`).ReplaceAllString(body(e.get("/static/app.css")), "")
	top, media := splitMedia(t, css)
	if v := lastDecl(top, ".seasons .del", "text-align"); v != "right" {
		t.Errorf(".seasons .del: text-align %q, want right", v)
	}
	if v := lastDecl(top, ".seasons .del", "padding-right"); v != "0" {
		t.Errorf(".seasons .del: padding-right %q, want 0", v)
	}
	for _, m := range media {
		if strings.Contains(m.body, ".seasons .del") || strings.Contains(m.body, ".seasons th") || strings.Contains(m.body, ".seasons td") {
			t.Errorf("a rule of the cells of .seasons inside @media %s: the column is the same on every screen", m.query)
		}
	}
	r, _, err := e.st.AddRequest(context.Background(), store.Request{Kind: "tv", TMDBID: 87108, Title: "Chernobyl", Year: 2019}, []store.Item{{Season: 1}, {Season: 2}})
	if err != nil {
		t.Fatal(err)
	}
	panel := e.panelOf(r)
	if !strings.Contains(panel, `<th scope="col" class="del"><span class="sr">Azioni</span></th>`) {
		t.Error("the header of the column of «Elimina» has no class del")
	}
	if n := len(regexp.MustCompile(`<td class="del"><a class="btn small danger-outline" href="richieste/\d+/elimina\?stagione=\d">Elimina`).FindAllString(panel, -1)); n != 2 {
		t.Errorf("%d cells del with «Elimina», want 2:\n%s", n, panel)
	}
}
