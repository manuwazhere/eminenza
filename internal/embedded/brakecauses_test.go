package embedded

import (
	"context"
	"runtime"
	"runtime/metrics"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	g "github.com/anacrolix/generics"
	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/metainfo"
	"github.com/anacrolix/torrent/storage"

	"github.com/manuwazhere/eminenza/internal/download"
)

// The caps of the checks and of the memory: 30 s of the speed between 256
// MiB and 4 GiB; 70% of the limit found, off with none.
func TestChecksAndMemoryCaps(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		speed float64
		want  int64
	}{
		{0, 256 << 20},
		{1_000_000, 256 << 20},
		{118_000_000, 3_540_000_000},
		{295_000_000, 4 << 30},
	} {
		if got := checksCap(c.speed); got != c.want {
			t.Errorf("checksCap(%.0f) = %d, want %d", c.speed, got, c.want)
		}
	}
	for _, c := range []struct{ limit, want int64 }{
		{0, 0},
		{-1, 0},
		{1 << 30, 751619276},
		{512 << 20, 375809638},
	} {
		if got := memoryCap(c.limit); got != c.want {
			t.Errorf("memoryCap(%d) = %d, want %d", c.limit, got, c.want)
		}
	}
}

// The verdict of the brake: each cause over its cap puts it on, with its
// reason; on, it stays while a cause is at half of its cap or more; the
// memory is Go's plus the outside; with no limit found the memory is no
// cause.
func TestBrakeVerdict(t *testing.T) {
	t.Parallel()
	caps := brakeCaps{disk: 100, memory: 1000, checks: 400}
	for _, c := range []struct {
		name   string
		m      brakeMeasure
		caps   brakeCaps
		braked bool
		on     bool
		reason BrakeReason
	}{
		{"all under", brakeMeasure{outside: 100, held: 800, backlog: 400}, caps, false, false, ""},
		{"disk over", brakeMeasure{outside: 101}, caps, false, true, BrakeDisk},
		{"memory over: Go's and the outside", brakeMeasure{outside: 90, held: 911}, caps, false, true, BrakeMemory},
		{"checks over", brakeMeasure{backlog: 401}, caps, false, true, BrakeChecks},
		{"two over: the one furthest", brakeMeasure{outside: 150, backlog: 1000}, caps, false, true, BrakeChecks},
		{"on, one at half", brakeMeasure{backlog: 200}, caps, true, true, BrakeChecks},
		{"on, the nearest is the reason", brakeMeasure{outside: 50, backlog: 300}, caps, true, true, BrakeChecks},
		{"on, all under half", brakeMeasure{outside: 49, held: 400, backlog: 199}, caps, true, false, ""},
		{"no limit: no memory cause", brakeMeasure{held: 1 << 40}, brakeCaps{disk: 100, checks: 400}, false, false, ""},
		{"no limit, on: the memory does not hold it", brakeMeasure{held: 1 << 40, outside: 49}, brakeCaps{disk: 100, checks: 400}, true, false, ""},
	} {
		on, reason := brakeVerdict(c.m, c.caps, c.braked)
		if on != c.on || reason != c.reason {
			t.Errorf("%s: %v %q, want %v %q", c.name, on, reason, c.on, c.reason)
		}
	}
}

// The case of 7 December (the server, 1 GiB, 1G, NVMe on ZFS): a backlog of the
// checks of 255 MiB, 1.5 MiB of socket buffers, Go holding 140 MiB, the data
// at 118 MB/s. The old brake summed the backlog with the rest, over its cap
// of 256 MiB, and braked 11 times in 2 minutes; now no cause is over its
// cap.
func TestBrakeCaseOf7December(t *testing.T) {
	t.Parallel()
	const limit, speed = 1 << 30, 118_000_000
	c := brakeCaps{disk: brakeCap(speed, limit), memory: memoryCap(limit), checks: checksCap(speed)}
	m := brakeMeasure{outside: 3 << 19, held: 140 << 20, backlog: 255 << 20} // the log said 1 and 255 MiB, rounded
	if on, reason := brakeVerdict(m, c, false); on {
		t.Errorf("the brake on (%s) in the case of 7 December, caps %+v", reason, c)
	}
	// And the backlog at the end of an ISO of 6 GiB with 2 checks at once
	// (outcome 346: ~0.9 GiB) neither.
	m.backlog = 900 << 20
	if on, reason := brakeVerdict(m, c, false); on {
		t.Errorf("the brake on (%s) with 900 MiB of backlog at 118 MB/s, caps %+v", reason, c)
	}
}

