package web

import (
	"context"
	"fmt"
	"html"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/store"
)

var (
	reSeen = regexp.MustCompile(`<div id="elenco" data-indirizzo="([^"]+)" data-inplace>\s*<input type="hidden" id="copieviste" name="(\w+)" value="(\d+)"`)
	reNew  = regexp.MustCompile(`<button [^>]*id="aggiornaelenco">Aggiorna l&#39;elenco</button>|<button [^>]*id="aggiornaelenco">Aggiorna l'elenco</button>`)
)

// The notice of the copies compared in the background (message 500), as the
// page asks for it: the address of the tabs, with the count the list on the
// page carries. While it works it says how far it is, and the page asks every
// 4 s; at the end the button only when copies were joined since the list was
// made; the list asked again carries the new count, and the notice goes.
func TestCopiesNotice(t *testing.T) {
	e := newEnv(t)
	r := e.addMovie()
	e.copiesSearch(r)
	set := func(c requests.CopyCheck) {
		e.adopter.mu.Lock()
		e.adopter.copies = c
		e.adopter.mu.Unlock()
	}
	set(requests.CopyCheck{Working: true, Done: 3, Total: 9, Joined: 2})
	page := body(e.get(fmt.Sprintf("/richieste/%d/release?ordina=seeder&verso=giu&tutte=1", r.ID)))
	if !strings.Contains(page, "Confronto le copie: 3 di 9…") {
		t.Fatal("the page does not say the copies are being compared")
	}
	addr, every := tabsOf(t, page)
	if every != "every 4s" || !strings.Contains(page, `<div hx-include="#copieviste"><div id="schede"`) {
		t.Errorf("the tabs ask %s", every)
	}
	seen := reSeen.FindStringSubmatch(page)
	if seen == nil {
		t.Fatal("the list does not carry its count")
	}
	ask := func(count string) string {
		w := e.do(http.MethodGet, addr+"&"+seen[2]+"="+count, nil, htmx)
		mustStatus(t, w, http.StatusOK)
		return body(w)
	}
	if f := ask(seen[3]); !strings.Contains(f, "Confronto le copie: 3 di 9…") || reNew.MatchString(f) {
		t.Errorf("while it works:\n%s", f)
	}
	set(requests.CopyCheck{Joined: 2})
	if f := ask(seen[3]); strings.Contains(f, "Confronto") || strings.Contains(f, "Trovate") || reNew.MatchString(f) {
		t.Errorf("ended with nothing joined:\n%s", f)
	}
	set(requests.CopyCheck{Joined: 3})
	f := ask(seen[3])
	if _, every := tabsOf(t, f); !strings.Contains(f, "Trovate altre copie uguali") || !reNew.MatchString(f) || every != "every 30s" {
		t.Errorf("ended with copies joined, %s:\n%s", every, f)
	}
	// The list, asked again at the address it carries: the same sort, all of it.
	list := html.UnescapeString(seen[1])
	if !strings.Contains(list, "ordina=seeder&verso=giu") || !strings.Contains(list, "tutte=1") {
		t.Errorf("the address of the list is %q", list)
	}
	again := reSeen.FindStringSubmatch(body(e.get("/" + list)))
	if again == nil || again[3] != "3" || strings.Contains(ask(again[3]), "Trovate") {
		t.Errorf("the list asked again carries %q", again)
	}
}

func hashRow(e *env, id, title, ix, status, hash string, seeders int) store.FoundRelease {
	return store.FoundRelease{ReleaseID: id, Status: status, Title: title, Indexer: ix, Indexers: ix, Size: 9_000_000_000, Seeders: seeders, Score: 100, InfoHash: hash, FoundAt: e.now}
}

