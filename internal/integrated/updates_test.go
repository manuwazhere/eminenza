package integrated

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/catalog"
	"github.com/manuwazhere/eminenza/internal/store"
)

// fakeSource is a source of the catalog in loopback, whose definitions
// the test changes between two checks.
type fakeSource struct {
	mu   sync.Mutex
	defs map[string]string // id -> file
	down bool
	srv  *httptest.Server
}

func newSource(t *testing.T, defs map[string]string) *fakeSource {
	f := &fakeSource{defs: defs}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		if f.down {
			http.Error(w, "giù", http.StatusBadGateway)
			return
		}
		var entries []catalog.Entry
		var zb bytes.Buffer
		zw := zip.NewWriter(&zb)
		for id, data := range f.defs {
			entries = append(entries, catalog.Entry{ID: id, Name: id, Type: "public", SHA: catalog.BlobSHA([]byte(data))})
			wr, _ := zw.Create(id + ".yml")
			wr.Write([]byte(data))
		}
		zw.Close()
		switch r.URL.Path {
		case "/11":
			json.NewEncoder(w).Encode(entries)
		case "/11/package.zip":
			w.Write(zb.Bytes())
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeSource) set(id, data string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.defs[id] = data
}

// fintoAt is the made-up tracker with these links.
func fintoAt(t *testing.T, links ...string) string {
	def := string(definition(t))
	return strings.Replace(def, "links:\n  - https://finto.example/\n", "links:\n  - "+strings.Join(links, "\n  - ")+"\n", 1)
}

// updatesAdmin is an Admin on a source whose catalog is downloaded, with
// the made-up tracker added from it at its first link.
func updatesAdmin(t *testing.T, first string) (*Admin, *fakeSource, store.Indexer) {
	src := newSource(t, map[string]string{"finto": first})
	st := openStore(t)
	a := &Admin{Set: New(Options{Store: st}), DataDir: t.TempDir(), Fetch: catalog.FetchOptions{URL: src.srv.URL}}
	if _, err := a.FetchCatalog(context.Background()); err != nil {
		t.Fatal(err)
	}
	data, entry, err := catalog.Definition(a.DataDir, "finto")
	if err != nil {
		t.Fatal(err)
	}
	ix := store.Indexer{DefID: "finto", Origin: "catalog", Schema: 11, DefSHA: entry.SHA, DefYAML: data, Name: "Tracker finto", Enabled: true}
	if ix.ID, err = st.AddIndexer(context.Background(), ix); err != nil {
		t.Fatal(err)
	}
	return a, src, ix
}

func row(t *testing.T, a *Admin, id int64) store.Indexer {
	t.Helper()
	ix, err := a.store().FindIndexer(context.Background(), "finto")
	if err != nil || ix.ID != id {
		t.Fatalf("row %d: %+v %v", id, ix, err)
	}
	return ix
}

// Same domain and no login: the check applies the new version by itself
// and keeps it among the last applied; nothing waits.
func TestCheckAppliesAnUpdateWithTheSameDomain(t *testing.T) {
	a, src, ix := updatesAdmin(t, fintoAt(t, "https://finto.example/"))
	newer := strings.Replace(fintoAt(t, "https://finto.example/"), "name: Tracker finto", "name: Tracker finto 2", 1)
	src.set("finto", newer)
	res, err := a.CheckCatalog(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Applied) != 1 || res.Waiting != 0 {
		t.Fatalf("result %+v, want one applied", res)
	}
	got := row(t, a, ix.ID)
	if got.DefSHA != catalog.BlobSHA([]byte(newer)) || string(got.DefYAML) != newer || got.Name != "Tracker finto 2" || got.BaseURL != "" {
		t.Errorf("row after: sha %s name %q base %q", got.DefSHA, got.Name, got.BaseURL)
	}
	st, _ := a.State()
	if st.CheckedAt.IsZero() || st.Error != "" || len(st.Applied) != 1 || st.Applied[0].Name != "Tracker finto" {
		t.Errorf("state %+v", st)
	}
	if us, _ := a.Updates(context.Background()); len(us) != 0 {
		t.Errorf("updates after: %+v", us)
	}
}

// A domain that changes, or a definition that logs in, waits for a
// confirmation; the confirmation applies the plan shown and only that one,
// and the saved session goes only when the domain changes.
func TestUpdateWithAnotherDomainWaits(t *testing.T) {
	a, src, ix := updatesAdmin(t, fintoAt(t, "https://finto.example/"))
	ctx := context.Background()
	if err := a.store().SaveIndexerCookies(ctx, ix.ID, "session:finto.example", store.SolverCookies{SolvedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	moved := fintoAt(t, "https://nuovo.example/")
	src.set("finto", moved)
	res, err := a.CheckCatalog(ctx)
	if err != nil || len(res.Applied) != 0 || res.Waiting != 1 {
		t.Fatalf("check: %+v %v, want one waiting", res, err)
	}
	u, err := a.Update(ctx, ix.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !u.DomainChanged() || u.Auto() || !u.Waiting() || u.OldBase != "https://finto.example/" || u.NewBase != "https://nuovo.example/" {
		t.Errorf("update %+v", u)
	}
	if got := u.RemovedLinks(); len(got) != 1 || got[0] != "https://finto.example/" {
		t.Errorf("removed %q", got)
	}
	// The catalog changes again after the page showed the plan: refused.
	again := fintoAt(t, "https://ancora.example/")
	src.set("finto", again)
	if _, err := catalog.Fetch(ctx, a.Fetch, a.DataDir); err != nil {
		t.Fatal(err)
	}
	if err := a.Apply(ctx, ix.ID, ix.DefSHA, u.NewSHA); !errors.Is(err, ErrUpdateChanged) {
		t.Fatalf("stale plan: %v, want ErrUpdateChanged", err)
	}
	if got := row(t, a, ix.ID); got.DefSHA != ix.DefSHA {
		t.Fatal("stale plan changed the row")
	}
	u, _ = a.Update(ctx, ix.ID)
	if err := a.Apply(ctx, ix.ID, ix.DefSHA, u.NewSHA); err != nil {
		t.Fatal(err)
	}
	if got := row(t, a, ix.ID); got.DefSHA != catalog.BlobSHA([]byte(again)) {
		t.Errorf("sha after %s", got.DefSHA)
	}
	if c, _ := a.store().IndexerCookies(ctx, ix.ID); len(c) != 0 {
		t.Errorf("session kept after a change of domain: %v", c)
	}
}

func TestUpdateWithALoginWaits(t *testing.T) {
	a, src, ix := updatesAdmin(t, fintoAt(t, "https://finto.example/"))
	ctx := context.Background()
	if err := a.store().SaveIndexerCookies(ctx, ix.ID, "session:finto.example", store.SolverCookies{SolvedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	login, err := os.ReadFile("testdata/finto-login.yml")
	if err != nil {
		t.Fatal(err)
	}
	// Same id and same domain as the one added: only the login differs.
	withLogin := strings.NewReplacer("id: finto-login", "id: finto", "https://finto-login.example/", "https://finto.example/").Replace(string(login))
	// The credentials are there already: only the login keeps it waiting.
	if err := a.store().SetIndexerSettings(ctx, ix.ID, map[string]string{"username": "mario", "password": "segreta"}); err != nil {
		t.Fatal(err)
	}
	src.set("finto", withLogin)
	res, err := a.CheckCatalog(ctx)
	if err != nil || len(res.Applied) != 0 || res.Waiting != 1 {
		t.Fatalf("check: %+v %v, want one waiting", res, err)
	}
	u, _ := a.Update(ctx, ix.ID)
	if !u.Login || u.Auto() || u.Unsupported != "" || len(u.NeedValues) != 0 || u.DomainChanged() {
		t.Fatalf("update %+v", u)
	}
	if err := a.Apply(ctx, ix.ID, ix.DefSHA, u.NewSHA); err != nil {
		t.Fatal(err)
	}
	if c, _ := a.store().IndexerCookies(ctx, ix.ID); len(c) != 1 {
		t.Errorf("session gone without a change of domain: %v", c)
	}
}

// A new version the engine does not support is never applied, not even
// with a confirmation: the indexer keeps the one it has.
func TestUnsupportedUpdateIsNeverApplied(t *testing.T) {
	a, src, ix := updatesAdmin(t, fintoAt(t, "https://finto.example/"))
	ctx := context.Background()
	bad := fintoAt(t, "https://finto.example/") + "login:\n  path: entra\n  method: post\n  captcha: {type: image, selector: img, input: c}\n"
	src.set("finto", bad)
	res, err := a.CheckCatalog(ctx)
	if err != nil || len(res.Applied) != 0 || res.Waiting != 0 {
		t.Fatalf("check: %+v %v, want nothing applied and nothing waiting", res, err)
	}
	u, err := a.Update(ctx, ix.ID)
	if err != nil || u.Unsupported == "" || u.Waiting() || u.Auto() {
		t.Fatalf("update %+v %v", u, err)
	}
	if err := a.Apply(ctx, ix.ID, ix.DefSHA, u.NewSHA); err == nil {
		t.Fatal("unsupported definition applied")
	}
	if got := row(t, a, ix.ID); got.DefSHA != ix.DefSHA {
		t.Error("row changed")
	}
}

// «Lascia com'è» sets that version aside until another comes out.
func TestIgnoreLastsUntilTheNextVersion(t *testing.T) {
	a, src, ix := updatesAdmin(t, fintoAt(t, "https://finto.example/"))
	ctx := context.Background()
	src.set("finto", fintoAt(t, "https://nuovo.example/"))
	if _, err := a.CheckCatalog(ctx); err != nil {
		t.Fatal(err)
	}
	u, _ := a.Update(ctx, ix.ID)
	if err := a.Ignore(ctx, ix.ID, ix.DefSHA, "altro"); !errors.Is(err, ErrUpdateChanged) {
		t.Errorf("ignore of another version: %v", err)
	}
	if err := a.Ignore(ctx, ix.ID, ix.DefSHA, u.NewSHA); err != nil {
		t.Fatal(err)
	}
	res, err := a.CheckCatalog(ctx)
	if err != nil || res.Waiting != 0 {
		t.Fatalf("check after ignore: %+v %v", res, err)
	}
	if u, _ := a.Update(ctx, ix.ID); !u.Ignored || u.Waiting() {
		t.Errorf("update after ignore %+v", u)
	}
	src.set("finto", fintoAt(t, "https://nuovo.example/", "https://altro.example/"))
	res, err = a.CheckCatalog(ctx)
	if err != nil || res.Waiting != 1 {
		t.Fatalf("check of the next version: %+v %v", res, err)
	}
	if u, _ := a.Update(ctx, ix.ID); u.Ignored || !u.Waiting() {
		t.Errorf("next version %+v", u)
	}
}

// No catalog: the check does nothing. A source down: nothing changes, the
// error is kept, and the check is due again after RetryAfter.
func TestCheckWithoutCatalogAndWithTheSourceDown(t *testing.T) {
	src := newSource(t, map[string]string{"finto": fintoAt(t, "https://finto.example/")})
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	a := &Admin{Set: New(Options{Store: openStore(t)}), DataDir: t.TempDir(), Fetch: catalog.FetchOptions{URL: src.srv.URL}, Now: func() time.Time { return now }}
	res, err := a.CheckCatalog(context.Background())
	if err != nil || !res.Skipped || catalog.Exists(a.DataDir) {
		t.Fatalf("without catalog: %+v %v", res, err)
	}
	if _, err := a.FetchCatalog(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !a.CheckDue() {
		t.Error("never checked, not due")
	}
	src.mu.Lock()
	src.down = true
	src.mu.Unlock()
	if _, err := a.CheckCatalog(context.Background()); err == nil {
		t.Fatal("source down: no error")
	}
	st, _ := a.State()
	if !st.CheckedAt.Equal(now) || !strings.Contains(st.Error, "502") {
		t.Errorf("state %+v", st)
	}
	if a.CheckDue() {
		t.Error("due again at once")
	}
	now = now.Add(RetryAfter)
	if !a.CheckDue() {
		t.Error("failed check not due again after RetryAfter")
	}
}
