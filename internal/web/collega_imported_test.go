package web

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/requests"
)

var reConfirmForms = regexp.MustCompile(`(?s)<form class="confirm" method="post" action="([^"]+)">(.*?)</form>`)

// formWithAction reads, from the markup of a page, the confirmation form that
// goes to an address ending in suffix: its address and its hidden fields, as
// the browser sends them.
func formWithAction(t *testing.T, page, suffix string) (string, url.Values) {
	t.Helper()
	for _, m := range reConfirmForms.FindAllStringSubmatch(page, -1) {
		if !strings.HasSuffix(m[1], suffix) {
			continue
		}
		form := url.Values{}
		for _, in := range reInput.FindAllStringSubmatch(m[2], -1) {
			form.Add(in[1], in[2])
		}
		return linkOf(m[1]), form
	}
	t.Fatalf("no form to %s in:\n%s", suffix, page)
	return "", nil
}

// planOfImported opens the list of the releases, uses the first one, asks to
// replace, and returns the page of the plan, every step sent as the browser
// sends it.
func planOfImported(t *testing.T, e *env) (*httptest.ResponseRecorder, int64) {
	t.Helper()
	r := e.addMovie()
	e.savedSearch(r)
	listPath := fmt.Sprintf("/richieste/%d/release", r.ID)
	list := body(e.get(listPath))
	rows := formsIn(list, listPath, list)
	if len(rows) == 0 {
		t.Fatalf("no «Usa questa» form in:\n%s", list)
	}
	w := e.post(rows[0].action, rows[0].values)
	mustStatus(t, w, http.StatusOK)
	action, form := formWithAction(t, body(w), "/collega/sostituisci")
	w = e.post(action, form)
	mustStatus(t, w, http.StatusOK)
	return w, r.ID
}

// The plan of replacing an imported item lists the library files that go
// away (upper bound), says the old torrent is not touched now and that the
// library changes only after the import; the confirmation form of the markup
// carries out the plan, and the outcome says the old torrent seeds on.
func TestReplaceOfAnImportedItemShowsTheLibraryFilesAndWaits(t *testing.T) {
	e := newEnv(t)
	e.adopter.covered, e.adopter.imported = true, true
	e.adopter.libraryFiles = []string{"/srv/media/movies/Il nome della rosa (1986)/Il nome della rosa (1986).it.srt", "/srv/media/movies/Il nome della rosa (1986)/Il nome della rosa (1986).mkv"}
	page, id := planOfImported(t, e)
	mustContain(t, page, "Dalla libreria andranno via:",
		"Il nome della rosa (1986).it.srt", "Il nome della rosa (1986).mkv",
		"i file con lo stesso nome del nuovo vengono sostituiti dal nuovo, non persi",
		"Il torrent vecchio non viene toccato ora",
		"Il download sostituito è già in libreria:",
		"resta in libreria e a seminare finché il torrent nuovo non è importato")
	// The choice of removing now is not offered: the old torrent is not touched.
	mustNotContain(t, page, "collega/subito", "Toglilo subito", "sotto il minimo di rapporto")

	action, form := formWithAction(t, body(page), "/collega/conferma")
	if action != fmt.Sprintf("/richieste/%d/collega/conferma", id) {
		t.Errorf("action = %s", action)
	}
	w := e.post(action, form)
	mustStatus(t, w, http.StatusOK)
	mustContain(t, w, "resta a seminare, e la libreria non è cambiata", "del torrent nuovo, tutto o niente")
	if got := e.adopter.adopted; len(got) != 1 || !got[0].Replaces[0].Imported {
		t.Errorf("adopted = %+v", got)
	}
}

// A forged «subito» does not change an imported replace: it is ignored.
func TestForceNowIsIgnoredForAnImportedReplace(t *testing.T) {
	e := newEnv(t)
	e.adopter.covered, e.adopter.imported = true, true
	e.adopter.libraryFiles = []string{"/srv/media/movies/Rosa/Rosa.mkv"}
	page, id := planOfImported(t, e)
	_, form := formWithAction(t, body(page), "/collega/conferma")
	w := e.post(fmt.Sprintf("/richieste/%d/collega/subito", id), url.Values{"piano": {form.Get("piano")}, "subito": {"si"}})
	mustStatus(t, w, http.StatusOK)
	mustContain(t, w, "Dalla libreria andranno via:")
	mustNotContain(t, w, "Hai scelto di togliere subito", "Toglilo subito")
	for _, ar := range e.adopter.planned {
		if ar.ForceNow {
			t.Errorf("planned with ForceNow: %+v", ar)
		}
	}
}

// An imported item the swap cannot take whole is refused with a message that
// says why and what to do instead.
func TestImportedRefusalMessage(t *testing.T) {
	e := newEnv(t)
	e.adopter.covered = true
	e.adopter.planErr = fmt.Errorf("%w: Serie.S01.PACK", requests.ErrAdoptImported)
	r := e.addMovie()
	e.savedSearch(r)
	listPath := fmt.Sprintf("/richieste/%d/release", r.ID)
	list := body(e.get(listPath))
	rows := formsIn(list, listPath, list)
	w := e.post(rows[0].action, rows[0].values)
	action, form := formWithAction(t, body(w), "/collega/sostituisci")
	w = e.post(action, form)
	mustStatus(t, w, http.StatusConflict)
	mustContain(t, w, "«Serie.S01.PACK»", "pacchetto della stagione intera", "elimina prima dalla libreria")
	mustNotContain(t, w, "non si può sostituire</")
}
