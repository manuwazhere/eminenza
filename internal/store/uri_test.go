package store

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// The database is the file at the path given, whatever the path has: «#»
// (an URI fragment), «?» (the parameters), «%» (an escape), and a relative
// path. Open makes it exactly there and nowhere else, OpenExisting opens
// the same file, and the pragmas of the URI hold on the connection. Before,
// the path was put in the URI as it was: «#» and «?» cut it (another file
// was opened) and «%» was read as an escape (found with a subtest named
// «marked#01», whose database was a file outside its folder, the same for
// every run).
func TestOpenAnyPath(t *testing.T) {
	for _, c := range []struct {
		name, dir string
		relative  bool
	}{
		{"hash and question mark", "a#b?c", false},
		{"percent", "a%41b%2", false},
		{"relative with a hash", "rel#1", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			root := t.TempDir()
			path := filepath.Join(root, c.dir, DBFile)
			if c.relative {
				t.Chdir(root)
				path = filepath.Join(c.dir, DBFile)
			}
			s, err := Open(path)
			if err != nil {
				t.Fatal(err)
			}
			pragmas(t, s)
			s.Close()
			if _, err := os.Stat(path); err != nil {
				t.Fatalf("the database is not at %s: %v", path, err)
			}
			var names []string
			entries, _ := os.ReadDir(root)
			for _, e := range entries {
				names = append(names, e.Name())
			}
			if !slices.Equal(names, []string{c.dir}) {
				t.Errorf("in the folder: %q, want only %q", names, c.dir)
			}
			s, err = OpenExisting(path)
			if err != nil {
				t.Fatalf("OpenExisting: %v", err)
			}
			defer s.Close()
			pragmas(t, s)
		})
	}
}

// pragmas checks that the pragmas of the URI hold on the connection.
func pragmas(t *testing.T, s *Store) {
	t.Helper()
	var fk, busy int
	if err := s.db.QueryRow(`PRAGMA foreign_keys`).Scan(&fk); err != nil || fk != 1 {
		t.Errorf("foreign_keys = %d, %v; want 1", fk, err)
	}
	if err := s.db.QueryRow(`PRAGMA busy_timeout`).Scan(&busy); err != nil || busy != 5000 {
		t.Errorf("busy_timeout = %d, %v; want 5000", busy, err)
	}
}
