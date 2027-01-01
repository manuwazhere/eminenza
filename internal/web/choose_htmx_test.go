package web

import (
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/requests"
)

// formAttr reads an attribute of the opening tag of a form (sentForm.attrs).
func formAttr(attrs, name string) string {
	m := regexp.MustCompile(`\s` + regexp.QuoteMeta(name) + `="([^"]*)"`).FindStringSubmatch(attrs)
	if m == nil {
		return ""
	}
	return m[1]
}

// R23: «Usa questa» is sent by htmx, so that the page stays alive while the
// server works (Safari did not run the count of the amber notice during the
// posting of a native form). The forms still carry method and action, for a
// browser without the script.
func TestTheChooseFormIsSentByHTMX(t *testing.T) {
	e := newEnv(t)
	r := e.addMovie()
	e.chooseSearch(r)
	listPath := fmt.Sprintf("/richieste/%d/release", r.ID)
	list := body(e.get(listPath))
	rows := formsIn(list, listPath, list)
	if len(rows) != 4 {
		t.Fatalf("forms of the list = %+v", rows)
	}
	check := func(where string, f sentForm) {
		t.Helper()
		if formAttr(f.attrs, "method") != "post" || formAttr(f.attrs, "action") != formAttr(f.attrs, "hx-post") || formAttr(f.attrs, "hx-post") == "" {
			t.Errorf("%s: the form does not post the same way with and without htmx: %q", where, f.attrs)
		}
		if formAttr(f.attrs, "hx-target") != "body" || !strings.HasPrefix(formAttr(f.attrs, "hx-swap"), "innerHTML") || formAttr(f.attrs, "hx-sync") != "body:replace" {
			t.Errorf("%s: the answer does not take the place of the body, one at a time: %q", where, f.attrs)
		}
		if strings.Contains(f.attrs, "hx-push-url") || strings.Contains(f.attrs, "hx-boost") {
			t.Errorf("%s: the address of the history is the server's to say: %q", where, f.attrs)
		}
	}
	for i, f := range rows {
		check(fmt.Sprintf("row %d", i), f)
	}

	// The forms of the red notice too.
	e.adopter.fetchErr = map[string]error{"prima": &requests.FetchError{Indexer: "MagnetoDue", Err: &indexer.StatusError{Code: 500}}}
	w := e.do(http.MethodPost, rows[0].action, rows[0].values, htmx)
	mustStatus(t, w, http.StatusBadGateway)
	buttons := formsIn(alertOf(body(w)), rows[0].action, body(w))
	if len(buttons) != 2 {
		t.Fatalf("buttons = %+v", buttons)
	}
	for _, f := range buttons {
		check(f.label, f)
	}
}

// By htmx the answers are the pages of today, whole, for the body, and the
// server says which address the history keeps; no redirect, because the plan
// lives only in the answer of the server (a token), not at an address of its
// own.
func TestChooseByHTMXAnswersWithThePage(t *testing.T) {
	e := newEnv(t)
	r := e.addMovie()
	e.chooseSearch(r)
	listPath := fmt.Sprintf("/richieste/%d/release", r.ID)
	list := body(e.get(listPath))
	rows := formsIn(list, listPath, list)
	if len(rows) != 4 {
		t.Fatalf("forms of the list = %+v", rows)
	}
	// What the browser does with the header: the address of the list, as the
	// page it is on has it (same depth, same <base>).
	at, _ := url.Parse("http://arr.lan" + listPath)
	if m := baseRe.FindStringSubmatch(list); m != nil {
		at, _ = at.Parse(m[1])
	}
	wantList := listPath + "?episodio=0&stagione=0"
	resolve := func(w interface{ Get(string) string }, header string) string {
		u, err := at.Parse(w.Get(header))
		if err != nil {
			t.Fatal(err)
		}
		return u.RequestURI()
	}
	wholePage := func(where, markup string) {
		t.Helper()
		if !strings.HasPrefix(strings.TrimSpace(markup), "<!doctype html>") || !strings.Contains(markup, "<title>") || !strings.Contains(markup, `<div id="avvisi"`) {
			t.Errorf("%s: not a whole page", where)
		}
	}

	// The plan.
	w := e.do(http.MethodPost, rows[0].action, rows[0].values, htmx)
	mustStatus(t, w, http.StatusOK)
	mustContain(t, w, "Usare questa release?")
	wholePage("plan", body(w))
	if got := resolve(w.Header(), "HX-Push-Url"); got != wantList {
		t.Errorf("the plan goes in the history at %q, want %q", got, wantList)
	}
	for _, h := range []string{"HX-Redirect", "HX-Retarget", "HX-Reswap", "HX-Replace-Url", "Location"} {
		if w.Header().Get(h) != "" {
			t.Errorf("the plan comes with %s: %q", h, w.Header().Get(h))
		}
	}

	// The item has a download: the page that asks to replace it.
	e.adopter.covered = true
	w = e.do(http.MethodPost, rows[0].action, rows[0].values, htmx)
	mustStatus(t, w, http.StatusOK)
	mustContain(t, w, "La voce ha già un download", "Sostituisci")
	wholePage("covered", body(w))
	if got := resolve(w.Header(), "HX-Push-Url"); got != wantList {
		t.Errorf("the page of the download goes in the history at %q, want %q", got, wantList)
	}
	e.adopter.covered = false

	// The file is not had: the list again with the red notice and the forms
	// to try again, 502, in the place of the page; the history keeps its entry.
	e.adopter.fetchErr = map[string]error{"prima": &requests.FetchError{Indexer: "MagnetoDue", Err: &indexer.StatusError{Code: 500}}}
	w = e.do(http.MethodPost, rows[0].action, rows[0].values, htmx)
	mustStatus(t, w, http.StatusBadGateway)
	wholePage("502", body(w))
	mustContain(t, w, `class="notice error choosefail"`, "MagnetoDue non ha dato il file del torrent (errore 500).", "Riprova", "Prova la successiva")
	if got := resolve(w.Header(), "HX-Replace-Url"); got != wantList {
		t.Errorf("the list again is at %q, want %q", got, wantList)
	}
	for _, h := range []string{"HX-Push-Url", "HX-Redirect", "HX-Retarget", "HX-Reswap", "HX-Reselect"} {
		if w.Header().Get(h) != "" {
			t.Errorf("the 502 comes with %s: %q (the page takes the place of the body)", h, w.Header().Get(h))
		}
	}

	// A refusal that is a notice, not a page: in the place of the errors, as
	// every error of htmx, and the history untouched.
	bad := e.do(http.MethodPost, rows[0].action, url.Values{"release": {"prima"}, "stagione": {"-1"}, "episodio": {"0"}}, htmx)
	mustStatus(t, bad, http.StatusBadRequest)
	if bad.Header().Get("HX-Retarget") != "#avvisi" || bad.Header().Get("HX-Push-Url") != "" || bad.Header().Get("HX-Replace-Url") != "" || strings.Contains(body(bad), "<html") {
		t.Errorf("a refusal by htmx: %v", bad.Header())
	}
}

