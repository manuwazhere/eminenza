package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/app"
	"github.com/manuwazhere/eminenza/internal/config"
	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/embedded"
	"github.com/manuwazhere/eminenza/internal/svcerr"
	"github.com/manuwazhere/eminenza/internal/view"
)

// fakeDownloads is a client of the Download section with torrents given by
// the test, and counts of the readings.
type fakeDownloads struct {
	mu       sync.Mutex
	items    []view.DownloadItem
	err      error // of Items
	stats    *view.EngineStats
	statsErr error
	brake    view.Brake

	readings, statsReads atomic.Int64
	done                 []string // the actions and removals run: "pausa <hash>", "rimuovi <hash> file"
	// detail is what Detail gives besides the torrent, by hash; detailErr
	// fails it.
	detail    map[string]view.DownloadDetailInput
	detailErr error
	// removeErr is what RemoveAs answers for a hash, after noting it.
	removeErr map[string]error
	// incomplete is what RemoveAs was told of each hash: planned as not
	// complete.
	incomplete map[string]bool
}

func (f *fakeDownloads) note(s string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.done = append(f.done, s)
	return nil
}

func (f *fakeDownloads) ran() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.done...)
}

func (f *fakeDownloads) Items(context.Context) ([]view.DownloadItem, error) {
	f.readings.Add(1)
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.items, f.err
}

func (f *fakeDownloads) Detail(_ context.Context, hash string) (view.DownloadDetailInput, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.detailErr != nil {
		return view.DownloadDetailInput{}, f.detailErr
	}
	for _, it := range f.items {
		if it.T.Has(hash) {
			in := f.detail[it.T.Hash]
			in.Item = it
			return in, nil
		}
	}
	return view.DownloadDetailInput{}, download.ErrNoTorrent
}

func (f *fakeDownloads) AddManual(context.Context, download.AddOptions) error {
	return f.note("aggiungi")
}
func (f *fakeDownloads) Pause(_ context.Context, h string) error   { return f.note("pausa " + h) }
func (f *fakeDownloads) Resume(_ context.Context, h string) error  { return f.note("riprendi " + h) }
func (f *fakeDownloads) Recheck(_ context.Context, h string) error { return f.note("ricontrolla " + h) }
func (f *fakeDownloads) Redownload(_ context.Context, h string) error {
	return f.note("riscarica " + h)
}
func (f *fakeDownloads) RemoveAs(_ context.Context, h string, _ download.Role, files, incomplete bool) error {
	f.mu.Lock()
	if f.incomplete == nil {
		f.incomplete = map[string]bool{}
	}
	f.incomplete[h] = incomplete
	err := f.removeErr[h]
	f.mu.Unlock()
	if err != nil {
		f.note("rifiuta " + h)
		return err
	}
	if files {
		return f.note("rimuovi " + h + " file")
	}
	return f.note("rimuovi " + h)
}
func (f *fakeDownloads) SaveRoot() string               { return "/dl" }
func (f *fakeDownloads) MaxActive() int                 { return 0 }
func (f *fakeDownloads) SeedRatios() (float64, float64) { return 1, 0 }
func (f *fakeDownloads) Brake() view.Brake              { return f.brake }
func (f *fakeDownloads) Stats(context.Context) (*view.EngineStats, error) {
	f.statsReads.Add(1)
	return f.stats, f.statsErr
}

func hashOf(c byte) string { return strings.Repeat(string(c), 40) }

func dlEnv(t *testing.T, f *fakeDownloads) *env {
	t.Helper()
	return newEnvWith(t, func(o *Options) {
		o.Config.Downloader = config.DownloaderEmbedded
		o.Downloads = f
	})
}

type dlJSON struct {
	Rows []view.DownloadRow `json:"rows"`
	view.DownloadsPage
	Sorts []sortHead `json:"sorts"`
}

func getJSON(t *testing.T, e *env, target string) (int, dlJSON, map[string]string) {
	t.Helper()
	w := e.get(target)
	var page dlJSON
	var errs map[string]string
	if w.Code == http.StatusOK {
		if err := json.Unmarshal(w.Body.Bytes(), &page); err != nil {
			t.Fatalf("%s: %v\n%s", target, err, w.Body.String())
		}
	} else {
		json.Unmarshal(w.Body.Bytes(), &errs)
	}
	return w.Code, page, errs
}

