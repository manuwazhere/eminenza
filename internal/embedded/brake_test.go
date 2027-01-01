package embedded

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	g "github.com/anacrolix/generics"
	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/metainfo"
	"github.com/anacrolix/torrent/storage"

	"github.com/manuwazhere/eminenza/internal/download"
)

// The cap: brakeSeconds of the speed to the storage between the minimum
// and the maximum, the minimum before any speed is measured, never over a
// quarter of the limit of the memory found.
func TestBrakeCap(t *testing.T) {
	const mb = 1e6
	for _, c := range []struct {
		name  string
		speed float64
		limit int64
		want  int64
	}{
		{"no speed yet: the minimum", 0, 0, 64 << 20},
		{"slow: the minimum", 10 * mb, 0, 64 << 20},
		{"5 s of 30 MB/s", 30 * mb, 0, 150_000_000},
		{"fast: the maximum", 200 * mb, 0, 512 << 20},
		{"1 GiB of memory (the server): a quarter", 200 * mb, 1 << 30, 256 << 20},
		{"8 GiB: the maximum", 200 * mb, 8 << 30, 512 << 20},
		{"128 MiB of memory: under the minimum", 0, 128 << 20, 32 << 20},
	} {
		if got := brakeCap(c.speed, c.limit); got != c.want {
			t.Errorf("%s: %d, want %d", c.name, got, c.want)
		}
	}
}

// Held by the brake, a download is active, waiting for the disk, however
// long without data; a pause, a missing file, a check again and the queue
// come first, and a torrent complete is seeding.
func TestDecideStateBraked(t *testing.T) {
	const size = 1000
	old := 10 * time.Hour
	for _, c := range []struct {
		name   string
		in     stateInput
		want   download.State
		detail string
	}{
		{"braked, long without data", stateInput{braked: true, onDisk: true, done: 10, size: size, sinceActivity: old, sinceAdded: old}, download.StateActive, "waiting for the disk"},
		{"braked, its pieces being checked", stateInput{braked: true, checking: true, onDisk: true, done: 10, size: size, sinceActivity: old, sinceAdded: old}, download.StateActive, "waiting for the disk"},
		{"paused wins", stateInput{braked: true, paused: true, size: size}, download.StatePaused, "paused"},
		{"queued wins", stateInput{braked: true, queued: true, size: size}, download.StateQueued, "queued"},
		{"missing files win", stateInput{braked: true, missing: true, size: size}, download.StateError, "missing files"},
		{"complete: seeding", stateInput{braked: true, onDisk: true, done: size, size: size}, download.StateActive, "seeding"},
	} {
		if got, detail := decideState(c.in); got != c.want || detail != c.detail {
			t.Errorf("%s: %v (%s), want %v (%s)", c.name, got, detail, c.want, c.detail)
		}
	}
}

// brakeDisk is a storage whose data written are dirty until it writes them
// back, at speed bytes per second; a write waits while the dirty data are
// over limit (the kernel throttles the writers).
type brakeDisk struct {
	inner storage.ClientImpl
	speed int64
	limit int64
	dirty atomic.Int64
	stop  chan struct{}
}

func (d *brakeDisk) drain() {
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	step := d.speed / 100
	for {
		select {
		case <-d.stop:
			return
		case <-tick.C:
		}
		for {
			n := d.dirty.Load()
			if n == 0 || d.dirty.CompareAndSwap(n, max(n-step, 0)) {
				break
			}
		}
	}
}

func (d *brakeDisk) OpenTorrent(ctx context.Context, info *metainfo.Info, ih metainfo.Hash) (storage.TorrentImpl, error) {
	t, err := d.inner.OpenTorrent(ctx, info, ih)
	if err != nil {
		return t, err
	}
	if piece := t.Piece; piece != nil {
		t.Piece = func(p metainfo.Piece) storage.PieceImpl { return &brakePiece{piece(p), d} }
	}
	if piece := t.PieceWithHash; piece != nil {
		t.PieceWithHash = func(p metainfo.Piece, h g.Option[[]byte]) storage.PieceImpl { return &brakePiece{piece(p, h), d} }
	}
	return t, nil
}

type brakePiece struct {
	storage.PieceImpl
	d *brakeDisk
}

func (p *brakePiece) WriteAt(b []byte, off int64) (int, error) {
	for p.d.dirty.Load() > p.d.limit {
		time.Sleep(5 * time.Millisecond)
	}
	n, err := p.PieceImpl.WriteAt(b, off)
	p.d.dirty.Add(int64(n))
	return n, err
}

// smallBrake makes the cap of the brake cap, whatever the speed, and its
// round quick, for the test.
func smallBrake(t *testing.T, cap int64) {
	oldEvery, oldMin, oldMax := brakeEvery, brakeMin, brakeMax
	brakeEvery, brakeMin, brakeMax = 50*time.Millisecond, cap, cap
	t.Cleanup(func() { brakeEvery, brakeMin, brakeMax = oldEvery, oldMin, oldMax })
}

