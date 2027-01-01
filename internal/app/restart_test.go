package app

import (
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/store"
)

type engineWith struct {
	download.Downloader
	down error
}

func (e engineWith) Down() error { return e.down }

func restartLog(t *testing.T) (*slog.Logger, *strings.Builder) {
	var b strings.Builder
	return slog.New(slog.NewTextHandler(&b, nil)), &b
}

// A clean stop is measured by the next start, and by that one only.
func TestRestartMeasuresACleanStopOnce(t *testing.T) {
	dir := t.TempDir()
	log, out := restartLog(t)
	r := OpenRestart(dir, time.Now(), log)
	if b := r.Boot(); !b.First || b.OffKnown {
		t.Fatalf("the first start: %+v", b)
	}
	r.Ready(engineWith{})
	if b := r.Boot(); b.Ready <= 0 || b.EngineDown {
		t.Fatalf("ready: %+v", b)
	}
	r.Close(true)

	// the process that starts 2.8 s later, and is killed
	start := time.Now().Add(2800 * time.Millisecond)
	r = OpenRestart(dir, start, log)
	if b := r.Boot(); b.First || !b.OffKnown || b.Off < 2700*time.Millisecond || b.Off > 2900*time.Millisecond {
		t.Fatalf("after a clean stop: %+v", b)
	}
	r.Ready(engineWith{down: errors.New("port taken")})
	if !r.Boot().EngineDown {
		t.Error("the engine down is not told")
	}

	// after the kill nobody knows, and the old hour is not taken for a good one
	r = OpenRestart(dir, start.Add(time.Hour), log)
	if b := r.Boot(); b.First || b.OffKnown {
		t.Fatalf("after a kill: %+v", b)
	}
	// nor after a stop that did not close well
	r.Ready(nil)
	r.Close(false)
	if b := OpenRestart(dir, start.Add(2*time.Hour), log).Boot(); b.OffKnown || b.First {
		t.Fatalf("after a stop not clean: %+v", b)
	}
	if out.Len() != 0 {
		t.Errorf("log: %s", out)
	}
	if left, _ := filepath.Glob(filepath.Join(dir, "*.tmp")); len(left) != 0 {
		t.Errorf("left: %v", left)
	}
}

// What the file holds may be anything: no number is made up.
func TestRestartFileNotToBeBelieved(t *testing.T) {
	now := time.Now()
	stamp := func(d time.Duration) string { return now.Add(d).UTC().Format(time.RFC3339Nano) }
	for name, c := range map[string]struct {
		file  string
		known bool
	}{
		"empty":                     {"", false},
		"broken":                    {`{"started":"20`, false},
		"another thing":             {`[1,2]`, false},
		"no stop":                   {`{"started":"` + stamp(-time.Hour) + `"}`, false},
		"the clock went back":       {`{"started":"` + stamp(-time.Hour) + `","stopped":"` + stamp(time.Minute) + `"}`, false},
		"went back while it ran":    {`{"started":"` + stamp(-time.Hour) + `","stopped":"` + stamp(-2*time.Hour) + `"}`, false},
		"at once, to the hundredth": {`{"started":"` + stamp(-time.Hour) + `","stopped":"` + stamp(5*time.Millisecond) + `"}`, true},
		"good":                      {`{"started":"` + stamp(-time.Hour) + `","stopped":"` + stamp(-time.Minute) + `"}`, true},
	} {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, RestartFile), []byte(c.file), 0o600); err != nil {
			t.Fatal(err)
		}
		log, _ := restartLog(t)
		if b := OpenRestart(dir, now, log).Boot(); b.OffKnown != c.known || b.First || b.Off < 0 {
			t.Errorf("%s: %+v, known %v", name, b, c.known)
		}
	}
}

// A start that ends before the page answers (its port taken) leaves the hour
// of the stop as it was: the app was off all along.
func TestRestartThatNeverAnswered(t *testing.T) {
	dir := t.TempDir()
	log, _ := restartLog(t)
	OpenRestart(dir, time.Now(), log).Close(true)
	if b := OpenRestart(dir, time.Now(), log).Boot(); !b.First {
		t.Fatalf("a first start that failed: %+v", b)
	}
	good := `{"started":"2026-12-29T10:00:00Z","stopped":"2026-12-29T11:00:00Z"}`
	path := filepath.Join(dir, RestartFile)
	if err := os.WriteFile(path, []byte(good), 0o600); err != nil {
		t.Fatal(err)
	}
	r := OpenRestart(dir, time.Now(), log)
	if b, _ := os.ReadFile(path); strings.Contains(string(b), "stopped") {
		t.Errorf("the hour is still there while it runs: %s", b)
	}
	r.Close(true)
	if b, _ := os.ReadFile(path); string(b) != good {
		t.Errorf("file = %s, want it as it was", b)
	}
}

