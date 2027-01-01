package embedded

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/download"
)

// Queued comes after a missing file, a pause and a check again, and before
// everything else: never stalled, whatever the time without data.
func TestDecideStateQueued(t *testing.T) {
	t.Parallel()
	const size = 1000
	old := 10 * time.Hour
	for _, c := range []struct {
		name string
		in   stateInput
		want download.State
	}{
		{"queued, long without data", stateInput{queued: true, onDisk: true, done: 10, size: size, sinceActivity: old, sinceAdded: old}, download.StateQueued},
		{"queued, nothing yet", stateInput{queued: true, size: size, sinceActivity: old, sinceAdded: old}, download.StateQueued},
		{"queued while its pieces are checked", stateInput{queued: true, checking: true, rechecking: true, onDisk: true, size: size}, download.StateQueued},
		{"missing files win", stateInput{queued: true, missing: true, size: size}, download.StateError},
		{"paused wins", stateInput{queued: true, paused: true, size: size}, download.StatePaused},
		{"a check again wins", stateInput{queued: true, verifying: true, size: size}, download.StateSettling},
	} {
		if got, _ := decideState(c.in); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}

// queueEngine is an engine with the clock given, closed at the end of the
// test.
func queueEngine(t *testing.T, cfg Config, c *clock) *Engine {
	t.Helper()
	e, err := newWithClock(cfg, c.Now)
	if e != nil {
		track(t, e)
		t.Cleanup(func() { e.Close() })
	}
	if err != nil {
		t.Fatal(err)
	}
	return e
}

// statesOf returns the state of each torrent of the engine, any role, by
// hash.
func statesOf(t *testing.T, e *Engine) map[string]download.Torrent {
	t.Helper()
	all, err := e.ListAll(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]download.Torrent{}
	for _, tor := range all {
		out[tor.Hash] = tor
	}
	return out
}

// The queue with TORRENT_MAX_ACTIVE 2 (decided on 13 November): a torrent
// complete does not count; a magnet without metadata and a torrent added by
// hand count; the others wait by when they were added, never stalled. A
// pause frees a slot for the first one waiting; a download resumed waits
// when the queue is full (no torrent is pushed back for it); Resume does
// nothing to one waiting; a removal frees a slot; a lower maximum sends the
// newest back to the queue; 0 takes every torrent out, its last activity
// from then.
func TestQueue(t *testing.T) {
	t.Parallel()
	cfg := testConfig(t)
	cfg.MaxActive = 2
	c := &clock{now: time.Date(2026, 11, 13, 10, 0, 0, 0, time.UTC)}
	e := queueEngine(t, cfg, c)
	ctx := context.Background()

	// A seed, complete: it never counts.
	seedData := makeTorrent(t, cfg.DownloadDir, "Seme", 64<<10, map[string]int{"": 256 << 10})
	seed := mustHashes(t, seedData).V1
	if err := e.Add(ctx, download.AddOptions{Files: []download.TorrentFile{{Data: seedData}}}); err != nil {
		t.Fatal(err)
	}
	settled(t, e, seed, 1)
	complete(t, e, seed)

	// Four downloads with no peer, one second apart: a .torrent, a magnet,
	// one added by hand, a .torrent.
	src := t.TempDir()
	torrentOf := func(name string) []byte { return makeTorrent(t, src, name, 64<<10, map[string]int{"": 256 << 10}) }
	aData, cData, dData := torrentOf("A"), torrentOf("C"), torrentOf("D")
	a, b, cc, d := mustHashes(t, aData).V1, strings.Repeat("b", 40), mustHashes(t, cData).V1, mustHashes(t, dData).V1
	for _, add := range []func() error{
		func() error { return e.Add(ctx, download.AddOptions{Files: []download.TorrentFile{{Data: aData}}}) },
		func() error { return e.Add(ctx, download.AddOptions{URLs: []string{magnetTo(b, "B", "127.0.0.1:9")}}) },
		func() error {
			return e.AddManual(ctx, download.AddOptions{Files: []download.TorrentFile{{Data: cData}}})
		},
		func() error { return e.Add(ctx, download.AddOptions{Files: []download.TorrentFile{{Data: dData}}}) },
	} {
		c.Add(time.Second)
		if err := add(); err != nil {
			t.Fatal(err)
		}
	}
	names := map[string]string{seed: "seed", a: "A", b: "B", cc: "C", d: "D"}
	want := func(step string, queued ...string) {
		t.Helper()
		got := statesOf(t, e)
		for h, name := range names {
			tor, ok := got[h]
			if !ok {
				continue // removed
			}
			isQueued := tor.State == download.StateQueued
			if isQueued != slices.Contains(queued, name) {
				t.Errorf("%s: %s is %v (%s), want queued %v", step, name, tor.State, tor.Detail, !isQueued)
			}
		}
	}
	want("added", "C", "D")
	if got := statesOf(t, e)[seed]; got.State != download.StateActive || got.Detail != "seeding" {
		t.Errorf("the seed = %v (%s), want active, seeding", got.State, got.Detail)
	}
	if got := statesOf(t, e)[b]; got.State != download.StateMeta {
		t.Errorf("the magnet holding a slot = %v, want meta", got.State)
	}

	// Long in the queue: never stalled.
	c.Add(10 * time.Hour)
	want("ten hours later", "C", "D")

	if err := e.Pause(ctx, a); err != nil {
		t.Fatal(err)
	}
	want("A paused", "D")
	if err := e.Resume(ctx, d); err != nil {
		t.Fatalf("Resume of a torrent queued: %v", err)
	}
	want("D resumed", "D")
	if err := e.Resume(ctx, a); err != nil {
		t.Fatal(err)
	}
	want("A resumed: it waits, B and C keep their slots", "A", "D")
	if err := e.Remove(ctx, b, true); err != nil {
		t.Fatal(err)
	}
	want("B removed: A, added before D, takes the slot", "D")

	if err := e.SetMaxActive(ctx, 1); err != nil {
		t.Fatal(err)
	}
	want("maximum 1: C, newer than A, back to the queue", "C", "D")
	if e.MaxActive() != 1 {
		t.Errorf("MaxActive = %d, want 1", e.MaxActive())
	}

	c.Add(time.Hour)
	if err := e.SetMaxActive(ctx, 0); err != nil {
		t.Fatal(err)
	}
	want("no queue")
	got := statesOf(t, e)[d]
	if got.State != download.StateActive || got.LastActivity != c.Now().Unix() {
		t.Errorf("D out of the queue = %v (%s), last activity %v; want downloading, active from now %v",
			got.State, got.Detail, time.Unix(got.LastActivity, 0).UTC(), c.Now())
	}
	if err := e.SetMaxActive(ctx, -1); err == nil {
		t.Error("SetMaxActive(-1) accepted")
	}
}

// A torrent waiting in the queue gets no peers and no data, not even its
// metadata; when the slot frees it downloads, and when that download
// completes the one waiting after it takes the slot, from the sampler.
func TestQueuedGetsNoData(t *testing.T) {
	t.Parallel()
	s, _, hs := seeder(t, "Coda", map[string]int{"": 3 << 20})
	cfg := testConfig(t)
	cfg.MaxActive = 1
	cfg.DownloadLimit = 512 << 10 // a few seconds of download, to see it hold the slot
	e := newEngine(t, cfg)
	ctx := context.Background()
	yData := makeTorrent(t, t.TempDir(), "Y", 64<<10, map[string]int{"": 256 << 10})
	y := mustHashes(t, yData).V1
	if err := e.Add(ctx, download.AddOptions{Files: []download.TorrentFile{{Data: yData}}}); err != nil {
		t.Fatal(err)
	}
	if err := e.Add(ctx, download.AddOptions{URLs: []string{magnetTo(hs.V1, "Coda", peerAddr(t, s))}}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(2 * time.Second)
	got, err := e.Get(ctx, hs.V1)
	if err != nil || got.State != download.StateQueued || got.NumPeers != 0 || got.Size != 0 || got.Progress != 0 {
		t.Fatalf("magnet queued after 2 s = %+v, %v; want queued, no peer, no metadata", got, err)
	}

	if err := e.Pause(ctx, y); err != nil {
		t.Fatal(err)
	}
	waitFor(t, e, hs.V1, 10*time.Second, func(tor download.Torrent) bool { return tor.Progress > 0 })
	if err := e.Resume(ctx, y); err != nil {
		t.Fatal(err)
	}
	if got, _ := e.Get(ctx, y); got.State != download.StateQueued {
		t.Errorf("Y resumed while the magnet downloads = %v, want queued", got.State)
	}
	waitFor(t, e, hs.V1, 30*time.Second, func(tor download.Torrent) bool { return tor.Progress == 1 })
	waitFor(t, e, y, 5*time.Second, func(tor download.Torrent) bool { return tor.State != download.StateQueued })
}

// The queue is not kept: after a restart it is made again, by when the
// torrents were added.
func TestQueueAfterRestart(t *testing.T) {
	t.Parallel()
	cfg := testConfig(t)
	cfg.MaxActive = 1
	ctx := context.Background()
	src := t.TempDir()
	pData := makeTorrent(t, src, "P", 64<<10, map[string]int{"": 256 << 10})
	qData := makeTorrent(t, src, "Q", 64<<10, map[string]int{"": 256 << 10})
	p, q := mustHashes(t, pData).V1, mustHashes(t, qData).V1
	e := open(t, cfg)
	for _, data := range [][]byte{pData, qData} {
		if err := e.Add(ctx, download.AddOptions{Files: []download.TorrentFile{{Data: data}}}); err != nil {
			t.Fatal(err)
		}
	}
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	e = open(t, cfg)
	got := statesOf(t, e)
	if got[p].State == download.StateQueued || got[q].State != download.StateQueued {
		t.Errorf("after a restart: P %v, Q %v; want P downloading, Q queued", got[p].State, got[q].State)
	}
}

// complete waits until the sampler saw the torrent complete: from then it
// does not count for the queue.
func complete(t *testing.T, e *Engine, hash string) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		e.mu.Lock()
		full := slices.ContainsFunc(e.entries, func(en *entry) bool { return en.id == hash && en.full })
		e.mu.Unlock()
		if full {
			return
		}
	}
	t.Fatalf("%s never seen complete by the sampler", hash)
}