// Without htmx (no script, or a browser that did not send HX-Request) the
// answers are those of the native form: the page, whole, with no header of
// htmx.
func TestChooseWithoutHTMXAnswersAsBefore(t *testing.T) {
	e := newEnv(t)
	r := e.addMovie()
	e.chooseSearch(r)
	listPath := fmt.Sprintf("/richieste/%d/release", r.ID)
	list := body(e.get(listPath))
	rows := formsIn(list, listPath, list)
	if len(rows) != 4 {
		t.Fatalf("forms of the list = %+v", rows)
	}
	noHeaders := func(where string, w interface{ Values(string) []string }, keys ...string) {
		t.Helper()
		for _, h := range keys {
			if len(w.Values(h)) > 0 {
				t.Errorf("%s: %s = %v", where, h, w.Values(h))
			}
		}
	}
	all := []string{"HX-Push-Url", "HX-Replace-Url", "HX-Redirect", "HX-Retarget", "HX-Reswap", "HX-Reselect", "Location"}

	w := e.post(rows[0].action, rows[0].values)
	mustStatus(t, w, http.StatusOK)
	mustContain(t, w, "Usare questa release?", "<!doctype html>")
	noHeaders("plan", w.Header(), all...)

	e.adopter.covered = true
	w = e.post(rows[0].action, rows[0].values)
	mustStatus(t, w, http.StatusOK)
	mustContain(t, w, "La voce ha già un download")
	noHeaders("covered", w.Header(), all...)
	e.adopter.covered = false

	e.adopter.fetchErr = map[string]error{"prima": &requests.FetchError{Indexer: "MagnetoDue", Err: &indexer.StatusError{Code: 500}}}
	w = e.post(rows[0].action, rows[0].values)
	mustStatus(t, w, http.StatusBadGateway)
	mustContain(t, w, "<!doctype html>", `class="notice error choosefail"`, "Riprova", "Prova la successiva")
	noHeaders("502", w.Header(), all...)

	// htmx's own boosted links ask for whole pages as well: no headers.
	w = e.do(http.MethodPost, rows[0].action, rows[0].values, map[string]string{"HX-Request": "true", "HX-Boosted": "true"})
	mustStatus(t, w, http.StatusBadGateway)
	noHeaders("boosted", w.Header(), all...)
}

// The script counts down with the htmx form: it starts on the submit that
// htmx also hears, reads the same attributes of the form, and ends the count
// when htmx has the answer (or none), only for the form that is counting.
func TestTheScriptCountsDownTheHTMXForm(t *testing.T) {
	e := newEnv(t)
	js := body(e.get("/static/app.js"))
	for _, want := range []string{`addEventListener("submit"`, `form.matches("form.scegli")`, `"htmx:beforeSwap", "htmx:afterRequest"`,
		`e.detail.elt === chooseForm`, `getResponseHeader("HX-Replace-Url")`, `"htmx:historyRestore"`, `"pageshow"`, `getAttribute("data-limite")`} {
		if !strings.Contains(js, want) {
			t.Errorf("app.js lacks %s", want)
		}
	}
	// The same attribute is read by the script and written by the server
	// on the form htmx sends.
	r := e.addMovie()
	e.chooseSearch(r)
	listPath := fmt.Sprintf("/richieste/%d/release", r.ID)
	list := body(e.get(listPath))
	for _, f := range formsIn(list, listPath, list) {
		if formAttr(f.attrs, "hx-post") == "" || formAttr(f.attrs, "data-limite") != "60" || formAttr(f.attrs, "data-indexer") == "" {
			t.Errorf("the htmx form lacks what the script reads: %q", f.attrs)
		}
	}
}