// A folder that cannot be written stops neither the start nor the stop: a
// WARN, and no old hour that looks good later.
func TestRestartThatCannotWrite(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, RestartFile)
	if err := os.WriteFile(path, []byte(`{"started":"2026-12-29T10:00:00Z","stopped":"2026-12-29T11:00:00Z"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(path+".tmp", "x"), 0o755); err != nil { // in the place of the temporary file
		t.Fatal(err)
	}
	log, out := restartLog(t)
	r := OpenRestart(dir, time.Now(), log)
	if !r.Boot().OffKnown || !strings.Contains(out.String(), "level=WARN") {
		t.Errorf("%+v, log %s", r.Boot(), out)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("the old hour is still there: %v", err)
	}
	r.Ready(nil)
	r.Close(true)
	if strings.Count(out.String(), "level=WARN") != 2 {
		t.Errorf("log %s", out)
	}
}

// A file that is there and cannot be read, and a start that never answers: the
// next one does not take itself for the first.
func TestRestartFileNotReadable(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, RestartFile)
	if err := os.Symlink(path, path); err != nil { // a loop: not readable for root either
		t.Fatal(err)
	}
	log, _ := restartLog(t)
	r := OpenRestart(dir, time.Now(), log)
	if b := r.Boot(); b.First || b.OffKnown {
		t.Fatalf("not readable: %+v", b)
	}
	r.Close(true)
	if b := OpenRestart(dir, time.Now(), log).Boot(); b.First || b.OffKnown {
		t.Errorf("the next one: %+v", b)
	}
}

// The database written long after the stop (a version that does not know the
// file, a command) makes the measure unknown; one written with the stop, only
// read, or copied with its folder, does not.
func TestRestartAfterAnotherVersion(t *testing.T) {
	now := time.Now()
	stop := now.Add(-72 * time.Hour)
	for name, c := range map[string]struct {
		file, db, wal time.Duration // after the stop; wal 0: none
		known         bool
	}{
		"written at the stop":     {0, 0, 0, true},
		"a little later":          {0, 30 * time.Second, 0, true},
		"another version closed":  {0, 48 * time.Hour, 0, false},
		"another version, killed": {0, 0, 48 * time.Hour, false},
		"the folder copied":       {48 * time.Hour, 48*time.Hour + 20*time.Second, 0, true},
	} {
		dir := t.TempDir()
		db := store.DBPath(dir)
		at := func(p, text string, d time.Duration) {
			if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.Chtimes(p, stop.Add(d), stop.Add(d)); err != nil {
				t.Fatal(err)
			}
		}
		at(filepath.Join(dir, RestartFile), `{"started":"`+stop.Add(-time.Hour).Format(time.RFC3339Nano)+`","stopped":"`+stop.Format(time.RFC3339Nano)+`"}`, c.file)
		at(db, "x", c.db)
		if c.wal != 0 {
			at(db+"-wal", "x", c.wal)
		}
		log, _ := restartLog(t)
		if b := OpenRestart(dir, now, log).Boot(); b.OffKnown != c.known || b.Changed == c.known || b.First {
			t.Errorf("%s: %+v, known %v", name, b, c.known)
		}
	}
}

// Reading the database leaves its hour as it was.
func TestReadingTheDatabaseDoesNotWriteIt(t *testing.T) {
	path := store.DBPath(t.TempDir())
	st, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	st.Close()
	old := time.Now().Add(-time.Hour).Truncate(time.Second)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
	if st, err = store.OpenExisting(path); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Settings(t.Context()); err != nil {
		t.Fatal(err)
	}
	st.Close()
	if fi, err := os.Stat(path); err != nil || !fi.ModTime().Equal(old) {
		t.Errorf("written at %v, want %v (%v)", fi.ModTime(), old, err)
	}
}
