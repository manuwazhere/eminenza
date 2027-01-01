package storetest

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/manuwazhere/eminenza/internal/store"
)

// A copy of the model is the database store.Open makes: the same schema, no
// migration to apply, journal in WAL, and the copies do not share anything.
func TestCopyIsAFreshMigratedDatabase(t *testing.T) {
	a := Open(t)
	defer a.Close()
	b := Open(t)
	defer b.Close()
	if from, to := a.Migrated(); from != to {
		t.Fatalf("Migrated() = %d, %d: a copy applies no migration", from, to)
	}
	ctx := context.Background()
	if _, err := a.Requests(ctx); err != nil {
		t.Fatalf("Requests on a copy: %v", err)
	}
	// store.Open on the copy finds nothing to migrate.
	path := filepath.Join(t.TempDir(), "again.db")
	c := OpenAt(t, path)
	c.Close()
	raw, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	var mode string
	if err := raw.QueryRow("PRAGMA journal_mode").Scan(&mode); err != nil || mode != "wal" {
		t.Fatalf("journal_mode = %q (%v), want wal: the model keeps what Open sets", mode, err)
	}
	raw.Close()
	d, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if from, to := d.Migrated(); from != to {
		t.Fatalf("store.Open on a copy migrated %d -> %d", from, to)
	}
}