// With a disk slower than the network the brake holds the downloads while
// the dirty data are over its cap and lets them go under half of it, many
// times: the dirty data stay near the cap, over it by the data in flight
// when it is put on (the disk alone would let them reach its own limit,
// eight times the cap), the download completes, a torrent braked is
// "waiting for the disk", never stalled, and one paused while braked gets
// no data when the brake lets go.
func TestBrakeSlowDisk(t *testing.T) {
	const capBytes = 16 << 20
	smallBrake(t, capBytes)
	// The slow disk and the measure of the brake from it before any engine
	// starts: the brake loop of every engine reads them.
	d := &brakeDisk{speed: 16_000_000, limit: 8 * capBytes, stop: make(chan struct{})}
	go d.drain()
	t.Cleanup(func() { close(d.stop) })
	old := outsideHeap
	outsideHeap = func() (int64, bool) { return d.dirty.Load(), true }
	t.Cleanup(func() { outsideHeap = old })
	s, _, hs := seeder(t, "Freno", map[string]int{"": 96 << 20})
	pData := makeTorrent(t, s.cfg.DownloadDir, "Pausa", 256<<10, map[string]int{"": 32 << 20})
	ph := mustHashes(t, pData).V1
	ctx := context.Background()
	if err := s.Add(ctx, download.AddOptions{Files: []download.TorrentFile{{Data: pData}}}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, s, ph, 20*time.Second, func(tor download.Torrent) bool { return tor.Progress == 1 })

	cfg := testConfig(t)
	cfg.DownloadLimit = 32 << 20
	l, err := newEngineWith(cfg, time.Now, func(tc *torrent.ClientConfig) {
		testLibConfig(tc)
		d.inner = tc.DefaultStorage
		tc.DefaultStorage = d
	})
	if err != nil {
		t.Fatal(err)
	}
	track(t, l)
	t.Cleanup(func() { l.Close() })
	for _, h := range []string{hs.V1, ph} {
		name := map[string]string{hs.V1: "Freno", ph: "Pausa"}[h]
		if err := l.Add(ctx, download.AddOptions{URLs: []string{magnetTo(h, name, peerAddr(t, s))}}); err != nil {
			t.Fatal(err)
		}
	}

	var maxDirty int64
	sawWaiting, paused := false, false
	var pen *entry
	var readAtPause int64
	read := func() int64 { st := pen.t.Stats(); return st.BytesReadUsefulData.Int64() }
	deadline := time.Now().Add(90 * time.Second)
	for {
		if time.Now().After(deadline) {
			t.Fatalf("not complete in 90 s; brake on %d times\n%s", l.BrakeTightens(), diagnose(l, hs.V1))
		}
		maxDirty = max(maxDirty, d.dirty.Load())
		got, err := l.Get(ctx, hs.V1)
		if err != nil {
			t.Fatal(err)
		}
		if got.State == download.StateStalled {
			t.Fatalf("braked download stalled: %+v", got)
		}
		if got.Detail == "waiting for the disk" {
			sawWaiting = true
			if got.State != download.StateActive {
				t.Errorf("waiting for the disk with state %v", got.State)
			}
		}
		if !paused && l.Braked() {
			if err := l.Pause(ctx, ph); err != nil {
				t.Fatal(err)
			}
			if pen, err = l.find("test", ph); err != nil {
				t.Fatal(err)
			}
			paused, readAtPause = true, read()
		}
		if got.Progress == 1 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Logf("brake on %d times, dirty at most %d MiB (cap %d MiB, the disk's own limit %d MiB)",
		l.BrakeTightens(), maxDirty>>20, capBytes>>20, d.limit>>20)
	if n := l.BrakeTightens(); n < 2 {
		t.Errorf("brake on %d times, want several", n)
	}
	if !sawWaiting {
		t.Error("never seen waiting for the disk")
	}
	if maxDirty > 3*capBytes {
		t.Errorf("dirty data up to %d MiB, over three times the cap of %d MiB", maxDirty>>20, capBytes>>20)
	}
	if !paused {
		t.Fatal("the brake was never seen on, to pause the other torrent")
	}
	// The brake lets go at the end (the data written back): the paused one
	// stays paused, and gets no more data from its seeder.
	for deadline := time.Now().Add(10 * time.Second); l.Braked() && time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
	}
	if l.Braked() {
		t.Fatal("the brake still on 10 s after the download")
	}
	// Its connection may be gone while it was stopped: the seeder found
	// again by a tracker, so that a torrent let through would download.
	pen.t.AddPeers([]torrent.PeerInfo{{Addr: torrent.StringAddr(peerAddr(t, s)), Source: torrent.PeerSourceTracker}})
	before := read()
	time.Sleep(2 * time.Second)
	p, err := l.Get(ctx, ph)
	if err != nil {
		t.Fatal(err)
	}
	// What was in flight at the pause still arrives: the requests sent and
	// what the sockets held. It is memory the brake has to bound; on a
	// machine whose receive buffers grow to 32 MiB (tcp_rmem) it was seen
	// at 9-10 MiB, so the bound is the cap of the brake, not less.
	const inFlightMax = 16 << 20
	inFlight := read() - readAtPause
	t.Logf("the paused one: %v, progress %.3f; in flight at the pause: %d KiB (at most %d KiB)", p.State, p.Progress, inFlight>>10, inFlightMax>>10)
	if p.State != download.StatePaused || read() != before || inFlight > inFlightMax {
		t.Errorf("paused while braked, after the brake let go: %v, %d KiB received after the pause, %d in the last 2 s",
			p.State, (read()-readAtPause)>>10, (read()-before)>>10)
	}
}

// A disk that keeps up never puts the brake on.
func TestBrakeFastDisk(t *testing.T) {
	s, _, hs := seeder(t, "Veloce", map[string]int{"": 48 << 20})
	cfg := testConfig(t)
	cfg.DownloadLimit = 32 << 20
	l := newEngine(t, cfg)
	if err := l.Add(context.Background(), download.AddOptions{URLs: []string{magnetTo(hs.V1, "Veloce", peerAddr(t, s))}}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, l, hs.V1, 60*time.Second, func(tor download.Torrent) bool { return tor.Progress == 1 })
	if n := l.BrakeTightens(); n != 0 {
		t.Errorf("brake on %d times with a disk that keeps up", n)
	}
}
