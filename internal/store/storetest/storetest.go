// Package storetest opens databases for tests. Migrating a new database to
// the last schema costs about 260 ms under -race, and almost every test of
// requests, web, scheduler, app and view opened one: the schema is migrated
// once per test process, into a model whose bytes stay in memory, and every
// test gets a copy of it in its own file (8 December 2026).
//
// Only test files import this package, so the binary of the product does not
// change. The tests of the migrations themselves keep calling store.Open on
// an empty file.
package storetest

import (
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/manuwazhere/eminenza/internal/store"
)

var (
	once  sync.Once
	model []byte
	merr  error
)

// build migrates a database in a folder of its own and keeps its bytes. The
// store is closed before they are read, so the write-ahead log is folded into
// the file and nothing is left beside it.
func build() {
	dir, err := os.MkdirTemp("", "storetest-model-*")
	if err != nil {
		merr = err
		return
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "model.db")
	st, err := store.Open(path)
	if err != nil {
		merr = err
		return
	}
	if err := st.Close(); err != nil {
		merr = err
		return
	}
	model, merr = os.ReadFile(path)
}

// OpenAt writes the migrated model to path and opens it, as store.Open(path)
// on a new file would have done, without migrating. The store is not closed:
// callers close it as they did before.
func OpenAt(t testing.TB, path string) *store.Store {
	t.Helper()
	once.Do(build)
	if merr != nil {
		t.Fatalf("storetest: model database: %v", merr)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	// O_EXCL: never replace a database that is there.
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Write(model); err != nil {
		f.Close()
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	st, err := store.OpenExisting(path)
	if err != nil {
		t.Fatal(err)
	}
	return st
}

// Open is OpenAt on a new file in the folder of the test.
func Open(t testing.TB) *store.Store {
	t.Helper()
	return OpenAt(t, filepath.Join(t.TempDir(), "eminenza.db"))
}