// quietBrake makes the brake loop of the engines started after it never
// tick: the test runs brakeStep itself.
func quietBrake(t *testing.T) {
	old := brakeEvery
	brakeEvery = time.Hour
	t.Cleanup(func() { brakeEvery = old })
}

// fakeMemory makes outsideHeap and heldMemory return what the test sets.
func fakeMemory(t *testing.T) (outside, held *atomic.Int64) {
	outside, held = new(atomic.Int64), new(atomic.Int64)
	oldO, oldH := outsideHeap, heldMemory
	outsideHeap = func() (int64, bool) { return outside.Load(), true }
	heldMemory = held.Load
	t.Cleanup(func() { outsideHeap, heldMemory = oldO, oldH })
	return outside, held
}

// The memory near its cap puts the brake on with the reason memory, in the
// line of the log and in BrakeReason, and lets it go under half; the line
// tells every cause with its cap.
func TestBrakeMemoryCause(t *testing.T) {
	quietBrake(t)
	_, held := fakeMemory(t)
	rec := recordLog(t)
	e := newEngine(t, testConfig(t))
	e.memLimit.Store(1 << 30)
	var b brakeState
	now := time.Now()
	held.Store(800 << 20)
	e.brakeStep(&b, now)
	if !e.Braked() || e.BrakeReason() != BrakeMemory {
		t.Fatalf("Go holding 800 MiB of 1 GiB: braked %v, reason %q", e.Braked(), e.BrakeReason())
	}
	var line *int
	rec.mu.Lock()
	for i, r := range rec.recs {
		if r.Message == "embedded: brake on: the memory is near its cap" {
			line = &i
		}
	}
	if line == nil {
		rec.mu.Unlock()
		t.Fatalf("no line of the brake on for the memory: %v", rec.messages())
	}
	r := rec.recs[*line]
	rec.mu.Unlock()
	for k, want := range map[string]string{"reason": "memory", "held_mib": "800", "held_cap_mib": "717", "sock_dirty_mib": "0",
		"sock_dirty_cap_mib": "64", "backlog_mib": "0", "backlog_cap_mib": "256", "checks_mib_s": "0"} {
		if got := recAttr(r, k); got != want {
			t.Errorf("%s = %q, want %s", k, got, want)
		}
	}
	held.Store(400 << 20) // over half of the cap (358 MiB)
	e.brakeStep(&b, now.Add(time.Second))
	if !e.Braked() {
		t.Fatal("let go with the memory over half of its cap")
	}
	held.Store(300 << 20)
	e.brakeStep(&b, now.Add(2*time.Second))
	if e.Braked() || e.BrakeReason() != "" {
		t.Fatalf("the memory under half of its cap: braked %v, reason %q", e.Braked(), e.BrakeReason())
	}
	// With no limit found the memory is no cause.
	e.memLimit.Store(0)
	held.Store(1 << 40)
	e.brakeStep(&b, now.Add(3*time.Second))
	if e.Braked() {
		t.Fatal("braked for the memory with no limit found")
	}
}

