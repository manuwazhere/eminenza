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

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/store"
)

// D55, commit 4: the rows of the list built from the grabs.

const handTitle = "Rosa.Aggiunto.A.Mano.1986.1080p.ITA"

// handReplacing is a film whose old grab («buona», oldTitle) is replaced by a
// torrent added by hand, downloading: the old one with its mark of removal
// on and its torrent stopped in the client (D38), so the choice can be
// cancelled. search saves the list of savedSearch first.
func (e *env) handReplacing(client *cancelClient, search bool) replacing {
	e.t.Helper()
	ctx := context.Background()
	r := e.addMovie()
	if search {
		e.savedSearch(r)
	}
	old, err := e.st.AddGrab(ctx, store.Grab{RequestID: r.ID, ReleaseID: "buona", InfoHash: hash40("b"), Title: oldTitle, Method: requests.MethodManual})
	if err != nil {
		e.t.Fatal(err)
	}
	if err := e.st.SetGrabState(ctx, old.ID, store.GrabReplaced); err != nil {
		e.t.Fatal(err)
	}
	if err := e.st.SetRemovePending(ctx, old.ID, true); err != nil {
		e.t.Fatal(err)
	}
	nw, err := e.st.AddGrab(ctx, store.Grab{RequestID: r.ID, ReleaseID: "adopted:" + hash40("c"), InfoHash: hash40("c"), Title: handTitle, Method: requests.MethodAdopted})
	if err != nil {
		e.t.Fatal(err)
	}
	if err := e.st.SetItem(ctx, r.ID, 0, 0, store.StateSent, ""); err != nil {
		e.t.Fatal(err)
	}
	client.put(hash40("b"), "Rosa.B", download.StatePaused, .5)
	client.put(hash40("c"), "Rosa.C", download.StateActive, .2)
	return replacing{r: r, old: old, new: nw}
}

var reTabHref = regexp.MustCompile(`<nav class="tabs"[^>]*>(?s:(.*?))</nav>`)
var reHref = regexp.MustCompile(`href="([^"]*)"`)

// tabHrefs are the addresses of the tabs of a page, as written in it.
func tabHrefs(page string) []string {
	m := reTabHref.FindStringSubmatch(page)
	if m == nil {
		return nil
	}
	var out []string
	for _, h := range reHref.FindAllStringSubmatch(m[1], -1) {
		out = append(out, html.UnescapeString(h[1]))
	}
	return out
}

// checkHandAtTheTop checks the row of the torrent added by hand: first, its
// title with «torrent importato a mano», its state and «Annulla scelta» for
// its grab, taken from the markup.
func checkHandAtTheTop(t *testing.T, page, listPath string, rp replacing) {
	t.Helper()
	if order := rowOrder(page); len(order) == 0 || order[0] != handTitle || count(order, handTitle) != 1 {
		t.Fatalf("rows = %q: want the torrent added by hand first, once", order)
	}
	i := strings.Index(page, `<span class="reltitle">`+handTitle+`</span>`)
	if row := page[i:]; !strings.HasPrefix(row[strings.Index(row, `<span class="sub">`):], `<span class="sub">torrent importato a mano</span>`) {
		t.Errorf("the release cell of the hand row = %q", row[:strings.Index(row, "</th>")])
	}
	cell := releaseCell(t, page, handTitle)
	forms := cancelFormsIn(cell, listPath, page)
	if len(forms) != 1 || forms[0].label != "Annulla scelta" || forms[0].values.Get("grab") != fmt.Sprint(rp.new.ID) || !saysInUse(cell, "in download") {
		t.Errorf("the cell of the hand row = %q, forms %+v", cell, forms)
	}
	if f := formsIn(cell, listPath, page); len(f) != 0 {
		t.Errorf("the hand row offers «Usa questa»: %+v", f)
	}
}

// checkOldUnder checks that the old one is right under the hand row, once,
// with only its state.
func checkOldUnder(t *testing.T, page, listPath string) {
	t.Helper()
	order := rowOrder(page)
	if len(order) < 2 || order[1] != oldTitle || count(order, oldTitle) != 1 {
		t.Fatalf("rows = %q: want the old one second, once", order)
	}
	cell := releaseCell(t, page, oldTitle)
	if len(formsIn(cell, listPath, page)) != 0 || len(cancelFormsIn(cell, listPath, page)) != 0 || !strings.Contains(cell, html.EscapeString(oldWhileDownloadingText)) {
		t.Errorf("the cell of the old one = %q: want only its state", cell)
	}
}

