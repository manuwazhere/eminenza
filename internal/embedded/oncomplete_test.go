package embedded

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/download"
)

// gateSampler holds the sampler of the engines of cfg at the start of its
// turn until the returned function is called (and for good at the end of
// the test).
func gateSampler(t *testing.T, cfg Config) (open func()) {
	t.Helper()
	gate := make(chan struct{})
	var once atomic.Bool
	f := func() {
		if !once.Load() {
			<-gate
		}
	}
	cfg.hooks.sample.Store(&f)
	open = func() {
		if once.CompareAndSwap(false, true) {
			close(gate)
		}
	}
	t.Cleanup(func() { open(); cfg.hooks.sample.Store(nil) })
	return open
}

func addComplete(t *testing.T, e *Engine, dir, name string) string {
	t.Helper()
	data := makeTorrent(t, dir, name, 64<<10, map[string]int{"film.mkv": 1 << 20})
	if err := e.Add(context.Background(), download.AddOptions{Files: []download.TorrentFile{{Data: data}}}); err != nil {
		t.Fatal(err)
	}
	return mustHashes(t, data).V1
}

// A torrent that finishes calls SetOnComplete's function once; the next
// turns of the sampler do not call it again.
func TestOnCompleteCalledOnceWhenATorrentFinishes(t *testing.T) {
	cfg := testConfig(t)
	cfg.SampleEvery = fastSample
	e := newEngine(t, cfg)
	var n atomic.Int32
	e.SetOnComplete(func() { n.Add(1) })
	rounds := samplerRounds(t, cfg)
	hash := addComplete(t, e, cfg.DownloadDir, "A")
	waitFor(t, e, hash, 20*time.Second, func(tor download.Torrent) bool { return !tor.CompletedAt.IsZero() })
	rounds(4)
	if got := n.Load(); got != 1 {
		t.Errorf("onComplete called %d times, want 1", got)
	}
}

// A torrent already complete at a restart (complete_at in its row) does not
// call it.
func TestOnCompleteNotCalledForATorrentCompleteBeforeTheRestart(t *testing.T) {
	cfg := testConfig(t)
	cfg.SampleEvery = fastSample
	e := newEngine(t, cfg)
	hash := addComplete(t, e, cfg.DownloadDir, "A")
	waitFor(t, e, hash, 20*time.Second, func(tor download.Torrent) bool { return !tor.CompletedAt.IsZero() })
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	openGate := gateSampler(t, cfg) // the function is set before the first turn
	e2 := open(t, cfg)
	var n atomic.Int32
	e2.SetOnComplete(func() { n.Add(1) })
	rounds := samplerRounds(t, cfg) // replaces the gate: the sampler goes on
	openGate()
	waitFor(t, e2, hash, 20*time.Second, func(tor download.Torrent) bool { return !tor.CompletedAt.IsZero() })
	rounds(4)
	if got := n.Load(); got != 0 {
		t.Errorf("onComplete called %d times for a torrent complete before the restart, want 0", got)
	}
}

// Not set, or set back to nil: nothing happens.
func TestOnCompleteNilIsNothing(t *testing.T) {
	cfg := testConfig(t)
	cfg.SampleEvery = fastSample
	e := newEngine(t, cfg)
	e.SetOnComplete(func() { t.Error("called after SetOnComplete(nil)") })
	e.SetOnComplete(nil)
	rounds := samplerRounds(t, cfg)
	hash := addComplete(t, e, cfg.DownloadDir, "A")
	waitFor(t, e, hash, 20*time.Second, func(tor download.Torrent) bool { return !tor.CompletedAt.IsZero() })
	rounds(3)
}

// Two torrents finishing in the same turn of the sampler: one call.
func TestOnCompleteTwoFinishesInOneTurnCallOnce(t *testing.T) {
	cfg := testConfig(t)
	cfg.SampleEvery = fastSample
	e := newEngine(t, cfg)
	var n atomic.Int32
	e.SetOnComplete(func() { n.Add(1) })
	openGate := gateSampler(t, cfg)
	h1 := addComplete(t, e, cfg.DownloadDir, "A")
	h2 := addComplete(t, e, cfg.DownloadDir, "B")
	for _, h := range []string{h1, h2} {
		waitAnyRole(t, e, h, func(tor download.Torrent) bool { return tor.Progress == 1 && !tor.Checking })
	}
	rounds := samplerRounds(t, cfg) // replaces the gate
	openGate()
	waitFor(t, e, h1, 20*time.Second, func(tor download.Torrent) bool { return !tor.CompletedAt.IsZero() })
	waitFor(t, e, h2, 20*time.Second, func(tor download.Torrent) bool { return !tor.CompletedAt.IsZero() })
	rounds(3)
	if got := n.Load(); got != 1 {
		t.Errorf("onComplete called %d times for two torrents finished in one turn, want 1", got)
	}
}

// The function is called with no lock of the engine held: a method that takes
// mu returns inside it (no deadlock).
func TestOnCompleteIsCalledWithoutTheLock(t *testing.T) {
	t.Parallel()
	cfg := testConfig(t)
	e := newEngine(t, cfg)
	done := make(chan bool, 1)
	e.SetOnComplete(func() {
		// List takes mu: with the lock held by the sampler it would not return.
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_, err := e.List(ctx)
		select {
		case done <- err == nil:
		default:
		}
	})
	hash := addComplete(t, e, cfg.DownloadDir, "A")
	select {
	case ok := <-done:
		if !ok {
			t.Error("List failed inside onComplete (mu held?)")
		}
	case <-time.After(30 * time.Second):
		t.Fatal("onComplete not called (or deadlocked)")
	}
	waitFor(t, e, hash, 20*time.Second, func(tor download.Torrent) bool { return !tor.CompletedAt.IsZero() })
}
