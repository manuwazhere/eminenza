package embedded

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/download"
)

// A judgement that ends in "check failed" ends its whenInfo with
// inWhenInfo and judging off together (endWhenInfo; message 075, finding
// 1). A Recheck at the end of whenInfo is kept and judges it again once
// whenInfo is over (D46): judging on until that judgement, shown as
// checking, not removed, its files kept. Before the finding, inWhenInfo
// went off first: a Recheck in between started a judgement whose judging
// the old whenInfo then turned off.
func TestJudgingStaysOnForAJudgementAgain(t *testing.T) {
	rec := recordLog(t)
	cfg := testConfig(t)
	ctx := context.Background()
	made := t.TempDir()
	data := makeTorrent(t, made, "Y", 64<<10, map[string]int{"a.mkv": 1 << 20, "b.mkv": 1 << 20})
	hash := mustHashes(t, data).V1
	if err := os.MkdirAll(filepath.Join(cfg.DownloadDir, "Y"), 0o755); err != nil {
		t.Fatal(err)
	}
	a, err := os.ReadFile(filepath.Join(made, "Y", "a.mkv"))
	if err != nil {
		t.Fatal(err)
	}
	aPath := filepath.Join(cfg.DownloadDir, "Y", "a.mkv")
	if err := os.WriteFile(aPath, a, 0o644); err != nil {
		t.Fatal(err)
	}
	// A piece of b.mkv (absent) left unknown in the first judgement: check
	// failed.
	var skip atomic.Bool
	skip.Store(true)
	testHookKnowRestSkip = func(i int) bool { return skip.Load() && i == 20 }
	runs := verifyRuns(t)
	var e *Engine
	var ends atomic.Int32
	endErr := make(chan error, 1)
	testHookWhenInfoEnd = func() {
		if ends.Add(1) != 1 {
			return
		}
		skip.Store(false)
		en, err := e.findAny(hash)
		if err != nil {
			endErr <- err
			return
		}
		e.mu.Lock()
		cf := en.checkFailed
		e.mu.Unlock()
		if !cf {
			endErr <- nil
			return
		}
		endErr <- e.Recheck(ctx, hash)
	}
	var starts atomic.Int32
	second, gate := make(chan struct{}), make(chan struct{})
	var open1 sync.Once
	release := func() { open1.Do(func() { close(gate) }) }
	testHookForeignStart = func() {
		if starts.Add(1) == 2 {
			close(second)
			<-gate
		}
	}
	t.Cleanup(func() {
		release()
		testHookKnowRestSkip = func(int) bool { return false }
		testHookWhenInfoEnd = func() {}
		testHookForeignStart = func() {}
	})
	e = open(t, cfg)
	t.Cleanup(release) // before Close, which waits for a judgement held
	if err := e.Add(ctx, download.AddOptions{Files: []download.TorrentFile{{Data: data}}}); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-endErr:
		if err != nil {
			t.Fatalf("Recheck at the end of whenInfo = %v, want nil", err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("whenInfo did not end")
	}
	// Kept: once whenInfo is over the torrent is judged again, held.
	select {
	case <-second:
	case <-time.After(20 * time.Second):
		t.Fatal("no second judgement: the Recheck at the end of whenInfo was lost")
	}
	en, err := e.findAny(hash)
	if err != nil {
		t.Fatal(err)
	}
	e.mu.Lock()
	cf, judging, inw := en.checkFailed, en.judging, en.inWhenInfo
	e.mu.Unlock()
	if cf || !judging || !inw {
		t.Errorf("second judgement held: checkFailed %v, judging %v, inWhenInfo %v; want judging, in whenInfo, out of check failed", cf, judging, inw)
	}
	heldAsChecking(t, e, hash, "before the second judgement")
	if _, err := os.Stat(aPath); err != nil {
		t.Errorf("a.mkv before the second judgement: %v, want kept", err)
	}
	release()
	got := waitFor(t, e, hash, 20*time.Second, func(tor download.Torrent) bool {
		on, _ := inWhenInfo(t, e, hash)
		return !on && !tor.Checking
	})
	if got.Detail != "downloading" || got.Progress != 0.5 {
		t.Errorf("judged again: %s %q, progress %v; want downloading at 0.5", got.State, got.Detail, got.Progress)
	}
	// Taken once: the end of the second judgement starts nothing more
	// (Close waits for whenInfo, where the kept check would start).
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	if n := starts.Load(); n != 2 {
		t.Errorf("%d judgements, want 2", n)
	}
	if n := runs.Load(); n != 0 {
		t.Errorf("%d checks of verify, want none: the Recheck kept judged it again", n)
	}
	if n := countLog(rec, "embedded: check again asked during the judgement: started"); n != 1 {
		t.Errorf("%d checks asked during a judgement started, want 1", n)
	}
}

// countLog is the number of records with the message in the engine's log.
func countLog(rec *recorder, msg string) int {
	rec.mu.Lock()
	defer rec.mu.Unlock()
	n := 0
	for _, r := range rec.recs {
		if r.Message == msg {
			n++
		}
	}
	return n
}