func someTorrents(now time.Time) []view.DownloadItem {
	return []view.DownloadItem{
		{T: download.Torrent{Hash: hashOf('a'), Name: "Il.Nome.Della.Rosa.1986.1080p", Size: 4e9, Progress: .42, State: download.StateActive, DLSpeed: 12_400_000, Role: download.RoleManaged, AddedAt: now.Add(-time.Hour)},
			RequestID: 7, RequestTitle: "Il nome della rosa (1986)"},
		{T: download.Torrent{Hash: hashOf('b'), Name: "debian-13.iso", Size: 4e9, Progress: 1, State: download.StateActive, UpSpeed: 800_000, Role: download.RoleManual, AddedAt: now.Add(-2 * time.Hour)}},
		{T: download.Torrent{Hash: hashOf('c'), Name: "Vecchio", Size: 1e9, Progress: 1, State: download.StateActive, Role: download.RoleRetiring, AddedAt: now.Add(-3 * time.Hour)}},
	}
}

// The page and its refresh show the torrents of the client with the words
// of the view: the request of a torrent, the filters with their counts, the
// sort and the search from the address, the totals and signals of the
// engine.
func TestDownloadPageAndItsRefresh(t *testing.T) {
	f := &fakeDownloads{}
	e := dlEnv(t, f)
	f.items = someTorrents(e.now)
	f.stats = &view.EngineStats{AllTimeDown: 4_510_000_000_000, AllTimeUp: 2_100_000_000_000, DHT: true, DHTNodes: 312, LastIncoming: e.now.Add(-3 * time.Minute)}

	w := e.get("/download")
	mustStatus(t, w, http.StatusOK)
	mustContain(t, w, "Il.Nome.Della.Rosa.1986.1080p", "richiesta: Il nome della rosa (1986)", "debian-13.iso", "aggiunto a mano",
		"in condivisione", "in semina fino al minimo", "↓ 4,10 TiB · ↑ 1,90 TiB", "DHT attivo: 312 nodi buoni.", "Porta raggiungibile")

	code, page, _ := getJSON(t, e, "/download/dati?filtro=semina&ordina=nome&verso=su")
	if code != http.StatusOK {
		t.Fatalf("JSON = %d", code)
	}
	if len(page.Rows) != 2 || page.Rows[0].Name != "debian-13.iso" || page.Rows[1].Name != "Vecchio" {
		t.Errorf("seeding by name: %+v", page.Rows)
	}
	counts := map[string]int{}
	for _, c := range page.Counts {
		counts[c.Key] = c.N
	}
	if counts["tutti"] != 3 || counts["download"] != 1 || counts["semina"] != 2 {
		t.Errorf("counts = %v", counts)
	}
	if !page.Totals.Net || !page.Totals.DHTOn || !page.Totals.PortOn || page.Totals.AllTime != "↓ 4,10 TiB · ↑ 1,90 TiB" {
		t.Errorf("totals = %+v", page.Totals)
	}
	if page.Next != view.DownloadsFast {
		t.Errorf("next = %d with data moving, want %d", page.Next, view.DownloadsFast)
	}
	var nome sortHead
	for _, s := range page.Sorts {
		if s.Key == "nome" {
			nome = s
		}
	}
	if !nome.Current || nome.AriaSort != "ascending" || !strings.Contains(nome.Href, "verso=giu") || !strings.Contains(nome.Href, "filtro=semina") {
		t.Errorf("heading of the sort by name = %+v", nome)
	}

	_, page, _ = getJSON(t, e, "/download/dati?q=ROSA")
	if len(page.Rows) != 1 || page.Rows[0].Hash != hashOf('a') {
		t.Errorf("search: %+v", page.Rows)
	}
}

// Many pages and clients that ask within a second share one reading of the
// torrents and one of the totals.
func TestDownloadReadingsShared(t *testing.T) {
	f := &fakeDownloads{}
	e := dlEnv(t, f)
	f.items = someTorrents(e.now)
	f.stats = &view.EngineStats{DHT: true}
	var wg sync.WaitGroup
	for range 20 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			e.get("/download/dati")
		}()
	}
	wg.Wait()
	if n, s := f.readings.Load(), f.statsReads.Load(); n != 1 || s != 1 {
		t.Errorf("readings for 20 refreshes at once: %d of the torrents, %d of the totals; want 1 and 1", n, s)
	}
}

