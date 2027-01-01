package embedded

import (
	"math"
	"runtime"
	"runtime/metrics"
	"time"

	"github.com/anacrolix/torrent"
)

// The brake (session 4b, 14 November; three causes since block 4, 11
// December): when the data received are more than the machine keeps up
// with, the engine stops asking for pieces, and asks again once they went
// down. Without it, on a machine with 1 GiB and a disk slower than the network
// the memory went over the cap of the container: the socket buffers of
// the peers, the dirty pages of the files, and the smart ban of the
// library, which keeps a print of every block until its piece is checked.
//
// What it measures, every brakeEvery, and the three causes, each with its
// cap (brakeVerdict):
//
//   - the disk (BrakeDisk): the socket buffers and the dirty pages (and in
//     writeback) of the process's cgroup (outsideHeap). Its cap
//     (brakeCap): brakeSeconds of the speed at which the data reach the
//     storage, measured by the flusher while the brake is off (when the
//     disk is the bottleneck the writes wait, and that speed is the
//     disk's), between brakeMin and brakeMax, and never over
//     brakeLimitFraction of the limit of the memory found (memory.go).
//     Before the flusher measured a speed: the minimum. On ZFS the dirty
//     pages are not the cgroup's: there a slow disk fills the socket
//     buffers instead, as the library writes in the read loop of each
//     connection (TestSlowDiskWithoutDirtyPages), and they count here;
//   - the memory (BrakeMemory): what Go holds from the system (heldMemory)
//     plus outsideHeap, over memoryCapFraction of the limit found; with no
//     limit found, off. The last defence, for what the other two do not
//     see;
//   - the checks (BrakeChecks): the backlog of the checks, the bytes of the
//     pieces downloaded and waiting for their check (queued, being checked
//     or marked, their completion known: not the check of the pieces at
//     the add, nor a check again asked by hand). In memory it weighs
//     little (a print of the smart ban per block, ~8 KiB per MiB: outcome
//     346, already in heldMemory); its cap (checksCap) is wide, checksSeconds
//     of the speed measured, between checksMin and checksMax, so that the
//     checks do not stay too far behind the data.
//
// It brakes when a cause is over its cap, and lets go when every one is
// under half of its own. The reason is the cause furthest over (or, while
// braked, nearest to) its cap: in the log, and for the page (BrakeReason).
//
// Braked, every torrent that downloads has its download disallowed
// (brakeHeld): the requests are cancelled, the peers stop sending, the
// socket buffers empty; the connections stay. Let go, the data come back
// to the ones that nothing else stops (a pause, a missing file, a check
// again, the queue). A torrent braked is active, "waiting for the disk",
// never stalled: the time braked does not count for the stall.

// brakeEvery is how often the brake measures; brakeSeconds, brakeMin and
// brakeMax make the cap of the disk; brakeLimitFraction of the limit of
// the memory found is the most it may be. checksSeconds, checksMin and
// checksMax make the cap of the backlog of the checks; memoryCapFraction
// of the limit found, the cap of the memory. Variables: a test makes them
// small, or large.
var (
	brakeEvery         = 250 * time.Millisecond
	brakeSeconds       = 5.0
	brakeMin           = int64(64 << 20)
	brakeMax           = int64(512 << 20)
	brakeLimitFraction = 0.25
	checksSeconds      = 30.0
	checksMin          = int64(256 << 20)
	checksMax          = int64(4 << 30)
	memoryCapFraction  = 0.70
)

// brakeTellEvery: at most one line about the brake this often; the changes
// in between are counted on the next one.
const brakeTellEvery = time.Minute

// BrakeReason is why the brake is on: the cause over its cap.
type BrakeReason string

// The causes of the brake; "" when it is off.
const (
	BrakeDisk   BrakeReason = "disk"   // the disk writes slower than the data arrive
	BrakeMemory BrakeReason = "memory" // the memory is near its cap
	BrakeChecks BrakeReason = "checks" // the checks of the pieces are behind
)

