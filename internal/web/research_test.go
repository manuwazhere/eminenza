package web

import (
	"context"
	"errors"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/svcerr"
)

var (
	reRifai    = regexp.MustCompile(`(?s)<form class="rifai"([^>]*)>(.*?)</form>`)
	reSearched = regexp.MustCompile(`l'elenco è quello dell'ultima ricerca \(([^)]*)\)`)
)

// researchForm reads «Rifai la ricerca» of a page of the releases as the
// browser has it: the form, its fields, the label and whether it is disabled.
func researchForm(t *testing.T, path, page string) (f sentForm, disabled bool) {
	t.Helper()
	m := reRifai.FindStringSubmatch(page)
	if m == nil {
		t.Fatalf("no «Rifai la ricerca» in the page:\n%s", page)
	}
	at, _ := url.Parse("http://arr.lan" + path)
	if b := baseRe.FindStringSubmatch(page); b != nil {
		at, _ = at.Parse(b[1])
	}
	f = sentForm{attrs: m[1], values: url.Values{}}
	if a := reAction.FindStringSubmatch(m[1]); a != nil {
		u, _ := at.Parse(a[1])
		f.action = u.Path
	}
	for _, in := range reInput.FindAllStringSubmatch(m[2], -1) {
		f.values.Add(in[1], in[2])
	}
	b := regexp.MustCompile(`(?s)<button([^>]*)>(.*?)</button>`).FindStringSubmatch(m[2])
	if b == nil {
		t.Fatalf("no button in the form:\n%s", m[2])
	}
	f.label = strings.TrimSpace(b[2])
	return f, strings.Contains(b[1], "disabled")
}

// researchShow is a show with a saved search for seasons 3 and 4.
func (e *env) researchShow() store.Request {
	e.t.Helper()
	r, _, err := e.st.AddRequest(context.Background(), store.Request{Kind: "tv", TMDBID: 105, Title: "Sex and the City", Year: 1998}, []store.Item{{Season: 3}, {Season: 4}})
	if err != nil {
		e.t.Fatal(err)
	}
	e.found(r, 3)
	e.found(r, 4)
	return r
}

// D51: «Rifai la ricerca» is in the page of the releases when there is a tab,
// carries the entry of the open tab, and is sent as the browser sends it. The
// search runs in the background; the page says how it went. The text no longer
// says that the page does not ask the indexers.
func TestResearchButtonSearchesTheOpenTab(t *testing.T) {
	e := newEnv(t)
	r := e.researchShow()
	path := fmt.Sprintf("/richieste/%d/release?stagione=4&episodio=0", r.ID)
	page := body(e.get(path))
	f, disabled := researchForm(t, path, page)
	if f.label != "Rifai la ricerca" || disabled || f.values.Get("stagione") != "4" || f.values.Get("episodio") != "0" || f.action != fmt.Sprintf("/richieste/%d/release/rifai", r.ID) {
		t.Fatalf("form = %+v disabled %v", f, disabled)
	}
	if strings.Contains(page, "non interroga gli indexer") {
		t.Error("the page still says that it does not ask the indexers")
	}
	e.searcher.researchResult = requests.ResearchResult{ListOnly: true, Found: 5, Accepted: 2}
	w := e.post(f.action, f.values)
	mustStatus(t, w, http.StatusSeeOther)
	waitFor(t, func() bool { return !e.srv.jobs.running(r.ID) })
	if got := e.searcher.researchedList(); len(got) != 1 || got[0] != [3]int64{r.ID, 4, 0} {
		t.Fatalf("searched = %v, want the season 4 tab", got)
	}
	again := e.follow(path)
	mustContain(t, again, "Stagione 4 (pacchetto): elenco aggiornato, 5 release trovate (2 accettate). Non è stato inviato né sostituito nulla.")
	// The other tab has no word of it.
	mustNotContain(t, e.get(fmt.Sprintf("/richieste/%d/release?stagione=3&episodio=0", r.ID)), "elenco aggiornato")
}

// With no saved search there is no tab and no button: the text of today stays.
func TestResearchButtonOnlyWithATab(t *testing.T) {
	e := newEnv(t)
	r := e.addShow()
	page := body(e.get(fmt.Sprintf("/richieste/%d/release", r.ID)))
	if !strings.Contains(page, "Nessuna ricerca salvata per questa richiesta: usa «Cerca ora» nella pagina della richiesta.") {
		t.Errorf("the text of today is gone:\n%s", page)
	}
	if strings.Contains(page, "Rifai la ricerca") || strings.Contains(page, `class="rifai"`) {
		t.Error("a button without a tab")
	}
}

// What the button does is told on the page: with no release taken it sends
// the best one, with one taken it only updates the list.
func TestResearchNoteSaysWhatTheButtonDoes(t *testing.T) {
	e := newEnv(t)
	r := e.addMovie()
	e.chooseSearch(r)
	path := fmt.Sprintf("/richieste/%d/release", r.ID)
	mustContain(t, e.get(path), "«Rifai la ricerca» interroga di nuovo gli indexer e invia la migliore release.")
	e.addGrab(r, "1111111111111111111111111111111111111111", store.GrabImported, 1)
	w := e.get(path)
	mustContain(t, w, "«Rifai la ricerca» interroga di nuovo gli indexer e aggiorna solo l'elenco: non invia né sostituisce nulla, per scegliere resta «Usa questa».")
	mustNotContain(t, w, "invia la migliore release", "non interroga gli indexer")
}

