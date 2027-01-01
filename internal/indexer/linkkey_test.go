package indexer

import (
	"os"
	"path/filepath"
	"testing"
)

// A key empty or cut does not stop the start: it is put aside, and a new
// one takes its place and stays.
func TestLinkKeyNotWhole(t *testing.T) {
	for _, bad := range []string{"", "corta"} {
		path := filepath.Join(t.TempDir(), "link.key")
		if err := os.WriteFile(path, []byte(bad), 0o600); err != nil {
			t.Fatal(err)
		}
		s, err := LoadSealer(path)
		if err != nil {
			t.Fatalf("key %q: %v", bad, err)
		}
		again, err := LoadSealer(path)
		if err != nil {
			t.Fatal(err)
		}
		if l, err := again.Open(s.Seal("magnet:x")); err != nil || l != "magnet:x" {
			t.Errorf("the new key did not stay: %q, %v", l, err)
		}
		if b, err := os.ReadFile(path + ".rovinata"); err != nil || string(b) != bad {
			t.Errorf("the broken file: %q, %v", b, err)
		}
		if fi, err := os.Stat(path); err != nil || fi.Mode().Perm() != 0o600 {
			t.Errorf("mode %v, %v", fi.Mode(), err)
		}
		if names, _ := os.ReadDir(filepath.Dir(path)); len(names) != 2 {
			t.Errorf("files left: %v", names)
		}
	}
}
