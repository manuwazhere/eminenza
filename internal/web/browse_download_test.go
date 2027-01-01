package web

import (
	"context"
	"errors"
	"fmt"
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/view"
)

// addClient is the client of the Download page that notes what «Scarica»
// hands it, and refuses when it is told to.
type addClient struct {
	*fakeDownloads
	amu   sync.Mutex
	added []download.AddOptions
	fail  error
}

func (c *addClient) AddManual(_ context.Context, o download.AddOptions) error {
	c.amu.Lock()
	defer c.amu.Unlock()
	c.added = append(c.added, o)
	return c.fail
}

func (c *addClient) adds() []download.AddOptions {
	c.amu.Lock()
	defer c.amu.Unlock()
	return append([]download.AddOptions(nil), c.added...)
}

const heatHash = "0123456789abcdef0123456789abcdef01234567"

// secretRel is a release whose links carry the key of Prowlarr.
func secretRel(ix, title, hash string) indexer.Release {
	r := browseRel(ix, title, 4, time.Hour, time.Now(), 2000)
	r.DownloadURL = "http://prowlarr.lan:9696/1/download?apikey=SEGRETO&link=abc&file=" + url.QueryEscape(title)
	r.GUID = "http://prowlarr.lan:9696/1/download?apikey=SEGRETO&guid=" + url.QueryEscape(title)
	if hash != "" {
		r.InfoHash = hash
		r.MagnetURL = "magnet:?xt=urn:btih:" + hash + "&tr=http%3A%2F%2Ft.example%2Fannounce%3Fpasskey%3DSEGRETO2"
	}
	return r
}

func getEnv(t *testing.T, b *fakeBrowser, c *addClient) *env {
	t.Helper()
	return newEnvWith(t, func(o *Options) {
		o.TorrentBrowser = b
		o.Downloads = c
	})
}

var (
	scaricaFormRe  = regexp.MustCompile(`(?s)<form class="scarica" method="post" action="([^"]*)"[^>]*>(.*?)</form>`)
	hiddenRe       = regexp.MustCompile(`<input type="hidden" name="([^"]*)" value="([^"]*)">`)
	scaricaAnyForm = regexp.MustCompile(`<form class="scarica"`)
)

type scaricaForm struct {
	action string
	fields url.Values
	tag    string // the whole form as the server wrote it
}

// scaricaForms are the forms of «Scarica» of a page, as the browser would
// send them: the address and the hidden fields, as they are in the markup.
func scaricaForms(t *testing.T, body string) []scaricaForm {
	t.Helper()
	var out []scaricaForm
	for _, m := range scaricaFormRe.FindAllStringSubmatch(body, -1) {
		f := scaricaForm{action: html.UnescapeString(m[1]), fields: url.Values{}, tag: m[0]}
		for _, h := range hiddenRe.FindAllStringSubmatch(m[2], -1) {
			f.fields.Add(h[1], html.UnescapeString(h[2]))
		}
		out = append(out, f)
	}
	return out
}

// sendForm sends a form of the page as the browser does: by POST, to the
// address of the markup, with the hidden fields (htmx adds its header).
func sendForm(t *testing.T, e *env, pg browserPage, f scaricaForm, htmx bool) *httptest.ResponseRecorder {
	t.Helper()
	u := pg.resolve(t, f.action, pg.base(t))
	hdr := map[string]string{}
	if htmx {
		hdr["HX-Request"] = "true"
	}
	return e.do(http.MethodPost, u.RequestURI(), f.fields, hdr)
}

// dlSearchPage runs a search to its end and returns the page with its results.
func dlSearchPage(t *testing.T, e *env, b *fakeBrowser) browserPage {
	t.Helper()
	pg := openPage(t, e, "/cerca-torrent?q=heat", nil)
	poll := pollOf(t, pg)
	b.openAll()
	return settle(t, e, pg, poll)
}

func heatBrowser(t *testing.T) *fakeBrowser {
	return newFakeBrowser(t, browseGroup{okStatus("alpha"), []indexer.Release{
		secretRel("alpha", "Heat ITA", heatHash),
		secretRel("alpha", "Heat ENG", ""), // no hash: the GUID has the key
	}})
}

func dlFormOf(t *testing.T, forms []scaricaForm, pg browserPage, title string) scaricaForm {
	t.Helper()
	rows := rowRe2.FindAllString(pg.body, -1)
	for i, r := range rows {
		if strings.Contains(r, ">"+title+"<") && i < len(forms) {
			return forms[i]
		}
	}
	t.Fatalf("no form for %q", title)
	return scaricaForm{}
}