// While the search runs the button waits, and the page loads again by itself
// when it ends (a search for another entry, or by «Cerca ora», does not).
func TestResearchPageWaitsForTheEndOfTheSearch(t *testing.T) {
	e := newEnv(t)
	r := e.researchShow()
	path := fmt.Sprintf("/richieste/%d/release?stagione=3&episodio=0", r.ID)
	f, _ := researchForm(t, path, body(e.get(path)))
	e.searcher.researchGate = make(chan struct{})
	e.searcher.researchResult = requests.ResearchResult{ListOnly: true, Found: 1, Accepted: 1}
	mustStatus(t, e.post(f.action, f.values), http.StatusSeeOther)
	waitFor(t, func() bool { return len(e.searcher.researchedList()) == 1 })

	page := body(e.follow(path))
	if _, disabled := researchForm(t, path, page); !disabled {
		t.Error("the button does not wait for the search that runs")
	}
	if !strings.Contains(page, "Ricerca in corso") {
		t.Error("the page does not say that a search runs")
	}
	addr, every := tabsOf(t, page)
	if every != "every 10s" || !strings.HasSuffix(addr, "&cerca=1") {
		t.Fatalf("tabs ask at %q, %s", addr, every)
	}
	w := e.do(http.MethodGet, addr, nil, htmx)
	if w.Header().Get("HX-Refresh") != "" {
		t.Error("loaded again while the search runs")
	}
	if a, _ := tabsOf(t, body(w)); !strings.HasSuffix(a, "&cerca=1") {
		t.Errorf("the tabs forgot the search that runs: %q", a)
	}
	// The other tab: the button waits too (one search of the request at a time),
	// but the page is not loaded again for a search that is not its own.
	other := fmt.Sprintf("/richieste/%d/release?stagione=4&episodio=0", r.ID)
	op := body(e.get(other))
	if _, disabled := researchForm(t, other, op); !disabled {
		t.Error("the button of the other tab does not wait")
	}
	if a, _ := tabsOf(t, op); strings.Contains(a, "cerca=1") {
		t.Errorf("the other tab waits for a search that is not its own: %q", a)
	}

	close(e.searcher.researchGate)
	waitFor(t, func() bool { return !e.srv.jobs.running(r.ID) })
	if w := e.do(http.MethodGet, addr, nil, htmx); w.Header().Get("HX-Refresh") != "true" {
		t.Errorf("the search ended: HX-Refresh %q, want true", w.Header().Get("HX-Refresh"))
	}
}

// With every indexer down the list stays the one before and the page says
// so: the time at the top is the old one, the list is the old one.
func TestResearchFailureKeepsTheListAndSaysSo(t *testing.T) {
	e := newEnv(t)
	r := e.researchShow()
	path := fmt.Sprintf("/richieste/%d/release?stagione=3&episodio=0", r.ID)
	before := body(e.get(path))
	was := reSearched.FindStringSubmatch(before)
	if was == nil {
		t.Fatalf("no time at the top:\n%s", before)
	}
	f, _ := researchForm(t, path, before)
	e.searcher.researchErr = svcerr.New("Prowlarr", svcerr.Unreachable, errors.New("dial tcp 10.1.1.1:9696 refused, apikey="+secretKey))
	mustStatus(t, e.post(f.action, f.values), http.StatusSeeOther)
	waitFor(t, func() bool { return !e.srv.jobs.running(r.ID) })

	aw := e.follow(path)
	after := body(aw)
	mustContain(t, aw, `class="notice error"`, "Show.S03.ITA.1080p")
	if want := "Stagione 3 (pacchetto): ricerca non riuscita. Prowlarr non risponde: riprova più tardi. L'elenco resta quello dell'ultima ricerca."; !strings.Contains(html.UnescapeString(after), want) {
		t.Errorf("page lacks %q", want)
	}
	mustNotContain(t, aw, "10.1.1.1", secretKey)
	if now := reSearched.FindStringSubmatch(after); now == nil || now[1] != was[1] {
		t.Errorf("the time at the top changed: %v -> %v", was, now)
	}
	if found, _ := e.st.Found(context.Background(), r.ID, 3, 0); len(found) != 1 {
		t.Errorf("saved list = %+v", found)
	}
}

// Not without Prowlarr, not for a form that is not one.
func TestResearchRefusals(t *testing.T) {
	e := newEnv(t)
	r := e.researchShow()
	path := fmt.Sprintf("/richieste/%d/release/rifai", r.ID)
	mustStatus(t, e.post(path, url.Values{"stagione": {"x"}, "episodio": {"0"}}), http.StatusBadRequest)
	mustStatus(t, e.post(path, url.Values{"stagione": {"-1"}, "episodio": {"0"}}), http.StatusBadRequest)
	mustStatus(t, e.post("/richieste/99/release/rifai", url.Values{"stagione": {"3"}, "episodio": {"0"}}), http.StatusNotFound)
	e.srv.opt.Searcher = nil
	mustStatus(t, e.post(path, url.Values{"stagione": {"3"}, "episodio": {"0"}}), http.StatusServiceUnavailable)
	page := body(e.get(fmt.Sprintf("/richieste/%d/release?stagione=3&episodio=0", r.ID)))
	if _, disabled := researchForm(t, "/x", page); !disabled {
		t.Error("the button works without Prowlarr")
	}
	if n := len(e.searcher.researchedList()); n != 0 {
		t.Errorf("searched %d times", n)
	}
}
