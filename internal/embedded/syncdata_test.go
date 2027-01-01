package embedded

import (
	"context"
	"math/rand/v2"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unsafe"

	"github.com/anacrolix/torrent"

	"github.com/manuwazhere/eminenza/internal/download"
)

// libData reads what the library allows of the data of a torrent, in and
// out: its own flags (dataDownloadDisallowed, dataUploadDisallowed), which
// it does not make public, read with reflect. Only for the tests, with
// nothing changing them meanwhile; a library that renames them makes it
// panic.
func libData(t *torrent.Torrent) (down, up bool) {
	v := reflect.ValueOf(t).Elem()
	state := v.FieldByName("dataDownloadDisallowed").FieldByName("state")
	disDown := (*atomic.Bool)(unsafe.Pointer(state.UnsafeAddr())).Load()
	disUp := *(*bool)(unsafe.Pointer(v.FieldByName("dataUploadDisallowed").UnsafeAddr()))
	return !disDown, !disUp
}

// noBrakeLoop keeps the brake's own loop from measuring during a test: the
// test puts the brake on and lets it go by hand.
func noBrakeLoop(t *testing.T) {
	old := brakeEvery
	brakeEvery = time.Hour
	t.Cleanup(func() { brakeEvery = old })
}

// hookOnce runs f once, in syncData between the decision and the calls to
// the library, for the first caller named why.
func hookOnce(t *testing.T, why string, f func()) {
	var once sync.Once
	h := func(w string) {
		if w == why {
			once.Do(f)
		}
	}
	testHookBeforeLibrary.Store(&h)
	t.Cleanup(func() { testHookBeforeLibrary.Store(nil) })
}

// racer runs act in its own goroutine and gives it time to do what it can
// before the caller goes on: with the old code it ran to the end there, so
// the caller's stale decision landed after it; with syncData it waits for
// budgetMu and decides after the caller.
func racer(act func()) {
	go act()
	time.Sleep(200 * time.Millisecond)
}

// downloading adds a torrent whose files are not on the disk and no peer
// has (it downloads nothing), and waits until it is downloading.
func downloading(t *testing.T, e *Engine, name string) (*entry, string) {
	t.Helper()
	data := makeTorrent(t, t.TempDir(), name, 64<<10, map[string]int{"": 1 << 20})
	hash := mustHashes(t, data).Primary()
	if err := e.Add(context.Background(), download.AddOptions{Files: []download.TorrentFile{{Data: data}}}); err != nil {
		t.Fatal(err)
	}
	// Shown as downloading already while whenInfo makes its pieces known
	// (no file on the disk): its end is waited for too, or a Recheck would
	// wait for its end (inWhenInfo, message 070, D46).
	waitFor(t, e, hash, 10*time.Second, func(tor download.Torrent) bool {
		on, _ := inWhenInfo(t, e, hash)
		return tor.Detail == "downloading" && !on
	})
	en, err := e.findAny(hash)
	if err != nil {
		t.Fatal(err)
	}
	return en, hash
}

// stopped fails the test unless the library lets no data of the torrent in
// nor out.
func stopped(t *testing.T, en *entry, what string) {
	t.Helper()
	if down, up := libData(en.t); down || up {
		t.Errorf("%s: the library lets the data in %v, out %v; want both stopped", what, down, up)
	}
}

// A Pause given while the brake lets go (R1.5 of the review of 15
// November): before c, letGo decided on the flags it read, the Pause
// disallowed the data meanwhile, and letGo's Allow came after: a torrent
// paused with its data let through.
func TestPauseWhileTheBrakeLetsGo(t *testing.T) {
	noBrakeLoop(t)
	e := newEngine(t, testConfig(t))
	ctx := context.Background()
	en, hash := downloading(t, e, "Film")
	e.tighten()
	if down, _ := libData(en.t); down {
		t.Fatal("the brake on: the data still let in")
	}
	paused := make(chan error, 1)
	hookOnce(t, "let go", func() { racer(func() { paused <- e.Pause(ctx, hash) }) })
	e.letGo()
	if err := <-paused; err != nil {
		t.Fatal(err)
	}
	stopped(t, en, "paused while the brake let go")
}

