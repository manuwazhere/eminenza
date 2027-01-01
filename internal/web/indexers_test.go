package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/cardigann"
	"github.com/manuwazhere/eminenza/internal/catalog"
	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/integrated"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/view"
)

// fakeAdmin is the service of the Indexer page in memory.
type fakeAdmin struct {
	mu        sync.Mutex
	items     []catalog.Item // nil: no catalog
	rows      []store.Indexer
	fetched   int
	probeErr  error
	enableErr error
	state     integrated.CatalogState
	checkErr  error         // of CheckCatalog and FetchCatalog
	gate      chan struct{} // when set, Add and Test wait for it
	added     []integrated.AddOptions
	settings  []map[string]string
	defs      map[string][]byte // the definitions the rows added get
	took      map[int64]time.Duration
	rowCounts map[int64]cardigann.RowCount
}

func (f *fakeAdmin) DefaultTimeout() time.Duration { return 60 * time.Second }
func (f *fakeAdmin) Catalog() ([]catalog.Item, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.items == nil {
		return nil, catalog.ErrNoCatalog
	}
	return f.items, nil
}
func (f *fakeAdmin) FetchCatalog(context.Context) (catalog.FetchResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.fetched++
	if f.checkErr != nil {
		return catalog.FetchResult{}, f.checkErr
	}
	f.items = []catalog.Item{
		{Entry: catalog.Entry{ID: "finto", Name: "Tracker finto", Description: `Tracker <b>finto</b> per FILM &amp; SERIE, <a href="https://finto.example/">sito</a>`, Type: "public", Language: "it-IT", Links: []string{"https://finto.example/", "https://specchio.example/"}}, Verdict: catalog.Verdict{Tier: catalog.TierG1, Categories: []int{5000, 2000}}},
		{Entry: catalog.Entry{ID: "chiuso", Name: "Chiuso", Type: "private", Language: "en-US"}, Verdict: catalog.Verdict{Tier: catalog.TierCaptcha}},
		{Entry: catalog.Entry{ID: "altro", Name: "Altro", Type: "public", Language: "en-US"}, Verdict: catalog.Verdict{Tier: catalog.TierG2}},
	}
	return catalog.FetchResult{Entries: 3, Written: 3}, nil
}
func (f *fakeAdmin) Indexers(context.Context) ([]store.Indexer, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]store.Indexer(nil), f.rows...), nil
}
func (f *fakeAdmin) wait() {
	if f.gate != nil {
		<-f.gate
	}
}
func (f *fakeAdmin) Add(_ context.Context, id string, opts integrated.AddOptions) (store.Indexer, integrated.Probe, error) {
	f.wait()
	f.mu.Lock()
	defer f.mu.Unlock()
	f.added = append(f.added, opts)
	if f.probeErr != nil {
		return store.Indexer{}, integrated.Probe{}, f.probeErr
	}
	ix := store.Indexer{ID: int64(len(f.rows) + 1), DefID: id, Name: "Tracker " + id, BaseURL: opts.BaseURL, Enabled: true, Solver: opts.Solver, Timeout: opts.Timeout,
		DefYAML: f.defs[id], Settings: opts.Settings}
	f.rows = append(f.rows, ix)
	return ix, integrated.Probe{Count: 12, Titles: []string{"Il Film 2024 ITA"}, Elapsed: 2 * time.Second}, nil
}
func (f *fakeAdmin) find(id int64) *store.Indexer {
	for i := range f.rows {
		if f.rows[i].ID == id {
			return &f.rows[i]
		}
	}
	return nil
}
func (f *fakeAdmin) Test(_ context.Context, id int64) (integrated.Probe, error) {
	f.wait()
	f.mu.Lock()
	defer f.mu.Unlock()
	ix := f.find(id)
	ix.LastAt, ix.LastOK, ix.LastCount = time.Now(), true, 7
	return integrated.Probe{Count: 7}, nil
}
func (f *fakeAdmin) SetEnabled(_ context.Context, id int64, on bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.enableErr != nil {
		return f.enableErr
	}
	f.find(id).Enabled = on
	return nil
}
func (f *fakeAdmin) SetTimeout(_ context.Context, id int64, d time.Duration) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.find(id).Timeout = d
	return nil
}
func (f *fakeAdmin) SetSolver(_ context.Context, id int64, mode string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.find(id).Solver = mode
	return nil
}
func (f *fakeAdmin) SetSettings(_ context.Context, id int64, values map[string]string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.settings = append(f.settings, values)
	ix := f.find(id)
	def, err := cardigann.Parse(ix.DefYAML)
	if err != nil {
		return err
	}
	merged, err := integrated.MergeSettings(def, ix.Settings, values)
	if err != nil {
		return err
	}
	ix.Settings = merged
	return nil
}
func (f *fakeAdmin) Delete(_ context.Context, id int64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := range f.rows {
		if f.rows[i].ID == id {
			f.rows = append(f.rows[:i], f.rows[i+1:]...)
			return nil
		}
	}
	return store.ErrNoIndexer
}