// The checks of the pieces downloaded are counted (checks_mib_s of the
// lines of the brake and of the memory): all of a download once it is
// complete, nothing for the pieces checked at the add.
func TestChecksCounted(t *testing.T) {
	const size = 16 << 20
	s, _, hs := seeder(t, "Contati", map[string]int{"": size})
	if n := s.checked.Load(); n != 0 {
		t.Errorf("the seeder counted %d bytes checked at the add", n)
	}
	l := newEngine(t, testConfig(t))
	if err := l.Add(context.Background(), download.AddOptions{URLs: []string{magnetTo(hs.V1, "Contati", peerAddr(t, s))}}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, l, hs.V1, 30*time.Second, func(tor download.Torrent) bool { return tor.Progress == 1 })
	deadline := time.Now().Add(5 * time.Second)
	for l.checked.Load() < size && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if n := l.checked.Load(); n != size {
		t.Errorf("%d bytes counted checked, want %d", n, size)
	}
	if got := checksRate(30<<20, 2*time.Second); got != 15 {
		t.Errorf("checksRate = %v, want 15", got)
	}
}

// The engine sets how many pieces are checked at once.
func TestPieceHashersSet(t *testing.T) {
	var perTorrent, all int
	e, err := newEngineWith(testConfig(t), time.Now, func(tc *torrent.ClientConfig) {
		testLibConfig(tc)
		perTorrent, all = tc.PieceHashersPerTorrent, tc.MaxActivePieceHashers
	})
	if err != nil {
		t.Fatal(err)
	}
	track(t, e)
	t.Cleanup(func() { e.Close() })
	if perTorrent != hashersPerTorrent || all != max(hashersAtLeast, runtime.NumCPU()) || all < perTorrent {
		t.Errorf("hashers %d per torrent and %d in all, want %d and max(%d, %d)", perTorrent, all, hashersPerTorrent, hashersAtLeast, runtime.NumCPU())
	}
}

// slowWrites is a storage that writes at speed bytes per second, one write
// at a time, and dirties no page: the model of a slow disk on ZFS, whose
// dirty data are not the cgroup's.
type slowWrites struct {
	inner   storage.ClientImpl
	speed   int64
	mu      sync.Mutex
	written atomic.Int64
}

type slowWritePiece struct {
	storage.PieceImpl
	d *slowWrites
}

func (p *slowWritePiece) WriteAt(b []byte, off int64) (int, error) {
	p.d.mu.Lock()
	time.Sleep(time.Duration(int64(len(b)) * int64(time.Second) / p.d.speed))
	p.d.mu.Unlock()
	n, err := p.PieceImpl.WriteAt(b, off)
	p.d.written.Add(int64(n))
	return n, err
}

func (d *slowWrites) OpenTorrent(ctx context.Context, info *metainfo.Info, ih metainfo.Hash) (storage.TorrentImpl, error) {
	t, err := d.inner.OpenTorrent(ctx, info, ih)
	if err != nil {
		return t, err
	}
	if piece := t.Piece; piece != nil {
		t.Piece = func(p metainfo.Piece) storage.PieceImpl { return &slowWritePiece{piece(p), d} }
	}
	if piece := t.PieceWithHash; piece != nil {
		t.PieceWithHash = func(p metainfo.Piece, h g.Option[[]byte]) storage.PieceImpl { return &slowWritePiece{piece(p, h), d} }
	}
	return t, nil
}