// A torrent added by hand BEFORE any search: the item has a tab and the row
// at the top, with the old one under it, built from the grabs.
func TestHandTorrentBeforeTheSearchIsAtTheTop(t *testing.T) {
	e, client := newCancelEnv(t)
	rp := e.handReplacing(client, false)
	listPath := fmt.Sprintf("/richieste/%d/release", rp.r.ID)
	w := e.get(listPath)
	mustStatus(t, w, http.StatusOK)
	page := body(w)
	mustNotContain(t, w, "Nessuna ricerca salvata")
	mustContain(t, w, "non c'è una ricerca salvata, qui ci sono solo i download scelti per lei")
	checkHandAtTheTop(t, page, listPath, rp)
	checkOldUnder(t, page, listPath)
	if order := rowOrder(page); len(order) != 2 {
		t.Errorf("rows = %q", order)
	}

	// The tabs asked again by the page keep the item.
	w = e.do(http.MethodGet, fmt.Sprintf("/richieste/%d/release/schede?stagione=0&episodio=0&visti=0-0", rp.r.ID), nil, htmx)
	mustStatus(t, w, http.StatusOK)
	if w.Header().Get("HX-Refresh") != "" {
		t.Errorf("the tabs ask for a reload: %v", w.Header())
	}
}

// Added AFTER the search, and then the search made again («Rifai la
// ricerca», or a search of D48, both write the list anew): the hand row stays
// first; the old one, in the search, moved under it once; out of the new
// list, its row built from its grab, still under it.
func TestHandTorrentAfterTheSearchStaysAtTheTop(t *testing.T) {
	e, client := newCancelEnv(t)
	rp := e.handReplacing(client, true)
	listPath := fmt.Sprintf("/richieste/%d/release", rp.r.ID)
	page := body(e.get(listPath))
	checkHandAtTheTop(t, page, listPath, rp)
	checkOldUnder(t, page, listPath)
	if order := rowOrder(page); len(order) != 4 {
		t.Errorf("rows = %q: want the three of the search and the hand row", order)
	}

	if err := e.st.ReplaceFound(context.Background(), rp.r.ID, 0, 0, []store.FoundRelease{
		{ReleaseID: "altra", Status: store.FoundAccepted, Title: "Il.Nome.Della.Rosa.1986.720p.ITA", Score: 100, FoundAt: e.now},
	}); err != nil {
		t.Fatal(err)
	}
	page = body(e.get(listPath))
	checkHandAtTheTop(t, page, listPath, rp)
	checkOldUnder(t, page, listPath)
	if order := rowOrder(page); len(order) != 3 || order[2] != "Il.Nome.Della.Rosa.1986.720p.ITA" {
		t.Errorf("rows = %q", order)
	}
}

// A hand torrent whose hash is also a release of the search is shown once,
// as the hand row.
func TestHandTorrentFoundBySearchIsShownOnce(t *testing.T) {
	e, client := newCancelEnv(t)
	rp := e.handReplacing(client, true)
	if err := e.st.ReplaceFound(context.Background(), rp.r.ID, 0, 0, []store.FoundRelease{
		{ReleaseID: "stesso", InfoHash: hash40("c"), Status: store.FoundAccepted, Title: "Lo.Stesso.Torrent", Score: 100, FoundAt: e.now},
		{ReleaseID: "altra", Status: store.FoundAccepted, Title: "Altra", Score: 100, FoundAt: e.now},
	}); err != nil {
		t.Fatal(err)
	}
	page := body(e.get(fmt.Sprintf("/richieste/%d/release", rp.r.ID)))
	if order := rowOrder(page); !slices.Equal(order, []string{handTitle, oldTitle, "Altra"}) {
		t.Errorf("rows = %q", order)
	}
}