// Rows with one hash and other names are one row (message 500): the accepted
// name leads it, with the most seeders, and the copies go by seeders.
func TestReleasesWithOneHashAreOneRow(t *testing.T) {
	e := newEnv(t)
	r := e.addMovie()
	h := hash40("a")
	if err := e.st.ReplaceFound(context.Background(), r.ID, 0, 0, []store.FoundRelease{
		hashRow(e, "ita", "Rosa 1986 1080p ITA FHC", "Corallo", store.FoundAccepted, h, 3),
		hashRow(e, "mid", "Rosa 1986 1080p iTA by FHC", "Lime", store.FoundAccepted, h, 40),
		hashRow(e, "eng", "Rosa 1986 1080p NF FHC", "Leet", store.FoundRejected, strings.ToUpper(h), 230),
	}); err != nil {
		t.Fatal(err)
	}
	rows := relRows(body(e.get(fmt.Sprintf("/richieste/%d/release", r.ID))))
	if len(rows) != 1 || relRowTitle(rows[0]) != "Rosa 1986 1080p ITA FHC" || !strings.Contains(rows[0], "<summary>3 copie</summary>") || !strings.Contains(rows[0], "<td>230</td>") {
		t.Fatalf("rows %q", rows)
	}
	var order []string
	for _, m := range regexp.MustCompile(`<li data-release="(\w+)">`).FindAllStringSubmatch(rows[0], -1) {
		order = append(order, m[1])
	}
	if !slices.Equal(order, []string{"eng", "mid", "ita"}) {
		t.Errorf("copies in the order %q, want by seeders", order)
	}
}

// A copy with another name found to be the torrent sent goes under the row
// of its grab, and its namesakes with it (message 502): no row apart, the
// note of the doubt and the button on the ones with no hash.
func TestTheNamesakesOfACopyFollowItUnderItsGrab(t *testing.T) {
	for _, method := range []string{requests.MethodAdopted, ""} {
		t.Run("method="+method, func(t *testing.T) {
			e := newEnv(t)
			r := e.addMovie()
			h, id := hash40("a"), "sent"
			if method != "" {
				id = "adopted:" + h
			}
			if _, err := e.st.AddGrab(context.Background(), store.Grab{RequestID: r.ID, ReleaseID: id, InfoHash: h, Title: "Rosa 1986 1080p ITA FHC", Method: method, Size: 9_000_000_000, State: store.GrabDownloading}); err != nil {
				t.Fatal(err)
			}
			rows := []store.FoundRelease{
				hashRow(e, "sent", "Rosa 1986 1080p ITA FHC", "Corallo", store.FoundAccepted, h, 3),
				hashRow(e, "other", "Rosa Edizione 1986 1080p iTA FHC", "Lime", store.FoundAccepted, h, 40),
				hashRow(e, "namesake", "Rosa.Edizione.1986.1080p.iTA.FHC.mkv", "Leet", store.FoundAccepted, "", 20),
				hashRow(e, "apart", "Rosa 1986 1080p ITA ALTRO", "Leet", store.FoundAccepted, "", 10),
			}
			if method != "" {
				rows = rows[1:] // one copy only under a torrent added by hand
			}
			if err := e.st.ReplaceFound(context.Background(), r.ID, 0, 0, rows); err != nil {
				t.Fatal(err)
			}
			list := fmt.Sprintf("/richieste/%d/release", r.ID)
			page := body(e.get(list))
			got := relRows(page)
			if len(got) != 2 {
				t.Fatalf("%d rows, want the one of the grab and the one apart:\n%s", len(got), strings.Join(got, "\n"))
			}
			if !strings.Contains(got[0], "forse lo stesso torrent di") || !strings.Contains(got[0], "già inviata: ") {
				t.Errorf("the row of the grab:\n%s", got[0])
			}
			var sends []string
			for _, f := range formsIn(got[0], list, page) {
				if strings.HasSuffix(f.action, "/scegli") {
					sends = append(sends, f.values.Get("release"))
				}
			}
			if !slices.Equal(sends, []string{"namesake"}) {
				t.Errorf("buttons for %q, want the namesake only", sends)
			}
		})
	}
}
