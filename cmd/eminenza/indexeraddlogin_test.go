package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/integrated"
	"github.com/manuwazhere/eminenza/internal/store"
)

// A login refused to an indexer that was deleted is not of the one added after
// with other credentials: the command starts its login again, as the page does.
// Without it the site was never asked (review of message 548, 6).
func TestIndexerAddForgetsALoginRefusedBefore(t *testing.T) {
	src := catalogSource(t)
	dir := t.TempDir()
	env := func(k string) string {
		return map[string]string{"DATA_DIR": dir, "INDEXER_CATALOG_URL": src.URL, "INDEXER": "embedded"}[k]
	}
	st, err := store.Open(store.DBPath(dir))
	if err != nil {
		t.Fatal(err)
	}
	st.Close()
	var out, errOut strings.Builder
	if err := runIndexerCatalog([]string{"fetch"}, &out, &errOut, env); err != nil {
		t.Fatal(err)
	}
	file := integrated.LoginFile(dir)
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(`{"prova": {"refused": "login rifiutato dal sito", "for": "x|x|auto", "epoch": 4}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := runIndexerAdd([]string{"prova"}, &out, &errOut, env); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	if r, _ := m["prova"]["refused"].(string); r != "" || m["prova"]["epoch"] != 5.0 {
		t.Errorf("the state of the logins after the add = %s, want the refusal forgotten", b)
	}
}
