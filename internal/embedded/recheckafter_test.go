package embedded

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/download"
)

// D46: a Recheck or Redownload asked while the judgement of an add is on
// (inWhenInfo) is kept and starts once at its end (endWhenInfo).

const (
	keptStarted = "embedded: check again asked during the judgement: started"
	keptNotDone = "embedded: check again asked during the judgement: not done"
)

// holdWhenInfoEnd holds the first whenInfo that ends at its end, before
// endWhenInfo takes the lock (testHookWhenInfoEnd): reached is closed when
// it gets there, release lets it go on (also at the end of the test).
func holdWhenInfoEnd(t *testing.T) (reached <-chan struct{}, release func()) {
	t.Helper()
	at, gate := make(chan struct{}), make(chan struct{})
	var once, open1 sync.Once
	testHookWhenInfoEnd = func() {
		first := false
		once.Do(func() { first = true; close(at) })
		if first {
			<-gate
		}
	}
	release = func() { open1.Do(func() { close(gate) }) }
	t.Cleanup(func() { release(); testHookWhenInfoEnd = func() {} })
	return at, release
}

// addHeldWithoutData adds the .torrent of a folder Y with one film whose
// data are not on the disk, and waits until its whenInfo is held at its end
// (judged: nothing there, every piece asked for). It returns the hash and
// the data of the film, made aside.
func addHeldWithoutData(t *testing.T, e *Engine, data []byte, reached <-chan struct{}) string {
	t.Helper()
	hash := mustHashes(t, data).V1
	if err := e.Add(context.Background(), download.AddOptions{Files: []download.TorrentFile{{Data: data}}}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-reached:
	case <-time.After(20 * time.Second):
		t.Fatal("whenInfo did not end")
	}
	if on, verifying := inWhenInfo(t, e, hash); !on || verifying {
		t.Fatalf("held at the end of whenInfo: inWhenInfo %v, verifying %v; want on, not verifying", on, verifying)
	}
	return hash
}

// putFilm writes the film of made/Y into the download folder, aside and
// renamed: a file copied in during the judgement.
func putFilm(t *testing.T, cfg Config, made string) {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(made, "Y", "film.mkv"))
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(cfg.DownloadDir, "Y")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "film.mkv")
	if err := os.WriteFile(path+".tmp", b, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(path+".tmp", path); err != nil {
		t.Fatal(err)
	}
}

// The case of TestDeleteDecisionChangedWithTheEngine (internal/app): the
// judgement of the add ran with the file absent, the file comes, and a
// Recheck meanwhile. It starts at the end of the judgement and finds all
// the data; before D46 it was left, and the torrent stayed at 0 (no first
// check of the library, DisableInitialPieceCheck).
func TestRecheckDuringTheJudgementStartsAtItsEnd(t *testing.T) {
	rec := recordLog(t)
	cfg := testConfig(t)
	made := t.TempDir()
	data := makeTorrent(t, made, "Y", 64<<10, map[string]int{"film.mkv": 1 << 20})
	runs := verifyRuns(t)
	reached, release := holdWhenInfoEnd(t)
	e := open(t, cfg)
	hash := addHeldWithoutData(t, e, data, reached)
	putFilm(t, cfg, made)
	if err := e.Recheck(context.Background(), hash); err != nil {
		t.Fatalf("Recheck during the judgement = %v, want nil", err)
	}
	if n := runs.Load(); n != 0 {
		t.Errorf("%d checks of verify during the judgement, want none", n)
	}
	release()
	checksDone(t, e, hash, runs, 1)
	settled(t, e, hash, 1)
	if n := countLog(rec, keptStarted); n != 1 {
		t.Errorf("%d lines %q, want 1", n, keptStarted)
	}
}

// Many asked during the same judgement, a Redownload among them with no
// file missing: one check at its end, a check again (no fetch: DownloadAll
// asks for every piece already), and nothing refused.
func TestRechecksDuringTheJudgementAreOne(t *testing.T) {
	rec := recordLog(t)
	cfg := testConfig(t)
	ctx := context.Background()
	made := t.TempDir()
	data := makeTorrent(t, made, "Y", 64<<10, map[string]int{"film.mkv": 1 << 20})
	runs := verifyRuns(t)
	reached, release := holdWhenInfoEnd(t)
	e := open(t, cfg)
	hash := addHeldWithoutData(t, e, data, reached)
	putFilm(t, cfg, made)
	for range 3 {
		if err := e.Recheck(ctx, hash); err != nil {
			t.Fatalf("Recheck during the judgement = %v, want nil", err)
		}
	}
	if err := e.Redownload(ctx, hash); err != nil {
		t.Fatalf("Redownload during the judgement = %v, want nil", err)
	}
	release()
	checksDone(t, e, hash, runs, 1)
	settled(t, e, hash, 1)
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	if n := runs.Load(); n != 1 {
		t.Errorf("%d checks of verify, want 1", n)
	}
	if n := countLog(rec, keptStarted); n != 1 {
		t.Errorf("%d lines %q, want 1", n, keptStarted)
	}
	if n := countLog(rec, keptNotDone); n != 0 {
		t.Errorf("%d lines %q, want none: %v", n, keptNotDone, rec.messages())
	}
	rec.mu.Lock()
	defer rec.mu.Unlock()
	for _, r := range rec.recs {
		if r.Message == keptStarted && recAttr(r, "fetch") != "false" {
			t.Errorf("fetch = %s, want false: no file missing", recAttr(r, "fetch"))
		}
	}
}

