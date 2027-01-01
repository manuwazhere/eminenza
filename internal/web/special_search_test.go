package web

import (
	"context"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/store"
)

var spLinkRe = regexp.MustCompile(`<a class="(btn small)" href="(cerca-torrent\?[^"]*)">([^<]*)(?:<span class="sr"> (S00E\d+)</span>)?</a>`)

// specialsListOf is the list of the specials of r as the browser gets it: the
// closed row of the panel gives the address.
func (e *env) specialsListOf(r store.Request) string {
	e.t.Helper()
	src := html.UnescapeString(hxGet.FindStringSubmatch(e.panelOf(r))[1])
	w := e.do(http.MethodGet, "/"+src, nil, htmx)
	mustStatus(e.t, w, http.StatusOK)
	return body(w)
}

// Each special of the list that was not sent has «Cerca torrent», a link to
// the free search by name, and no form to the search again of the list: S2 is
// gone.
func TestSpecialsListSearchesInCercaTorrent(t *testing.T) {
	e := newEnvWith(t, func(o *Options) { o.TorrentBrowser = newFakeBrowser(t) })
	r := e.specialsShowBare(3)
	list := e.specialsListOf(r)
	if strings.Contains(list, "<form") || strings.Contains(list, "spsearch") || strings.Contains(list, "release/rifai") {
		t.Errorf("a form in the list of the specials:\n%s", list)
	}
	byName := map[string]url.Values{}
	for _, m := range spLinkRe.FindAllStringSubmatch(list, -1) {
		u, err := url.Parse(html.UnescapeString(m[2]))
		if err != nil {
			t.Fatal(err)
		}
		if m[1] == "btn small" && m[3] == "Cerca torrent" {
			byName[m[4]] = u.Query()
		}
	}
	if len(byName) != 3 {
		t.Fatalf("links by name %v, want three:\n%s", byName, list)
	}
	n := byName["S00E02"]
	if n.Get("q") != "Chernobyl Speciale 2" {
		t.Errorf("text = %q", n.Get("q"))
	}
	if n.Get("richiesta") != fmt.Sprint(r.ID) || n.Get("stagione") != "0" || n.Get("episodio") != "2" {
		t.Errorf("context = %v", n)
	}
}

// Without the free search the list has no search to offer.
func TestSpecialsListWithoutCercaTorrentHasNoSearch(t *testing.T) {
	e := newEnv(t)
	r := e.specialsShow(3)
	list := e.specialsListOf(r)
	if strings.Contains(list, "cerca-torrent") || strings.Contains(list, "<form") {
		t.Errorf("a search without the free search:\n%s", list)
	}
}

// The search again of the list does not take a special any more (a special is
// searched in «Cerca torrent»): 400, nothing searched, no job. Episode 0 of
// season 0 of a show is an ordinary entry, as before.
func TestResearchRefusesASpecial(t *testing.T) {
	e := newEnv(t)
	r := e.specialsShow(3)
	path := fmt.Sprintf("/richieste/%d/release/rifai", r.ID)
	mustStatus(t, e.post(path, url.Values{"stagione": {"0"}, "episodio": {"2"}}), http.StatusBadRequest)
	if e.srv.jobs.running(r.ID) || len(e.searcher.researchedList()) != 0 {
		t.Error("a special was searched again from the list")
	}
	mustStatus(t, e.post(path, url.Values{"stagione": {"0"}, "episodio": {"0"}}), http.StatusSeeOther)
	waitFor(t, func() bool { return len(e.searcher.researchedList()) == 1 })
}