// The form sends the search and the release and nothing else: no link, no
// magnet, no key anywhere in the page, the button and its label included.
func TestBrowseDownloadFormHasOnlySearchAndRelease(t *testing.T) {
	b := heatBrowser(t)
	e := getEnv(t, b, &addClient{fakeDownloads: &fakeDownloads{}})
	pg := dlSearchPage(t, e, b)
	forms := scaricaForms(t, pg.body)
	if len(forms) != 2 || len(scaricaAnyForm.FindAllString(pg.body, -1)) != 2 {
		t.Fatalf("%d forms:\n%s", len(forms), pg.body)
	}
	for _, f := range forms {
		if len(f.fields) != 2 || f.fields.Get("lavoro") == "" || f.fields.Get("release") == "" {
			t.Errorf("fields = %v, want lavoro and release", f.fields)
		}
		for _, want := range []string{`hx-disabled-elt="find button"`, `hx-sync="this:drop"`, `>Scarica<`, `>Scarico…<`, `type="submit"`} {
			if !strings.Contains(f.tag, want) {
				t.Errorf("the form lacks %s: %s", want, f.tag)
			}
		}
		if strings.Contains(f.action, "lavoro=") {
			t.Errorf("the search is in the address too: %s", f.action)
		}
	}
	for _, bad := range []string{"SEGRETO", "apikey", "passkey", "magnet:", "btih", "prowlarr.lan", "download?", ".torrent", "guid"} {
		if strings.Contains(pg.body, bad) {
			t.Errorf("the page has %q", bad)
		}
	}
	if forms[0].fields.Get("release") == forms[1].fields.Get("release") {
		t.Error("two releases, one key")
	}
}

// «Scarica» of a release with a .torrent: the file reaches the client, the
// answer leads to the Download page (by the redirect of the form, or by that
// of htmx), and the search is as it was when it comes back.
func TestBrowseDownloadSendsTheTorrentAndGoesToDownload(t *testing.T) {
	for _, htmx := range []bool{false, true} {
		t.Run(fmt.Sprint("htmx=", htmx), func(t *testing.T) {
			b := heatBrowser(t)
			c := &addClient{fakeDownloads: &fakeDownloads{}}
			e := getEnv(t, b, c)
			pg := dlSearchPage(t, e, b)
			f := dlFormOf(t, scaricaForms(t, pg.body), pg, "Heat ITA")
			w := sendForm(t, e, pg, f, htmx)
			if htmx {
				mustStatus(t, w, http.StatusOK)
				if got := w.Header().Get("HX-Redirect"); got != "/download" && !strings.HasSuffix(got, "download") {
					t.Errorf("HX-Redirect = %q", got)
				}
			} else {
				mustStatus(t, w, http.StatusSeeOther)
				if got := w.Header().Get("Location"); !strings.HasSuffix(got, "download") {
					t.Errorf("Location = %q", got)
				}
			}
			adds := c.adds()
			if len(adds) != 1 || len(adds[0].Files) != 1 || len(adds[0].URLs) != 0 {
				t.Fatalf("adds = %+v", adds)
			}
			if adds[0].Files[0].Name != "Heat ITA.torrent" || string(adds[0].Files[0].Data) != "d4:infoe" {
				t.Errorf("file = %+v", adds[0].Files[0])
			}
			b.mu.Lock()
			fetched := append([]indexer.Release(nil), b.fetched...)
			b.mu.Unlock()
			if len(fetched) != 1 || fetched[0].Title != "Heat ITA" || fetched[0].DownloadURL == "" {
				t.Errorf("fetched = %+v: the release is the one of the search, with its links", fetched)
			}
			// The search is still there.
			again := getRef(t, e, pg, "cerca-torrent/risultati?lavoro="+f.fields.Get("lavoro"), map[string]string{"HX-Request": "true"})
			if !strings.Contains(again.page.body, "Heat ITA") {
				t.Error("the search is gone")
			}
		})
	}
}

// A release that has a magnet only: the client gets the link.
func TestBrowseDownloadSendsTheMagnet(t *testing.T) {
	b := heatBrowser(t)
	b.payload = func(indexer.Release) indexer.Payload {
		return indexer.Payload{Magnet: "magnet:?xt=urn:btih:" + heatHash}
	}
	c := &addClient{fakeDownloads: &fakeDownloads{}}
	e := getEnv(t, b, c)
	pg := dlSearchPage(t, e, b)
	w := sendForm(t, e, pg, dlFormOf(t, scaricaForms(t, pg.body), pg, "Heat ENG"), false)
	mustStatus(t, w, http.StatusSeeOther)
	adds := c.adds()
	if len(adds) != 1 || len(adds[0].Files) != 0 || len(adds[0].URLs) != 1 || adds[0].URLs[0] != "magnet:?xt=urn:btih:"+heatHash {
		t.Errorf("adds = %+v", adds)
	}
}

