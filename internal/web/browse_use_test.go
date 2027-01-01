package web

import (
	"context"
	"errors"
	"html"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/store"
)

var (
	usaFormRe = regexp.MustCompile(`(?s)<form class="usa" method="post" action="([^"]*)"[^>]*>(.*?)</form>`)
	useHash   = hash40("e")
)

// usaForms are the forms of «Usa questa» of a page as the browser would send
// them: the address and the hidden fields, as they are in the markup.
func usaForms(t *testing.T, body string) []scaricaForm {
	t.Helper()
	var out []scaricaForm
	for _, m := range usaFormRe.FindAllStringSubmatch(body, -1) {
		f := scaricaForm{action: html.UnescapeString(m[1]), fields: url.Values{}, tag: m[0]}
		for _, h := range hiddenRe.FindAllStringSubmatch(m[2], -1) {
			f.fields.Add(h[1], html.UnescapeString(h[2]))
		}
		out = append(out, f)
	}
	return out
}

// useReleases are what the search for a special gives: names that say nothing
// of an episode, the right special, other ones, and a release below MIN_SCORE.
func useReleases() []indexer.Release {
	now := time.Now()
	return []indexer.Release{
		browseRel("alpha", "Chernobyl Speciale 2 ITA", 5, time.Hour, now, 5000),
		browseRel("alpha", "Chernobyl S00E02 ITA", 5, time.Hour, now, 5000),
		browseRel("alpha", "Chernobyl Speciale 2 ENG", 5, time.Hour, now, 5000),
		browseRel("alpha", "Chernobyl S00E04 ITA", 5, time.Hour, now, 5000),
		browseRel("alpha", "Chernobyl S02E04 ITA", 5, time.Hour, now, 5000),
		browseRel("alpha", "Chernobyl S02 ITA", 5, time.Hour, now, 5000),
		browseRel("alpha", "Chernobyl S00 ITA", 5, time.Hour, now, 5000),
	}
}

// useEnv is the page of «Cerca torrent» for the special 2 of a show with five,
// the search finished, with the fake service that links torrents.
func useEnv(t *testing.T, opt func(*Options)) (*env, *fakeBrowser, store.Request, browserPage) {
	t.Helper()
	return useEnvFor(t, opt, "S00E02", useReleases(), nil)
}

// useEnvFor is useEnv for the special with the code, with the releases the
// search gives; payload says what the file of each one is (a magnet of
// useHash named by its title by default).
func useEnvFor(t *testing.T, opt func(*Options), code string, rels []indexer.Release, payload func(indexer.Release) indexer.Payload) (*env, *fakeBrowser, store.Request, browserPage) {
	t.Helper()
	b := newFakeBrowser(t, browseGroup{okStatus("alpha"), rels})
	b.openAll()
	if payload == nil {
		payload = func(rel indexer.Release) indexer.Payload {
			return indexer.Payload{Magnet: "magnet:?xt=urn:btih:" + useHash + "&dn=" + url.QueryEscape(rel.Title)}
		}
	}
	b.payload = payload
	e := newEnvWith(t, func(o *Options) {
		o.TorrentBrowser = b
		o.Downloads = &addClient{fakeDownloads: &fakeDownloads{}}
		if opt != nil {
			opt(o)
		}
	})
	r := e.specialsShowBare(5)
	link := specialsLinks(t, e, r)[code]
	// The list has «Cerca torrent» only for the specials that were not sent: the
	// grab of the special 4 (the one of specialsShow) comes after the link.
	if _, err := e.st.AddGrab(context.Background(), store.Grab{RequestID: r.ID, Season: 0, Episode: 4, ReleaseID: "sp4", InfoHash: hash40("d"), Title: "Chernobyl.S00E04.ITA.1080p", Method: "magnet"}); err != nil {
		t.Fatal(err)
	}
	first := openPage(t, e, "/"+link, nil)
	return e, b, r, settle(t, e, first, pollOf(t, first))
}

