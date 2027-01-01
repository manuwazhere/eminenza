package web

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"

	"github.com/manuwazhere/eminenza/internal/catalog"
	"github.com/manuwazhere/eminenza/internal/integrated"
	"github.com/manuwazhere/eminenza/internal/store"
)

// madeUp is a made-up definition at these links (no real site).
func madeUp(name string, links ...string) string {
	return "id: finto\nname: " + name + "\ntype: public\nlanguage: it-IT\nlinks:\n  - " + strings.Join(links, "\n  - ") +
		"\nsearch:\n  paths: [{path: cerca}]\n  rows: {selector: li}\n  fields: {title: {selector: a}, download: {selector: a, attribute: href}}\n"
}

// catalogSource serves a catalog of one definition, changed by the test.
type catalogSource struct {
	mu  sync.Mutex
	def string
	srv *httptest.Server
}

func newCatalogSource(t *testing.T, def string) *catalogSource {
	c := &catalogSource{def: def}
	c.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c.mu.Lock()
		defer c.mu.Unlock()
		switch r.URL.Path {
		case "/11":
			// The list says the links too, as the real one does.
			links := regexp.MustCompile(`(?m)^  - (https://\S+)$`).FindAllStringSubmatch(c.def, -1)
			e := catalog.Entry{ID: "finto", Name: "Finto", Type: "public", Language: "it-IT", SHA: catalog.BlobSHA([]byte(c.def))}
			for _, l := range links {
				e.Links = append(e.Links, l[1])
			}
			json.NewEncoder(w).Encode([]catalog.Entry{e})
		case "/11/package.zip":
			var b bytes.Buffer
			zw := zip.NewWriter(&b)
			f, _ := zw.Create("finto.yml")
			f.Write([]byte(c.def))
			zw.Close()
			w.Write(b.Bytes())
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(c.srv.Close)
	return c
}

func (c *catalogSource) set(def string) {
	c.mu.Lock()
	c.def = def
	c.mu.Unlock()
}

// realAdmin is the service of the page on a store and a data folder of the
// test, with the made-up indexer added from the catalog of src.
func realAdmin(t *testing.T, src *catalogSource) (*integrated.Admin, *store.Store) {
	st, err := store.Open(filepath.Join(t.TempDir(), "eminenza.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	a := &integrated.Admin{Set: integrated.New(integrated.Options{Store: st}), DataDir: t.TempDir(), Fetch: catalog.FetchOptions{URL: src.srv.URL}}
	if _, err := a.FetchCatalog(context.Background()); err != nil {
		t.Fatal(err)
	}
	data, entry, err := catalog.Definition(a.DataDir, "finto")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.AddIndexer(context.Background(), store.Indexer{DefID: "finto", Origin: "catalog", Schema: 11, DefSHA: entry.SHA, DefYAML: data, Name: "Tracker finto", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	return a, st
}

// An update with another domain, from the browser: the dot on the menu,
// the row with «Vedi differenze», the page of the differences with the
// domains in red at the top, then «Applica» of the plan shown. A plan that
// changed meanwhile applies nothing and opens the new one; «Lascia com'è»
// puts the dot out.
func TestIndexerUpdateFromThePage(t *testing.T) {
	src := newCatalogSource(t, madeUp("Tracker finto", "https://finto.example/"))
	a, st := realAdmin(t, src)
	e := newEnvWith(t, func(o *Options) { o.Indexers = a; o.Config.IndexerMode = "both"; o.Config.DataDir = a.DataDir })
	mustStatus(t, e.get("/indexers/punto"), http.StatusNoContent)

	src.set(madeUp("Tracker finto", "https://nuovo.example/", "https://specchio.example/"))
	pg := ixDone(t, e, ixSend(t, e, openPage(t, e, "/indexers", nil), "Controlla ora", nil))
	ixHas(t, pg.body, "Catalogo controllato: 0 definizioni aggiornate da sole, 1 in attesa di conferma.", "1 aggiornamento in attesa",
		`<span class="ixupd tone-warn">aggiornamento disponibile <a class="btn small" href="indexers/1/aggiornamento">Vedi differenze</a></span>`,
		// The row searches the domain of its definition until the update is applied.
		`<td class="ixc-dom" title="finto.example">finto.example</td>`)
	dot := e.get("/indexers/punto")
	mustStatus(t, dot, http.StatusOK)
	ixHas(t, dot.Body.String(), `class="navdot"`, "1 aggiornamento in attesa")
	ixHas(t, pg.body, `hx-get="indexers/punto"`)

	diff := openPage(t, e, pg.resolve(t, "indexers/1/aggiornamento", nil).RequestURI(), nil)
	red := strings.Index(diff.body, `<p class="ixred">Il dominio di ora, finto.example, non è più nella definizione: si passa a nuovo.example.</p>`)
	table := strings.Index(diff.body, `<table class="ixdiff">`)
	if red < 0 || table < 0 || red > table {
		t.Fatalf("the change of domain is not in red above the diff:\n%s", diff.body)
	}
	ixHas(t, diff.body, `<p class="ixred">Domini tolti: finto.example</p>`, "Domini nuovi: nuovo.example, specchio.example",
		`<tr class="ixdel"><td>6</td><td></td><td><code>-   - https://finto.example/</code></td></tr>`,
		`<tr class="ixadd"><td></td><td>6</td><td><code>&#43;   - https://nuovo.example/</code></td></tr>`,
		`name="azione" value="applica"`, `name="azione" value="lascia"`)

	// The catalog changes again while the page is open: «Applica» of the
	// plan shown applies nothing and opens the new plan.
	src.set(madeUp("Tracker finto", "https://ancora.example/"))
	if _, err := catalog.Fetch(context.Background(), a.Fetch, a.DataDir); err != nil {
		t.Fatal(err)
	}
	method, to, v := ixForm(t, diff, "Applica", url.Values{"azione": {"applica"}})
	w := e.do(method, to.RequestURI(), v, nil)
	mustStatus(t, w, http.StatusSeeOther)
	if loc := w.Header().Get("Location"); loc != "../../indexers/1/aggiornamento" {
		t.Fatalf("stale plan went to %q", loc)
	}
	if ix, _ := st.FindIndexer(context.Background(), "finto"); !strings.Contains(string(ix.DefYAML), "https://finto.example/") {
		t.Fatal("a stale plan was applied")
	}
	diff = openPage(t, e, to.RequestURI(), nil)
	ixHas(t, diff.body, "l&#39;aggiornamento è cambiato da quando è stato mostrato", "ancora.example")

	// «Lascia com'è» on the new plan: the dot goes out, the row says it.
	pg = ixSend(t, e, diff, "Lascia com", url.Values{"azione": {"lascia"}})
	ixHas(t, pg.body, "definizione lasciata com&#39;è, fino alla prossima versione", "versione nuova lasciata com&#39;è")
	mustStatus(t, e.get("/indexers/punto"), http.StatusNoContent)

	// «Applica» from the same page applies it after all.
	diff = openPage(t, e, to.RequestURI(), nil)
	ixLacks(t, diff.body, `value="lascia"`)
	pg = ixSend(t, e, diff, "Applica", url.Values{"azione": {"applica"}})
	ixHas(t, pg.body, "«Tracker finto»: definizione aggiornata.")
	if ix, _ := st.FindIndexer(context.Background(), "finto"); !strings.Contains(string(ix.DefYAML), "https://ancora.example/") || ix.DefSHA != catalog.BlobSHA(ix.DefYAML) {
		t.Errorf("after «Applica»: %s", ix.DefYAML)
	}
	ixLacks(t, pg.body, ">Vedi differenze</a>")
}

// Same domain and no login: «Controlla ora» applies it by itself and the
// page says it under the catalog; nothing waits.
func TestIndexerUpdateOnItsOwn(t *testing.T) {
	src := newCatalogSource(t, madeUp("Tracker finto", "https://finto.example/"))
	a, st := realAdmin(t, src)
	e := newEnvWith(t, func(o *Options) { o.Indexers = a; o.Config.IndexerMode = "both"; o.Config.DataDir = a.DataDir })
	src.set(madeUp("Tracker finto nuovo", "https://finto.example/"))
	pg := ixDone(t, e, ixSend(t, e, openPage(t, e, "/indexers", nil), "Controlla ora", nil))
	ixHas(t, pg.body, "Catalogo controllato: 1 definizione aggiornata da sole, 0 in attesa di conferma.", "aggiornata la definizione di Tracker finto",
		"0 aggiornamenti in attesa")
	ixLacks(t, pg.body, ">Vedi differenze</a>")
	mustStatus(t, e.get("/indexers/punto"), http.StatusNoContent)
	if ix, _ := st.FindIndexer(context.Background(), "finto"); ix.Name != "Tracker finto nuovo" {
		t.Errorf("name after %q", ix.Name)
	}
}

// «Definizioni tue» from the browser: a file that does not read and one
// too large are not saved, a good one is listed with «Aggiungi…» (the form
// says it is an own one), the same id again opens its differences and
// «Applica» writes it; an indexer of it whose file changes on the disk is
// stopped with «Vedi differenze»; one in use cannot be deleted.
func TestOwnDefinitionsFromThePage(t *testing.T) {
	src := newCatalogSource(t, madeUp("Tracker finto", "https://finto.example/"))
	a, st := realAdmin(t, src)
	e := newEnvWith(t, func(o *Options) { o.Indexers = a; o.Config.IndexerMode = "both"; o.Config.DataDir = a.DataDir })
	pg := openPage(t, e, "/indexers", nil)
	ixHas(t, pg.body, "Definizioni tue", `action="indexers/tue" enctype="multipart/form-data"`, `name="file" type="file"`, "Carica un file .yml", "Nessuna definizione tua.")

	upload := func(data []byte) *httptest.ResponseRecorder {
		w := e.postMultipart("/indexers/tue", nil, data)
		mustStatus(t, w, http.StatusSeeOther)
		return w
	}
	upload([]byte("id: [rotto"))
	pg = openPage(t, e, "/indexers", nil)
	ixHas(t, pg.body, "File non salvato: il file non si legge", "Nessuna definizione tua.")
	upload(bytes.Repeat([]byte("#"), integrated.MaxLocalSize+1))
	pg = openPage(t, e, "/indexers", nil)
	ixHas(t, pg.body, "File non ", "più grande di 1024 KiB", "Nessuna definizione tua.")
	mine := strings.Replace(madeUp("Tracker mio", "https://mio.example/"), "id: finto", "id: mio", 1)
	upload([]byte(mine))
	pg = openPage(t, e, "/indexers", nil)
	ixHas(t, pg.body, "«mio» salvata fra le definizioni tue.", "<code>mio.yml</code>", `href="indexers/aggiungi?def=mio&amp;origine=tue"`, `href="indexers/tue/mio/scarica"`)
	add := openPage(t, e, "/indexers/aggiungi?def=mio&origine=tue", nil)
	ixHas(t, add.body, `<input type="hidden" name="origine" value="tue">`, "Definizione tua · pubblico")
	dl := e.get("/indexers/tue/mio/scarica")
	mustStatus(t, dl, http.StatusOK)
	if dl.Body.String() != mine || !strings.Contains(dl.Header().Get("Content-Disposition"), `mio.yml`) {
		t.Errorf("download: %q %v", dl.Body.String(), dl.Header())
	}

	// The same id again: the differences, then «Applica».
	w := upload([]byte(strings.Replace(mine, "https://mio.example/", "https://mio2.example/", 1)))
	if loc := w.Header().Get("Location"); loc != "../indexers/tue/mio/aggiornamento" {
		t.Fatalf("second upload went to %q", loc)
	}
	diff := openPage(t, e, "/indexers/tue/mio/aggiornamento", nil)
	ixHas(t, diff.body, "Nuova versione della definizione tua «Tracker mio»", `action="indexers/tue/mio/aggiornamento"`, "mio2.example")
	ixLacks(t, diff.body, `value="lascia"`)
	pg = ixSend(t, e, diff, "Applica", url.Values{"azione": {"applica"}})
	ixHas(t, pg.body, "«mio»: definizione tua aggiornata.")
	if b, _ := a.LocalDefinition("mio"); !strings.Contains(string(b), "mio2.example") {
		t.Error("file not replaced")
	}

	// An indexer of it, then the file changed by hand: stopped.
	data, _ := a.LocalDefinition("mio")
	if _, err := st.AddIndexer(context.Background(), store.Indexer{DefID: "mio", Origin: "local", Schema: 11, DefSHA: catalog.BlobSHA(data), DefYAML: data, Name: "Tracker mio", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	pg = openPage(t, e, "/indexers", nil)
	ixHas(t, pg.body, "· definizione tua", "in uso da Tracker mio")
	ixLacks(t, pg.body, `href="indexers/tue/mio/elimina"`)
	mustStatus(t, e.post("/indexers/tue/mio/elimina", url.Values{}), http.StatusSeeOther)
	if _, err := a.LocalDefinition("mio"); err != nil {
		t.Fatal("a definition in use was deleted")
	}
	if err := os.WriteFile(filepath.Join(a.DataDir, integrated.LocalDir, "mio.yml"), []byte(mine), 0o600); err != nil {
		t.Fatal(err)
	}
	pg = openPage(t, e, "/indexers", nil)
	ixHas(t, pg.body, "fermo: il file della definizione è cambiato sul disco, da confermare", `href="indexers/2/aggiornamento"`)
	mustStatus(t, e.get("/indexers/punto"), http.StatusOK)
	diff = openPage(t, e, "/indexers/2/aggiornamento", nil)
	ixHas(t, diff.body, "Definizione di «Tracker mio» cambiata sul disco", "l'indexer è fermo")
	pg = ixSend(t, e, diff, "Applica", url.Values{"azione": {"applica"}})
	ixHas(t, pg.body, "«Tracker mio»: definizione aggiornata.")
	ixLacks(t, pg.body, "fermo:")
}