// outsideHeap is the memory a disk slower than the network fills outside
// the heap: the socket buffers and the dirty pages, in writeback too, of
// the process's cgroup (memory.stat). ok false: not readable. A test
// replaces it.
var outsideHeap = func() (int64, bool) {
	st, err := cgroupStat(procRoot)
	if err != nil {
		return 0, false
	}
	return st["sock"] + st["file_dirty"] + st["file_writeback"], true
}

// heldMemory is the memory Go holds from the system: all of it but what it
// gave back (the go_held of the line of the memory). A test replaces it.
var heldMemory = func() int64 {
	s := []metrics.Sample{{Name: "/memory/classes/total:bytes"}, {Name: "/memory/classes/heap/released:bytes"}}
	metrics.Read(s)
	return int64(s[0].Value.Uint64() - s[1].Value.Uint64())
}

// brakeCap is the cap of the disk from the speed of the data to the
// storage (bytes per second, 0: not measured yet) and the limit of the
// memory found (0: none).
func brakeCap(speed float64, limit int64) int64 {
	c := min(max(int64(speed*brakeSeconds), brakeMin), brakeMax)
	if limit > 0 {
		c = min(c, int64(float64(limit)*brakeLimitFraction))
	}
	return c
}

// checksCap is the cap of the backlog of the checks from the speed of the
// data to the storage (0: not measured yet: the minimum).
func checksCap(speed float64) int64 {
	return min(max(int64(speed*checksSeconds), checksMin), checksMax)
}

// memoryCap is the cap of the memory from the limit found; 0 (none found):
// 0, the cause off.
func memoryCap(limit int64) int64 {
	if limit <= 0 {
		return 0
	}
	return int64(float64(limit) * memoryCapFraction)
}

// brakeMeasure is what the brake measures once: outsideHeap (0 when not
// readable), heldMemory and the backlog of the checks.
type brakeMeasure struct {
	outside, held, backlog int64
}

// brakeCaps are the caps of the three causes; memory 0: off.
type brakeCaps struct {
	disk, memory, checks int64
}

// brakeVerdict is the brake's decision from a measure, the caps and
// whether it is on: on when a cause is over its cap, or (already on) when
// one is still at half of its cap or more; the reason, the cause with the
// measure largest for its cap ("" when off; the first of disk, memory,
// checks for a tie).
func brakeVerdict(m brakeMeasure, c brakeCaps, braked bool) (on bool, reason BrakeReason) {
	type cause struct {
		reason        BrakeReason
		measure, cap_ int64
	}
	causes := []cause{{BrakeDisk, m.outside, c.disk}, {BrakeMemory, m.held + m.outside, c.memory}, {BrakeChecks, m.backlog, c.checks}}
	best := -1.0
	for _, k := range causes {
		if k.cap_ <= 0 {
			continue
		}
		over := k.measure > k.cap_
		if braked {
			over = k.measure >= k.cap_/2
		}
		on = on || over
		if r := float64(k.measure) / float64(k.cap_); r > best {
			best, reason = r, k.reason
		}
	}
	if !on {
		return false, ""
	}
	return true, reason
}

// brakeState is the state of brakeLoop.
type brakeState struct {
	gaugeTold bool      // outsideHeap not readable, told once
	told      time.Time // the last line
	changes   int       // tightened or let go since the last line
	// done is the pieces downloaded and checked good of each torrent at the
	// measure before (checkedBytes), to add what is new to e.checked.
	done map[*entry]int64
}

// brakeLoop measures and brakes every brakeEvery until the engine closes.
func (e *Engine) brakeLoop() {
	defer e.wg.Done()
	var b brakeState
	tick := time.NewTicker(brakeEvery)
	defer tick.Stop()
	for {
		select {
		case <-e.stop:
			return
		case <-tick.C:
		}
		e.brakeStep(&b, e.now())
	}
}

// checkBacklog is the bytes of the pieces of the torrent downloaded and
// waiting for their check: queued, being checked or marked, with their
// completion known (the check at the add has it unknown).
func checkBacklog(t *torrent.Torrent) int64 {
	info := infoOf(t)
	if info == nil {
		return 0
	}
	var n int64
	for _, r := range t.PieceStateRuns() {
		if r.Ok && !r.Complete && (r.QueuedForHash || r.Hashing || r.Marking) {
			n += int64(r.Length) * info.PieceLength
		}
	}
	return n
}