// A torrent the client has already: the Italian words, the red notice over
// the same search, the button to try again, and nothing lost (choices
// included).
func TestBrowseDownloadDuplicateKeepsTheSearch(t *testing.T) {
	b := heatBrowser(t)
	c := &addClient{fakeDownloads: &fakeDownloads{}, fail: fmt.Errorf("add torrent %s: already there: %w", heatHash, download.ErrRejected)}
	e := getEnv(t, b, c)
	pg := dlSearchPage(t, e, b)
	forms := scaricaForms(t, pg.body)
	f := dlFormOf(t, forms, pg, "Heat ITA")
	for _, htmx := range []bool{false, true} {
		w := sendForm(t, e, pg, f, htmx)
		mustStatus(t, w, http.StatusBadGateway)
		got := body(w)
		if !strings.Contains(got, `<p class="notice error" role="alert">«Heat ITA» non è stato aggiunto: il client non l&#39;ha accettato: forse è già nei Download.</p>`) {
			t.Errorf("htmx=%v: no notice:\n%s", htmx, got)
		}
		if strings.Contains(got, "errore del motore") {
			t.Errorf("htmx=%v: the generic words", htmx)
		}
		if titles := relTitles(got); len(titles) != 2 {
			t.Errorf("htmx=%v: titles %v, want the two of the search", htmx, titles)
		}
		if again := scaricaForms(t, got); len(again) != 2 || again[0].fields.Get("lavoro") != f.fields.Get("lavoro") {
			t.Errorf("htmx=%v: no button to try again with the same search", htmx)
		}
		if !strings.Contains(got, `value="heat"`) {
			t.Errorf("htmx=%v: the field is not filled", htmx)
		}
		if htmx && w.Header().Get("HX-Replace-Url") == "" {
			t.Error("htmx: the address is not the page's")
		}
		for _, bad := range []string{"SEGRETO", "apikey", "passkey", "magnet:"} {
			if strings.Contains(got, bad) {
				t.Errorf("the answer has %q", bad)
			}
		}
	}
}

// The choices of the page (a sort, the category) come back with the failure.
func TestBrowseDownloadFailureKeepsTheChoices(t *testing.T) {
	b := newFakeBrowser(t, browseGroup{okStatus("alpha"), []indexer.Release{
		secretRel("alpha", "Zeta film", heatHash), secretRel("alpha", "Alfa film", "1123456789abcdef0123456789abcdef01234567"),
	}})
	c := &addClient{fakeDownloads: &fakeDownloads{}, fail: download.ErrBusy}
	e := getEnv(t, b, c)
	pg := dlSearchPage(t, e, b)
	sorted := getRef(t, e, pg, "cerca-torrent?lavoro="+scaricaForms(t, pg.body)[0].fields.Get("lavoro")+"&ordina=nome&verso=su", nil).page
	f := scaricaForms(t, sorted.body)[0]
	w := sendForm(t, e, sorted, f, false)
	mustStatus(t, w, http.StatusBadGateway)
	if titles := relTitles(body(w)); len(titles) != 2 || titles[0] != "Alfa film" {
		t.Errorf("titles %v: the sort was lost", titles)
	}
	if !strings.Contains(body(w), "si stanno togliendo") {
		t.Errorf("no words of the engine:\n%s", body(w))
	}
}