var (
	ixFormRe   = regexp.MustCompile(`(?s)<form method="(get|post)" action="([^"]*)"[^>]*>(.*?)</form>`)
	ixInputRe  = regexp.MustCompile(`<input[^>]*name="([^"]*)"[^>]*>`)
	ixSelectRe = regexp.MustCompile(`(?s)<select[^>]*name="([^"]*)"[^>]*>(.*?)</select>`)
	ixOptionRe = regexp.MustCompile(`<option value="([^"]*)"([^>]*)>`)
	ixValueRe  = regexp.MustCompile(`value="([^"]*)"`)
)

// ixForm is the form of the page whose markup holds label, with the values
// the browser sends: inputs as they are, set changes them, each select its
// selected option (the first without one).
func ixForm(t *testing.T, pg browserPage, label string, set url.Values) (method string, to *url.URL, v url.Values) {
	t.Helper()
	for _, m := range ixFormRe.FindAllStringSubmatch(pg.body, -1) {
		if !strings.Contains(m[3], label) {
			continue
		}
		v = url.Values{}
		for _, in := range ixInputRe.FindAllStringSubmatch(m[3], -1) {
			if strings.Contains(in[0], `type="checkbox"`) && !strings.Contains(in[0], " checked") {
				continue
			}
			val := ""
			if vv := ixValueRe.FindStringSubmatch(in[0]); vv != nil {
				val = html.UnescapeString(vv[1])
			}
			v.Set(in[1], val)
		}
		for _, sel := range ixSelectRe.FindAllStringSubmatch(m[3], -1) {
			opts := ixOptionRe.FindAllStringSubmatch(sel[2], -1)
			if len(opts) == 0 {
				continue
			}
			val := opts[0][1]
			for _, o := range opts {
				if strings.Contains(o[2], "selected") {
					val = o[1]
				}
			}
			v.Set(sel[1], html.UnescapeString(val))
		}
		for k, vs := range set {
			v[k] = vs
		}
		return strings.ToUpper(m[1]), pg.resolve(t, html.UnescapeString(m[2]), nil), v
	}
	t.Fatalf("no form with %q in the page:\n%s", label, pg.body)
	return
}

