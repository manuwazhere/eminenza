package embedded

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/download"
)

// The speed is over the last five seconds (message 086): with the brake the
// data come in bursts, and the bytes of the last second alone showed 0 B/s
// most of the time. All the bytes in one second and none in the four after:
// the speed is not 0 for the whole window, and 0 once the burst is out of
// it. The bytes out the same way.
func TestSpeedOverTheWindow(t *testing.T) {
	t0 := time.Date(2026, 11, 23, 18, 0, 0, 0, time.UTC)
	en := &entry{samples: []rateSample{{at: t0}}}
	const burst = 10 << 20
	in, out := en.speeds(t0.Add(time.Second), burst, burst/2)
	if in != burst || out != burst/2 {
		t.Errorf("after the burst: %d in, %d out, want %d, %d", in, out, burst, burst/2)
	}
	for s := 2; s <= 5; s++ {
		in, out = en.speeds(t0.Add(time.Duration(s)*time.Second), burst, burst/2)
		if want := int64(burst / s); in != want || out != want/2 {
			t.Errorf("%d s after the start, nothing since the burst: %d in, %d out, want %d, %d", s, in, out, want, want/2)
		}
	}
	in, out = en.speeds(t0.Add(6*time.Second), burst, burst/2)
	if in != 0 || out != 0 {
		t.Errorf("the burst out of the window: %d in, %d out, want 0", in, out)
	}
	if len(en.samples) > 6 {
		t.Errorf("%d samples kept, want at most the window's", len(en.samples))
	}
}

// A torrent paused shows no speed at once, not after the window: the
// speeds of its last seconds are not shown as moving.
func TestPausedShowsNoSpeedAtOnce(t *testing.T) {
	cfg := testConfig(t)
	ctx := context.Background()
	data := makeTorrent(t, cfg.DownloadDir, "Y", 64<<10, map[string]int{"film.mkv": 1 << 20})
	hash := mustHashes(t, data).V1
	e := open(t, cfg)
	if err := e.Add(ctx, download.AddOptions{Files: []download.TorrentFile{{Data: data}}}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, e, hash, 20*time.Second, func(tor download.Torrent) bool { return !tor.Checking && tor.Progress == 1 })
	// The sampler held at the start of its turn: the speeds set here stay.
	var hold, in atomic.Bool
	hold.Store(true)
	hook := func() {
		for hold.Load() {
			in.Store(true)
			select {
			case <-e.stop:
				return
			case <-time.After(5 * time.Millisecond):
			}
		}
	}
	e.cfg.hooks.sample.Store(&hook)
	t.Cleanup(func() { hold.Store(false); e.cfg.hooks.sample.Store(nil) })
	deadline := time.Now().Add(10 * time.Second)
	for !in.Load() {
		if time.Now().After(deadline) {
			t.Fatal("the sampler is not held")
		}
		time.Sleep(5 * time.Millisecond)
	}
	en, err := e.findAny(hash)
	if err != nil {
		t.Fatal(err)
	}
	e.mu.Lock()
	en.speed, en.upSpeed = 1<<20, 1<<20
	e.mu.Unlock()
	if got, _ := e.Get(ctx, hash); got.UpSpeed != 1<<20 {
		t.Fatalf("seeding: up speed %d, want the one set", got.UpSpeed)
	}
	if err := e.Pause(ctx, hash); err != nil {
		t.Fatal(err)
	}
	got, err := e.Get(ctx, hash)
	if err != nil {
		t.Fatal(err)
	}
	if got.State != download.StatePaused || got.DLSpeed != 0 || got.UpSpeed != 0 || got.ETA != 0 {
		t.Errorf("paused: %s, %d in, %d out, ETA %d, want paused with no speed", got.State, got.DLSpeed, got.UpSpeed, got.ETA)
	}
}