// The file cannot be had from Prowlarr: the notice has why, in the words of
// «Usa questa», and the search is intact with the button to try again.
func TestBrowseDownloadFetchFailureKeepsTheSearch(t *testing.T) {
	b := heatBrowser(t)
	b.fetchErr = &requests.FetchError{Indexer: "alpha", Err: &indexer.StatusError{Code: 502}}
	c := &addClient{fakeDownloads: &fakeDownloads{}}
	e := getEnv(t, b, c)
	pg := dlSearchPage(t, e, b)
	f := dlFormOf(t, scaricaForms(t, pg.body), pg, "Heat ITA")
	w := sendForm(t, e, pg, f, true)
	mustStatus(t, w, http.StatusBadGateway)
	got := body(w)
	if !strings.Contains(got, "alpha non ha dato il file del torrent (errore 502).") || !strings.Contains(got, `role="alert"`) {
		t.Errorf("no reason:\n%s", got)
	}
	if len(c.adds()) != 0 {
		t.Error("something was added")
	}
	if len(relTitles(got)) != 2 || len(scaricaForms(t, got)) != 2 {
		t.Error("the search is not intact")
	}
	// Without an indexer the words are those of the service.
	b.fetchErr = requests.ErrNoIndexer
	w = sendForm(t, e, pg, f, false)
	mustStatus(t, w, http.StatusBadGateway)
	if !strings.Contains(body(w), requests.ErrNoIndexer.Error()) {
		t.Errorf("no words for no indexer:\n%s", body(w))
	}
	// Any other failure of the fetch: not an unknown error shown as it is.
	b.fetchErr = errors.New("boom at 10.0.0.1")
	w = sendForm(t, e, pg, f, false)
	if strings.Contains(body(w), "boom") || !strings.Contains(body(w), "Errore imprevisto") {
		t.Errorf("a raw error:\n%s", body(w))
	}
}

// A search that is gone: «La ricerca è scaduta, rifalla», the field filled,
// nothing sent.
func TestBrowseDownloadExpiredSearch(t *testing.T) {
	b := heatBrowser(t)
	c := &addClient{fakeDownloads: &fakeDownloads{}}
	e := getEnv(t, b, c)
	pg := dlSearchPage(t, e, b)
	f := dlFormOf(t, scaricaForms(t, pg.body), pg, "Heat ITA")
	// Another search makes this one an ordinary job again (the last one is
	// remembered, and it does not expire).
	e.srv.opt.TorrentBrowser = newFakeBrowser(t, browseGroup{okStatus("alpha"), nil})
	openPage(t, e, "/cerca-torrent?q=other", nil)
	e.srv.opt.TorrentBrowser = b
	e.now = e.now.Add(browseTTL + time.Minute)
	for _, htmx := range []bool{false, true} {
		w := sendForm(t, e, pg, f, htmx)
		mustStatus(t, w, http.StatusGone)
		if !strings.Contains(body(w), "La ricerca è scaduta, rifalla") || !strings.Contains(body(w), `value="heat"`) {
			t.Errorf("htmx=%v:\n%s", htmx, body(w))
		}
	}
	// A release the search does not have: the same words.
	pg = dlSearchPage(t, e, b)
	f = dlFormOf(t, scaricaForms(t, pg.body), pg, "Heat ITA")
	f.fields.Set("release", "x"+strings.Repeat("0", 32))
	w := sendForm(t, e, pg, f, false)
	mustStatus(t, w, http.StatusGone)
	if !strings.Contains(body(w), "La ricerca è scaduta, rifalla") {
		t.Errorf("unknown release:\n%s", body(w))
	}
	if len(c.adds()) != 0 || len(b.fetchedCopy()) != 0 {
		t.Error("something was fetched or added")
	}
	// A form with nothing in it.
	w = e.do(http.MethodPost, "/cerca-torrent/scarica", url.Values{}, nil)
	mustStatus(t, w, http.StatusBadRequest)
}

func (b *fakeBrowser) fetchedCopy() []indexer.Release {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]indexer.Release(nil), b.fetched...)
}

// Without a client there is no button and the address is not there.
func TestBrowseDownloadNeedsAClient(t *testing.T) {
	b := heatBrowser(t)
	e := browseEnv(t, b)
	pg := dlSearchPage(t, e, b)
	if strings.Contains(pg.body, "Scarica") || strings.Contains(pg.body, "<form class=\"scarica\"") || strings.Contains(pg.body, `class="c-azione`) {
		t.Errorf("a button with no client:\n%s", pg.body)
	}
	w := e.do(http.MethodPost, "/cerca-torrent/scarica", url.Values{"lavoro": {"x"}, "release": {"y"}}, nil)
	mustStatus(t, w, http.StatusNotFound)
	// And without the search, no address at all.
	e2 := newEnvWith(t, func(o *Options) { o.Downloads = &addClient{fakeDownloads: &fakeDownloads{}} })
	mustStatus(t, e2.do(http.MethodPost, "/cerca-torrent/scarica", url.Values{"lavoro": {"x"}, "release": {"y"}}, nil), http.StatusNotFound)
}

