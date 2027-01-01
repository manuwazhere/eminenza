package app

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/manuwazhere/eminenza/internal/backup"
	"github.com/manuwazhere/eminenza/internal/catalog"
	"github.com/manuwazhere/eminenza/internal/embedded"
	"github.com/manuwazhere/eminenza/internal/integrated"
	"github.com/manuwazhere/eminenza/internal/store"
)

// Package backup has the names of the files of the data folder written in it:
// they are those of who writes them.
func TestTheNamesAreThoseOfTheOthers(t *testing.T) {
	want := []string{store.DBPath(""), LinkKeyFile(""), embedded.PortFileName, integrated.LoginFile(""), filepath.Join(integrated.LocalDir, "x.yml")}
	for _, n := range want {
		if !backup.Allowed(n) {
			t.Errorf("a copy leaves %s out", n)
		}
	}
	for _, n := range []string{RestartFile, ServeLockFile, filepath.Join(catalog.Dir, "elenco.json"), "torrent/state.json", "player/x"} {
		if backup.Allowed(n) {
			t.Errorf("a copy takes %s", n)
		}
	}
}

// A restore stopped halfway: there is no database for a moment, the folder of
// the data is still that one, and no command opens it.
func TestADataFolderWithARestoreHalfway(t *testing.T) {
	here, system := t.TempDir(), t.TempDir()
	dir := func() string {
		return environment(func(string) string { return "" }, here, system)("DATA_DIR")
	}
	if dir() != system {
		t.Fatalf("a new one: %s", dir())
	}
	if err := errors.Join(os.Mkdir(here+"/ripristino", 0o700), os.WriteFile(here+"/ripristino/diario.json", []byte("{}"), 0o600)); err != nil {
		t.Fatal(err)
	}
	if dir() != here {
		t.Errorf("halfway: %s", dir())
	}
	if _, err := LockCommand(here); !errors.Is(err, ErrRestorePending) {
		t.Errorf("a command: %v", err)
	}
	release, err := LockServe(here)
	if err != nil {
		t.Fatalf("serve: %v", err)
	}
	release()
}
