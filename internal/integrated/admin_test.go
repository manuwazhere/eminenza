package integrated

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/catalog"
	"github.com/manuwazhere/eminenza/internal/store"
)

// writeCatalog puts in a data folder a catalog with the made-up tracker
// at the address of s (its only link) and, as «escluso», a definition the
// engine does not support.
func writeCatalog(t *testing.T, s *site) string {
	t.Helper()
	dataDir := t.TempDir()
	dir := catalog.Folder(dataDir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	def := strings.Replace(string(definition(t)), "https://finto.example/", s.srv.URL+"/", 1)
	out := "id: escluso\nname: Escluso\ntype: private\nlinks: [https://escluso.example/]\nlogin:\n  path: login\n  method: post\n  captcha: {type: image, selector: img, input: c}\nsearch:\n  paths: [{path: cerca}]\n  rows: {selector: li}\n  fields: {title: {selector: a}}\n"
	var entries []catalog.Entry
	for id, data := range map[string]string{"finto": def, "escluso": out} {
		if err := os.WriteFile(filepath.Join(dir, id+".yml"), []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
		entries = append(entries, catalog.Entry{ID: id, Name: id, Type: "public", SHA: catalog.BlobSHA([]byte(data))})
	}
	list, _ := json.Marshal(entries)
	if err := os.WriteFile(filepath.Join(dir, "elenco.json"), list, 0o644); err != nil {
		t.Fatal(err)
	}
	return dataDir
}

// An indexer is added only after a test search that finds something: with
// the site down, a domain that is not one of the definition, an
// unsupported definition or one added already the table stays as it was.
func TestAddAfterATestSearch(t *testing.T) {
	st, s := openStore(t), newSite(t)
	a := &Admin{Set: New(Options{Store: st, Timeout: time.Second, SearchTimeout: 5 * time.Second}), DataDir: writeCatalog(t, s)}
	ctx := context.Background()

	if _, _, err := a.Add(ctx, "finto", AddOptions{BaseURL: "https://altro.example/"}); err == nil || !strings.Contains(err.Error(), "dominio") {
		t.Errorf("domain not of the definition: %v", err)
	}
	if _, _, err := a.Add(ctx, "escluso", AddOptions{}); err == nil || !strings.Contains(err.Error(), "non supportata") {
		t.Errorf("unsupported definition: %v", err)
	}
	if _, _, err := a.Add(ctx, "finto", AddOptions{Solver: "talvolta"}); err == nil {
		t.Error("a solver mode that does not exist was taken")
	}
	s.set("", 3*time.Second) // slower than the timeout of each request
	if _, _, err := a.Add(ctx, "finto", AddOptions{}); err == nil {
		t.Error("added with the site not answering")
	}
	if rows, _ := st.Indexers(ctx); len(rows) != 0 {
		t.Fatalf("rows after the failed adds: %+v", rows)
	}

	s.set("", 0)
	ix, pr, err := a.Add(ctx, "finto", AddOptions{Timeout: 90 * time.Second, Solver: store.SolverNever})
	if err != nil {
		t.Fatal(err)
	}
	if pr.Count != 1 || len(pr.Titles) != 1 || pr.Titles[0] != "Il Film 2024 1080p WEB-DL ITA" {
		t.Errorf("probe %+v", pr)
	}
	got, err := st.FindIndexer(ctx, "finto")
	if err != nil || got.ID != ix.ID || !got.Enabled || got.Timeout != 90*time.Second || got.Solver != store.SolverNever || got.DefSHA == "" || len(got.DefYAML) == 0 {
		t.Errorf("row %+v, %v", got, err)
	}
	if _, _, err := a.Add(ctx, "finto", AddOptions{}); !errors.Is(err, store.ErrIndexerExists) {
		t.Errorf("second add: %v", err)
	}
}

// The cookies the solver gets in the test of an indexer being added are
// kept for it: its first search does not call the solver again.
func TestAddKeepsTheCookiesOfTheTest(t *testing.T) {
	st, s := openStore(t), newSite(t)
	s.set("prova", 0)
	var calls atomic.Int32
	fsr := solverFor(t, s, &calls)
	a := &Admin{Set: New(Options{Store: st, SolverURL: fsr.URL}), DataDir: writeCatalog(t, s)}
	ix, _, err := a.Add(context.Background(), "finto", AddOptions{})
	if err != nil || calls.Load() != 1 {
		t.Fatalf("add: %v, %d solver calls", err, calls.Load())
	}
	cs, _ := st.IndexerCookies(context.Background(), ix.ID)
	if c := cs[strings.TrimPrefix(s.srv.URL, "http://")]; len(c.Cookies) != 1 || c.Cookies[0].Value != "prova" {
		t.Fatalf("cookies of the test: %+v", cs)
	}
	if rels, _, err := New(Options{Store: st, SolverURL: fsr.URL}).Search(context.Background(), film); err != nil || len(rels) != 1 || calls.Load() != 1 {
		t.Errorf("first search: %d releases, %d solver calls, %v", len(rels), calls.Load(), err)
	}
}

// «Prova» searches an indexer, disabled too, and keeps it as its last
// search; a test that finds nothing is a failure. Deleting it takes its
// cookies with it.
func TestTestAndDelete(t *testing.T) {
	st, s := openStore(t), newSite(t)
	id := add(t, st, s, "finto", definition(t), func(ix *store.Indexer) { ix.Enabled = false })
	a := &Admin{Set: New(Options{Store: st}), DataDir: t.TempDir()}
	ctx := context.Background()
	pr, err := a.Test(ctx, id)
	if err != nil || pr.Count != 1 {
		t.Fatalf("test: %+v, %v", pr, err)
	}
	ix, _ := st.FindIndexer(ctx, "finto")
	if ix.LastAt.IsZero() || !ix.LastOK || ix.LastCount != 1 {
		t.Errorf("last search %+v", ix)
	}
	s.srv.Close() // the site is gone
	if _, err := a.Test(ctx, id); err == nil {
		t.Error("test of a site that is gone did not fail")
	}
	if ix, _ = st.FindIndexer(ctx, "finto"); ix.LastOK || ix.LastError == "" {
		t.Errorf("failed test not kept: %+v", ix)
	}
	st.SaveIndexerCookies(ctx, id, "sito.example", store.SolverCookies{UserAgent: "UA", SolvedAt: time.Now()})
	if err := a.Delete(ctx, id); err != nil {
		t.Fatal(err)
	}
	if cs, _ := st.IndexerCookies(ctx, id); len(cs) != 0 {
		t.Errorf("cookies left: %+v", cs)
	}
	if _, err := a.Test(ctx, id); !errors.Is(err, store.ErrNoIndexer) {
		t.Errorf("test of a deleted indexer: %v", err)
	}
}

// A search that works and finds nothing is not a test that went.
func TestProbeEmpty(t *testing.T) {
	st, s := openStore(t), newSite(t)
	def := strings.Replace(string(definition(t)), `selector: ul.lista > li`, `selector: ul.vuota > li`, 1)
	if def == string(definition(t)) {
		t.Fatal("the path of the definition is not where the test expects it")
	}
	id := add(t, st, s, "finto", []byte(def), nil)
	a := &Admin{Set: New(Options{Store: st})}
	if _, err := a.Test(context.Background(), id); !errors.Is(err, ErrProbeEmpty) {
		t.Errorf("an empty test: %v", err)
	}
}
