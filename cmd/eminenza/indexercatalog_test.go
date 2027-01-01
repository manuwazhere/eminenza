package main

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
	"sync/atomic"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/catalog"
	"github.com/manuwazhere/eminenza/internal/integrated"
	"github.com/manuwazhere/eminenza/internal/store"
)

// catalogSource serves a catalog of the made-up sites of testdata, with
// try.yml as "prova" and try-login.yml as "prova-login".
func catalogSource(t *testing.T) *httptest.Server {
	t.Helper()
	var entries []map[string]any
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for id, file := range map[string]string{"prova": "testdata/try.yml", "prova-login": "testdata/try-login.yml"} {
		data, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		entries = append(entries, map[string]any{"id": id, "file": id, "name": "Sito " + id, "type": "public", "language": "it-IT", "sha": catalog.BlobSHA(data)})
		f, _ := zw.Create(id + ".yml")
		f.Write(data)
	}
	zw.Close()
	list, _ := json.Marshal(entries)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/11":
			w.Write(list)
		case "/11/package.zip":
			w.Write(buf.Bytes())
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestIndexerCatalogFetchAndList(t *testing.T) {
	src := catalogSource(t)
	dir := t.TempDir()
	env := func(k string) string {
		switch k {
		case "DATA_DIR":
			return dir
		case "INDEXER_CATALOG_URL":
			return src.URL
		}
		return ""
	}
	var out, errOut strings.Builder
	if err := runIndexerCatalog([]string{"list"}, &out, &errOut, env); err == nil || !strings.Contains(err.Error(), "non scaricato") {
		t.Errorf("list before fetch: %v", err)
	}
	if err := runIndexerCatalog([]string{"fetch"}, &out, &errOut, env); err != nil {
		t.Fatalf("fetch: %v\n%s", err, errOut.String())
	}
	if !strings.Contains(out.String(), "2 definizioni nell'elenco, 2 scritte") {
		t.Errorf("fetch output:\n%s", out.String())
	}
	out.Reset()
	if err := runIndexerCatalog([]string{"list"}, &out, &errOut, env); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"prova  ", "supportata", "prova-login", "non supportata: login con captcha", "totale"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("list without %q:\n%s", want, out.String())
		}
	}
	out.Reset()
	if err := runIndexerCatalog([]string{"list", "-supported"}, &out, &errOut, env); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), "prova-login") || !strings.Contains(out.String(), "Sito prova") {
		t.Errorf("list -supported:\n%s", out.String())
	}
}

