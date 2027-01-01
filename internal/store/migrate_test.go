package store

import (
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
)

// atVersion makes a database at path with the migrations up to version v,
// in WAL as one the app made (the mode stays in the file).
func atVersion(t *testing.T, path string, v int) {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`PRAGMA journal_mode = WAL`); err != nil {
		t.Fatal(err)
	}
	entries, err := migrations.ReadDir("migrations")
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	sort.Strings(names)
	for _, n := range names[:v] {
		body, _ := migrations.ReadFile("migrations/" + n)
		if _, err := db.Exec(string(body)); err != nil {
			t.Fatalf("%s: %v", n, err)
		}
	}
	if _, err := db.Exec(`PRAGMA user_version = ` + names[v-1][:3]); err != nil {
		t.Fatal(err)
	}
}

func userVersion(t *testing.T, path string) int {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var v int
	if err := db.QueryRow(`PRAGMA user_version`).Scan(&v); err != nil {
		t.Fatal(err)
	}
	return v
}

// Two processes open a database at version 14 at once (serve and a
// command after an update): both start, the migrations are applied once,
// no «table already exists». Ten times.
func TestMigrationsFromTwoProcessesAtOnce(t *testing.T) {
	for range 10 {
		path := filepath.Join(t.TempDir(), "eminenza.db")
		atVersion(t, path, 14)
		var wg sync.WaitGroup
		errs := make([]error, 2)
		for i := range errs {
			wg.Add(1)
			go func() {
				defer wg.Done()
				st, err := Open(path)
				if err == nil {
					st.Close()
				}
				errs[i] = err
			}()
		}
		wg.Wait()
		for _, err := range errs {
			if err != nil {
				t.Fatalf("open at once: %v", err)
			}
		}
		if v := userVersion(t, path); v != 39 {
			t.Fatalf("version = %d, want 36", v)
		}
	}
}

// A database a newer binary migrated is refused, with a clear message and
// nothing written.
func TestSchemaNewerThanTheBinary(t *testing.T) {
	path := filepath.Join(t.TempDir(), "eminenza.db")
	atVersion(t, path, 16)
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`PRAGMA user_version = 99`); err != nil {
		t.Fatal(err)
	}
	db.Close()
	_, err = Open(path)
	if !errors.Is(err, ErrSchemaNewer) || !strings.Contains(err.Error(), "versione 99") || !strings.Contains(err.Error(), "arriva alla 39") || !strings.Contains(err.Error(), "ripristina il backup") {
		t.Fatalf("Open = %v, want ErrSchemaNewer with the versions", err)
	}
	if v := userVersion(t, path); v != 99 {
		t.Errorf("version = %d, want 99 untouched", v)
	}
}

// OpenExisting neither creates nor migrates: a missing file and an older
// schema are ErrSchemaBehind, with nothing written; a newer one is
// ErrSchemaNewer; the schema of this binary opens.
func TestOpenExisting(t *testing.T) {
	dir := t.TempDir()
	missing := filepath.Join(dir, "eminenza.db")
	if _, err := OpenExisting(missing); !errors.Is(err, ErrSchemaBehind) || !strings.Contains(err.Error(), "avvia serve") {
		t.Errorf("missing: %v, want ErrSchemaBehind", err)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Errorf("missing database: %d files created", len(entries))
	}

	old := filepath.Join(t.TempDir(), "eminenza.db")
	atVersion(t, old, 15)
	if _, err := OpenExisting(old); !errors.Is(err, ErrSchemaBehind) || !strings.Contains(err.Error(), "versione 15") {
		t.Errorf("older: %v, want ErrSchemaBehind with the version", err)
	}
	if v := userVersion(t, old); v != 15 {
		t.Errorf("older: version = %d, want 15 untouched", v)
	}

	newer := filepath.Join(t.TempDir(), "eminenza.db")
	atVersion(t, newer, 16)
	db, err := sql.Open("sqlite", "file:"+newer)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`PRAGMA user_version = 99`); err != nil {
		t.Fatal(err)
	}
	db.Close()
	if _, err := OpenExisting(newer); !errors.Is(err, ErrSchemaNewer) {
		t.Errorf("newer: %v, want ErrSchemaNewer", err)
	}

	current := filepath.Join(t.TempDir(), "eminenza.db")
	st, err := Open(current)
	if err != nil {
		t.Fatal(err)
	}
	st.Close()
	st, err = OpenExisting(current)
	if err != nil {
		t.Fatalf("current: %v", err)
	}
	defer st.Close()
	if _, err := st.Requests(t.Context()); err != nil {
		t.Errorf("read: %v", err)
	}
}