// The hand row leads the copies of its torrent in the search (message 483):
// the two rows with its info hash, from two indexers, are in its details,
// with their pages and seeders and no button (the same torrent is already
// there); the row shows their indexers and the most seeders, not the sum. A
// release with the same name and size but another hash is a row of its own,
// with «Usa questa»: never by name.
func TestHandTorrentLeadsItsCopies(t *testing.T) {
	e, client := newCancelEnv(t)
	rp := e.handReplacing(client, true)
	const twin = "Rosa.Aggiunto.A.Mano.1986.1080p.ITA"
	if err := e.st.ReplaceFound(context.Background(), rp.r.ID, 0, 0, []store.FoundRelease{
		{ReleaseID: "guid:uno", InfoHash: strings.ToUpper(hash40("c")), Status: store.FoundAccepted, Title: "Rosa.Copia.Uno", Indexers: "TrackerUno", Size: 4 << 30, Seeders: 9, Score: 100, Details: "https://uno.example/t/1", FoundAt: e.now},
		{ReleaseID: "altra", InfoHash: hash40("d"), Status: store.FoundAccepted, Title: twin, Indexers: "TrackerTre", Size: 4 << 30, Seeders: 30, Score: 100, Details: "https://tre.example/t/3", FoundAt: e.now},
		{ReleaseID: "guid:due", InfoHash: hash40("c"), Status: store.FoundAccepted, Title: "Rosa.Copia.Due", Indexers: "TrackerDue", Size: 4 << 30, Seeders: 5, Score: 100, Details: "https://due.example/t/2", FoundAt: e.now},
	}); err != nil {
		t.Fatal(err)
	}
	listPath := fmt.Sprintf("/richieste/%d/release", rp.r.ID)
	page := body(e.get(listPath))
	rows := regexp.MustCompile(`(?s)<tr class="rel-[^"]*">.*?</tr>`).FindAllString(page, -1)
	if len(rows) != 3 {
		t.Fatalf("%d rows, want the hand row, the old one and the other torrent:\n%s", len(rows), page)
	}
	hand := rows[0]
	if !strings.Contains(hand, `<span class="reltitle">`+handTitle+`</span>`) {
		t.Fatalf("the first row is not the hand row: %s", hand)
	}
	for _, want := range []string{
		`<span class="sub">torrent importato a mano · TrackerUno, TrackerDue</span>`,
		`<summary>2 copie</summary>`,
		`https://uno.example/t/1`, `https://due.example/t/2`,
		`TrackerUno · 4,0 GiB · 9 seeder`, `TrackerDue · 4,0 GiB · 5 seeder`,
		`<td>9</td>`,
	} {
		if !strings.Contains(hand, html.EscapeString(want)) && !strings.Contains(hand, want) {
			t.Errorf("the hand row has no %q:\n%s", want, hand)
		}
	}
	th := hand[:strings.Index(hand, "</th>")]
	if f := formsIn(th, listPath, page); len(f) != 0 {
		t.Errorf("a copy of the hand torrent offers a button: %+v", f)
	}
	if strings.Count(th, "lo stesso torrent") != 2 {
		t.Errorf("the copies do not say they are the same torrent:\n%s", th)
	}
	cell := releaseCell(t, page, handTitle)
	if forms := cancelFormsIn(cell, listPath, page); len(forms) != 1 || forms[0].label != "Annulla scelta" {
		t.Errorf("the buttons of the hand row changed: %q", cell)
	}
	other := rows[2]
	if !strings.Contains(other, twin) || strings.Contains(other, "<details") {
		t.Fatalf("the release with the same name and another hash is not a row alone: %s", other)
	}
	if f := formsIn(other[strings.LastIndex(other, "<td>"):], listPath, page); len(f) != 1 || f[0].label != "Usa questa" || f[0].values.Get("release") != "altra" {
		t.Errorf("the other torrent offers %+v, want «Usa questa»", f)
	}
}