// A Pause given while the seeding starts again under the maximum ratio
// (the variant of R1.5 on the upload): before c, applySeedMax read the
// flags, the Pause stopped the upload meanwhile, and its Allow came after.
func TestPauseWhileSeedingStartsAgain(t *testing.T) {
	e := newEngine(t, testConfig(t))
	release := make(chan struct{})
	block := func() { <-release }
	e.cfg.hooks.sample.Store(&block) // the sampler would apply the maximum on its own
	t.Cleanup(func() { e.cfg.hooks.sample.Store(nil); close(release) })
	ctx := context.Background()
	en, hash := downloading(t, e, "Film")
	e.applySeedMax(en, true)
	if _, up := libData(en.t); up {
		t.Fatal("at the maximum ratio: the upload still let out")
	}
	paused := make(chan error, 1)
	hookOnce(t, "seed max", func() { racer(func() { paused <- e.Pause(ctx, hash) }) })
	e.applySeedMax(en, false)
	if err := <-paused; err != nil {
		t.Fatal(err)
	}
	stopped(t, en, "paused while its seeding started again")
}

// The brake letting go while a magnet is refused for its metadata (R1.5,
// the invalid torrent): before c, the refusal disallowed the data first and
// set its flag after, and letGo, between the two, let them through.
func TestBrakeLetsGoWhileATorrentIsRefused(t *testing.T) {
	noBrakeLoop(t)
	info := v1Files("Film", []string{"X", "..", "Y", "f"}, []string{"ok.nfo"})
	addr, hash := librarySeeder(t, info)
	e := newEngine(t, testConfig(t))
	ctx := context.Background()
	// No peer yet: its metadata cannot come before the brake holds it.
	if err := e.Add(ctx, download.AddOptions{URLs: []string{"magnet:?xt=urn:btih:" + hash + "&dn=Film"}}); err != nil {
		t.Fatal(err)
	}
	en, err := e.findAny(hash)
	if err != nil {
		t.Fatal(err)
	}
	e.tighten()
	e.mu.Lock()
	held := en.brakeHeld
	e.mu.Unlock()
	if !held {
		t.Fatal("the magnet is not held by the brake")
	}
	let := make(chan struct{})
	hookOnce(t, "invalid", func() { racer(func() { e.letGo(); close(let) }) })
	en.t.AddPeers(directPeers([]string{addr}))
	waitFor(t, e, hash, 20*time.Second, func(tor download.Torrent) bool { return tor.Invalid })
	<-let
	// whenInfo may not be past its last syncData («judged»), which writes the
	// flags read here: it does so under budgetMu.
	e.budgetMu.Lock()
	defer e.budgetMu.Unlock()
	stopped(t, en, "refused while the brake let go")
}

// A check again of a torrent stopped for a missing file fetches nothing:
// its data stay stopped for the whole check, whoever tells the library
// meanwhile (checkHeld), and after it when the data are still missing.
func TestRecheckOfAStoppedTorrentKeepsItsDataStopped(t *testing.T) {
	rec := recordLog(t)
	old := filesCheckEvery.Load()
	filesCheckEvery.Store(0)
	t.Cleanup(func() { filesCheckEvery.Store(old) })
	cfg := testConfig(t)
	data := makeTorrent(t, cfg.DownloadDir, "Film", 64<<10, map[string]int{"": 1 << 20})
	hash := mustHashes(t, data).Primary()
	e := newEngine(t, cfg)
	ctx := context.Background()
	if err := e.Add(ctx, download.AddOptions{Files: []download.TorrentFile{{Data: data}}}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, e, hash, 10*time.Second, func(tor download.Torrent) bool { return tor.Detail == "seeding" })
	if err := os.Remove(filepath.Join(cfg.DownloadDir, "Film")); err != nil {
		t.Fatal(err)
	}
	waitFor(t, e, hash, 10*time.Second, func(tor download.Torrent) bool { return tor.Detail == "missing files" })
	en, err := e.findAny(hash)
	if err != nil {
		t.Fatal(err)
	}
	stopped(t, en, "a file missing")
	during := make(chan [2]bool, 1)
	h := func(afterRead bool) {
		if afterRead {
			return
		}
		e.syncData(en, "test") // someone tells the library during the check
		down, up := libData(en.t)
		during <- [2]bool{down, up}
	}
	testHookVerifySettled.Store(&h)
	t.Cleanup(func() { testHookVerifySettled.Store(nil) })
	if err := e.Recheck(ctx, hash); err != nil {
		t.Fatal(err)
	}
	if d := <-during; d[0] || d[1] {
		t.Errorf("during the check: the library lets the data in %v, out %v; want both stopped", d[0], d[1])
	}
	waitFor(t, e, hash, 10*time.Second, func(tor download.Torrent) bool { return tor.Detail == "missing files" })
	// The state shows before verify is done: its last syncData («check end»)
	// may still write the flags the test reads without the lock of the
	// library. The line after it says verify is past it.
	waitWarn(t, rec, "embedded: torrent checked again, data still missing: it stays stopped")
	stopped(t, en, "checked again, the data still missing")
}

