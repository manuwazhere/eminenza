package main

import (
	"bytes"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/manuwazhere/eminenza/internal/store"
)

// migratedDir is a data folder with a database at the schema of this binary,
// as serve leaves it: the commands without the lock open it, never create it.
func migratedDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, store.DBFile))
	if err != nil {
		t.Fatal(err)
	}
	st.Close()
	return dir
}

// The commands without the lock of the data folder neither create nor
// migrate the database: with DATA_DIR empty they refuse and create no file.
func TestFreeCommandsDoNotCreateTheDatabase(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("DATA_DIR", dir)
	var out bytes.Buffer
	for name, run := range map[string]func() error{
		"request list":      func() error { return runRequest([]string{"list"}, &out, &out) },
		"request add":       func() error { return runRequest([]string{"add", "192"}, &out, &out) },
		"settings set":      func() error { return runSettings([]string{"set", "SEED_RATIO_MAX", "3"}, &out, &out) },
		"orphans":           func() error { return runOrphans(nil, &out, &out) },
		"schedule -dry-run": func() error { return runSchedule([]string{"-dry-run"}, &out, &out) },
	} {
		err := run()
		if !errors.Is(err, store.ErrSchemaBehind) {
			t.Errorf("%s: err = %v, want ErrSchemaBehind", name, err)
		} else if !bytes.Contains([]byte(err.Error()), []byte("avvia serve")) {
			t.Errorf("%s: %v, want it to say to start serve", name, err)
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		t.Errorf("file created in DATA_DIR: %s", e.Name())
	}
}

// A database behind this binary is refused by the commands without the
// lock, untouched; a command with the lock (request search) migrates it.
func TestFreeCommandsDoNotMigrate(t *testing.T) {
	dir := migratedDir(t)
	t.Setenv("DATA_DIR", dir)
	path := filepath.Join(dir, store.DBFile)
	backTo15(t, path)
	var out bytes.Buffer
	if err := runRequest([]string{"list"}, &out, &out); !errors.Is(err, store.ErrSchemaBehind) {
		t.Errorf("request list: %v, want ErrSchemaBehind", err)
	}
	if err := runSettings([]string{"set", "SEED_RATIO_MAX", "3"}, &out, &out); !errors.Is(err, store.ErrSchemaBehind) {
		t.Errorf("settings set: %v, want ErrSchemaBehind", err)
	}
	if v := version(t, path); v != 15 {
		t.Fatalf("version = %d after the free commands, want 15 untouched", v)
	}
	// search takes the lock and migrates; it then fails on the missing
	// request, after the migration.
	if err := runRequest([]string{"search", "7"}, &out, &out); err == nil || errors.Is(err, store.ErrSchemaBehind) {
		t.Errorf("request search: %v, want it to migrate and miss the request", err)
	}
	if v := version(t, path); v != 39 {
		t.Errorf("version = %d after request search, want 39", v)
	}
	if err := runRequest([]string{"list"}, &out, &out); err != nil {
		t.Errorf("request list after the migration: %v", err)
	}
}

// backTo15 undoes migrations 036 to 016 (030, 031 and 035 change only rows; 025 only in its new table: the
// rebuilt grabs is the same for the migrations before it), as a database a binary of before
// left it.
func backTo15(t *testing.T, path string) {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, q := range []string{
		`ALTER TABLE requests DROP COLUMN by_hand`,
		`DROP TABLE item_searches`,
		`ALTER TABLE requests DROP COLUMN quality`,
		`DROP TABLE watched`,
		`ALTER TABLE episodes DROP COLUMN original_title`,
		`ALTER TABLE episodes DROP COLUMN title`,
		`ALTER TABLE found_releases DROP COLUMN leechers`,
		`DROP TABLE indexer_cookies`,
		`DROP TABLE indexers`,
		`ALTER TABLE found_releases DROP COLUMN details_url`,
		`ALTER TABLE found_releases DROP COLUMN reason_code`,
		`DROP TABLE absolute_map`,
		`ALTER TABLE search_schedule DROP COLUMN kind`,
		`ALTER TABLE grabs DROP COLUMN no_alt_searches`,
		`ALTER TABLE requests DROP COLUMN seen_season`,
		`ALTER TABLE requests ADD COLUMN all_seasons INTEGER NOT NULL DEFAULT 0`, // 024 dropped it; 019 reads it
		`ALTER TABLE engine_torrents DROP COLUMN refetch`,
		`ALTER TABLE engine_torrents DROP COLUMN invalid`,
		`ALTER TABLE engine_torrents DROP COLUMN owned_at`,
		`ALTER TABLE engine_torrents DROP COLUMN removing`,
		`ALTER TABLE grabs DROP COLUMN remove_pending`,
		`DROP TABLE library_replacements`,
		`DROP TABLE library_swap_old`,
		`DROP TABLE library_swap_files`,
		`DROP TABLE library_swaps`,
		`PRAGMA user_version = 15`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
}

func version(t *testing.T, path string) int {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+path+"?mode=ro")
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
