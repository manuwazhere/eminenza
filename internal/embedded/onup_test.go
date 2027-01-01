package embedded

import (
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// SetOnUp's function is called once, after the bind is back and the engine
// has started: with the engine up (Down nil) and the line "ready" already
// said.
func TestOnUpCalledOnceWhenTheBindComesBack(t *testing.T) {
	rec := recordLog(t)
	calls := fakeBind(t, 6)
	cfg := testConfig(t)
	cfg.Bind = "eth9"
	e := newEngine(t, cfg)

	var n atomic.Int64
	var downAtCall atomic.Value // error or nil
	var readyAtCall atomic.Bool
	called := make(chan struct{}, 4)
	e.SetOnUp(func() {
		n.Add(1)
		downAtCall.Store(struct{ err error }{e.Down()})
		readyAtCall.Store(rec.has(msgEngineReady))
		called <- struct{}{}
	})
	select {
	case <-called:
	case <-time.After(10 * time.Second):
		t.Fatalf("onUp not called (bindIP asked %d times)", calls.Load())
	}
	time.Sleep(10 * bindRetryEvery)
	if got := n.Load(); got != 1 {
		t.Errorf("onUp called %d times, want 1", got)
	}
	if v := downAtCall.Load().(struct{ err error }); v.err != nil {
		t.Errorf("Down at the call = %v, want nil", v.err)
	}
	if !readyAtCall.Load() {
		t.Error("onUp called before the line \"embedded engine ready\"")
	}
}

// A start that fails after the bind is back, a bind that is not IPv4 and a
// start that works at once never call it.
func TestOnUpNeverOnTheWaysThatEndDown(t *testing.T) {
	t.Run("boot fails", func(t *testing.T) {
		rec := recordLog(t)
		fakeBind(t, 2)
		cfg := testConfig(t)
		cfg.Bind = "eth9"
		notADir := filepath.Join(t.TempDir(), "file")
		if err := os.WriteFile(notADir, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		cfg.StateDir = filepath.Join(notADir, "state")
		e, err := newTest(cfg)
		if err != nil {
			t.Fatal(err)
		}
		var n atomic.Int64
		e.SetOnUp(func() { n.Add(1) })
		waitUntil(t, "the ERROR of the start", 10*time.Second, func() bool { return len(rec.levelRecords(slog.LevelError, msgNotStarted)) > 0 })
		waitUntil(t, "the thread of the retry gone", 5*time.Second, func() bool { return retryThreads() == 0 })
		if got := n.Load(); got != 0 {
			t.Errorf("onUp called %d times after a start that failed", got)
		}
		if err := e.Down(); !errors.Is(err, ErrNotStarted) {
			t.Errorf("Down = %v, want ErrNotStarted inside", err)
		}
		e.Close()
	})
	t.Run("bind not IPv4", func(t *testing.T) {
		cfg := testConfig(t)
		cfg.Bind = "::1"
		e := newEngine(t, cfg)
		var n atomic.Int64
		e.SetOnUp(func() { n.Add(1) })
		time.Sleep(200 * time.Millisecond)
		if got := n.Load(); got != 0 {
			t.Errorf("onUp called %d times for a bind that cannot come back", got)
		}
	})
	t.Run("start at once", func(t *testing.T) {
		cfg := testConfig(t)
		e := newEngine(t, cfg)
		var n atomic.Int64
		e.SetOnUp(func() { n.Add(1) })
		time.Sleep(200 * time.Millisecond)
		if got := n.Load(); got != 0 {
			t.Errorf("onUp called %d times by a start that worked at once", got)
		}
	})
}

// SetOnUp while the retry runs (and reads it) is safe: run with -race.
func TestSetOnUpWhileTheRetryRuns(t *testing.T) {
	fakeBind(t, 8)
	cfg := testConfig(t)
	cfg.Bind = "eth9"
	e := newEngine(t, cfg)
	var n atomic.Int64
	var wg sync.WaitGroup
	stop := make(chan struct{})
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-stop:
					return
				default:
					e.SetOnUp(func() { n.Add(1) })
					e.SetOnUp(nil)
					e.SetOnUp(func() { n.Add(1) })
				}
			}
		}()
	}
	waitUntil(t, "the engine up", 10*time.Second, func() bool { return e.Down() == nil })
	close(stop)
	wg.Wait()
	if got := n.Load(); got > 1 {
		t.Errorf("onUp called %d times, want at most 1", got)
	}
}