// A release whose hash is in the client has the tag with the link to the
// Download page instead of the button; the others have the button; the
// client is read once for the whole page, whatever the rows; a client that
// cannot be read leaves the buttons.
func TestBrowseDownloadTagForWhatIsInTheClient(t *testing.T) {
	other := "2123456789abcdef0123456789abcdef01234567"
	var rels []indexer.Release
	for i := range 30 {
		rels = append(rels, secretRel("alpha", fmt.Sprintf("Film %02d", i), fmt.Sprintf("%040x", i+1000)))
	}
	rels = append(rels, secretRel("alpha", "Heat ITA", heatHash), secretRel("alpha", "Heat ENG", other))
	b := newFakeBrowser(t, browseGroup{okStatus("alpha"), rels})
	fd := &fakeDownloads{items: []view.DownloadItem{{T: download.Torrent{Hash: heatHash, Name: "Heat ITA"}}}}
	c := &addClient{fakeDownloads: fd}
	e := getEnv(t, b, c)
	pg := dlSearchPage(t, e, b)
	rows := rowRe2.FindAllString(pg.body, -1)
	if len(rows) != 32 {
		t.Fatalf("%d rows", len(rows))
	}
	for _, r := range rows {
		inClient := strings.Contains(r, ">Heat ITA<")
		hasTag := strings.Contains(r, `<a class="tag accepted" href="download">già nei Download</a>`)
		hasBtn := strings.Contains(r, `<form class="scarica"`)
		if inClient != hasTag || inClient == hasBtn {
			t.Errorf("row %q: tag %v button %v", titleRe.FindStringSubmatch(r)[1], hasTag, hasBtn)
		}
	}
	// One reading for the page and its polls within the second, not one per row.
	if n := fd.readings.Load(); n > 2 {
		t.Errorf("%d readings of the client for 32 rows", n)
	}
	// A client that does not answer: the buttons are all there.
	fd.mu.Lock()
	fd.err = errors.New("down")
	fd.mu.Unlock()
	e.srv.dlSnap.forget()
	pg = dlSearchPage(t, e, b)
	if n := len(scaricaForms(t, pg.body)); n != 32 || strings.Contains(pg.body, "già nei Download") {
		t.Errorf("%d buttons with the client down", n)
	}
	// An add forgets the reading: the next page sees the new torrent.
	fd.mu.Lock()
	fd.err = nil
	fd.items = append(fd.items, view.DownloadItem{T: download.Torrent{Hash: other, Name: "Heat ENG"}})
	fd.mu.Unlock()
	f := dlFormOf(t, scaricaForms(t, pg.body), pg, "Heat ITA")
	mustStatus(t, sendForm(t, e, pg, f, false), http.StatusSeeOther)
	pg = dlSearchPage(t, e, b)
	if n := strings.Count(pg.body, "già nei Download"); n != 2 {
		t.Errorf("%d tags after the add, want 2", n)
	}
}

// Two sends of the same form: the markup keeps the button from a second click
// (disabled while it goes, the same form not sent again), and the client's
// refusal of the second one is a notice, not a second torrent.
func TestBrowseDownloadTwiceIsOneTorrent(t *testing.T) {
	b := heatBrowser(t)
	c := &addClient{fakeDownloads: &fakeDownloads{}}
	e := getEnv(t, b, c)
	pg := dlSearchPage(t, e, b)
	f := dlFormOf(t, scaricaForms(t, pg.body), pg, "Heat ITA")
	if !strings.Contains(f.tag, `hx-disabled-elt="find button"`) || !strings.Contains(f.tag, `hx-sync="this:drop"`) {
		t.Fatalf("the form does not protect from a second click: %s", f.tag)
	}
	mustStatus(t, sendForm(t, e, pg, f, true), http.StatusOK)
	c.fail = fmt.Errorf("add torrent: already there: %w", download.ErrRejected)
	w := sendForm(t, e, pg, f, true)
	mustStatus(t, w, http.StatusBadGateway)
	if !strings.Contains(body(w), "forse è già nei Download") {
		t.Errorf("no notice:\n%s", body(w))
	}
}

// The address is guarded as the other changes are: a page of another site
// (its Origin), another name (its Host) and a request that no browser of the
// page would send are refused, and nothing is fetched or added.
func TestBrowseDownloadIsGuarded(t *testing.T) {
	b := heatBrowser(t)
	c := &addClient{fakeDownloads: &fakeDownloads{}}
	e := getEnv(t, b, c)
	pg := dlSearchPage(t, e, b)
	f := dlFormOf(t, scaricaForms(t, pg.body), pg, "Heat ITA")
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
	if len(c.adds()) != 0 || len(b.fetchedCopy()) != 0 {
		t.Error("a refused request fetched or added")
	}
}
