package web

import (
	"context"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/tmdb"
)

var reSpecialDelete = regexp.MustCompile(`<a class="btn small danger-outline" href="([^"]+)">Elimina<span class="sr"> lo speciale (S00E\d+)</span></a>`)

// specialDeleteLinks are the «Elimina» of a list of specials, by code.
func specialDeleteLinks(page string) map[string]string {
	out := map[string]string{}
	for _, m := range reSpecialDelete.FindAllStringSubmatch(page, -1) {
		out[m[2]] = html.UnescapeString(m[1])
	}
	return out
}

// planConfirmForm reads the confirmation form of a plan page as a browser sends it:
// the address it posts to and the hidden fields.
func planConfirmForm(t *testing.T, page string) (string, url.Values) {
	t.Helper()
	m := reConfirm.FindStringSubmatch(page)
	if m == nil {
		t.Fatal("no confirmation form")
	}
	form := url.Values{}
	for _, in := range reInput.FindAllStringSubmatch(m[2], -1) {
		form.Add(in[1], in[2])
	}
	at, _ := url.Parse("http://arr.lan/")
	action, _ := at.Parse(m[1])
	return action.Path, form
}

// The list of the specials of a request has «Elimina» for each special that
// has something to delete (a file of the library, a torrent) and for no other;
// the panel itself and the list of a title with no request have none. The link
// goes to the plan of the special, the confirmation is sent with the fields of
// the page, and the special goes (its torrent with its files, its rows) while
// the other specials and the request stay.
func TestDeleteASpecialFromTheList(t *testing.T) {
	e := newEnv(t)
	r := e.specialsShow(6)
	h := hash40("d")
	e.remover.torrents[h] = download.Torrent{Hash: h, Name: "Chernobyl.S00E04", ContentPath: "/downloads/Chernobyl.S00E04", Progress: .3}

	list := body(e.do(http.MethodGet, fmt.Sprintf("/richieste/%d/stagione/0/episodi", r.ID), nil, htmx))
	links := specialDeleteLinks(list)
	want := map[string]string{}
	for _, c := range []string{"S00E01", "S00E02", "S00E03", "S00E04"} {
		want[c] = fmt.Sprintf("richieste/%d/elimina?speciale=%d", r.ID, int(c[5]-'0'))
	}
	if fmt.Sprint(links) != fmt.Sprint(want) {
		t.Fatalf("links = %v, want %v (none for the specials with nothing to delete)", links, want)
	}
	if strings.Contains(e.panelOf(r), "elimina?speciale") {
		t.Error("a special link in the panel")
	}

	at, _ := url.Parse("http://arr.lan/")
	link, _ := at.Parse(links["S00E04"])
	w := e.get(link.RequestURI())
	mustStatus(t, w, http.StatusOK)
	mustContain(t, w, "Elimina lo speciale S00E04", "Speciale S00E04 di Chernobyl (2019)", "Lo speciale, i suoi file in libreria, i suoi torrent e i loro file",
		"lo speciale S00E04 dal database", "Speciali (stagione 0)", `Chernobyl.S00E04&#34;, con i file in /downloads/Chernobyl.S00E04`)
	mustNotContain(t, w, "S00E03", "stagione 1")
	page := body(w)
	if b := reConfirmBtn.FindStringSubmatch(page); b == nil || b[1] != "Sì, elimina lo speciale S00E04" {
		t.Errorf("button = %v", b)
	}
	// The tabs of the other modes carry the special.
	if !strings.Contains(page, "elimina?modo=tieni-file&amp;speciale=4") {
		t.Errorf("the tabs lose the special:\n%s", page)
	}
	action, form := planConfirmForm(t, page)
	if form.Get("speciale") != "4" || form.Has("stagione") {
		t.Fatalf("form = %v, want the special in it", form)
	}

	w = e.post(action, form)
	mustStatus(t, w, http.StatusOK)
	mustContain(t, w, "Speciale eliminato", "Speciale S00E04 di Chernobyl (2019)", `href="titolo/tv/87108">Torna alla richiesta`)
	if want := []string{h + " true"}; !slices.Equal(e.remover.deleted, want) {
		t.Errorf("deleted = %v, want %v", e.remover.deleted, want)
	}
	ctx := context.Background()
	if _, err := e.st.Request(ctx, r.ID); err != nil {
		t.Fatalf("the request is gone: %v", err)
	}
	if gs, _ := e.st.Grabs(ctx, r.ID); len(gs) != 0 {
		t.Errorf("grabs = %+v, want none", gs)
	}
	if ims, _ := e.st.Imports(ctx, r.ID); len(ims) != 3 {
		t.Errorf("imports = %d, want the 3 of the other specials", len(ims))
	}
	list = body(e.do(http.MethodGet, fmt.Sprintf("/richieste/%d/stagione/0/episodi", r.ID), nil, htmx))
	if links := specialDeleteLinks(list); len(links) != 3 || links["S00E04"] != "" {
		t.Errorf("links after the delete = %v", links)
	}
}