// An engine that does not answer: the page says so and its refresh will
// try again; the JSON is a 503 with the reason. Totals not read: the status
// bar shows no totals and no lamps, the list stays.
func TestDownloadEngineNotAnswering(t *testing.T) {
	f := &fakeDownloads{err: errors.New("the engine did not answer in time")}
	e := dlEnv(t, f)
	w := e.get("/download")
	mustStatus(t, w, http.StatusOK)
	mustContain(t, w, "Il motore non ha risposto:", "si aggiorna da solo appena torna.")
	time.Sleep(snapshotTTL)
	code, _, errs := getJSON(t, e, "/download/dati")
	if code != http.StatusServiceUnavailable || errs["error"] != "Il motore non risponde." {
		t.Errorf("JSON with the engine down = %d %v", code, errs)
	}

	f.mu.Lock()
	f.err, f.items = nil, someTorrents(e.now)
	f.mu.Unlock()
	f.statsErr = errors.New("no answer")
	time.Sleep(snapshotTTL)
	code, page, _ := getJSON(t, e, "/download/dati")
	if code != http.StatusOK || len(page.Rows) != 3 || page.Totals.Net || page.Totals.AllTime != "" {
		t.Errorf("totals not read: %d, %d rows, totals %+v; want the list without totals", code, len(page.Rows), page.Totals)
	}
}

// With qBittorrent there is no list: the page points to its WebUI, the
// refresh has nothing.
func TestDownloadPageWithQBittorrent(t *testing.T) {
	e := newEnvWith(t, func(o *Options) {
		o.Config.Downloader = config.DownloaderQBittorrent
		o.Config.QBTURL = "http://192.0.2.20:8080"
	})
	w := e.get("/download")
	mustStatus(t, w, http.StatusOK)
	mustContain(t, w, `href="http://192.0.2.20:8080"`, "Apri qBittorrent")
	if strings.Contains(body(w), `id="dl-rows"`) {
		t.Error("a list of torrents with qBittorrent")
	}
	if code, _, _ := getJSON(t, e, "/download/dati"); code != http.StatusNotFound {
		t.Errorf("JSON with qBittorrent = %d, want 404", code)
	}
}

// The panel of a torrent of a request opens its request; one added by hand
// leads to the page that links it to a request.
func TestDetailLinks(t *testing.T) {
	f := &fakeDownloads{}
	e := dlEnv(t, f)
	f.items = someTorrents(e.now)
	w := e.do(http.MethodGet, "/download/t/"+hashOf('a'), nil, htmx)
	mustStatus(t, w, http.StatusOK)
	mustContain(t, w, `href="richieste/7"`, "Apri la richiesta")
	mustNotContain(t, w, "Collega a una richiesta")
	w = e.do(http.MethodGet, "/download/t/"+hashOf('b'), nil, htmx)
	mustStatus(t, w, http.StatusOK)
	mustContain(t, w, `href="download/collega?h=`+hashOf('b')+`"`, "Collega a una richiesta…")
	mustNotContain(t, w, `href="orfani"`)
	w = e.do(http.MethodGet, "/download/t/"+hashOf('c'), nil, htmx) // retiring
	mustNotContain(t, w, "Collega a una richiesta")
}