// With one copy in the search the hand row has its indexer, seeders and page,
// and no list of copies.
func TestHandTorrentWithOneCopy(t *testing.T) {
	e, client := newCancelEnv(t)
	rp := e.handReplacing(client, true)
	if err := e.st.ReplaceFound(context.Background(), rp.r.ID, 0, 0, []store.FoundRelease{
		{ReleaseID: "guid:uno", InfoHash: hash40("c"), Status: store.FoundAccepted, Title: "Rosa.Copia.Uno", Indexers: "TrackerUno", Size: 4 << 30, Seeders: 7, Score: 100, Details: "https://uno.example/t/1", FoundAt: e.now},
	}); err != nil {
		t.Fatal(err)
	}
	page := body(e.get(fmt.Sprintf("/richieste/%d/release", rp.r.ID)))
	hand := page[strings.Index(page, `<span class="reltitle">`+handTitle):]
	hand = hand[:strings.Index(hand, "</tr>")]
	for _, want := range []string{`href="https://uno.example/t/1"`, `torrent importato a mano · TrackerUno</span>`, `<td>7</td>`} {
		if !strings.Contains(hand, want) {
			t.Errorf("the hand row has no %q:\n%s", want, hand)
		}
	}
	if strings.Contains(hand, "<details") {
		t.Errorf("one copy is listed:\n%s", hand)
	}
}

// No row for a grab replaced long ago (not linked to the choice) nor for a
// choice cancelled (its release discarded): they are not the old one.
func TestNoRowForHistoricalReplacedGrabs(t *testing.T) {
	e, client := newCancelEnv(t)
	ctx := context.Background()
	r := e.addMovie()
	for _, g := range []store.Grab{
		{RequestID: r.ID, ReleaseID: "adopted:" + hash40("1"), InfoHash: hash40("1"), Title: "Storico.A.Mano", Method: requests.MethodAdopted},
		{RequestID: r.ID, ReleaseID: "vecchia", InfoHash: hash40("2"), Title: "Storico.Ricerca", Method: requests.MethodManual},
		{RequestID: r.ID, ReleaseID: "adopted:" + hash40("3"), InfoHash: hash40("3"), Title: "Annullato.A.Mano", Method: requests.MethodAdopted, Note: "sostituzione annullata a mano: il torrent non c'è più"},
	} {
		h, err := e.st.AddGrab(ctx, g)
		if err != nil {
			t.Fatal(err)
		}
		if err := e.st.SetGrabState(ctx, h.ID, store.GrabReplaced); err != nil {
			t.Fatal(err)
		}
	}
	cur, err := e.st.AddGrab(ctx, store.Grab{RequestID: r.ID, ReleaseID: "adopted:" + hash40("4"), InfoHash: hash40("4"), Title: handTitle, Method: requests.MethodAdopted})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.st.SetGrabState(ctx, cur.ID, store.GrabImported); err != nil {
		t.Fatal(err)
	}
	listPath := fmt.Sprintf("/richieste/%d/release", r.ID)
	page := body(e.get(listPath))
	if order := rowOrder(page); !slices.Equal(order, []string{handTitle}) {
		t.Errorf("rows = %q: want only the torrent added by hand", order)
	}
	cell := releaseCell(t, page, handTitle)
	if len(cancelFormsIn(cell, listPath, page)) != 0 || len(formsIn(cell, listPath, page)) != 0 || !saysInUse(cell, "in libreria") {
		t.Errorf("the cell = %q: want its state, no button", cell)
	}
	_ = client
}