// No «Elimina» in the list of the specials of a title with no request.
func TestNoSpecialDeleteInTheListOfATitle(t *testing.T) {
	e, _ := titleEnv(t, 5, nil)
	w := e.do(http.MethodGet, "/titolo/tv/87108/speciali", nil, htmx)
	mustStatus(t, w, http.StatusOK)
	mustContain(t, w, "Speciale 1<")
	if strings.Contains(body(w), "elimina") || strings.Contains(body(w), "Elimina") {
		t.Errorf("a delete link in the list of a title:\n%s", body(w))
	}
}

// A special with only its item (sent by adoption, torrent already gone) has
// the link too; the only item of a request has none, and an address written
// by hand gets the reason. Wrong addresses are 400, and nothing is deleted.
func TestDeleteASpecialWhereItCannotBe(t *testing.T) {
	e := newEnv(t)
	r := e.twoSeasons(false, 0)
	e.withSpecial(r)
	list := body(e.do(http.MethodGet, fmt.Sprintf("/richieste/%d/stagione/0/episodi", r.ID), nil, htmx))
	if links := specialDeleteLinks(list); len(links) != 1 || links["S00E05"] == "" {
		t.Errorf("links = %v", links)
	}

	one, _, err := e.st.AddRequest(context.Background(), store.Request{Kind: "tv", TMDBID: 1399, Title: "Il trono di spade", Year: 2011}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.st.SetItem(context.Background(), one.ID, 0, 5, store.StateSent, ""); err != nil {
		t.Fatal(err)
	}
	w := e.get(fmt.Sprintf("/richieste/%d/elimina?speciale=5", one.ID))
	mustStatus(t, w, http.StatusConflict)
	mustContain(t, w, "è l&#39;unica cosa della richiesta")
	w = e.get(fmt.Sprintf("/richieste/%d/elimina?speciale=9", r.ID))
	mustStatus(t, w, http.StatusConflict)
	mustContain(t, w, "non c&#39;è niente da eliminare")
	mustStatus(t, e.get(fmt.Sprintf("/richieste/%d/elimina?speciale=x", r.ID)), http.StatusBadRequest)
	mustStatus(t, e.get(fmt.Sprintf("/richieste/%d/elimina?speciale=0", r.ID)), http.StatusBadRequest)
	mustStatus(t, e.get(fmt.Sprintf("/richieste/%d/elimina?speciale=", r.ID)), http.StatusBadRequest)
	mustStatus(t, e.get(fmt.Sprintf("/richieste/%d/elimina?stagione=1&speciale=5", r.ID)), http.StatusBadRequest)
	mustStatus(t, e.post(fmt.Sprintf("/richieste/%d/elimina", r.ID), url.Values{"stagione": {"1"}, "speciale": {"5"}, "conferma": {"si"}, "piano": {"x"}}), http.StatusBadRequest)
	if len(e.remover.deleted) != 0 {
		t.Errorf("deleted = %v", e.remover.deleted)
	}
}

// The plan confirmed is the one read: a torrent that came for the special
// after the page was shown makes the delete show the new plan, with nothing
// removed.
func TestDeleteASpecialWhosePlanChanged(t *testing.T) {
	e := newEnv(t)
	r := e.twoSeasons(false, 0)
	e.withSpecial(r)
	w := e.get(fmt.Sprintf("/richieste/%d/elimina?speciale=5", r.ID))
	mustStatus(t, w, http.StatusOK)
	action, form := planConfirmForm(t, body(w))

	h := hash40("again")
	if _, err := e.st.AddGrab(context.Background(), store.Grab{RequestID: r.ID, Season: 0, Episode: 5, ReleaseID: "sp5b", InfoHash: h, Title: "Chernobyl.S00E05.ITA.2", Method: "magnet"}); err != nil {
		t.Fatal(err)
	}
	e.remover.torrents[h] = download.Torrent{Hash: h, Name: "Chernobyl.S00E05.2", ContentPath: "/downloads/Chernobyl.S00E05.2", Progress: .3}
	w = e.post(action, form)
	mustStatus(t, w, http.StatusConflict)
	mustContain(t, w, "Nel frattempo qualcosa è cambiato", "Chernobyl.S00E05.2")
	if len(e.remover.deleted) != 0 {
		t.Errorf("deleted = %v", e.remover.deleted)
	}
	if gs, _ := e.st.Grabs(context.Background(), r.ID); len(gs) != 4 {
		t.Errorf("grabs = %d, want all 4 kept", len(gs))
	}
	// The new plan, confirmed, removes both torrents of the special.
	action, form = planConfirmForm(t, body(w))
	mustStatus(t, e.post(action, form), http.StatusOK)
	if len(e.remover.deleted) != 2 {
		t.Errorf("deleted = %v, want both torrents of the special", e.remover.deleted)
	}
}

// A special that has only its item (as the two the old S2 made) has no «Elimina»:
// nothing was sent or imported for it, so its action is «Cerca torrent»; the
// special with a download or a file has «Elimina» and no «Cerca torrent».
func TestSpecialWithOnlyItsItemHasCercaTorrentNotElimina(t *testing.T) {
	e := newEnvWith(t, func(o *Options) { o.TorrentBrowser = newFakeBrowser(t) })
	r := e.specialsShow(6)
	err := e.st.Tx(context.Background(), func(tx *store.Store) error {
		return tx.AddItems(context.Background(), r.ID, []store.Item{{Season: 0, Episode: 5, State: store.StateRequested}, {Season: 0, Episode: 6, State: store.StateRequested}})
	})
	if err != nil {
		t.Fatal(err)
	}
	list := body(e.do(http.MethodGet, fmt.Sprintf("/richieste/%d/stagione/0/episodi", r.ID), nil, htmx))
	links := specialDeleteLinks(list)
	if _, ok := links["S00E05"]; ok || links["S00E01"] == "" || links["S00E04"] == "" || len(links) != 4 {
		t.Errorf("delete links = %v, want S00E01-04 only", links)
	}
	for _, code := range []string{"S00E05", "S00E06"} {
		if !strings.Contains(list, `>Cerca torrent<span class="sr"> `+code) {
			t.Errorf("no «Cerca torrent» for %s:\n%s", code, list)
		}
	}
	if strings.Contains(list, `>Cerca torrent<span class="sr"> S00E01`) {
		t.Error("«Cerca torrent» next to «Elimina»")
	}
}

// The page of a special that has only its item (nothing sent, nothing in the
// library): no choice among «Elimina tutto», «Tieni i file» and «Solo la
// richiesta», no word about files or torrents, only what really goes. A special
// that has a torrent keeps the three ways.
func TestDeletePageOfABareSpecialHasNoModes(t *testing.T) {
	e := newEnv(t)
	r := e.specialsShow(6)
	err := e.st.Tx(context.Background(), func(tx *store.Store) error {
		return tx.AddItems(context.Background(), r.ID, []store.Item{{Season: 0, Episode: 5, State: store.StateRequested}})
	})
	if err != nil {
		t.Fatal(err)
	}
	w := e.get(fmt.Sprintf("/richieste/%d/elimina?speciale=5", r.ID))
	mustStatus(t, w, http.StatusOK)
	mustContain(t, w, "Elimina lo speciale S00E05", "non ha torrent né file", "Sì, elimina lo speciale S00E05", "Indietro")
	mustNotContain(t, w, "Tieni i file", "Solo la richiesta", "Elimina tutto", "i suoi file in libreria", "Cosa eliminare")
	page := body(w)
	action, form := planConfirmForm(t, page)
	w = e.post(action, form)
	mustStatus(t, w, http.StatusOK)
	mustContain(t, w, "Speciale eliminato")

	// S00E04 has a grab: the three ways are there.
	w = e.get(fmt.Sprintf("/richieste/%d/elimina?speciale=4", r.ID))
	mustStatus(t, w, http.StatusOK)
	mustContain(t, w, "Tieni i file", "Solo la richiesta", "Elimina tutto")
}

// The same for a season with no torrent and no file: no choice of the ways.
func TestDeletePageOfABareSeasonHasNoModes(t *testing.T) {
	e := newEnv(t)
	r := e.addShow()
	err := e.st.Tx(context.Background(), func(tx *store.Store) error {
		return tx.AddItems(context.Background(), r.ID, []store.Item{{Season: 2, State: store.StateRequested}})
	})
	if err != nil {
		t.Fatal(err)
	}
	w := e.get(fmt.Sprintf("/richieste/%d/elimina?stagione=2", r.ID))
	mustStatus(t, w, http.StatusOK)
	mustContain(t, w, "Elimina la stagione 2", "non ha torrent né file", "Sì, elimina la stagione 2")
	mustNotContain(t, w, "Tieni i file", "Solo la richiesta", "Cosa eliminare")
}

// The only special of a request, when something was sent or imported for it:
// its «Elimina» leads to the plan of the whole request (the plan of a special
// refuses the only item of a request). The special with nothing sent or
// imported next to it has «Cerca torrent».
func TestOnlySpecialOfARequestDeletesTheRequest(t *testing.T) {
	e := newEnvWith(t, func(o *Options) { o.TorrentBrowser = newFakeBrowser(t) })
	ctx := context.Background()
	r, _, err := e.st.AddRequest(ctx, store.Request{Kind: "tv", TMDBID: 87108, Title: "Chernobyl", Year: 2019}, []store.Item{{Season: 0, Episode: 2}})
	if err != nil {
		t.Fatal(err)
	}
	var eps []store.Episode
	var named []tmdb.Episode
	for i := 1; i <= 2; i++ {
		air := e.now.AddDate(-1, 0, 0)
		eps = append(eps, store.Episode{RequestID: r.ID, Season: 0, Episode: i, AirDate: air})
		named = append(named, tmdb.Episode{Number: i, Name: fmt.Sprintf("Speciale %d", i), AirDate: air})
	}
	if err := e.st.ReplaceSeason(ctx, r.ID, 0, time.Time{}, eps, e.now); err != nil {
		t.Fatal(err)
	}
	e.tmdb.seasons = map[int]map[int]tmdb.Season{87108: {0: {Number: 0, Name: "Speciali", Episodes: named}}}
	if err := e.st.AddImport(ctx, store.Import{RequestID: r.ID, Season: 0, Episode: 2, Source: "/downloads/s.mkv",
		Dest: "/series/Chernobyl (2019)/Season 00/Chernobyl (2019) - S00E02.mkv", Method: "hardlink"}); err != nil {
		t.Fatal(err)
	}
	list := body(e.do(http.MethodGet, fmt.Sprintf("/richieste/%d/stagione/0/episodi", r.ID), nil, htmx))
	links := specialDeleteLinks(list)
	if want := fmt.Sprintf("richieste/%d/elimina", r.ID); len(links) != 1 || links["S00E02"] != want {
		t.Fatalf("delete links = %v, want only S00E02 -> %q:\n%s", links, want, list)
	}
	if !strings.Contains(list, `>Cerca torrent<span class="sr"> S00E01`) || strings.Contains(list, `>Cerca torrent<span class="sr"> S00E02`) {
		t.Errorf("the actions are not «Cerca torrent» for S00E01 and «Elimina» for S00E02:\n%s", list)
	}
	w := e.get("/" + links["S00E02"])
	mustStatus(t, w, http.StatusOK)
	mustContain(t, w, "Elimina la richiesta")
	mustNotContain(t, w, "Elimina lo speciale")
}