// A disk slower than the network that dirties no page (ZFS: outcome 348),
// with the brake off: what is received waits in the socket buffers, not in
// the heap. The library writes each block in the read loop of its
// connection (readLoopState.writeChunks): while the write waits the
// connection reads nothing more, the receive buffer fills, TCP stops the
// sender. So what the engine received is what it wrote, within a batch per
// connection, the backlog of the checks stays small and the live heap does
// not grow with the data.
//
// It holds as long as the library writes in the read loop. A version that
// queued the blocks to write in the heap would make the received run ahead
// of the written, and this test fail: then the memory, not TCP, would have
// to stop the data on ZFS (the cause memory of the brake, message 347).
func TestSlowDiskWithoutDirtyPages(t *testing.T) {
	quietBrake(t) // the brake off: it never measures
	const size, speed = 96 << 20, 16_000_000
	s, _, hs := seeder(t, "Lento", map[string]int{"": size})
	d := &slowWrites{speed: speed}
	l, err := newEngineWith(testConfig(t), time.Now, func(tc *torrent.ClientConfig) {
		testLibConfig(tc)
		d.inner = tc.DefaultStorage
		tc.DefaultStorage = d
	})
	if err != nil {
		t.Fatal(err)
	}
	track(t, l)
	t.Cleanup(func() { l.Close() })
	live := []metrics.Sample{{Name: "/gc/heap/live:bytes"}}
	heapLive := func() int64 {
		runtime.GC()
		metrics.Read(live)
		return int64(live[0].Value.Uint64())
	}
	base := heapLive()
	ctx := context.Background()
	if err := l.Add(ctx, download.AddOptions{URLs: []string{magnetTo(hs.V1, "Lento", peerAddr(t, s))}}); err != nil {
		t.Fatal(err)
	}
	var en *entry
	for deadline := time.Now().Add(10 * time.Second); en == nil; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the torrent not found in 10 s")
		}
		if found, err := l.find("test", hs.V1); err == nil && found.t != nil {
			en = found
		}
	}
	received := func() int64 { st := en.t.Stats(); return st.BytesReadData.Int64() }
	var ahead, backlog, grown int64
	lastGC := time.Now()
	for deadline := time.Now().Add(60 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("not complete in 60 s: received %d MiB, written %d MiB", received()>>20, d.written.Load()>>20)
		}
		ahead = max(ahead, received()-d.written.Load())
		backlog = max(backlog, checkBacklog(en.t))
		if time.Since(lastGC) >= 500*time.Millisecond {
			grown = max(grown, heapLive()-base)
			lastGC = time.Now()
		}
		if en.t.BytesMissing() == 0 && d.written.Load() >= size {
			break
		}
	}
	t.Logf("received ahead of written by %d KiB at most, backlog of the checks %d KiB at most, live heap grown %d MiB at most",
		ahead>>10, backlog>>10, grown>>20)
	if n := l.BrakeTightens(); n != 0 {
		t.Errorf("the brake on %d times, want off", n)
	}
	if ahead > 8<<20 {
		t.Errorf("received ahead of written by %d MiB: the blocks wait in the heap, not in the sockets", ahead>>20)
	}
	if backlog > 16<<20 {
		t.Errorf("backlog of the checks up to %d MiB", backlog>>20)
	}
	if grown > 32<<20 {
		t.Errorf("live heap grown by %d MiB with a file of %d MiB", grown>>20, size>>20)
	}
}

// A torrent held by the brake tells why: the disk (also for a reason not
// known, as before the reasons), the checks, the memory.
func TestDecideStateBrakedReason(t *testing.T) {
	t.Parallel()
	old := 10 * time.Hour
	for reason, want := range map[BrakeReason]string{
		"": "waiting for the disk", BrakeDisk: "waiting for the disk",
		BrakeChecks: "waiting for the checks", BrakeMemory: "waiting for memory",
	} {
		in := stateInput{braked: true, brakeReason: reason, onDisk: true, done: 10, size: 1000, sinceActivity: old, sinceAdded: old}
		if got, detail := decideState(in); got != download.StateActive || detail != want {
			t.Errorf("braked for %q: %v (%s), want active (%s)", reason, got, detail, want)
		}
	}
}

// LastBrakeReason stays after the brake let go (the page shows the mark
// for 45 s more); BrakeReason is "" once off.
func TestLastBrakeReason(t *testing.T) {
	quietBrake(t)
	_, held := fakeMemory(t)
	e := newEngine(t, testConfig(t))
	if r := e.LastBrakeReason(); r != "" {
		t.Errorf("never braked: last reason %q", r)
	}
	e.memLimit.Store(1 << 30)
	var b brakeState
	held.Store(800 << 20)
	e.brakeStep(&b, time.Now())
	held.Store(0)
	e.brakeStep(&b, time.Now())
	if e.Braked() || e.BrakeReason() != "" || e.LastBrakeReason() != BrakeMemory {
		t.Errorf("after the brake for the memory let go: braked %v, reason %q, last %q", e.Braked(), e.BrakeReason(), e.LastBrakeReason())
	}
}
