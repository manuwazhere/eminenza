package web

import (
	"html"
	"io/fs"
	"net/http"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/view"
)

// The open list of a menu drawn by us (message 666): the browser makes such a
// menu as wide as the chosen option, so the words of all of them are in its
// button (data-labels) and hold the width.

var (
	menuRe       = regexp.MustCompile(`(?s)<select\b.*?</select>`)
	menuButtonRe = regexp.MustCompile(`(?s)^<select\b[^>]*><button type="button" data-labels="([^"]*)"><selectedcontent></selectedcontent></button>`)
	menuOptionRe = regexp.MustCompile(`(?s)<option\b[^>]*>(.*?)</option>`)
)

func TestEveryMenuHoldsTheWordsOfItsOptions(t *testing.T) {
	e, _ := titleEnv(t, 3, func(o *Options) {
		o.Settings = &memSettings{}
		o.Downloads = &fakeDownloads{items: []view.DownloadItem{manual('a', "Un & un altro", "/dl/A", 1.5), manual('b', "Altro.Film", "/dl/B", 1.5)}}
	})
	seen := map[string]bool{}
	check := func(e *env, path string) {
		t.Helper()
		w := e.get(path)
		mustStatus(t, w, http.StatusOK)
		menus := menuRe.FindAllString(body(w), -1)
		if len(menus) == 0 {
			t.Errorf("%s: no menu", path)
		}
		for _, m := range menus {
			name := regexp.MustCompile(` name="([^"]*)"`).FindStringSubmatch(m)[1]
			seen[name] = true
			b := menuButtonRe.FindStringSubmatch(m)
			if b == nil {
				t.Errorf("%s: the menu %q has no button with the words of its options", path, name)
				continue
			}
			var words []string
			for _, o := range menuOptionRe.FindAllStringSubmatch(m, -1) {
				words = append(words, html.UnescapeString(o[1]))
			}
			if got, want := strings.TrimSuffix(html.UnescapeString(b[1]), "\n"), strings.Join(words, "\n"); got != want {
				t.Errorf("%s: the menu %q holds the words %q, its options are %q", path, name, got, want)
			}
		}
	}
	for _, path := range []string{"/titolo/tv/87108", "/esplora/", "/esplora/novita-streaming", "/cerca?q=il", "/titolo/movie/192/torrent", "/titolo/tv/1399/torrent", "/impostazioni", "/richieste/1/release", "/download/collega?h=" + hashOf('a')} {
		if path == "/richieste/1/release" { // from here on with a request
			e.savedSearch(e.addMovie())
		}
		check(e, path)
	}
	f := &fakeAdmin{}
	ix := ixEnv(t, f, "embedded")
	if _, err := f.FetchCatalog(t.Context()); err != nil {
		t.Fatal(err)
	}
	check(ix, "/indexers/aggiungi?def=finto")
	for _, name := range []string{"qualita", "stagione", "ordine", "filtro", "lingua", "scelto", "ordina", "richiesta", "base", "solver", "MAX_RESOLUTION_TV"} {
		if !seen[name] {
			t.Errorf("the menu %q was in none of the pages", name)
		}
	}
	// And in the templates, for the menus that no page here shows.
	files, err := fs.Glob(os.DirFS("templates"), "*.html")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range files {
		b, err := os.ReadFile("templates/" + name)
		if err != nil {
			t.Fatal(err)
		}
		if menus, buttons := strings.Count(string(b), "<select "), strings.Count(string(b), `><button type="button" data-labels="`); menus != buttons {
			t.Errorf("%s: %d menus, %d with the words of their options", name, menus, buttons)
		}
	}
}

// Where the browser cannot draw the list nothing changes: every rule of the
// open list is inside the one @supports.
func TestTheOpenListIsDrawnOnlyWhereTheBrowserCan(t *testing.T) {
	e := newEnv(t)
	css := regexp.MustCompile(`(?s)/\*.*?\*/`).ReplaceAllString(body(e.get("/static/app.css")), "")
	const cond = "@supports (appearance: base-select) {"
	if strings.Count(css, cond) != 1 {
		t.Fatalf("%d blocks %q, want one", strings.Count(css, cond), cond)
	}
	before, rest, _ := strings.Cut(css, cond)
	inside, after, _ := strings.Cut(rest, "\n}\n")
	for _, mark := range []string{"base-select", "::picker", "::checkmark", "selectedcontent", "data-labels", "--opt-h"} {
		if !strings.Contains(inside, mark) {
			t.Errorf("the block lacks %s", mark)
		}
		if strings.Contains(before+after, mark) {
			t.Errorf("%s is outside of the block", mark)
		}
	}
	// The button is the first child of a menu where the browser keeps it: the first option is the first of its type.
	if strings.Contains(css, "option:not(:first-child)") {
		t.Error("the first option of a menu is taken for its first child")
	}
}

// A key in the open list is for the list: the script says so before any other listener of the keys.
func TestTheKeysOfAnOpenListStayInIt(t *testing.T) {
	js := body(newEnv(t).get("/static/app.js"))
	guard := strings.Index(js, `if (e.target.tagName === "OPTION") { e.stopImmediatePropagation(); }`)
	first := strings.Index(js, `addEventListener("keydown"`)
	if guard < 0 || first < 0 || first > guard || strings.Count(js[:guard], `addEventListener("keydown"`) != 1 || !strings.Contains(js[first-len("window."):guard], "window.addEventListener") {
		t.Error("the first listener of the keys does not leave to an open list its own")
	}
}
