package web

import (
	"fmt"
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/store"
)

// hrefPath is the path a link of a page leads to as the browser resolves it:
// the <base> of the page against the address of the page, the link against
// that.
func hrefPath(pagePath, page, href string) string {
	at, _ := url.Parse("http://arr.lan" + pagePath)
	if m := baseRe.FindStringSubmatch(page); m != nil {
		at, _ = at.Parse(m[1])
	}
	u, _ := at.Parse(html.UnescapeString(href))
	return u.Path
}

// linkOfButton is the address of the link «label» of a page, as the browser
// resolves it, or "" when the page has no such link.
func linkOfButton(pagePath, page, label string) string {
	m := regexp.MustCompile(`<a [^>]*href="([^"]*)"[^>]*>\s*` + regexp.QuoteMeta(label) + `\s*</a>`).FindStringSubmatch(page)
	if m == nil {
		return ""
	}
	return hrefPath(pagePath, page, m[1])
}

// «Indietro» of the pages of «Usa questa» leads back to the list of the
// releases it was opened from (message 403; «Annulla» led to the title
// before), and the page of an error of the request leads to the title (R22c,
// 2 December): from the page of the film, «Release trovate», «Usa questa» on
// a release, «La voce ha già un download» and «Indietro»; or «Sostituisci:
// mostrami il piano», the plan and «Indietro». The addresses are those of the
// markup, resolved as the browser resolves them, through the <base> of the
// page.
func TestCancelOfUseThisLeadsToTheTitle(t *testing.T) {
	e := newEnv(t)
	e.adopter.covered = true
	r := e.addMovie()
	e.savedSearch(r)
	title := fmt.Sprintf("/titolo/%s/%d", r.Kind, r.TMDBID)

	page := body(e.get(title))
	releases := linkOfButton(title, page, "Release trovate")
	if releases != fmt.Sprintf("/richieste/%d/release", r.ID) {
		t.Fatalf("«Release trovate» leads to %q", releases)
	}
	list := body(e.get(releases))
	var use *sentForm
	for _, f := range formsIn(list, releases, list) {
		f := f
		if f.values.Get("release") == "buona" {
			use = &f
		}
	}
	if use == nil || use.label != "Usa questa" {
		t.Fatalf("no «Usa questa» on the release in the page of the releases:\n%s", list)
	}

	// The item has a download: the page that says so, and «Annulla».
	w := e.post(use.action, use.values)
	mustStatus(t, w, http.StatusOK)
	covered := body(w)
	mustContain(t, w, "La voce ha già un download")
	if got := linkOfButton(use.action, covered, "Indietro"); got != releases {
		t.Errorf("«Indietro» of «La voce ha già un download» leads to %q, want the list it was opened from, %q", got, releases)
	}

	// «Sostituisci: mostrami il piano»: the plan, and «Annulla».
	action, form := formOf(t, covered)
	w = e.post(action, form)
	mustStatus(t, w, http.StatusOK)
	mustContain(t, w, "Sì, sostituisci e usa questa")
	if got := linkOfButton(action, body(w), "Indietro"); got != releases {
		t.Errorf("«Indietro» of the plan leads to %q, want the list it was opened from, %q", got, releases)
	}

	// A plan that is no more (it is good for 20 minutes) or one that cannot be
	// carried out is an error page: it leads to the title too, not only home.
	for _, c := range []struct{ name, path string }{
		{"replace with a plan that is gone", fmt.Sprintf("/richieste/%d/collega/sostituisci", r.ID)},
		{"confirm with a plan that is gone", fmt.Sprintf("/richieste/%d/collega/conferma", r.ID)},
		{"the page of the releases of the request", fmt.Sprintf("/richieste/%d/release/scegli", r.ID)},
	} {
		w := e.post(c.path, url.Values{"piano": {"scaduto"}})
		mustErrorLeadsTo(t, c.name, c.path, w, title)
	}

	// An error with no title in sight leads only home.
	w = e.get("/richieste/9999/release")
	if w.Code != http.StatusNotFound {
		t.Fatalf("a request that does not exist: %d", w.Code)
	}
	if got := linkOfButton("/richieste/9999/release", body(w), "Torna al titolo"); got != "" {
		t.Errorf("an error about no title has «Torna al titolo» to %q", got)
	}
	if got := linkOfButton("/richieste/9999/release", body(w), "Torna alla home"); got != "/" {
		t.Errorf("«Torna alla home» leads to %q, want /", got)
	}
}

func mustErrorLeadsTo(t *testing.T, name, path string, w *httptest.ResponseRecorder, title string) {
	t.Helper()
	if w.Code < 400 {
		t.Errorf("%s: status %d, want an error", name, w.Code)
		return
	}
	if got := linkOfButton(path, body(w), "Torna al titolo"); got != title {
		t.Errorf("%s: «Torna al titolo» leads to %q, want %q:\n%s", name, got, title, body(w))
	}
	if got := linkOfButton(path, body(w), "Torna alla home"); got != "/" {
		t.Errorf("%s: «Torna alla home» leads to %q, want /", name, got)
	}
}

// The page of an error of a title (an address /titolo/{kind}/{id}…) leads to
// that title.
func TestErrorOfATitleLeadsToIt(t *testing.T) {
	e := newEnv(t)
	e.tmdb.detailErr = fmt.Errorf("boom")
	w := e.get("/titolo/movie/4242")
	mustErrorLeadsTo(t, "title that fails", "/titolo/movie/4242", w, "/titolo/movie/4242")
	if strings.Contains(body(e.get("/titolo/film/1")), "Torna al titolo") {
		t.Error("a title that is not valid has «Torna al titolo»")
	}
}

// «Annulla» of the page that confirms the delete of a whole request leads to
// the page of the title, not to the list of the requests (R22d): «Elimina
// tutto…» of a series and «Elimina…» of a film, found in the markup of the
// page of the title and followed as the browser does.
func TestCancelOfDeleteLeadsToTheTitle(t *testing.T) {
	e := newEnv(t)
	for _, c := range []struct {
		name, label string
		add         func() store.Request
	}{
		{"film", "Elimina…", e.addMovie},
		{"series", "Elimina tutto…", e.addShow},
	} {
		r := c.add()
		title := fmt.Sprintf("/titolo/%s/%d", r.Kind, r.TMDBID)
		page := body(e.get(title))
		del := linkOfButton(title, page, c.label)
		if del != fmt.Sprintf("/richieste/%d/elimina", r.ID) {
			t.Fatalf("%s: «%s» leads to %q", c.name, c.label, del)
		}
		w := e.get(del)
		mustStatus(t, w, http.StatusOK)
		if got := linkOfButton(del, body(w), "Indietro"); got != title {
			t.Errorf("%s: «Indietro» of the delete leads to %q, want %q", c.name, got, title)
		}
	}
}
