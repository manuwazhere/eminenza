package store

import (
	"path/filepath"
	"testing"
)

func TestDBPath(t *testing.T) {
	dir := t.TempDir()
	if got := DBPath(dir); got != filepath.Join(dir, "eminenza.db") {
		t.Errorf("path = %s", got)
	}
}