// The page that links a torrent added by hand: the requests, the one its
// name suggests chosen; «Avanti» leads to the form of that request with the
// hash in it (its plan and its confirmation follow). One of a request
// points to it; a retiring one is not linked.
func TestLinkPage(t *testing.T) {
	f := &fakeDownloads{}
	e := dlEnv(t, f)
	f.items = []view.DownloadItem{
		{T: download.Torrent{Hash: hashOf('b'), Name: "Il.Nome.Della.Rosa.1986.1080p.BluRay.x264.ITA-GRP", Size: 4e9, Progress: 1, State: download.StateActive, Role: download.RoleManual}},
		{T: download.Torrent{Hash: hashOf('c'), Name: "Vecchio", Progress: 1, State: download.StateActive, Role: download.RoleRetiring}},
		{T: download.Torrent{Hash: hashOf('a'), Name: "Rosa", Role: download.RoleManaged}, RequestID: 7},
		{T: download.Torrent{Hash: hashOf('d'), Name: "debian-13.iso", Progress: 1, State: download.StateActive, Role: download.RoleManual}},
	}
	r := e.addMovie()
	w := e.get("/download/collega?h=" + hashOf('b'))
	mustStatus(t, w, http.StatusOK)
	mustContain(t, w, "Il.Nome.Della.Rosa.1986.1080p.BluRay.x264.ITA-GRP", fmt.Sprintf(`<option value="%d" selected>Il nome della rosa (1986), film (suggerita dal nome)</option>`, r.ID),
		`action="download/collega/avanti"`, `name="h" value="`+hashOf('b')+`"`)
	mustNotContain(t, w, `<option value="">Scegli…</option>`)

	w = e.get("/download/collega?h=" + hashOf('d'))
	mustContain(t, w, `<option value="">Scegli…</option>`, "non indica con certezza nessuna delle richieste")

	w = e.get(fmt.Sprintf("/download/collega/avanti?h=%s&richiesta=%d", hashOf('b'), r.ID))
	mustStatus(t, w, http.StatusSeeOther)
	to := afterRedirectFrom(t, "/download/collega/avanti", w)
	if want := fmt.Sprintf("/richieste/%d/torrent?hash=%s", r.ID, hashOf('b')); to != want {
		t.Fatalf("Avanti leads to %s, want %s", to, want)
	}
	mustContain(t, e.get(to), `value="`+hashOf('b')+`"`)
	w = e.get("/download/collega/avanti?h=" + hashOf('b')) // no request chosen: back to the page
	if to := afterRedirectFrom(t, "/download/collega/avanti", w); to != "/download/collega?h="+hashOf('b') {
		t.Errorf("Avanti without a request leads to %s", to)
	}

	mustContain(t, e.get("/download/collega?h="+hashOf('a')), "È già un torrent di una richiesta", `href="richieste/7"`)
	w = e.get("/download/collega?h=" + hashOf('c'))
	mustContain(t, w, "in semina fino al minimo, poi si toglie da solo: non si collega")
	mustNotContain(t, w, "<select")
	mustStatus(t, e.get("/download/collega?h="+hashOf('e')), http.StatusNotFound)
}

// afterRedirectFrom is the address a redirect of the page at from leads
// to, resolved as the browser does.
func afterRedirectFrom(t *testing.T, from string, w *httptest.ResponseRecorder) string {
	t.Helper()
	base, _ := url.Parse("http://arr.lan:8787" + from)
	to, err := base.Parse(w.Header().Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	return to.RequestURI()
}

// engineDownCauses are the two ways the engine is down, as its calls answer.
func engineDownCauses() []struct {
	name string
	err  error
	want string
} {
	return []struct {
		name string
		err  error
		want string
	}{
		{"bind not there", svcerr.New("Motore torrent", svcerr.Unreachable, fmt.Errorf("list: bind eth9: %w", embedded.ErrBindUnavailable)), app.EngineNotListeningText},
		{"not started", svcerr.New("Motore torrent", svcerr.Unreachable, fmt.Errorf("list: %w: bind ::1: only IPv4 is supported", embedded.ErrNotStarted)), app.EngineNotStartedText},
	}
}

// userMessage says the common text of each of the two causes (before the
// service's usual one), with 502, and never the address or the raw error.
func TestUserMessageOfTheEngineDown(t *testing.T) {
	for _, c := range engineDownCauses() {
		msg, status := userMessage(fmt.Errorf("monitor: %w", c.err))
		if msg != c.want || status != http.StatusBadGateway {
			t.Errorf("%s: %d %q, want 502 %q", c.name, status, msg, c.want)
		}
	}
	// Any other engine error keeps the usual text.
	other := svcerr.New("Motore torrent", svcerr.Unreachable, context.DeadlineExceeded)
	if msg, _ := userMessage(other); strings.Contains(msg, "avviato") || strings.Contains(msg, "raggiungibile") {
		t.Errorf("a timeout says the text of the engine down: %q", msg)
	}
}

// The Download page and its refresh say the common text when the engine is
// down for one of the two causes (the notice of the page, the error of the
// JSON); any other error keeps its own (TestDownloadEngineNotAnswering).
func TestDownloadPageWithTheEngineDown(t *testing.T) {
	for _, c := range engineDownCauses() {
		t.Run(c.name, func(t *testing.T) {
			f := &fakeDownloads{err: c.err}
			e := dlEnv(t, f)
			w := e.get("/download")
			mustStatus(t, w, http.StatusOK)
			mustContain(t, w, c.want)
			if strings.Contains(body(w), "Il motore non ha risposto") || strings.Contains(body(w), "eth9") || strings.Contains(body(w), "IPv4") {
				t.Errorf("the page keeps the usual text or shows the detail")
			}
			time.Sleep(snapshotTTL)
			code, _, errs := getJSON(t, e, "/download/dati")
			if code != http.StatusServiceUnavailable || errs["error"] != c.want {
				t.Errorf("JSON = %d %v, want 503 %q", code, errs, c.want)
			}
		})
	}
}