// Pause, Resume, the brake, the queue and its size, run together in a
// random order: at the end the library lets through the data of every
// torrent exactly as its flags want, with no deadlock and no race for
// -race. It checks the final state only: a decision on old flags shows
// here only if it is the last call to the library for that torrent, and
// any later operation corrects it, so this test passes also without the
// serialisation of syncData under budgetMu (review of c, message 044,
// finding 1). The order of the decisions is defended by
// TestPauseWhileTheBrakeLetsGo and TestPauseWhileSeedingStartsAgain. The
// short wait between each decision and its calls to the library mixes the
// operations more.
func TestDataFollowTheFlags(t *testing.T) {
	noBrakeLoop(t)
	e := newEngine(t, testConfig(t))
	ctx := context.Background()
	wait := func(string) { time.Sleep(time.Millisecond) }
	testHookBeforeLibrary.Store(&wait)
	t.Cleanup(func() { testHookBeforeLibrary.Store(nil) })
	var ens []*entry
	var hashes []string
	for _, name := range []string{"A", "B", "C", "D"} {
		en, h := downloading(t, e, name)
		ens, hashes = append(ens, en), append(hashes, h)
	}
	var wg sync.WaitGroup
	for g := range 6 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r := rand.New(rand.NewPCG(uint64(g), 7))
			for range 150 {
				h := hashes[r.IntN(len(hashes))]
				var err error
				switch r.IntN(6) {
				case 0:
					err = e.Pause(ctx, h)
				case 1:
					err = e.Resume(ctx, h)
				case 2:
					e.tighten()
				case 3:
					e.letGo()
				case 4:
					e.applyBudget()
				case 5:
					err = e.SetMaxActive(ctx, r.IntN(3))
				}
				if err != nil {
					t.Error(err)
				}
			}
		}()
	}
	wg.Wait()
	testHookBeforeLibrary.Store(nil)
	for i, en := range ens {
		e.mu.Lock()
		down, up := en.wantDown(), en.wantUp()
		e.mu.Unlock()
		if gd, gu := libData(en.t); gd != down || gu != up {
			t.Errorf("torrent %d: the library lets the data in %v, out %v; its flags want %v, %v", i, gd, gu, down, up)
		}
	}
}

// whenChecked runs f once in a check again, after the check and before
// what it found is read: the torrent is still being checked.
func whenChecked(t *testing.T, f func()) {
	var once sync.Once
	h := func(afterRead bool) {
		if !afterRead {
			once.Do(f)
		}
	}
	testHookVerifySettled.Store(&h)
	t.Cleanup(func() { testHookVerifySettled.Store(nil) })
}

// checkOver waits for the end of a check again of the torrent.
func checkOver(t *testing.T, e *Engine, en *entry) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		e.mu.Lock()
		v := en.verifying
		e.mu.Unlock()
		if !v {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("the check again did not end")
}

// letIn fails the test unless the library lets the data of the torrent in
// and out.
func letIn(t *testing.T, en *entry, what string) {
	t.Helper()
	if down, up := libData(en.t); !down || !up {
		t.Errorf("%s: the library lets the data in %v, out %v; want both let through", what, down, up)
	}
}