// checkedBytes is the bytes of the pieces of the torrent downloaded and
// checked good: they had data written by a peer (not the ones checked at
// the add, nor checked again by hand without new data).
func checkedBytes(t *torrent.Torrent) int64 {
	info := infoOf(t)
	if info == nil {
		return 0
	}
	st := t.Stats()
	return st.PiecesDirtiedGood.Int64() * info.PieceLength
}

// checksRate is the speed of the checks of the pieces downloaded, in MiB
// per second with one decimal, from the bytes checked since a time.
func checksRate(bytes int64, since time.Duration) float64 {
	if since <= 0 {
		return 0
	}
	return math.Round(float64(bytes)/since.Seconds()/(1<<20)*10) / 10
}

// brakeStep measures once, and brakes or lets go.
func (e *Engine) brakeStep(b *brakeState, now time.Time) {
	entries, err := e.snapshot("brake")
	if err != nil {
		return
	}
	var m brakeMeasure
	done := make(map[*entry]int64, len(entries))
	for _, en := range entries {
		e.mu.Lock()
		skip := en.verifying || en.full
		e.mu.Unlock()
		if !skip {
			m.backlog += checkBacklog(en.t)
		}
		n := checkedBytes(en.t)
		if before := b.done[en]; n > before { // a torrent seen first: from 0, its stats are of this run
			e.checked.Add(n - before)
		}
		done[en] = n
	}
	b.done = done
	var ok bool
	m.outside, ok = outsideHeap()
	if !ok {
		m.outside = 0
		if !b.gaugeTold {
			b.gaugeTold = true
			e.log().Info("embedded: the brake measures the memory of Go and the backlog of the checks only: memory.stat of the cgroup not readable")
		}
	}
	m.held = heldMemory()
	speed, limit := float64(e.arrival.Load()), e.memLimit.Load()
	c := brakeCaps{disk: brakeCap(speed, limit), memory: memoryCap(limit), checks: checksCap(speed)}
	e.mu.Lock()
	braked := e.braked
	e.mu.Unlock()
	on, reason := brakeVerdict(m, c, braked)
	switch {
	case on && !braked:
		e.setBrakeReason(reason)
		e.tighten()
		b.changes++
	case !on && braked:
		e.letGo()
		b.changes++
	case on:
		e.setBrakeReason(reason)
		e.tighten() // the torrents that started to download while braked
	}
	if b.changes > 0 && now.Sub(b.told) >= brakeTellEvery {
		rate := e.checks.rate(now, e.checked.Load())
		e.mu.Lock()
		braked, reason = e.braked, e.brakeReason
		e.mu.Unlock()
		msg := "embedded: brake off: every cause under half of its cap"
		if braked {
			msg = brakeOnMessages[reason]
		}
		memCap := any(mib(c.memory))
		if c.memory == 0 {
			memCap = "off"
		}
		e.log().Info(msg, "reason", string(reason),
			"sock_dirty_mib", mib(m.outside), "sock_dirty_cap_mib", mib(c.disk),
			"held_mib", mib(m.held+m.outside), "held_cap_mib", memCap,
			"backlog_mib", mib(m.backlog), "backlog_cap_mib", mib(c.checks),
			"checks_mib_s", rate, "changes", b.changes, "tightened", e.brakeTightens.Load())
		b.told, b.changes = now, 0
	}
}

// brakeOnMessages is the line of the log of the brake on, by its reason.
var brakeOnMessages = map[BrakeReason]string{
	BrakeDisk:   "embedded: brake on: the data wait for the disk",
	BrakeMemory: "embedded: brake on: the memory is near its cap",
	BrakeChecks: "embedded: brake on: the checks of the pieces are behind",
}

// brakeDetails is the detail of a torrent held by the brake, by the reason
// ("": the disk, as before the reasons).
var brakeDetails = map[BrakeReason]string{
	"":          "waiting for the disk",
	BrakeDisk:   "waiting for the disk",
	BrakeMemory: "waiting for memory",
	BrakeChecks: "waiting for the checks",
}

