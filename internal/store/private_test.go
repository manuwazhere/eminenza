//go:build unix

package store

import (
	"os"
	"path/filepath"
	"testing"
)

// The database has keys in it: its owner alone reads it, in a folder that
// everybody reads too, whether it is made now or was there already.
func TestTheDatabaseIsPrivate(t *testing.T) {
	path := filepath.Join(t.TempDir(), "data", DBFile)
	if err := os.Mkdir(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	files := []string{path, path + "-wal", path + "-shm"}
	check := func(when string) {
		t.Helper()
		for _, p := range files {
			if fi, err := os.Stat(p); err != nil || fi.Mode().Perm() != 0o600 {
				t.Errorf("%s: %s: %v, %v", when, filepath.Base(p), fi, err)
			}
		}
	}
	st, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetSetting(t.Context(), "TMDB_READ_TOKEN", "x"); err != nil {
		t.Fatal(err)
	}
	check("made now")
	// As one of before left it, stopped halfway: with its WAL there.
	for _, p := range files {
		if err := os.Chmod(p, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	again, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	check("there already")
	if v, err := again.Settings(t.Context()); err != nil || v["TMDB_READ_TOKEN"] != "x" {
		t.Errorf("%v, %v", v, err)
	}
	again.Close()
	st.Close()
}