// «Scarica di nuovo» with the brake on, and the brake letting go during
// the check (R1.3 of the review of 15 November): before c, letGo skipped
// a torrent being checked and the end of the check gave nothing back, so
// its data stayed stopped for good, neither paused nor braked.
func TestRedownloadWhileBrakedGetsItsDataAfterTheCheck(t *testing.T) {
	noBrakeLoop(t)
	old := filesCheckEvery.Load()
	filesCheckEvery.Store(0)
	t.Cleanup(func() { filesCheckEvery.Store(old) })
	cfg := testConfig(t)
	data := makeTorrent(t, cfg.DownloadDir, "Film", 64<<10, map[string]int{"": 1 << 20})
	hash := mustHashes(t, data).Primary()
	e := newEngine(t, cfg)
	ctx := context.Background()
	if err := e.Add(ctx, download.AddOptions{Files: []download.TorrentFile{{Data: data}}}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, e, hash, 10*time.Second, func(tor download.Torrent) bool { return tor.Detail == "seeding" })
	if err := os.Remove(filepath.Join(cfg.DownloadDir, "Film")); err != nil {
		t.Fatal(err)
	}
	waitFor(t, e, hash, 10*time.Second, func(tor download.Torrent) bool { return tor.Detail == "missing files" })
	en, err := e.findAny(hash)
	if err != nil {
		t.Fatal(err)
	}
	e.tighten()
	var heldDuring atomic.Bool
	whenChecked(t, func() {
		down, _ := libData(en.t)
		heldDuring.Store(!down)
		e.letGo()
	})
	if err := e.Redownload(ctx, hash); err != nil {
		t.Fatal(err)
	}
	checkOver(t, e, en)
	if !heldDuring.Load() {
		t.Error("the brake did not hold its data during the check")
	}
	letIn(t, en, "downloaded again, the brake let go during the check")
}

// «Ricontrolla» of a download held by the brake, and the brake letting go
// during the check (R1.3): before c its data stayed stopped for good.
func TestRecheckWhileBrakedGetsItsDataAfterTheCheck(t *testing.T) {
	noBrakeLoop(t)
	e := newEngine(t, testConfig(t))
	ctx := context.Background()
	en, hash := downloading(t, e, "Film")
	e.tighten()
	stoppedIn(t, en, "the brake on")
	var heldDuring atomic.Bool
	whenChecked(t, func() {
		down, _ := libData(en.t)
		heldDuring.Store(!down)
		e.letGo()
	})
	if err := e.Recheck(ctx, hash); err != nil {
		t.Fatal(err)
	}
	checkOver(t, e, en)
	if !heldDuring.Load() {
		t.Error("the brake did not hold its data during the check")
	}
	letIn(t, en, "checked again, the brake let go during the check")
}

// stoppedIn fails the test unless the library lets no data of the torrent
// in.
func stoppedIn(t *testing.T, en *entry, what string) {
	t.Helper()
	if down, _ := libData(en.t); down {
		t.Fatalf("%s: the library still lets the data in", what)
	}
}

// The brake holds every torrent that fetches data (R1.2 of the review of
// 15 November): before c it held only the ones that count for the queue,
// so not one complete before that downloads again, nor one being checked
// again.
func TestBrakeHoldsWhoeverFetches(t *testing.T) {
	noBrakeLoop(t)
	e := newEngine(t, testConfig(t))
	for _, c := range []struct {
		name string
		set  func(en *entry)
	}{
		{"complete before", func(en *entry) { en.complete = time.Now() }},
		{"checked again", func(en *entry) { en.verifying = true }},
	} {
		en, _ := downloading(t, e, c.name)
		e.mu.Lock()
		c.set(en)
		full := en.full
		e.mu.Unlock()
		if full {
			t.Fatalf("%s: complete now, want downloading", c.name)
		}
		e.tighten()
		e.mu.Lock()
		held := en.brakeHeld
		en.verifying = false
		e.mu.Unlock()
		if !held {
			t.Errorf("%s: not held by the brake", c.name)
		}
		if down, _ := libData(en.t); down {
			t.Errorf("%s: the brake on, the library still lets the data in", c.name)
		}
		e.letGo()
	}
}

