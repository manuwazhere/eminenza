package catalog

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/config"
)

func TestDefaultURLIsTheOneOfTheConfiguration(t *testing.T) {
	if DefaultURL != config.DefaultIndexerCatalogURL {
		t.Errorf("catalog.DefaultURL %q, config %q", DefaultURL, config.DefaultIndexerCatalogURL)
	}
}

// defs are made-up definitions: the fake tracker of internal/cardigann and
// variants of it. No real tracker.
func defs(t *testing.T) map[string][]byte {
	t.Helper()
	read := func(name string) []byte {
		b, err := os.ReadFile(filepath.Join("..", "cardigann", "testdata", name))
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	html, js := read("fake.yml"), read("json.yml")
	with := func(old, new string) []byte {
		if !bytes.Contains(html, []byte(old)) {
			t.Fatalf("fake.yml has no %q", old)
		}
		return bytes.Replace(html, []byte(old), []byte(new), 1)
	}
	return map[string][]byte{
		"finto":         html,
		"finto-json":    js,
		"finto-login":   with("search:\n", "login:\n  path: entra\n  method: post\n  inputs:\n    user: \"{{ .Config.username }}\"\nsearch:\n"),
		"finto-captcha": with("search:\n", "login:\n  path: entra\n  method: form\n  captcha:\n    type: image\n    selector: img.captcha\n    input: captcha\nsearch:\n"),
		"finto-cp1251":  with("encoding: UTF-8", "encoding: windows-1251"),
		"finto-rotto":   []byte("id: [rotto\n"),
	}
}

type source struct {
	list    []byte
	pkg     []byte
	failPkg bool
	hits    []string
}

func (s *source) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.hits = append(s.hits, r.URL.Path)
	switch r.URL.Path {
	case "/master/11":
		w.Write(s.list)
	case "/master/11/package.zip":
		if s.failPkg {
			http.Error(w, "no", http.StatusBadGateway)
			return
		}
		w.Write(s.pkg)
	default:
		http.NotFound(w, r)
	}
}

// build makes the list and the package of files; the entries of tamper get a
// wrong sha, those of missing are left out of the package.
func build(t *testing.T, files map[string][]byte, tamper, missing []string) *source {
	t.Helper()
	var entries []map[string]any
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, id := range []string{"finto", "finto-captcha", "finto-cp1251", "finto-json", "finto-login", "finto-rotto", "finto-sha", "finto-manca"} {
		data, ok := files[id]
		if !ok {
			data = files["finto"]
		}
		sha := BlobSHA(data)
		if id == "finto-sha" || contains(tamper, id) {
			sha = BlobSHA([]byte("altro"))
		}
		entries = append(entries, map[string]any{"id": id, "file": id, "name": "Finto " + id, "type": "public", "language": "it-IT", "links": []string{"https://finto.example/"}, "sha": sha})
		if id == "finto-manca" || contains(missing, id) {
			continue
		}
		f, err := zw.Create(id + ".yml")
		if err != nil {
			t.Fatal(err)
		}
		f.Write(data)
	}
	// A file outside the top of the package and a name that climbs out are ignored.
	f, _ := zw.Create("altro/finto.yml")
	f.Write([]byte("x"))
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	list, err := json.Marshal(entries)
	if err != nil {
		t.Fatal(err)
	}
	return &source{list: list, pkg: buf.Bytes()}
}

func contains(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}