// A torrent removed after a Recheck kept for the end of its judgement: the
// check does not start (verify finds no torrent), and it is told.
func TestRecheckKeptForARemovedTorrentStartsNothing(t *testing.T) {
	rec := recordLog(t)
	cfg := testConfig(t)
	ctx := context.Background()
	made := t.TempDir()
	data := makeTorrent(t, made, "Y", 64<<10, map[string]int{"film.mkv": 1 << 20})
	runs := verifyRuns(t)
	reached, release := holdWhenInfoEnd(t)
	e := open(t, cfg)
	hash := addHeldWithoutData(t, e, data, reached)
	if err := e.Recheck(ctx, hash); err != nil {
		t.Fatalf("Recheck during the judgement = %v, want nil", err)
	}
	if err := e.Delete(ctx, hash, false); err != nil {
		t.Fatalf("Delete during the judgement = %v", err)
	}
	release()
	// Close waits for whenInfo, where the kept check would start.
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	if n := runs.Load(); n != 0 {
		t.Errorf("%d checks of verify, want none", n)
	}
	if n := countLog(rec, keptStarted); n != 0 {
		t.Errorf("%d lines %q, want none", n, keptStarted)
	}
	if n := countLog(rec, keptNotDone); n != 1 {
		t.Errorf("%d lines %q, want 1: %v", n, keptNotDone, rec.messages())
	}
}

// The engine closed while a Recheck is kept for the end of a judgement:
// Close ends, and the check does not start.
func TestRecheckKeptAtTheCloseStartsNothing(t *testing.T) {
	rec := recordLog(t)
	cfg := testConfig(t)
	made := t.TempDir()
	data := makeTorrent(t, made, "Y", 64<<10, map[string]int{"film.mkv": 1 << 20})
	runs := verifyRuns(t)
	reached, release := holdWhenInfoEnd(t)
	e := open(t, cfg)
	hash := addHeldWithoutData(t, e, data, reached)
	putFilm(t, cfg, made)
	if err := e.Recheck(context.Background(), hash); err != nil {
		t.Fatalf("Recheck during the judgement = %v, want nil", err)
	}
	closed := make(chan error, 1)
	go func() { closed <- e.Close() }()
	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		e.mu.Lock()
		c := e.closed
		e.mu.Unlock()
		if c {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("Close did not start")
		}
	}
	release()
	select {
	case err := <-closed:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("Close did not end")
	}
	if n := runs.Load(); n != 0 {
		t.Errorf("%d checks of verify, want none", n)
	}
	if n := countLog(rec, keptStarted); n != 0 {
		t.Errorf("%d lines %q, want none", n, keptStarted)
	}
	if n := countLog(rec, keptNotDone); n != 1 {
		t.Errorf("%d lines %q, want 1: %v", n, keptNotDone, rec.messages())
	}
}

// A torrent refused during its judgement (invalid: files outside its
// folder) gives its error to a Recheck at the end of whenInfo at once, as
// always (message 068): nothing is kept for the end.
func TestRecheckOfATorrentRefusedInItsJudgementIsNotKept(t *testing.T) {
	rec := recordLog(t)
	info := v1Files("Film", []string{"X", "..", "Y", "f"}, []string{"ok.nfo"})
	addr, hash, stop := stoppableLibrarySeeder(t, info)
	defer stop()
	cfg := testConfig(t)
	ctx := context.Background()
	reached, release := holdWhenInfoEnd(t)
	e := open(t, cfg)
	if err := e.Add(ctx, download.AddOptions{URLs: []string{magnetTo(hash, "Film", addr)}}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-reached:
	case <-time.After(20 * time.Second):
		t.Fatal("whenInfo did not end")
	}
	if err := e.Recheck(ctx, hash); !errors.Is(err, download.ErrUnsafePaths) {
		t.Errorf("Recheck at the end of the judgement of a refused torrent = %v, want ErrUnsafePaths", err)
	}
	en, err := e.findAny(hash)
	if err != nil {
		t.Fatal(err)
	}
	e.mu.Lock()
	kept := en.recheckAfter
	e.mu.Unlock()
	if kept {
		t.Error("a Recheck refused is kept for the end of the judgement")
	}
	release()
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	if n := countLog(rec, keptStarted) + countLog(rec, keptNotDone); n != 0 {
		t.Errorf("%d lines of a check kept, want none", n)
	}
}