// ixSend sends a form of the page and follows the redirect to the page.
func ixSend(t *testing.T, e *env, pg browserPage, label string, set url.Values) browserPage {
	t.Helper()
	method, to, v := ixForm(t, pg, label, set)
	if method == http.MethodGet { // the fields in the address, as the browser sends them
		to.RawQuery = v.Encode()
		return openPage(t, e, to.RequestURI(), nil)
	}
	w := e.do(method, to.RequestURI(), v, nil)
	mustStatus(t, w, http.StatusSeeOther)
	next, err := to.Parse(w.Header().Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	return openPage(t, e, next.RequestURI(), nil)
}

func ixEnv(t *testing.T, f *fakeAdmin, mode string) *env {
	return newEnvWith(t, func(o *Options) { o.Indexers = f; o.Config.IndexerMode = mode })
}

// ixDone waits for the jobs of the page as the page does: the poll answers
// 204 while one runs, then asks for a reload.
func ixDone(t *testing.T, e *env, pg browserPage) browserPage {
	t.Helper()
	poll := regexp.MustCompile(`hx-get="([^"]*)" hx-trigger="every 2s"`).FindStringSubmatch(pg.body)
	if poll == nil {
		return pg
	}
	to := pg.resolve(t, poll[1], nil)
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		w := e.do(http.MethodGet, to.RequestURI(), nil, htmx)
		if w.Code == http.StatusOK && w.Header().Get("HX-Refresh") == "true" {
			return openPage(t, e, pg.url.RequestURI(), nil)
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("the jobs of the Indexer page did not end")
	return pg
}

// The whole page as a person uses it, with what the browser sends: empty
// with «Scarica il catalogo»; the catalog with the filters and the grey
// definitions with their reason; «Aggiungi…», its form and the test search;
// the table with the last search, enable, timeout and solver, «Prova» and
// the deletion with its confirmation. «Indexers» is in the menu of the gear
// (message 480), and the page says when INDEXER does not use it.
func TestIndexerPage(t *testing.T) {
	f := &fakeAdmin{}
	e := ixEnv(t, f, "prowlarr")
	pg := openPage(t, e, "/indexers", nil)
	ixHas(t, pg.body, `<li role="none"><a role="menuitem" href="indexers" aria-current="page">Indexers<span id="ix-dot" hx-get="indexers/punto"`)
	ixLacks(t, pg.body, `<a href="indexers"`)
	ixHas(t, pg.body, "Nessun indexer.", "Gli indexer integrati di questa pagina sono spenti", ">Scarica il catalogo</button>")

	pg = ixDone(t, e, ixSend(t, e, pg, "Scarica il catalogo", nil))
	if f.fetched != 1 {
		t.Fatalf("catalog fetched %d times", f.fetched)
	}
	ixHas(t, pg.body, "Catalogo scaricato: 3 definizioni nell&#39;elenco, 3 scritte.", "3 definizioni, 2 si possono aggiungere oggi",
		"serve un account (captcha): non ancora", `href="indexers/aggiungi?def=finto"`, `data-sort="accesso">Accesso<span class="arrow"`, `<td class="ixaccess"><span class="ixacc">libero</span><span class="ixacc-short">libero</span></td>`,
		// on one line in the wide catalog: up to «: », the whole in the title (message 475)
		`<span class="ixacc">serve un account (captcha): non ancora</span><span class="ixacc-short" title="serve un account (captcha): non ancora">serve un account (captcha)</span>`)
	ixNoTiers(t, pg.body)
	// the description as text, in its column and under the name (cut at two lines, whole in the title), the site as text
	// the categories after it, as neutral tags in the fixed order (message 475)
	ixHas(t, pg.body, `<th scope="col" class="ixc-desc">Descrizione</th><th scope="col" class="ixc-cats">Categorie</th><th scope="col" class="ixc-site" aria-sort="none"><a href="indexers?ordina=sito&amp;verso=su#catalogo" data-sort="sito">Sito<span class="arrow"`,
		`<span class="ixdesc ixdesc-under" title="Tracker finto per FILM &amp; SERIE, sito">Tracker finto per FILM &amp; SERIE, sito</span>`,
		`<td class="ixc-desc"><span class="ixdesc" title="Tracker finto per FILM &amp; SERIE, sito">Tracker finto per FILM &amp; SERIE, sito</span></td>`,
		`<td class="ixc-cats"><span class="tag ixcat">Film</span><span class="tag ixcat">Serie</span></td>`, `<td class="ixc-cats"></td>`,
		`<td class="ixc-site" title="finto.example">finto.example</td>`, `<td class="ixc-desc"></td>`, `<td class="ixc-site"></td>`)
	if strings.Contains(pg.body, `href="https://finto.example/">sito`) {
		t.Error("the link of the description is on the page")
	}
	filtered := ixSend(t, e, pg, "Filtra", url.Values{"italiano": {"1"}})
	if !strings.Contains(filtered.body, "Tracker finto") || strings.Contains(filtered.body, ">Altro<") || strings.Contains(filtered.body, ">Chiuso<") {
		t.Errorf("filter «italiano»:\n%s", filtered.body)
	}

	add := getRef(t, e, pg, "indexers/aggiungi?def=finto", nil)
	mustStatus(t, add.w, http.StatusOK)
	ixHas(t, add.page.body, "Aggiungi «Tracker finto»", `<option value="https://specchio.example/">`)
	f.gate = make(chan struct{})
	running := ixSend(t, e, add.page, "Prova e aggiungi", url.Values{"timeout": {"90"}, "base": {"https://specchio.example/"}, "solver": {"always"}})
	ixHas(t, running.body, "Ricerca di prova di «finto» in corso", `hx-get="indexers/stato"`)
	close(f.gate)
	pg = ixDone(t, e, running)
	if len(f.added) != 1 || !reflect.DeepEqual(f.added[0], integrated.AddOptions{BaseURL: "https://specchio.example/", Timeout: 90 * time.Second, Solver: "always"}) {
		t.Fatalf("add sent %+v", f.added)
	}
	ixHas(t, pg.body, "Aggiunto «Tracker finto»: la ricerca di prova («2024») ha trovato 12 release in 2s.", "<li>Il Film 2024 ITA</li>",
		"specchio.example", "nessuna ricerca", `<span class="note">aggiunto</span>`)
	ixNoTiers(t, pg.body)

	// With indexers in the table, the form of an add is the form alone,
	// never a page that says there are none.
	again := openPage(t, e, "/indexers/aggiungi?def=altro", nil)
	ixHas(t, again.body, "Aggiungi «Altro»", `<a href="indexers">← Indexers</a>`)
	ixLacks(t, again.body, "Nessun indexer", "Nessuna definizione", `id="h-aggiunti"`, `id="h-catalogo"`)
	ixLabelled(t, again.body)

	// the switch (message 518): one touch, only its row swapped, no notice that moves the page
	const swOn, swOff = `id="sw-1" role="switch" aria-checked="true" aria-label="Usa Tracker finto nelle ricerche"`, `id="sw-1" role="switch" aria-checked="false"`
	ixHas(t, pg.body, swOn, `<span aria-hidden="true">Attivo</span>`, `<tr id="ix-1" class="" data-inplace="sw-1">`,
		`hx-target="#ix-1" hx-select="#ix-1" hx-swap="outerHTML show:none" hx-push-url="false"`,
		`<label for="t-1">Timeout<span class="sr">`, `<label for="s-1">Solver<span class="sr">`,
		`<a class="btn small danger-outline" href="indexers/1/elimina">Elimina…</a>`)
	pg = ixSend(t, e, pg, swOn, nil)
	ixHas(t, pg.body, swOff, `<span aria-hidden="true">Disattivato</span>`, `<tr id="ix-1" class="ixdisabled"`)
	ixLacks(t, pg.body, "«Tracker finto» disattivato", swOn)
	pg = ixSend(t, e, pg, swOff, nil)
	ixHas(t, pg.body, swOn)
	f.enableErr = errors.New("database occupato")
	_, to, v := ixForm(t, pg, swOn, nil)
	w := e.do(http.MethodPost, to.RequestURI(), v, nil)
	mustStatus(t, w, http.StatusInternalServerError)
	ixHas(t, w.Body.String(), `<p class="notice error" role="alert">«Tracker finto» resta com&#39;era: database occupato</p>`)
	f.enableErr = nil
	pg = ixSend(t, e, pg, swOn, nil)
	pg = ixSend(t, e, pg, ">Salva</button>", url.Values{"timeout": {""}, "solver": {"never"}})
	if ix := f.rows[0]; ix.Timeout != 0 || ix.Solver != "never" || ix.Enabled {
		t.Errorf("row after the changes %+v", ix)
	}
	pg = ixDone(t, e, ixSend(t, e, pg, ">Prova</button>", nil))
	ixHas(t, pg.body, "Prova di «Tracker finto»: 7 release", ": 7 release</td>")

	conf := getRef(t, e, pg, "indexers/1/elimina", nil)
	mustStatus(t, conf.w, http.StatusOK)
	ixHas(t, conf.page.body, "Eliminare «Tracker finto»?", "con i cookie del suo solver")
	ixLacks(t, conf.page.body, "Nessun indexer", "Nessuna definizione")
	pg = ixSend(t, e, conf.page, ">Elimina</button>", nil)
	ixHas(t, pg.body, "«Tracker finto» eliminato", "Nessun indexer.")
	if len(f.rows) != 0 {
		t.Errorf("rows after the deletion: %+v", f.rows)
	}
}

// A failed test search adds nothing and says why; the page with INDEXER=both
// says the indexers search; the actions want the Origin of the page and a
// known host, as every form of the interface; without the service there is
// no page and no menu entry.
func TestIndexerPageRefusals(t *testing.T) {
	f := &fakeAdmin{probeErr: errors.New("la ricerca di prova non ha trovato niente")}
	f.FetchCatalog(context.Background())
	e := ixEnv(t, f, "both")
	add := openPage(t, e, "/indexers/aggiungi?def=finto", nil)
	pg := ixDone(t, e, ixSend(t, e, add, "Prova e aggiungi", nil))
	ixHas(t, pg.body, "«finto» non aggiunto: la ricerca di prova non ha trovato niente", "INDEXERS=both", "Nessun indexer.")
	if len(f.rows) != 0 {
		t.Error("added after a failed test")
	}
	mustStatus(t, e.get("/indexers/aggiungi?def=chiuso"), http.StatusConflict)
	mustStatus(t, e.get("/indexers/7/elimina"), http.StatusNotFound)

	_, to, v := ixForm(t, pg, "Controlla ora", nil)
	mustStatus(t, e.do(http.MethodPost, to.RequestURI(), v, map[string]string{"Origin": "http://altro.example"}), http.StatusForbidden)
	mustStatus(t, hostReq(e, http.MethodGet, "/indexers", "altro.example", nil), http.StatusMisdirectedRequest)
	if f.fetched != 1 {
		t.Errorf("catalog fetched %d times: the refused POST went through", f.fetched)
	}

	plain := newEnv(t)
	mustStatus(t, plain.get("/indexers"), http.StatusNotFound)
	if strings.Contains(body(plain.get("/")), `href="indexers"`) {
		t.Error("the menu has «Indexer» without the service")
	}
}

func ixLacks(t *testing.T, page string, unwanted ...string) {
	t.Helper()
	for _, u := range unwanted {
		if strings.Contains(page, u) {
			t.Errorf("the page has %q:\n%s", u, page)
		}
	}
}

// ixNoTiers checks that the page never shows the tiers of the engine (G1-G4,
// «Gradino»): what a definition needs is said in words.
func ixNoTiers(t *testing.T, page string) {
	t.Helper()
	if m := regexp.MustCompile(`\bG[1-4]\b|Gradino`).FindString(page); m != "" {
		t.Errorf("the page shows %q:\n%s", m, page)
	}
}

// ixLabelled checks that every field of the forms of the page (not the
// hidden ones) has a label for its id.
func ixLabelled(t *testing.T, page string) {
	t.Helper()
	n := 0
	for _, m := range regexp.MustCompile(`<(input|select)\b[^>]*>`).FindAllString(page, -1) {
		if strings.Contains(m, `type="hidden"`) || strings.Contains(m, `type="search"`) {
			continue
		}
		id := regexp.MustCompile(`\bid="([^"]+)"`).FindStringSubmatch(m)
		if id == nil {
			t.Errorf("a field without id: %s", m)
			continue
		}
		n++
		if !regexp.MustCompile(`<label\b[^>]*\bfor="` + regexp.QuoteMeta(id[1]) + `"`).MatchString(page) {
			t.Errorf("no label for %s", m)
		}
	}
	if n == 0 {
		t.Error("no field in the page")
	}
}

func ixHas(t *testing.T, page string, want ...string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(page, w) {
			t.Errorf("the page lacks %q:\n%s", w, page)
		}
	}
}

// The settings of a definition with a login, as the browser sends them:
// the add takes them from its form; the row has its own form, where the
// password is never written back (only «già impostata») and a password left
// empty keeps the saved one.
func TestIndexerPageSettingsOfALogin(t *testing.T) {
	const pass = "Segret0-Del-Test"
	def := []byte("id: privato\nname: Privato\ntype: private\nlanguage: it-IT\nlinks: [https://privato.example/]\n" +
		"settings:\n  - {name: username, type: text, label: Username}\n  - {name: password, type: password, label: Password}\n" +
		"  - {name: freeleech, type: checkbox, label: Filter freeleech only, default: false}\n" +
		"  - {name: sort, type: select, label: Sort requested from site, default: 3, options: {3: created, 5: seeders}}\n  - {name: info, type: info, label: Nota, default: x}\n" +
		"login:\n  path: entra\n  method: post\n  inputs: {uid: \"{{ .Config.username }}\", pwd: \"{{ .Config.password }}\"}\n" +
		"search:\n  paths: [{path: cerca}]\n  rows: {selector: li}\n  fields: {title: {selector: a}}\n")
	dataDir := t.TempDir()
	dir := catalog.Folder(dataDir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	entry := catalog.Entry{ID: "privato", Name: "Privato", Type: "private", Language: "it-IT", SHA: catalog.BlobSHA(def), Links: []string{"https://privato.example/"}}
	list, _ := json.Marshal([]catalog.Entry{entry})
	if err := os.WriteFile(filepath.Join(dir, "privato.yml"), def, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "elenco.json"), list, 0o644); err != nil {
		t.Fatal(err)
	}
	f := &fakeAdmin{items: []catalog.Item{{Entry: entry, Verdict: catalog.Verdict{Tier: catalog.TierG3}}}, defs: map[string][]byte{"privato": def}}
	e := newEnvWith(t, func(o *Options) { o.Indexers = f; o.Config.IndexerMode = "both"; o.Config.DataDir = dataDir })
	pg := openPage(t, e, "/indexers", nil)
	ixHas(t, pg.body, `href="indexers/aggiungi?def=privato"`)
	add := openPage(t, e, pg.resolve(t, "indexers/aggiungi?def=privato", nil).RequestURI(), nil)
	ixHas(t, add.body, "Login su: il dominio scelto sopra", `name="set-username"`, `name="set-password" type="password"`, `name="set-freeleech" type="checkbox"`,
		`<option value="3" selected>data</option>`, `<option value="5">seeder</option>`,
		`<label for="ix-set-username">Utente</label>`, `<label for="ix-set-password">Password</label>`,
		`<label for="ix-set-freeleech">Solo freeleech</label><small class="ixnote">Filter freeleech only</small>`,
		`<label for="ix-set-sort">Ordina per</label>`, `<small class="ixnote">Sort requested from site</small>`)
	ixLacks(t, add.body, "Nessun indexer", `<small class="ixnote">Password</small>`)
	ixLabelled(t, add.body)
	if strings.Contains(add.body, `name="set-info"`) {
		t.Error("an info notice is a field")
	}
	pg = ixDone(t, e, ixSend(t, e, add, "Prova e aggiungi", url.Values{"set-username": {"mario"}, "set-password": {pass}}))
	want := map[string]string{"username": "mario", "password": pass, "freeleech": "false", "sort": "3"}
	if len(f.added) != 1 || !reflect.DeepEqual(f.added[0].Settings, want) {
		t.Fatalf("add sent %+v", f.added)
	}
	ixHas(t, pg.body, "login su privato.example", `placeholder="già impostata"`, `value="mario"`, "Login su: privato.example.",
		`<label for="r1-set-username">Utente</label>`)
	ixLabelled(t, pg.body)
	ixNoTiers(t, pg.body)
	if strings.Contains(pg.body, pass) {
		t.Error("the password is in the page")
	}
	pg = ixSend(t, e, pg, "Salva le impostazioni di Tracker privato", url.Values{"set-username": {"luigi"}, "set-freeleech": {"true"}})
	if len(f.settings) != 1 || !reflect.DeepEqual(f.settings[0], map[string]string{"username": "luigi", "password": "", "freeleech": "true", "sort": "3"}) {
		t.Fatalf("settings sent %+v", f.settings)
	}
	ixHas(t, pg.body, "«Tracker privato»: impostazioni della definizione salvate. La prossima ricerca rifà il login.", `value="luigi"`, `placeholder="già impostata"`)
	if strings.Contains(pg.body, pass) {
		t.Error("the password is in the page after the change")
	}
}

// A key of type text in the definition (isoladoro-api: «apikey», message
// 473) is a password field: added from the form, never written back in the
// page, «già impostata», and left empty it keeps the saved one; the info_*
// notice of the definition is under the fields, as plain text.
func TestIndexerPageKeyIsASecret(t *testing.T) {
	const key = "Chiave-Segreta-Del-Test-0123"
	def := []byte("id: chiave\nname: Chiave\ntype: private\nlanguage: it-IT\nlinks: [https://chiave.example/]\n" +
		"settings:\n  - {name: apikey, type: text, label: APIKey}\n" +
		"  - name: info_key\n    type: info\n    label: About your API key\n" +
		"    default: \"Find or Generate a new API Token in your <a href=\\\"https://chiave.example/\\\" target=\\\"_blank\\\">Chiave</a> account <i>My Settings</i> page.\"\n" +
		"  - {name: freeleech, type: checkbox, label: Search freeleech only, default: false}\n" +
		"login:\n  path: api/torrents\n  method: get\n" +
		"search:\n  paths: [{path: cerca}]\n  rows: {selector: li}\n  fields: {title: {selector: a}}\n")
	dataDir := t.TempDir()
	dir := catalog.Folder(dataDir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	entry := catalog.Entry{ID: "chiave", Name: "Chiave", Type: "private", Language: "it-IT", SHA: catalog.BlobSHA(def), Links: []string{"https://chiave.example/"}}
	list, _ := json.Marshal([]catalog.Entry{entry})
	if err := os.WriteFile(filepath.Join(dir, "chiave.yml"), def, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "elenco.json"), list, 0o644); err != nil {
		t.Fatal(err)
	}
	f := &fakeAdmin{items: []catalog.Item{{Entry: entry, Verdict: catalog.Verdict{Tier: catalog.TierG3}}}, defs: map[string][]byte{"chiave": def}}
	e := newEnvWith(t, func(o *Options) { o.Indexers = f; o.Config.IndexerMode = "both"; o.Config.DataDir = dataDir })
	pg := openPage(t, e, "/indexers", nil)
	add := openPage(t, e, pg.resolve(t, "indexers/aggiungi?def=chiave", nil).RequestURI(), nil)
	note := `<p class="ixnote ixinfo"><strong>About your API key</strong>: Find or Generate a new API Token in your Chiave account My Settings page.</p>`
	ixHas(t, add.body, `<label for="ix-set-apikey">Chiave API</label>`, `name="set-apikey" type="password" autocomplete="new-password">`, note)
	ixLacks(t, add.body, `name="set-apikey" type="text"`, `name="set-info_key"`)
	ixLabelled(t, add.body)
	pg = ixDone(t, e, ixSend(t, e, add, "Prova e aggiungi", url.Values{"set-apikey": {key}}))
	if len(f.added) != 1 || f.added[0].Settings["apikey"] != key {
		t.Fatalf("add sent %+v", f.added)
	}
	ixHas(t, pg.body, `name="set-apikey" type="password" autocomplete="new-password" placeholder="già impostata">`, note)
	if strings.Contains(pg.body, key) {
		t.Error("the key is in the page")
	}
	pg = ixSend(t, e, pg, "Salva le impostazioni di Tracker chiave", url.Values{"set-freeleech": {"true"}})
	if got := f.rows[0].Settings; got["apikey"] != key || got["freeleech"] != "true" {
		t.Fatalf("after a save with the key empty: %v", got)
	}
	ixHas(t, pg.body, `placeholder="già impostata"`)
	if strings.Contains(pg.body, key) {
		t.Error("the key is in the page after the change")
	}
	const other = "Altra-Chiave-Del-Test"
	ixSend(t, e, pg, "Salva le impostazioni di Tracker chiave", url.Values{"set-apikey": {other}})
	if got := f.rows[0].Settings["apikey"]; got != other {
		t.Fatalf("a new key not saved: %q", got)
	}
}

// The old address of the page, /indexer, and its subpages go to /indexers
// for good, with the query and the method kept (message 463).
func TestIndexerOldAddressMoved(t *testing.T) {
	e := ixEnv(t, &fakeAdmin{}, "both")
	for _, c := range []struct{ method, from, to string }{
		{http.MethodGet, "/indexer", "./indexers"},
		{http.MethodGet, "/indexer?q=x&italiano=1", "./indexers?q=x&italiano=1"},
		{http.MethodGet, "/indexer/aggiungi?def=finto", "../indexers/aggiungi?def=finto"},
		{http.MethodPost, "/indexer/1/prova", "../../indexers/1/prova"},
	} {
		var rec *httptest.ResponseRecorder
		if c.method == http.MethodGet {
			rec = e.get(c.from)
		} else {
			rec = e.post(c.from, url.Values{})
		}
		if rec.Code != http.StatusPermanentRedirect || rec.Header().Get("Location") != c.to {
			t.Errorf("%s %s: %d to %q, want 308 to %q", c.method, c.from, rec.Code, rec.Header().Get("Location"), c.to)
		}
		u, _ := url.Parse("http://x" + c.from)
		if got := u.ResolveReference(mustURL(t, rec.Header().Get("Location"))).RequestURI(); !strings.HasPrefix(got, "/indexers") {
			t.Errorf("%s resolves to %s", c.from, got)
		}
	}
	mustStatus(t, e.get("/indexers"), http.StatusOK)
}

func mustURL(t *testing.T, s string) *url.URL {
	t.Helper()
	u, err := url.Parse(s)
	if err != nil {
		t.Fatal(err)
	}
	return u
}

func (f *fakeAdmin) Updates(context.Context) ([]integrated.Update, error) { return nil, nil }
func (f *fakeAdmin) Update(context.Context, int64) (integrated.Update, error) {
	return integrated.Update{}, integrated.ErrUpdateChanged
}
func (f *fakeAdmin) Apply(context.Context, int64, string, string) error {
	return integrated.ErrUpdateChanged
}
func (f *fakeAdmin) Ignore(context.Context, int64, string, string) error {
	return integrated.ErrUpdateChanged
}
func (f *fakeAdmin) CheckCatalog(context.Context) (integrated.CheckResult, error) {
	return integrated.CheckResult{}, f.checkErr
}
func (f *fakeAdmin) State() (integrated.CatalogState, error) { return f.state, nil }

func (f *fakeAdmin) Took() (map[int64]time.Duration, error) { return f.took, nil }

func (f *fakeAdmin) Rows() (map[int64]cardigann.RowCount, error) { return f.rowCounts, nil }

func (f *fakeAdmin) LocalFiles(context.Context) ([]integrated.LocalFile, error) { return nil, nil }
func (f *fakeAdmin) LocalDefinition(string) ([]byte, error)                     { return nil, os.ErrNotExist }
func (f *fakeAdmin) Upload(context.Context, []byte) (integrated.Uploaded, error) {
	return integrated.Uploaded{}, errors.New("no")
}
func (f *fakeAdmin) PendingUpload(context.Context, string) (integrated.Update, error) {
	return integrated.Update{}, integrated.ErrUpdateChanged
}
func (f *fakeAdmin) ConfirmUpload(context.Context, string, string, string) error {
	return integrated.ErrUpdateChanged
}
func (f *fakeAdmin) DeleteLocal(context.Context, string) error { return os.ErrNotExist }

// Message 466: the list of the indexers says the type of the definition,
// how long the last search took and the torrents sent from it in the last
// 30 days, from the engine and through Prowlarr under the same name; the
// list and the catalog take the whole width.
func TestIndexerPageTypeDurationAndSent(t *testing.T) {
	f := &fakeAdmin{
		rows: []store.Indexer{{ID: 1, Name: "Tracker finto", DefID: "finto", DefYAML: []byte(madeUp("Tracker finto", "https://finto.example/")), Enabled: true, Solver: "auto"}},
		took: map[int64]time.Duration{1: 12300 * time.Millisecond},
	}
	e := ixEnv(t, f, "both")
	r := e.addMovie()
	ctx := context.Background()
	for i, g := range []struct {
		indexer string
		ago     time.Duration
	}{
		{"Tracker finto", 24 * time.Hour}, {"Tracker finto", 48 * time.Hour}, {"Tracker finto" + indexer.EmbeddedSuffix, time.Hour},
		{"Tracker finto", 40 * 24 * time.Hour}, // older than 30 days
		{"Altro", time.Hour},
	} {
		at := time.Now().Add(-g.ago)
		e.st.SetClock(func() time.Time { return at }) // AddGrab sends at the clock of the store
		_, err := e.st.AddGrab(ctx, store.Grab{RequestID: r.ID, Episode: i + 1, ReleaseID: fmt.Sprint("r", i), InfoHash: hash40(fmt.Sprint(i)), Title: "x", Indexer: g.indexer, Method: "torrent"})
		e.st.SetClock(time.Now)
		if err != nil {
			t.Fatal(err)
		}
	}
	pg := openPage(t, e, "/indexers", nil)
	ixHas(t, pg.body, `<section class="ixfull" aria-labelledby="h-aggiunti">`, `<section class="ixfull" aria-labelledby="h-catalogo" id="catalogo" data-inplace="ix-filtra">`,
		`<th scope="col">Tipo</th>`, `<th scope="col">Durata</th>`, `<th scope="col">Inviate in 30 giorni</th>`,
		`<td class="ixc-type">pubblico</td>`, `<td class="ixc-took">12 s</td>`, `<td class="ixc-sent">integrato 1 · Prowlarr 2</td>`,
		`<span class="ixmeta">pubblico · inviate in 30&nbsp;giorni: integrato 1 · Prowlarr 2</span>`, `<td class="ixc-dom" title="finto.example">finto.example</td>`,
		`Timeout: vuoto = 60 s (INDEXER_TIMEOUT). Solver: con <em>auto</em> FlareSolverr si usa solo quando il sito chiede una verifica; con <em>sempre</em> per ogni richiesta; con <em>mai</em> non si usa, e una verifica conta come errore.`)

	// With INDEXERS=embedded the names have no suffix: all of the engine.
	e2 := ixEnv(t, f, "embedded")
	r2 := e2.addMovie()
	e2.st.AddGrab(ctx, store.Grab{RequestID: r2.ID, ReleaseID: "a", InfoHash: hash40("a"), Title: "x", Indexer: "Tracker finto", Method: "torrent"})
	ixHas(t, openPage(t, e2, "/indexers", nil).body, `<td class="ixc-sent">1</td>`)
}

// The list of the indexers in steps (message 468): the fixed columns have
// a width in rem, the three of text share the rest; Tipo and «Inviate in 30
// giorni» go under the name where the three would have less than 11rem
// each, the blocks start where they would have less than that without the
// two. The catalog goes by the same two thresholds.
func TestIndexerListSteps(t *testing.T) {
	css := dlCSS(t)
	widths := map[int]float64{}
	for _, m := range regexp.MustCompile(`(?m)^\.ixlist > thead th:nth-child\((\d)\) \{ width: ([\d.]+)rem; \}`).FindAllStringSubmatch(css, -1) {
		n, _ := strconv.Atoi(m[1])
		w, _ := strconv.ParseFloat(m[2], 64)
		widths[n] = w
	}
	if len(widths) != 6 || widths[1] != 0 || widths[3] != 0 || widths[4] != 0 {
		t.Fatalf("fixed columns of the list: %v (want 2, 5, 6, 7, 8, 9)", widths)
	}
	all := 0.0
	for _, w := range widths {
		all += w
	}
	steps := regexp.MustCompile(`@container ixt \(width < ([\d.]+)rem\)`).FindAllStringSubmatch(css, -1)
	var got []string
	for _, m := range steps {
		got = append(got, m[1])
	}
	want := []string{strconv.FormatFloat(all+3*11, 'f', -1, 64), strconv.FormatFloat(all-widths[2]-widths[6]+3*11, 'f', -1, 64)}
	slices.Sort(got)
	// The catalog on a phone (message 510): blocks where the name would have
	// less than 10rem beside the fixed columns left under the second step.
	fixed := 0.0
	for _, m := range regexp.MustCompile(`(?m)^\.ixcatalog > thead th:nth-child\([5-8]\) \{ width: ([\d.]+)rem; \}`).FindAllStringSubmatch(css, -1) {
		w, _ := strconv.ParseFloat(m[1], 64)
		fixed += w
	}
	phone := strconv.FormatFloat(fixed+10, 'f', -1, 64)
	if !slices.Equal(got, []string{phone, want[1], want[1], want[0], want[0]}) {
		t.Errorf("thresholds %v, want %v each twice, the list and the catalog, and %s for the catalog in blocks", got, want, phone)
	}
	// A full screen (message 470): some fixed columns wider, and the step
	// where Stato and Azioni go back in a row is their sum plus three times 11rem.
	wide := map[int]float64{}
	for k, v := range widths {
		wide[k] = v
	}
	for _, m := range regexp.MustCompile(`(?m)^  \.ixlist > thead th:nth-child\((\d)\) \{ width: ([\d.]+)rem; \}`).FindAllStringSubmatch(css, -1) {
		n, _ := strconv.Atoi(m[1])
		w, _ := strconv.ParseFloat(m[2], 64)
		wide[n] = w
	}
	sumWide := 0.0
	for _, w := range wide {
		sumWide += w
	}
	if len(wide) != 6 || sumWide <= all {
		t.Errorf("wide columns of the list: %v", wide)
	}
	if step := "@container ixt (width >= " + strconv.FormatFloat(sumWide+3*11, 'f', -1, 64) + "rem)"; !strings.Contains(css, step) {
		t.Errorf("app.css lacks %q", step)
	}
	for _, rule := range []string{
		`.ixlist :is(.ixc-state, .ixc-set, .ixactions, .ixc-took) { white-space: nowrap; }`,
		`.ixlist td.ixc-dom { white-space: nowrap; overflow: hidden; text-overflow: ellipsis; }`,
		`.ixlist .ixmeta { display: block; }`,
		// everything on the line of the name, the labels under their fields (message 606)
		`.ixlist > tbody > tr[id] > :is(th, td) { vertical-align: top; line-height: 1.5rem;`,
		`.ixlist .ixopt { flex-direction: column-reverse; justify-content: flex-end; align-items: flex-start; }`,
		`.ixcatalog :is(th, td):is(.ixc-site, .ixc-cats) { display: none; }`,
		`.ixcatalog > thead th.ixc-desc, .ixcatalog td.ixc-desc { width: 100%; max-width: 0; white-space: nowrap; }`,
		`.ixcatalog td.ixaccess > .ixacc-short { display: inline; }`,
		`.ixcatalog :is(th, td).ixc-desc { display: none; }`,
		`.ixcatalog > tbody > tr { display: flex; flex-wrap: wrap;`,
	} {
		if !strings.Contains(css, rule) {
			t.Errorf("app.css lacks %q", rule)
		}
	}
	if strings.Contains(css, ".ixlist :is(th, td) { overflow-wrap: anywhere; }") {
		t.Error("the cells of the list break words anywhere, letter by letter")
	}
}

// The error of the catalog can carry its address, a user or a token: the page
// sends to the log, for the check of every day and for the two buttons.
func TestTheErrorOfTheCatalogStaysInTheLog(t *testing.T) {
	const raw = `Get "http://pippo:pluto@192.0.2.7/gettone": giù`
	f := &fakeAdmin{}
	f.FetchCatalog(context.Background())
	f.state, f.checkErr = integrated.CatalogState{CheckedAt: time.Now(), Error: raw}, errors.New(raw)
	e := ixEnv(t, f, "both")
	ixHas(t, openPage(t, e, "/indexers", nil).body, "Catalogo: "+view.CatalogFailedText(f.state)+".")
	for button, says := range map[string]string{"Controlla ora": "Catalogo non controllato: vedi il log.", "Scarica il catalogo": "Catalogo non scaricato: vedi il log."} {
		e := e
		if button == "Scarica il catalogo" {
			e = ixEnv(t, &fakeAdmin{checkErr: f.checkErr}, "both") // the button is there with no catalog
		}
		pg := ixDone(t, e, ixSend(t, e, openPage(t, e, "/indexers", nil), button, nil))
		ixHas(t, pg.body, says)
		if strings.Contains(pg.body, "gettone") {
			t.Errorf("%s: the page has the address of the catalog", button)
		}
	}
}