// A torrent complete before, its file deleted and downloaded again, gets no
// data while the brake is on, and completes once it lets go (R1.2): before
// c the brake skipped it (it no longer counts for the queue) and it went on
// downloading. The test waits twice, for two things found writing it: full
// may be a second old (the sampler's), so the brake may hold the torrent at
// its next round; and the blocks already in the buffers of the connection
// come after the requests are cancelled.
func TestBrakeHoldsADownloadAgain(t *testing.T) {
	const capBytes = 16 << 20
	smallBrake(t, capBytes)
	var pressure atomic.Int64 // what the brake measures outside the heap
	old := outsideHeap
	outsideHeap = func() (int64, bool) { return pressure.Load(), true }
	t.Cleanup(func() { outsideHeap = old })
	oldFiles := filesCheckEvery.Load()
	filesCheckEvery.Store(0)
	t.Cleanup(func() { filesCheckEvery.Store(oldFiles) })
	s, _, hs := seeder(t, "Film", map[string]int{"": 32 << 20})
	cfg := testConfig(t)
	cfg.DownloadLimit = 4 << 20 // 8 s for the whole file: the brake comes in the middle
	l := newEngine(t, cfg)
	ctx := context.Background()
	if err := l.Add(ctx, download.AddOptions{URLs: []string{magnetTo(hs.V1, "Film", peerAddr(t, s))}}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, l, hs.V1, 30*time.Second, func(tor download.Torrent) bool { return tor.Progress == 1 })
	en, err := l.findAny(hs.V1)
	if err != nil {
		t.Fatal(err)
	}
	waitComplete := func() {
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			l.mu.Lock()
			done := !en.complete.IsZero()
			l.mu.Unlock()
			if done {
				return
			}
			time.Sleep(50 * time.Millisecond)
		}
		t.Fatal("not noted complete")
	}
	waitComplete()
	if err := os.Remove(filepath.Join(cfg.DownloadDir, "Film")); err != nil {
		t.Fatal(err)
	}
	waitFor(t, l, hs.V1, 10*time.Second, func(tor download.Torrent) bool { return tor.Detail == "missing files" })
	if err := l.Redownload(ctx, hs.V1); err != nil {
		t.Fatal(err)
	}
	// Complete, the two dropped each other; no tracker nor DHT here: the
	// seeder again once the check is over.
	checkOver(t, l, en)
	en.t.AddPeers(directPeers([]string{peerAddr(t, s)}))
	read := func() int64 { st := en.t.Stats(); return st.BytesReadUsefulData.Int64() }
	start := read()
	deadline := time.Now().Add(10 * time.Second)
	for read() < start+(1<<20) {
		if time.Now().After(deadline) {
			got, _ := l.Get(ctx, hs.V1)
			d, u := libData(en.t)
			t.Fatalf("not downloading again: %+v; data in %v out %v; braked %v; read %d from %d", got, d, u, l.Braked(), read(), start)
		}
		time.Sleep(50 * time.Millisecond)
	}
	pressure.Store(2 * capBytes) // the disk falls behind: the brake goes on
	deadline = time.Now().Add(5 * time.Second)
	for !l.Braked() {
		if time.Now().After(deadline) {
			t.Fatal("the brake did not go on")
		}
		time.Sleep(20 * time.Millisecond)
	}
	// full is the sampler's, every second: the brake, at each round while it
	// is on, holds the torrent once it is no longer complete there.
	deadline = time.Now().Add(5 * time.Second)
	for {
		if down, _ := libData(en.t); !down {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the brake on, the library still lets the data in")
		}
		time.Sleep(20 * time.Millisecond)
	}
	// The blocks already sent before the requests were cancelled (in the
	// buffers of the connection) are read at the speed of the limit: they
	// come first, until nothing comes for half a second.
	deadline = time.Now().Add(5 * time.Second)
	for last := read(); ; {
		time.Sleep(500 * time.Millisecond)
		now := read()
		if now == last {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("data still coming with the brake on: %d bytes in the last half second", now-last)
		}
		last = now
	}
	held := read()
	time.Sleep(2 * time.Second)
	if got := read(); got > held {
		t.Errorf("%d bytes came with the brake on, want none", got-held)
	}
	pressure.Store(0)
	waitFor(t, l, hs.V1, 30*time.Second, func(tor download.Torrent) bool {
		return tor.Progress == 1 && tor.State != download.StateSettling
	})
}