func TestIndexerAddListSetSearch(t *testing.T) {
	src := catalogSource(t)
	var hits atomic.Int32
	site := trySite(t, false, &hits)
	dir := t.TempDir()
	env := func(k string) string {
		switch k {
		case "DATA_DIR":
			return dir
		case "INDEXER_CATALOG_URL":
			return src.URL
		case "INDEXER":
			return "embedded"
		}
		return ""
	}
	var out, errOut strings.Builder
	// Free commands: no database is created for them.
	if err := runIndexerList(nil, &out, &errOut, env); !errors.Is(err, store.ErrSchemaBehind) {
		t.Errorf("list without a database: %v", err)
	}
	integrated.AllowLocalSites(t)
	st, err := store.Open(store.DBPath(dir))
	if err != nil {
		t.Fatal(err)
	}
	st.Close()
	if err := runIndexerCatalog([]string{"fetch"}, &out, &errOut, env); err != nil {
		t.Fatal(err)
	}
	if err := runIndexerAdd([]string{"prova-login"}, &out, &errOut, env); err == nil || !strings.Contains(err.Error(), "non supportata") {
		t.Errorf("add of a definition with a login with a captcha: %v", err)
	}
	if err := runIndexerAdd([]string{"-set", "nessuna=1", "prova"}, &out, &errOut, env); err == nil {
		t.Error("add with a setting the definition does not have: no error")
	}
	out.Reset()
	if err := runIndexerAdd([]string{"-base", site.URL, "prova"}, &out, &errOut, env); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "Aggiunto l'indexer 1: Sito di prova (prova, sha ") {
		t.Errorf("add output: %s", out.String())
	}
	if err := runIndexerAdd([]string{"-base", site.URL, "prova"}, &out, &errOut, env); !errors.Is(err, store.ErrIndexerExists) {
		t.Errorf("second add: %v", err)
	}
	if err := runIndexerSet([]string{"-timeout", "90s", "-solver", "never", "prova"}, &out, &errOut, env); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := runIndexerList(nil, &out, &errOut, env); err != nil {
		t.Fatal(err)
	}
	if got := out.String(); !strings.Contains(got, "Sito di prova") || !strings.Contains(got, "1m30s") || !strings.Contains(got, "never") || !strings.Contains(got, "attivo") {
		t.Errorf("list:\n%s", got)
	}
	out.Reset()
	if err := runIndexerSearch([]string{"-year", "2024", "Il Film"}, &out, &errOut, env); err != nil {
		t.Fatalf("%v\n%s", err, errOut.String())
	}
	if got := out.String(); !strings.Contains(got, "Ricerca con integrato") || !strings.Contains(got, "accettata") || !strings.Contains(got, "Il Film 2024 1080p WEB-DL ITA ENG") {
		t.Errorf("search:\n%s", got)
	}
	if err := runIndexerSet([]string{"-disable", "1"}, &out, &errOut, env); err != nil {
		t.Fatal(err)
	}
	if err := runIndexerSearch([]string{"-year", "2024", "Il Film"}, &out, &errOut, env); err == nil {
		t.Error("search with the only indexer disabled: no error")
	}
	out.Reset()
	if err := runIndexerSearch([]string{"-only", "prova", "-year", "2024", "Il Film"}, &out, &errOut, env); err != nil || !strings.Contains(out.String(), "accettata") {
		t.Errorf("search -only of a disabled one: %v\n%s", err, out.String())
	}
}

// The password of an indexer never shows in `indexer list` nor in what
// `indexer set -set` writes; a password left empty keeps the one saved.
func TestIndexerPasswordNotShown(t *testing.T) {
	const pass = "Segret0-Del-Test"
	dir := t.TempDir()
	env := func(k string) string {
		if k == "DATA_DIR" {
			return dir
		}
		return ""
	}
	st, err := store.Open(store.DBPath(dir))
	if err != nil {
		t.Fatal(err)
	}
	def := []byte("id: privato\nname: Privato\ntype: private\nlinks: [https://privato.example/]\n" +
		"settings:\n  - {name: username, type: text, label: Utente}\n  - {name: password, type: password, label: Password}\n" +
		"login:\n  path: entra\n  method: post\n  inputs: {uid: \"{{ .Config.username }}\", pwd: \"{{ .Config.password }}\"}\n" +
		"search:\n  paths: [{path: cerca}]\n  rows: {selector: li}\n  fields: {title: {selector: a}}\n")
	ctx := context.Background()
	id, err := st.AddIndexer(ctx, store.Indexer{DefID: "privato", Origin: "catalog", Schema: 11, DefSHA: catalog.BlobSHA(def), DefYAML: def,
		Name: "Privato", Enabled: true, Settings: map[string]string{"username": "mario", "password": pass}})
	if err == nil {
		err = st.RecordIndexerSearch(ctx, id, time.Now(), false, 0, "login rifiutato dal sito: Credenziali non valide")
	}
	st.Close()
	if err != nil {
		t.Fatal(err)
	}
	var out, errOut strings.Builder
	if err := runIndexerSet([]string{"-set", "username=luigi", "-set", "password=", "privato"}, &out, &errOut, env); err != nil {
		t.Fatal(err)
	}
	if err := runIndexerList(nil, &out, &errOut, env); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String()+errOut.String(), pass) || !strings.Contains(out.String(), "Credenziali non valide") {
		t.Errorf("output:\n%s%s", out.String(), errOut.String())
	}
	st, err = store.Open(store.DBPath(dir))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ix, err := st.FindIndexer(ctx, "privato")
	if err != nil || ix.Settings["password"] != pass || ix.Settings["username"] != "luigi" {
		t.Errorf("settings after set: %v, %v", ix.Settings, err)
	}
}