// A series: a pack added by hand goes to the tab (s, 0), S01E03-04 to (1, 3),
// with no saved search for either.
func TestHandTorrentsOfASeriesHaveTheirTabs(t *testing.T) {
	e, _ := newCancelEnv(t)
	ctx := context.Background()
	r := e.addShow()
	for _, g := range []store.Grab{
		{RequestID: r.ID, Season: 1, ReleaseID: "adopted:" + hash40("5"), InfoHash: hash40("5"), Title: "Chernobyl.S01.Pacchetto", Method: requests.MethodAdopted},
		{RequestID: r.ID, Season: 1, Episode: 3, ReleaseID: "adopted:" + hash40("6"), InfoHash: hash40("6"), Title: "Chernobyl.S01E03-04", Method: requests.MethodAdopted},
	} {
		if _, err := e.st.AddGrab(ctx, g); err != nil {
			t.Fatal(err)
		}
	}
	listPath := fmt.Sprintf("/richieste/%d/release", r.ID)
	page := body(e.get(listPath))
	tabs := tabHrefs(page)
	want := []string{fmt.Sprintf("richieste/%d/release?stagione=1&episodio=0", r.ID), fmt.Sprintf("richieste/%d/release?stagione=1&episodio=3", r.ID)}
	if !slices.Equal(tabs, want) {
		t.Fatalf("tabs = %q, want %q", tabs, want)
	}
	if order := rowOrder(page); !slices.Equal(order, []string{"Chernobyl.S01.Pacchetto"}) {
		t.Errorf("rows of (1, 0) = %q", order)
	}
	if strings.Contains(page, "non si cerca da sola") {
		t.Errorf("(1, 0) is an item: «Rifai la ricerca» is offered")
	}
	page = body(e.get("/" + tabs[1]))
	if order := rowOrder(page); !slices.Equal(order, []string{"Chernobyl.S01E03-04"}) {
		t.Errorf("rows of (1, 3) = %q", order)
	}
	// (1, 3) is not an item of the request: nothing to search for it.
	if !regexp.MustCompile(`(?s)<form class="rifai".*?type="submit" disabled>Rifai la ricerca</button>`).MatchString(page) ||
		!strings.Contains(page, "questa voce non si cerca da sola") {
		t.Errorf("«Rifai la ricerca» of (1, 3) is not disabled")
	}
}

// An old torrent added by hand, linked to the choice but waiting for no
// replacement (the choice saved its library replacement and is in the
// library, whole: for a partial one see TestOldOneBehindPartialSaysWhy), has
// no button and says «non più disponibile» with why: with a hash cut short,
// its magnet cannot be made; with a full one, its source is not saved. Never «Aggiungi torrent» (adding it again is refused,
// TestHandOldOneAddedAgainByHandIsRefused).
func TestHandOldOneNotAvailableSaysWhy(t *testing.T) {
	for _, c := range []struct {
		hash, why string
	}{
		{hash40("7")[:32], "dai suoi hash salvati non si rifà il magnet"},
		{hash40("8"), "la sua sorgente non è salvata"},
	} {
		e, _ := newCancelEnv(t)
		ctx := context.Background()
		r := e.addMovie()
		old, err := e.st.AddGrab(ctx, store.Grab{RequestID: r.ID, ReleaseID: "adopted:" + c.hash, InfoHash: c.hash, Title: oldTitle, Method: requests.MethodAdopted})
		if err != nil {
			t.Fatal(err)
		}
		if err := e.st.SetGrabState(ctx, old.ID, store.GrabReplaced); err != nil {
			t.Fatal(err)
		}
		cur, err := e.st.AddGrab(ctx, store.Grab{RequestID: r.ID, ReleaseID: "adopted:" + hash40("9"), InfoHash: hash40("9"), Title: handTitle, Method: requests.MethodAdopted})
		if err != nil {
			t.Fatal(err)
		}
		if err := e.st.SetGrabState(ctx, cur.ID, store.GrabImported); err != nil {
			t.Fatal(err)
		}
		if err := e.st.SaveReplacement(ctx, r.ID, cur.ID, old.ID, []string{"/movies/Rosa (1986)/Rosa (1986).mkv"}); err != nil {
			t.Fatal(err)
		}
		listPath := fmt.Sprintf("/richieste/%d/release", r.ID)
		page := body(e.get(listPath))
		if order := rowOrder(page); !slices.Equal(order, []string{handTitle, oldTitle}) {
			t.Fatalf("rows = %q", order)
		}
		cell := releaseCell(t, page, oldTitle)
		if len(formsIn(cell, listPath, page)) != 0 || len(cancelFormsIn(cell, listPath, page)) != 0 || strings.Contains(cell, "<form") ||
			!strings.Contains(cell, "non più disponibile") || !strings.Contains(cell, html.EscapeString(c.why)) || strings.Contains(cell, "Aggiungi torrent") {
			t.Errorf("hash %s: the cell of the old one = %q", c.hash, cell)
		}
	}
}

// count is how many times s is in list.
func count(list []string, s string) int {
	n := 0
	for _, x := range list {
		if x == s {
			n++
		}
	}
	return n
}