// realUse is the service that links torrents over a client that takes what is
// sent, to be the Adopter of a test.
func realUse(client *useClient) func(*Options) {
	return func(o *Options) {
		o.Adopter = &requests.Service{Store: o.Store, TMDB: o.TMDB, Torrents: client, SavePath: "/downloads", Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
		o.Canceller = nil
	}
}

func newUseClient(name string) *useClient {
	return &useClient{cancelClient: cancelClient{torrents: map[string]download.Torrent{}}, name: name}
}

// useFormOf is the form of «Usa questa» of the row with the title.
func useFormOf(t *testing.T, pg browserPage, title string) scaricaForm {
	t.Helper()
	rows := rowRe2.FindAllString(pg.body, -1)
	for _, row := range rows {
		if strings.Contains(row, ">"+title+"<") {
			if fs := usaForms(t, row); len(fs) == 1 {
				return fs[0]
			}
		}
	}
	t.Fatalf("no «Usa questa» for %q in:\n%s", title, pg.body)
	return scaricaForm{}
}

// «Usa questa» is only in the search made for a special, and its form says the
// search and the release, nothing else: «accetta» only on a release below the
// minimum («Usa comunque»). It is the only action of a row: no «Scarica».
func TestBrowseUseFormIsOnlySearchAndRelease(t *testing.T) {
	e, _, _, pg := useEnv(t, nil)
	forms := usaForms(t, pg.body)
	if len(forms) != len(useReleases()) {
		t.Fatalf("%d forms of «Usa questa» for %d releases", len(forms), len(useReleases()))
	}
	for _, f := range forms {
		want := 2
		if f.fields.Get("accetta") != "" {
			want = 3
		}
		if len(f.fields) != want || f.fields.Get("lavoro") == "" || f.fields.Get("release") == "" ||
			strings.Contains(f.tag, "richiesta") || strings.Contains(f.tag, "episodio") || strings.Contains(f.tag, "stagione") {
			t.Errorf("the form says more than the search and the release: %s", f.tag)
		}
		if u := pg.resolve(t, f.action, pg.base(t)); u.Path != "/cerca-torrent/usa" || u.Query().Get("lavoro") != "" {
			t.Errorf("the form posts to %s", u)
		}
	}
	under := useFormOf(t, pg, "Chernobyl Speciale 2 ENG")
	if under.fields.Get("accetta") != "1" || !strings.Contains(under.tag, "Usa comunque") {
		t.Errorf("below the minimum there is no «Usa comunque»: %s", under.tag)
	}
	if ok := useFormOf(t, pg, "Chernobyl Speciale 2 ITA"); ok.fields.Get("accetta") != "" || !strings.Contains(ok.tag, "Usa questa") {
		t.Errorf("a release over the minimum: %s", ok.tag)
	}
	// With the special named «Usa questa» is the one action on a row (8 December).
	if n := len(scaricaForms(t, pg.body)); n != 0 {
		t.Errorf("%d forms of «Scarica» beside «Usa questa», want none", n)
	}

	// A free search, or a search without a client, has none.
	free := openPage(t, e, "/cerca-torrent?q=heat", nil)
	if fs := usaForms(t, settle(t, e, free, pollOf(t, free)).body); len(fs) != 0 {
		t.Errorf("a free search has «Usa questa»: %d", len(fs))
	}
	_, _, _, pg2 := useEnv(t, func(o *Options) { o.Adopter = nil })
	if fs := usaForms(t, pg2.body); len(fs) != 0 {
		t.Errorf("without a service that links torrents there is «Usa questa»: %d", len(fs))
	}
}

// «Usa questa» plans the link of the torrent to the special of the search, with
// the release it came from, and shows the plan to confirm: nothing is sent.
func TestBrowseUsePlansTheSpecialOfTheSearch(t *testing.T) {
	e, b, r, pg := useEnv(t, nil)
	f := useFormOf(t, pg, "Chernobyl Speciale 2 ITA")
	w := sendForm(t, e, pg, f, true)
	mustStatus(t, w, http.StatusOK)
	if got := w.Header().Get("HX-Push-Url"); !strings.HasPrefix(got, "cerca-torrent?lavoro="+f.fields.Get("lavoro")) {
		t.Errorf("the plan is pushed under %q, want the search", got)
	}
	if _, form := formWithAction(t, body(w), "/collega/conferma"); form == nil {
		t.Fatal("the plan has no confirmation")
	}
	e.adopter.mu.Lock()
	defer e.adopter.mu.Unlock()
	if len(e.adopter.planned) != 1 || len(e.adopter.adopted) != 0 {
		t.Fatalf("planned %d, adopted %d", len(e.adopter.planned), len(e.adopter.adopted))
	}
	ar := e.adopter.planned[0]
	if ar.RequestID != r.ID || ar.Hash != "" || ar.Payload == nil || !strings.Contains(ar.Payload.Magnet, useHash) {
		t.Errorf("planned %+v", ar)
	}
	if ar.Target == nil || ar.Target.Season != 0 || len(ar.Target.Episodes) != 1 || ar.Target.Episodes[0] != 2 || !ar.Target.IsSpecial() {
		t.Errorf("target %+v, want the special 2", ar.Target)
	}
	rel := useReleases()[0]
	if c := ar.Chosen; c == nil || c.Indexer != "alpha" || c.Refused != "" || c.Method != "" || c.ReleaseID != indexer.Release(rel).ID() {
		t.Errorf("chosen %+v", c)
	}
	if got := b.fetchedCopy(); len(got) != 1 || got[0].Title != rel.Title {
		t.Errorf("fetched %v", got)
	}
}

// Below MIN_SCORE: refused with the reason, nothing fetched, unless the form
// says «accetta» («Usa comunque»): then the plan says it was refused by the
// search and is taken by choice.
func TestBrowseUseBelowTheMinimum(t *testing.T) {
	e, b, _, pg := useEnv(t, nil)
	f := useFormOf(t, pg, "Chernobyl Speciale 2 ENG")
	without := scaricaForm{action: f.action, fields: url.Values{"lavoro": {f.fields.Get("lavoro")}, "release": {f.fields.Get("release")}}}
	for _, htmx := range []bool{false, true} {
		w := sendForm(t, e, pg, without, htmx)
		mustStatus(t, w, http.StatusConflict)
		if !strings.Contains(body(w), "non si può usare") || !strings.Contains(body(w), "sotto il minimo") {
			t.Errorf("htmx=%v:\n%s", htmx, body(w))
		}
		if usaForms(t, body(w)) == nil {
			t.Errorf("htmx=%v: the choices are gone", htmx)
		}
	}
	if len(b.fetchedCopy()) != 0 || len(e.adopter.planned) != 0 {
		t.Fatal("a refusal fetched or planned")
	}
	w := sendForm(t, e, pg, f, false)
	mustStatus(t, w, http.StatusOK)
	if len(e.adopter.planned) != 1 || e.adopter.planned[0].Chosen == nil || e.adopter.planned[0].Chosen.Refused == "" {
		t.Fatalf("planned %+v", e.adopter.planned)
	}
}

// A name that says another episode, a season or the whole of season 0 is
// refused with what it says, and «accetta» does not change it; a name that
// says nothing, or the right special, goes through.
func TestBrowseUseNameThatSaysAnotherEpisode(t *testing.T) {
	e, b, _, pg := useEnv(t, nil)
	for title, said := range map[string]string{
		"Chernobyl S00E04 ITA": "S00E04",
		"Chernobyl S02E04 ITA": "S02E04",
		"Chernobyl S02 ITA":    "S02",
		"Chernobyl S00 ITA":    "S00 (la stagione 0 intera)",
	} {
		f := useFormOf(t, pg, title)
		for _, accept := range []string{"", "1"} {
			f.fields.Set("accetta", accept)
			w := sendForm(t, e, pg, f, false)
			mustStatus(t, w, http.StatusConflict)
			if bd := body(w); !strings.Contains(bd, "dice "+said+", non S00E02") {
				t.Errorf("%s accetta=%q:\n%s", title, accept, bd)
			}
		}
	}
	if len(b.fetchedCopy()) != 0 || len(e.adopter.planned) != 0 {
		t.Fatalf("a refusal fetched %d or planned %d", len(b.fetchedCopy()), len(e.adopter.planned))
	}
	for _, title := range []string{"Chernobyl Speciale 2 ITA", "Chernobyl S00E02 ITA"} {
		mustStatus(t, sendForm(t, e, pg, useFormOf(t, pg, title), false), http.StatusOK)
	}
	if len(e.adopter.planned) != 2 {
		t.Errorf("planned %d, want 2", len(e.adopter.planned))
	}
}

// The search is gone, the release is not in it, the search was not for a
// special, the form is empty: the same answers as «Scarica».
func TestBrowseUseExpiredAndNotForASpecial(t *testing.T) {
	e, b, _, pg := useEnv(t, nil)
	f := useFormOf(t, pg, "Chernobyl Speciale 2 ITA")

	// A search that was free has no «Usa questa»: 404 even with a true release.
	free := openPage(t, e, "/cerca-torrent?q=heat", nil)
	settle(t, e, free, pollOf(t, free))
	other := scaricaForm{action: f.action, fields: url.Values{}}
	for k, v := range f.fields {
		other.fields[k] = v
	}
	m := pollRe.FindStringSubmatch(free.body)
	if m == nil {
		t.Fatal("no poll")
	}
	tok, _ := url.Parse(html.UnescapeString(m[1]))
	other.fields.Set("lavoro", tok.Query().Get("lavoro"))
	mustStatus(t, sendForm(t, e, pg, other, false), http.StatusNotFound)

	// A release the search does not have, and an empty form.
	f2 := scaricaForm{action: f.action, fields: url.Values{"lavoro": {f.fields.Get("lavoro")}, "release": {"x" + strings.Repeat("0", 32)}}}
	if w := sendForm(t, e, pg, f2, false); w.Code != http.StatusGone || !strings.Contains(body(w), "La ricerca è scaduta, rifalla") {
		t.Errorf("unknown release: %d\n%s", w.Code, body(w))
	}
	mustStatus(t, e.do(http.MethodPost, "/cerca-torrent/usa", url.Values{}, nil), http.StatusBadRequest)

	// The search is forgotten.
	e.srv.opt.TorrentBrowser = newFakeBrowser(t, browseGroup{okStatus("alpha"), nil})
	openPage(t, e, "/cerca-torrent?q=other", nil)
	e.srv.opt.TorrentBrowser = b
	e.now = e.now.Add(browseTTL + time.Minute)
	if w := sendForm(t, e, pg, f, true); w.Code != http.StatusGone || !strings.Contains(body(w), "La ricerca è scaduta, rifalla") {
		t.Errorf("expired: %d\n%s", w.Code, body(w))
	}
	if len(e.adopter.planned) != 0 {
		t.Error("something was planned")
	}
}

// The file of the release is not had: the message, the choices stay, nothing
// is planned.
func TestBrowseUseFetchFailureKeepsTheChoices(t *testing.T) {
	e, b, _, pg := useEnv(t, nil)
	b.fetchErr = &requests.FetchError{Indexer: "alpha", Err: errors.New("boom")}
	w := sendForm(t, e, pg, useFormOf(t, pg, "Chernobyl Speciale 2 ITA"), false)
	mustStatus(t, w, http.StatusBadGateway)
	if !strings.Contains(body(w), "non è stato scaricato") || len(usaForms(t, body(w))) != len(useReleases()) {
		t.Errorf("answer:\n%s", body(w))
	}
	if len(e.adopter.planned) != 0 {
		t.Error("something was planned")
	}
}

// The request deleted after the search: a clear error, nothing planned.
func TestBrowseUseRequestDeletedAfterTheSearch(t *testing.T) {
	e, _, r, pg := useEnv(t, nil)
	if err := e.st.DeleteRequest(context.Background(), r.ID); err != nil {
		t.Fatal(err)
	}
	w := sendForm(t, e, pg, useFormOf(t, pg, "Chernobyl Speciale 2 ITA"), false)
	mustStatus(t, w, http.StatusNotFound)
	if !strings.Contains(body(w), "Richiesta non trovata") {
		t.Errorf("answer:\n%s", body(w))
	}
	if len(e.adopter.adopted) != 0 {
		t.Error("something was adopted")
	}
}

// The new address is as guarded as the others: another host, another origin
// and a cross-site request do nothing.
func TestBrowseUseIsGuarded(t *testing.T) {
	e, b, _, pg := useEnv(t, nil)
	f := useFormOf(t, pg, "Chernobyl Speciale 2 ITA")
	target := pg.resolve(t, f.action, pg.base(t)).RequestURI()
	send := func(host string, header map[string]string) int {
		r := httptest.NewRequest(http.MethodPost, target, strings.NewReader(f.fields.Encode()))
		r.Host = host
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		for k, v := range header {
			r.Header.Set(k, v)
		}
		w := httptest.NewRecorder()
		e.h.ServeHTTP(w, r)
		return w.Code
	}
	for name, tc := range map[string]struct {
		host   string
		header map[string]string
		want   int
	}{
		"other origin": {"arr.lan:8787", map[string]string{"Origin": "http://evil.example"}, http.StatusForbidden},
		"other host":   {"evil.example", map[string]string{"Origin": "http://evil.example"}, http.StatusMisdirectedRequest},
		"cross-site":   {"arr.lan:8787", map[string]string{"Sec-Fetch-Site": "cross-site"}, http.StatusForbidden},
	} {
		if got := send(tc.host, tc.header); got != tc.want {
			t.Errorf("%s: status %d, want %d", name, got, tc.want)
		}
	}
	if len(b.fetchedCopy()) != 0 || len(e.adopter.planned) != 0 {
		t.Error("a refused request fetched or planned")
	}
}

// useClient is a downloader that takes what is sent: a magnet becomes a torrent
// with the name given by the test.
type useClient struct {
	cancelClient
	name string
	n    int // how many times something was sent
}

func (c *useClient) Add(_ context.Context, o download.AddOptions) error {
	c.mu.Lock()
	c.n++
	c.mu.Unlock()
	for _, u := range o.URLs {
		if strings.Contains(u, useHash) {
			c.put(useHash, c.name, download.StateActive, 0)
		}
	}
	return nil
}

// With the real service: the plan shown is the plan confirmed, the grab is the
// special 2 sent (and the item (0, 2) with it), the plan is used up, and a
// second «Usa questa» of the same torrent does not make a second grab.
func TestBrowseUseConfirmMakesOneGrabOfTheSpecial(t *testing.T) {
	client := newUseClient("Chernobyl.Speciale.2.ITA.1080p-GRP")
	e, _, r, pg := useEnv(t, realUse(client))
	f := useFormOf(t, pg, "Chernobyl Speciale 2 ITA")
	w := sendForm(t, e, pg, f, false)
	mustStatus(t, w, http.StatusOK)
	confirm, form := formWithAction(t, body(w), "/collega/conferma")
	// A second «Usa questa» of the same release before the first is confirmed.
	again := sendForm(t, e, pg, f, false)
	mustStatus(t, again, http.StatusOK)
	confirm2, form2 := formWithAction(t, body(again), "/collega/conferma")

	ctx := context.Background()
	if gs, _ := e.st.Grabs(ctx, r.ID); len(gs) != 1 { // the grab of the special 4 of the fixture
		t.Fatalf("grabs before: %+v", gs)
	}
	mustStatus(t, e.post(confirm, form), http.StatusOK)
	gs, _ := e.st.Grabs(ctx, r.ID)
	var mine []store.Grab
	for _, g := range gs {
		if g.InfoHash == useHash {
			mine = append(mine, g)
		}
	}
	if len(mine) != 1 || mine[0].Season != 0 || mine[0].Episode != 2 || mine[0].ReleaseID != indexer.Release(useReleases()[0]).ID() {
		t.Fatalf("grabs = %+v", gs)
	}
	if !hasChosenEvent(t, e, r.ID, mine[0].ID) {
		t.Errorf("no event «chosen» for the grab")
	}
	items, _ := e.st.Items(ctx, r.ID)
	sent := false
	for _, it := range items {
		if it.Season == 0 && it.Episode == 2 && it.State == store.StateSent {
			sent = true
		}
	}
	if !sent {
		t.Errorf("the item (0, 2) is not sent: %+v", items)
	}
	mustStatus(t, e.post(confirm, form), http.StatusGone) // the plan is used up
	if w := e.post(confirm2, form2); w.Code == http.StatusOK {
		t.Errorf("the second plan was confirmed: %s", strconv.Itoa(w.Code))
	}
	n := 0
	gs, _ = e.st.Grabs(ctx, r.ID)
	for _, g := range gs {
		if g.InfoHash == useHash {
			n++
		}
	}
	if n != 1 {
		t.Errorf("%d grabs of the torrent, want 1", n)
	}
}

// hasChosenEvent says whether the grab has the event of a release chosen by hand.
func hasChosenEvent(t *testing.T, e *env, reqID, grabID int64) bool {
	t.Helper()
	evs, err := e.st.Events(context.Background(), reqID)
	if err != nil {
		t.Fatal(err)
	}
	for _, ev := range evs {
		if ev.GrabID == grabID && ev.Kind == requests.EventChosen {
			return true
		}
	}
	return false
}

// A release below the minimum chosen anyway ends as a choice by hand as well:
// the grab, the item and the event «chosen».
func TestBrowseUseConfirmOfAReleaseBelowTheMinimum(t *testing.T) {
	client := newUseClient("Chernobyl.Speciale.2.ENG.1080p-GRP")
	e, _, r, pg := useEnv(t, realUse(client))
	f := useFormOf(t, pg, "Chernobyl Speciale 2 ENG") // «Usa comunque»: the form has accetta
	w := sendForm(t, e, pg, f, false)
	mustStatus(t, w, http.StatusOK)
	mustContain(t, w, "la ricerca aveva scartato questa release")
	confirm, form := formWithAction(t, body(w), "/collega/conferma")
	mustStatus(t, e.post(confirm, form), http.StatusOK)
	gs, _ := e.st.Grabs(context.Background(), r.ID)
	var id int64
	for _, g := range gs {
		if g.InfoHash == useHash && g.Season == 0 && g.Episode == 2 {
			id = g.ID
		}
	}
	if id == 0 || !hasChosenEvent(t, e, r.ID, id) {
		t.Errorf("grab %d, grabs %+v", id, gs)
	}
}

// The title of the indexer says nothing, the torrent says another episode (a
// magnet with its name, or a file): refused as a title is, nothing kept for a
// confirmation, no grab, and «accetta» changes nothing.
func TestBrowseUseNameOfTheTorrentSaysAnotherEpisode(t *testing.T) {
	client := newUseClient("x")
	rels := []indexer.Release{browseRel("alpha", "Chernobyl Speciale 2 ITA", 5, time.Hour, time.Now(), 5000)}
	e, _, r, pg := useEnvFor(t, realUse(client), "S00E02", rels, func(indexer.Release) indexer.Payload {
		return indexer.Payload{Magnet: "magnet:?xt=urn:btih:" + useHash + "&dn=Chernobyl.S02E04.ITA.1080p-GRP"}
	})
	f := useFormOf(t, pg, "Chernobyl Speciale 2 ITA")
	for _, accept := range []string{"", "1"} {
		f.fields.Set("accetta", accept)
		for _, htmx := range []bool{false, true} {
			w := sendForm(t, e, pg, f, htmx)
			mustStatus(t, w, http.StatusConflict)
			if !strings.Contains(body(w), "dice S02E04, non S00E02") || strings.Contains(body(w), "/collega/conferma") {
				t.Errorf("accetta=%q htmx=%v:\n%s", accept, htmx, body(w))
			}
		}
	}
	gs, _ := e.st.Grabs(context.Background(), r.ID)
	for _, g := range gs {
		if g.InfoHash == useHash {
			t.Errorf("a grab was made: %+v", g)
		}
	}
	if client.n != 0 {
		t.Errorf("something was sent: %d", client.n)
	}
}

// A special that has a grab already: «Usa questa» offers to replace it, the
// second step plans the replacement, the confirmation does it. Every form is
// the one the server wrote, and the history keeps the search.
func TestBrowseUseOnASpecialThatHasADownload(t *testing.T) {
	client := newUseClient("Chernobyl.Speciale.4.ITA.1080p-GRP")
	client.put(hash40("d"), "Chernobyl.S00E04.ITA.1080p", download.StateActive, .3) // the grab of the fixture
	rels := []indexer.Release{browseRel("alpha", "Chernobyl Speciale 4 ITA", 5, time.Hour, time.Now(), 5000)}
	e, _, r, pg := useEnvFor(t, realUse(client), "S00E04", rels, nil)
	f := useFormOf(t, pg, "Chernobyl Speciale 4 ITA")
	ctx := context.Background()

	w := sendForm(t, e, pg, f, true)
	mustStatus(t, w, http.StatusOK)
	mustContain(t, w, "La voce ha già un download", "Sostituisci")
	push := w.Header().Get("HX-Push-Url")
	if pu, err := pg.base(t).Parse(push); err != nil || pu.Path != "/cerca-torrent" || pu.Query().Get("lavoro") != f.fields.Get("lavoro") {
		t.Errorf("the offer goes in the history at %q", push)
	}
	// The forms are as the browser has them: relative to the page of the search, which keeps its <base>.
	offer, offerForm := formWithAction(t, body(w), "/collega/sostituisci")
	if u := pg.resolve(t, offer, pg.base(t)); u.Path != "/richieste/"+strconv.FormatInt(r.ID, 10)+"/collega/sostituisci" {
		t.Errorf("the offer posts to %s", u)
	}
	if n := countGrabs(t, e, r.ID, useHash); n != 0 {
		t.Fatalf("%d grabs before the confirmation", n)
	}

	w = e.post(offer, offerForm)
	mustStatus(t, w, http.StatusOK)
	mustContain(t, w, "Usare questa release?", "Sostituisce")
	confirm, form := formWithAction(t, body(w), "/collega/conferma")
	if n := countGrabs(t, e, r.ID, useHash); n != 0 {
		t.Fatalf("%d grabs before the confirmation", n)
	}
	mustStatus(t, e.post(confirm, form), http.StatusOK)
	gs, _ := e.st.Grabs(ctx, r.ID)
	var old, fresh *store.Grab
	for i, g := range gs {
		switch {
		case g.InfoHash == hash40("d"):
			old = &gs[i]
		case g.InfoHash == useHash:
			fresh = &gs[i]
		}
	}
	if old == nil || fresh == nil || old.State != store.GrabReplaced || fresh.Season != 0 || fresh.Episode != 4 {
		t.Fatalf("grabs = %+v", gs)
	}
	if !hasChosenEvent(t, e, r.ID, fresh.ID) {
		t.Error("no event «chosen»")
	}
}

func countGrabs(t *testing.T, e *env, reqID int64, hash string) int {
	t.Helper()
	gs, err := e.st.Grabs(context.Background(), reqID)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, g := range gs {
		if g.InfoHash == hash {
			n++
		}
	}
	return n
}

// scaricaToo is the client of the Download section over the same downloader
// as the service: «Scarica» sends the torrent there, as the real one does.
type scaricaToo struct {
	*addClient
	to *useClient
}

func (c *scaricaToo) AddManual(ctx context.Context, o download.AddOptions) error {
	if err := c.addClient.AddManual(ctx, o); err != nil {
		return err
	}
	return c.to.Add(ctx, o)
}

// «Scarica» and then «Usa questa» of the same release: the torrent is in the
// client already, the plan takes it as it is (nothing is sent again), and the
// grab is the special's, so there is never a second torrent.
func TestBrowseUseAfterScaricaTakesTheTorrentThatIsThere(t *testing.T) {
	client := newUseClient("Chernobyl.Speciale.2.ITA.1080p-GRP")
	both := &scaricaToo{addClient: &addClient{fakeDownloads: &fakeDownloads{}}, to: client}
	e, b, r, pg := useEnv(t, func(o *Options) {
		realUse(client)(o)
		o.Downloads = both
	})
	title := "Chernobyl Speciale 2 ITA"
	// «Scarica» is on a free search (the results of a special have only «Usa
	// questa», 8 December): the same release from the search of its name.
	free := openPage(t, e, "/cerca-torrent?q="+url.QueryEscape("Chernobyl Speciale 2"), nil)
	poll := pollOf(t, free)
	b.openAll()
	free = settle(t, e, free, poll)
	rows := rowRe2.FindAllString(free.body, -1)
	var scarica scaricaForm
	for i, row := range rows {
		if strings.Contains(row, ">"+title+"<") {
			scarica = scaricaForms(t, free.body)[i]
		}
	}
	if scarica.action == "" {
		t.Fatal("no «Scarica»")
	}
	mustStatus(t, sendForm(t, e, free, scarica, false), http.StatusSeeOther)
	if client.n != 1 || len(client.torrents) != 1 {
		t.Fatalf("after «Scarica»: sent %d, torrents %d", client.n, len(client.torrents))
	}

	w := sendForm(t, e, pg, useFormOf(t, pg, title), false)
	mustStatus(t, w, http.StatusOK)
	confirm, form := formWithAction(t, body(w), "/collega/conferma")
	mustStatus(t, e.post(confirm, form), http.StatusOK)
	if client.n != 1 || len(client.torrents) != 1 {
		t.Errorf("after «Usa questa»: sent %d, torrents %d, want the one of «Scarica»", client.n, len(client.torrents))
	}
	if n := countGrabs(t, e, r.ID, useHash); n != 1 {
		t.Errorf("%d grabs of the torrent, want 1", n)
	}
}