func TestFetchVerifiesAndClassifies(t *testing.T) {
	src := build(t, defs(t), nil, nil)
	srv := httptest.NewServer(src)
	defer srv.Close()
	dir := t.TempDir()
	res, err := Fetch(context.Background(), FetchOptions{URL: srv.URL + "/master/"}, dir)
	if err != nil {
		t.Fatal(err)
	}
	if res.Entries != 8 || res.Written != 6 {
		t.Errorf("entries %d written %d, want 8 and 6", res.Entries, res.Written)
	}
	if res.Rejected["finto-sha"] != "sha diverso da quello dell'elenco" || res.Rejected["finto-manca"] != "file assente nel pacchetto" {
		t.Errorf("rejected %v", res.Rejected)
	}
	if _, err := os.Stat(filepath.Join(Folder(dir), "finto-sha.yml")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a file with the wrong sha was written: %v", err)
	}
	items, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]Item{}
	for _, it := range items {
		got[it.ID] = it
	}
	want := map[string]Tier{"finto": TierG1, "finto-json": TierG2, "finto-login": TierG3, "finto-captcha": TierCaptcha, "finto-cp1251": TierOut, "finto-rotto": TierOut}
	for id, tier := range want {
		if it := got[id]; it.Tier != tier || it.Unusable != "" {
			t.Errorf("%s: tier %q unusable %q, want %q", id, it.Tier, it.Unusable, tier)
		}
	}
	// G3 (a login without a captcha) can be added since step 9 of M7.
	if !got["finto"].Usable() || !got["finto"].Solver || !got["finto-login"].Usable() || got["finto-captcha"].Usable() {
		t.Errorf("usable: finto %v (solver %v), finto-login %v", got["finto"].Usable(), got["finto"].Solver, got["finto-login"].Usable())
	}
	if r := got["finto-cp1251"].Reason; r != "encoding windows-1251" {
		t.Errorf("reason of finto-cp1251 %q", r)
	}
	if !strings.HasPrefix(got["finto-rotto"].Reason, "definizione illeggibile") {
		t.Errorf("reason of finto-rotto %q", got["finto-rotto"].Reason)
	}
	for _, id := range []string{"finto-sha", "finto-manca"} {
		if got[id].Unusable == "" || got[id].Usable() {
			t.Errorf("%s usable", id)
		}
	}

	data, e, err := Definition(dir, "finto")
	if err != nil || e.Name != "Finto finto" || BlobSHA(data) != e.SHA {
		t.Errorf("Definition: %v %+v", err, e)
	}
	// A file changed on the disk is not used.
	if err := os.WriteFile(filepath.Join(Folder(dir), "finto.yml"), append(data, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := Definition(dir, "finto"); err == nil || !strings.Contains(err.Error(), "cambiato") {
		t.Errorf("Definition of a changed file: %v", err)
	}
	items, _ = Load(dir)
	for _, it := range items {
		if it.ID == "finto" && (it.Unusable == "" || it.Usable()) {
			t.Errorf("changed file usable: %+v", it)
		}
	}
}

// A download that fails leaves the catalog as it was, and nothing behind.
func TestFetchFailureKeepsCatalog(t *testing.T) {
	src := build(t, defs(t), nil, nil)
	srv := httptest.NewServer(src)
	defer srv.Close()
	dir := t.TempDir()
	if _, err := Fetch(context.Background(), FetchOptions{URL: srv.URL + "/master"}, dir); err != nil {
		t.Fatal(err)
	}
	before, _ := Load(dir)
	src.failPkg = true
	src.list = []byte(`[{"id":"nuovo","file":"nuovo","sha":"00"}]`)
	if _, err := Fetch(context.Background(), FetchOptions{URL: srv.URL + "/master"}, dir); err == nil {
		t.Fatal("no error with the package failing")
	}
	after, err := Load(dir)
	if err != nil || len(after) != len(before) {
		t.Errorf("catalog changed: %d items before, %d after (%v)", len(before), len(after), err)
	}
	ents, _ := os.ReadDir(filepath.Join(dir, Dir))
	if len(ents) != 1 {
		var names []string
		for _, e := range ents {
			names = append(names, e.Name())
		}
		t.Errorf("left in the folder: %v", names)
	}
	// A second good download replaces the first.
	src.failPkg = false
	src.list = build(t, defs(t), []string{"finto"}, nil).list
	if _, err := Fetch(context.Background(), FetchOptions{URL: srv.URL + "/master"}, dir); err != nil {
		t.Fatal(err)
	}
	if _, _, err := Definition(dir, "finto"); err == nil {
		t.Error("finto still usable after a list with another sha")
	}
}

func TestFetchRefusesRedirectToAnotherHost(t *testing.T) {
	other := httptest.NewServer(build(t, defs(t), nil, nil))
	defer other.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL+r.URL.Path, http.StatusFound)
	}))
	defer srv.Close()
	dir := t.TempDir()
	_, err := Fetch(context.Background(), FetchOptions{URL: srv.URL + "/master"}, dir)
	if err == nil || !strings.Contains(err.Error(), "redirect") {
		t.Errorf("redirect to another host: %v", err)
	}
	if _, err := Load(dir); !errors.Is(err, ErrNoCatalog) {
		t.Errorf("Load after a refused download: %v", err)
	}
}

func TestFileNamesStayInTheFolder(t *testing.T) {
	for name, want := range map[string]string{"finto": "finto.yml", "../finto": "", "a/b": "", "": "", "Finto": "Finto.yml", ".finto": "", "-x": ""} {
		if got := (Entry{ID: "x", File: name}).fileName(); name != "" && got != want {
			t.Errorf("fileName(%q) = %q, want %q", name, got, want)
		}
	}
	if got := (Entry{ID: "finto"}).fileName(); got != "finto.yml" {
		t.Errorf("fileName without file = %q", got)
	}
}

func TestBlobSHA(t *testing.T) {
	// git hash-object of an empty file.
	if got := BlobSHA(nil); got != "e69de29bb2d1d6434b8b29ae775ad8c2e48c5391" {
		t.Errorf("BlobSHA(empty) = %s", got)
	}
}
