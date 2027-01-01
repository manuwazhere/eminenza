package web

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/store"
)

// sentForm is a form of the page as the browser sends it: its address, its
// fields and the label of its button.
type sentForm struct {
	action, label string
	values        url.Values
	attrs         string
}

var (
	reForm   = regexp.MustCompile(`(?s)<form class="scegli"([^>]*)>(.*?)</form>`)
	reAction = regexp.MustCompile(`action="([^"]+)"`)
	reInput  = regexp.MustCompile(`<input type="hidden" name="([^"]+)" value="([^"]*)">`)
	reButton = regexp.MustCompile(`(?s)<button[^>]*>(.*?)</button>`)
)

// formsIn reads the forms of «Usa questa» in a piece of markup of the page
// at path, whose whole markup is page: their addresses as the browser has
// them, through the <base> of the page.
func formsIn(markup, path, page string) []sentForm {
	var out []sentForm
	at, _ := url.Parse("http://arr.lan" + path)
	if m := baseRe.FindStringSubmatch(page); m != nil {
		at, _ = at.Parse(m[1])
	}
	for _, m := range reForm.FindAllStringSubmatch(markup, -1) {
		f := sentForm{attrs: m[1], values: url.Values{}}
		if a := reAction.FindStringSubmatch(m[1]); a != nil {
			u, _ := at.Parse(a[1])
			f.action = u.Path
		}
		for _, in := range reInput.FindAllStringSubmatch(m[2], -1) {
			f.values.Add(in[1], in[2])
		}
		if b := reButton.FindStringSubmatch(m[2]); b != nil {
			f.label = strings.TrimSpace(b[1])
		}
		out = append(out, f)
	}
	return out
}

// alertOf is the markup of the place of the errors (#avvisi) of a page.
func alertOf(page string) string {
	i := strings.Index(page, `<div id="avvisi"`)
	j := strings.Index(page, `<main`)
	if i < 0 || j < i {
		return ""
	}
	return page[i:j]
}

// chooseSearch saves a search of the movie with three accepted releases,
// from MagnetoDue, Alfa and TrackerUno, and a refused one between.
func (e *env) chooseSearch(r store.Request) {
	e.t.Helper()
	err := e.st.ReplaceFound(context.Background(), r.ID, 0, 0, []store.FoundRelease{
		{ReleaseID: "prima", Status: store.FoundAccepted, Title: "Rosa.1986.ITA.1080p-AAA", Indexer: "MagnetoDue", Indexers: "MagnetoDue", Score: 100, FoundAt: e.now},
		{ReleaseID: "scartata", Status: store.FoundRejected, Reason: "non italiana", Title: "Rose.1986.1080p-ENG", Indexer: "Alfa", Score: -10000, FoundAt: e.now},
		{ReleaseID: "seconda", Status: store.FoundAccepted, Title: "Rosa.1986.ITA.720p-BBB", Indexer: "Alfa", Indexers: "Alfa", Score: 100, FoundAt: e.now},
		{ReleaseID: "terza", Status: store.FoundAccepted, Title: "Rosa.1986.ITA.576p-CCC", Indexer: "TrackerUno", Indexers: "TrackerUno", Score: 100, FoundAt: e.now},
	})
	if err != nil {
		e.t.Fatal(err)
	}
}