// setBrakeReason keeps why the brake is on, for BrakeReason.
func (e *Engine) setBrakeReason(r BrakeReason) {
	e.mu.Lock()
	e.brakeReason = r
	e.mu.Unlock()
}

// tighten brakes: every torrent that fetches data (fetching) has its
// download disallowed and held by the brake (syncData). One at a time with
// applyBudget and release.
func (e *Engine) tighten() {
	e.budgetMu.Lock()
	defer e.budgetMu.Unlock()
	e.mu.Lock()
	if !e.braked {
		e.braked = true
		e.brakeTightens.Add(1)
		e.noteBrakeOn(e.now())
	}
	var hold []*entry
	for _, en := range e.entries {
		if en.fetching() && !en.brakeHeld {
			en.brakeHeld = true
			hold = append(hold, en)
		}
	}
	e.mu.Unlock()
	for _, en := range hold {
		e.syncDataLocked(en, "tighten")
	}
}

// letGo takes the brake off: the torrents it held get their data back,
// unless something else stops them (a pause, a missing file, the queue:
// syncData). A torrent being checked again too (R1.3 of the review of 15
// November): a check changes no data, and Redownload fetches meanwhile.
func (e *Engine) letGo() {
	e.budgetMu.Lock()
	defer e.budgetMu.Unlock()
	now := e.now()
	e.mu.Lock()
	e.braked = false
	var allow []*entry
	for _, en := range e.entries {
		if !en.brakeHeld {
			continue
		}
		en.brakeHeld = false
		en.activity = now // its time without data starts from here
		allow = append(allow, en)
	}
	e.mu.Unlock()
	for _, en := range allow {
		e.syncDataLocked(en, "let go")
	}
}

// Braked reports whether the brake is on: for the Status page.
func (e *Engine) Braked() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.braked
}

// BrakeReason is why the brake is on ("" when off): the cause over its
// cap when it was put on, or, while it stays on, the one nearest to it.
func (e *Engine) BrakeReason() BrakeReason {
	e.mu.Lock()
	defer e.mu.Unlock()
	if !e.braked {
		return ""
	}
	return e.brakeReason
}

// LastBrakeReason is why the brake was on the last time ("" if never):
// the page tells it while it shows the mark of the brake, after the brake
// let go too.
func (e *Engine) LastBrakeReason() BrakeReason {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.brakeReason
}

// BrakeTightens is how many times the brake was put on since the start.
func (e *Engine) BrakeTightens() int64 { return e.brakeTightens.Load() }

// measureArrival takes the speed of the data to the storage from a round
// of the flusher: come bytes since the round before, d ago. Not while the
// brake is on (no data on purpose); averaged with the speed before.
func (e *Engine) measureArrival(come int64, d time.Duration) {
	if come <= 0 || d <= 0 {
		return
	}
	e.mu.Lock()
	braked := e.braked
	e.mu.Unlock()
	if braked {
		return
	}
	speed := int64(float64(come) / d.Seconds())
	if old := e.arrival.Load(); old > 0 {
		speed = (old + speed) / 2
	}
	e.arrival.Store(speed)
}

// hashersPerTorrent is how many pieces of a torrent are checked at once,
// and hashersAtLeast the least of them for the whole engine (the library's
// default is the number of CPUs; 2 per torrent). A check mostly waits for
// the read of its piece: with a disk slow to read back more of them at once
// make the checks keep up with the data, on one core too (outcome 350: the
// probes at 1 and 10 cores; outcome 357, with patch 8 of the library: on
// ZFS and on reads that overlap, a backlog of 7-15 MiB against 301-954 MiB
// with 2, and no worse on reads one at a time). Variables: a test reads
// them.
var (
	hashersPerTorrent = 8
	hashersAtLeast    = 16
)

// pieceHashers is how many checks at once for a torrent and for the whole
// engine: hashersPerTorrent, and the most of hashersAtLeast and the
// number of CPUs.
func pieceHashers() (perTorrent, all int) {
	return hashersPerTorrent, max(hashersAtLeast, runtime.NumCPU())
}