// The page of the releases of a special (with a list saved before S2 went
// away) says that it is searched by hand and chosen with «Usa questa»: the
// buttons to use a release are active, and «Rifai la ricerca» is disabled.
func TestSpecialReleasesPageCanSend(t *testing.T) {
	e := newEnv(t)
	r := e.specialsShow(3)
	if err := e.st.SetItem(context.Background(), r.ID, 0, 2, store.StateRequested, ""); err != nil {
		t.Fatal(err)
	}
	err := e.st.ReplaceFound(context.Background(), r.ID, 0, 2, []store.FoundRelease{
		{ReleaseID: "uno", Status: store.FoundAccepted, Title: "Chernobyl.S00E02.ITA.1080p-AAA", Indexer: "Alfa", Indexers: "Alfa", Score: 100, FoundAt: e.now}})
	if err != nil {
		t.Fatal(err)
	}
	path := fmt.Sprintf("/richieste/%d/release?stagione=0&episodio=2", r.ID)
	w := e.get(path)
	page := body(w)
	mustContain(t, w, "Chernobyl.S00E02.ITA.1080p-AAA", "puntata speciale", "scegli con «Usa questa»")
	mustNotContain(t, w, "invia la migliore release", "non è ancora attivo")
	m := reForm.FindStringSubmatch(page)
	if m == nil || strings.Contains(m[0], "disabled") || !strings.Contains(m[0], `name="stagione" value="0"`) || !strings.Contains(m[0], `name="episodio" value="2"`) {
		t.Errorf("«Usa questa» is disabled or does not ask for (0, 2):\n%s", m)
	}
	if _, disabled := researchForm(t, path, page); !disabled {
		t.Error("«Rifai la ricerca» of a special is enabled")
	}
}

// «Usa questa» of a special posts what the page says (season 0, the episode)
// and asks for the plan of that entry; the confirmation adopts it.
func TestSpecialChoosePostsTheEntryOfThePage(t *testing.T) {
	e := newEnv(t)
	r := e.specialsShow(3)
	if err := e.st.SetItem(context.Background(), r.ID, 0, 2, store.StateRequested, ""); err != nil {
		t.Fatal(err)
	}
	err := e.st.ReplaceFound(context.Background(), r.ID, 0, 2, []store.FoundRelease{
		{ReleaseID: "uno", Status: store.FoundAccepted, Title: "Chernobyl.S00E02.ITA.1080p-AAA", Indexer: "Alfa", Indexers: "Alfa", Score: 100, FoundAt: e.now}})
	if err != nil {
		t.Fatal(err)
	}
	path := fmt.Sprintf("/richieste/%d/release?stagione=0&episodio=2", r.ID)
	page := body(e.get(path))
	forms := formsIn(page, path, page)
	if len(forms) != 1 || forms[0].label != "Usa questa" {
		t.Fatalf("forms = %+v", forms)
	}
	w := e.post(forms[0].action, forms[0].values)
	mustStatus(t, w, http.StatusOK)
	got := e.adopter.chosen
	if len(got) != 1 || got[0].Season != 0 || got[0].Episode != 2 || got[0].ReleaseID != "uno" || got[0].RequestID != r.ID {
		t.Fatalf("chosen = %+v", got)
	}
}

// A special created by a search by hand is no item left to search, and no
// search is waited for on its account: the page does not poll for ever.
func TestSpecialItemIsNotLeftToSearch(t *testing.T) {
	e := newEnv(t)
	r := e.specialsShow(3)
	items0, _ := e.st.Items(context.Background(), r.ID)
	for _, it := range items0 {
		if err := e.st.SetItem(context.Background(), r.ID, it.Season, it.Episode, store.StateSent, ""); err != nil {
			t.Fatal(err)
		}
	}
	if err := e.st.SetItem(context.Background(), r.ID, 0, 2, store.StateRequested, ""); err != nil {
		t.Fatal(err)
	}
	left, err := e.srv.leftToSearch(context.Background(), r)
	if err != nil || left {
		t.Errorf("leftToSearch = %v, %v, want false: a special is searched by hand only", left, err)
	}
	items, _ := e.st.Items(context.Background(), r.ID)
	grabs, _ := e.st.Grabs(context.Background(), r.ID)
	if _, _, _, waiting, err := e.srv.releaseTabs(context.Background(), r, items, grabs, [2]int{-1, -1}); err != nil || waiting {
		t.Errorf("releaseTabs waiting = %v, %v: a special with no list does not wait for one", waiting, err)
	}
}