// «Usa questa» on a release whose file its indexer does not give: the list
// again (502) with the red notice in the place of the errors, saying why in
// Italian, and two forms: «Riprova» (the same release) and «Prova la
// successiva» (the next accepted one, the refused one skipped). Both are
// sent as the browser sends them, read from the markup. Before, a long wait
// and «Errore imprevisto (vedi il log)».
func TestChooseAReleaseNotFetched(t *testing.T) {
	e := newEnvWith(t, func(o *Options) { o.Config.IndexerTimeout = 45 * time.Second })
	r := e.addMovie()
	e.chooseSearch(r)
	e.adopter.fetchErr = map[string]error{
		"prima":   &requests.FetchError{Indexer: "MagnetoDue", Err: fmt.Errorf("download torrent: %w", &indexer.TimeoutError{Limit: 45 * time.Second})},
		"seconda": &requests.FetchError{Indexer: "Alfa", Err: fmt.Errorf("download torrent: %w", &indexer.StatusError{Code: 500})},
	}

	// The list: each form says its indexer and the limit to count down.
	listPath := fmt.Sprintf("/richieste/%d/release", r.ID)
	list := body(e.get(listPath))
	rows := formsIn(list, listPath, list)
	if len(rows) != 4 || !strings.Contains(rows[0].attrs, `data-indexer="MagnetoDue"`) || !strings.Contains(rows[0].attrs, `data-limite="45"`) {
		t.Fatalf("forms of the list = %+v", rows)
	}
	if alertOf(list) == "" || len(formsIn(alertOf(list), listPath, list)) != 0 {
		t.Errorf("the list has a notice before any choice: %q", alertOf(list))
	}

	if rows[0].action != listPath+"/scegli" {
		t.Fatalf("the form goes to %q", rows[0].action)
	}
	w := e.post(rows[0].action, rows[0].values)
	mustStatus(t, w, http.StatusBadGateway)
	if e.adopter.limit != 60*time.Second {
		t.Errorf("«Usa questa» waited %v, want 15 s more than Prowlarr's 45", e.adopter.limit)
	}
	alert := alertOf(body(w))
	mustContain(t, w, "Release trovate")
	mustNotContain(t, w, "Errore imprevisto", "Prowlarr")
	if !strings.Contains(alert, `class="notice error choosefail"`) || !strings.Contains(alert, "Rosa.1986.ITA.1080p-AAA</strong>: MagnetoDue non ha dato il file del torrent entro 45 s.") {
		t.Fatalf("red notice = %q", alert)
	}
	buttons := formsIn(alert, rows[0].action, body(w))
	if len(buttons) != 2 || buttons[0].label != "Riprova" || buttons[1].label != "Prova la successiva" {
		t.Fatalf("buttons = %+v", buttons)
	}
	if !strings.Contains(alert, "La successiva: Rosa.1986.ITA.720p-BBB") || !strings.Contains(buttons[1].attrs, `data-indexer="Alfa"`) {
		t.Errorf("the next one is not told: %q", alert)
	}

	// «Riprova»: the same release.
	w = e.post(buttons[0].action, buttons[0].values)
	mustStatus(t, w, http.StatusBadGateway)
	if got := e.adopter.chosen[len(e.adopter.chosen)-1]; got.ReleaseID != "prima" || got.Season != 0 || got.Episode != 0 {
		t.Errorf("Riprova chose %+v", got)
	}
	// «Prova la successiva»: the second, whose indexer answers 500; then its
	// next, the third, which is had: the plan.
	w = e.post(buttons[1].action, buttons[1].values)
	mustStatus(t, w, http.StatusBadGateway)
	if !strings.Contains(alertOf(body(w)), "Alfa non ha dato il file del torrent (errore 500).") {
		t.Errorf("notice of the second = %q", alertOf(body(w)))
	}
	next := formsIn(alertOf(body(w)), buttons[1].action, body(w))
	if len(next) != 2 || next[1].values.Get("release") != "terza" {
		t.Fatalf("buttons after the second = %+v", next)
	}
	w = e.post(next[1].action, next[1].values)
	mustStatus(t, w, http.StatusOK)
	mustContain(t, w, "Usare questa release?")
	if got := e.adopter.chosen; len(got) != 4 || got[1].ReleaseID != "prima" || got[2].ReleaseID != "seconda" || got[3].ReleaseID != "terza" {
		t.Errorf("chosen = %+v", got)
	}

	// The last one has no next.
	e.adopter.fetchErr["terza"] = &requests.FetchError{Indexer: "TrackerUno", Err: &indexer.StatusError{Code: 500}}
	w = e.post(next[1].action, next[1].values)
	alert = alertOf(body(w))
	if b := formsIn(alert, next[1].action, body(w)); len(b) != 1 || b[0].label != "Riprova" || !strings.Contains(alert, "nessun'altra release accettata") {
		t.Errorf("last one: %q", alert)
	}
}

// The script of the page does the amber notice: it reads the forms and the
// attributes the server writes, and says what the user reads.
func TestTheScriptCountsDownWhatTheServerSays(t *testing.T) {
	e := newEnv(t)
	js := body(e.get("/static/app.js"))
	for _, want := range []string{`"form.scegli"`, `"data-indexer"`, `"data-limite"`, `getElementById("avvisi")`,
		`"Scarico il torrent da "`, `"al massimo "`, `"ancora un momento…"`, `"notice wait"`} {
		if !strings.Contains(js, want) {
			t.Errorf("app.js lacks %s", want)
		}
	}
	r := e.addMovie()
	e.chooseSearch(r)
	page := body(e.get(fmt.Sprintf("/richieste/%d/release", r.ID)))
	for _, want := range []string{`class="scegli"`, `data-indexer="`, `data-limite="60"`, `<div id="avvisi" role="alert">`} {
		if !strings.Contains(page, want) {
			t.Errorf("the page lacks %s", want)
		}
	}
	css := body(e.get("/static/app.css"))
	if !strings.Contains(css, ".notice.wait {") {
		t.Error("no style for the amber notice")
	}
}
