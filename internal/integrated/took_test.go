package integrated

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// The duration of the last search of each indexer survives in the file of
// the data folder (message 466); a broken file is written again.
func TestTookFile(t *testing.T) {
	path := TookFile(t.TempDir())
	if got, err := ReadTook(path); err != nil || len(got) != 0 {
		t.Fatalf("no file: %v, %v", got, err)
	}
	if err := recordTook(path, 1, 12300*time.Millisecond); err != nil {
		t.Fatal(err)
	}
	if err := recordTook(path, 2, time.Second); err != nil {
		t.Fatal(err)
	}
	if err := recordTook(path, 1, 4*time.Second); err != nil {
		t.Fatal(err)
	}
	got, err := ReadTook(path)
	if err != nil || len(got) != 2 || got[1] != 4*time.Second || got[2] != time.Second {
		t.Fatalf("read %v, %v", got, err)
	}
	if filepath.Base(path) != "ricerche.json" {
		t.Errorf("file %s", path)
	}
	os.WriteFile(path, []byte("{rotto"), 0o600)
	if _, err := ReadTook(path); err == nil {
		t.Error("a broken file is read")
	}
	if err := recordTook(path, 3, time.Second); err != nil {
		t.Fatal(err)
	}
	if got, err := ReadTook(path); err != nil || len(got) != 1 {
		t.Errorf("after a broken file: %v, %v", got, err)
	}
	if err := recordTook("", 1, time.Second); err != nil {
		t.Error(err)
	}
}
