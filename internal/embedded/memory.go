package embedded

import (
	"bufio"
	"bytes"
	"fmt"
	"math"
	"os"
	"path"
	"path/filepath"
	"runtime/debug"
	"runtime/metrics"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// The memory of the engine (session 4b, 14 November): the limit of the
// memory the process may use is found by itself, and Go's memory limit is
// a fraction of it, so that the garbage collector works harder before the
// container's cap, not after (the OOM of the server on 13 November: Go knew of
// no cap). The limit is the lowest of memory.max of the process's cgroup
// and of its ancestors that can be read (cgroup v2, from /proc/self/cgroup:
// by hand the process is in the scope of an SSH session, in production in
// a service's) and MemTotal of /proc/meminfo: on Docker memory.max wins; on
// the server memory.max is "max" (the cap is on the host) but lxcfs shows 1 GiB
// in meminfo, which wins; with no container the RAM. It is read again
// every minute (Proxmox changes the RAM of a container while it runs).
// GOMEMLIMIT set wins: the limit by hand.
//
// A line tells the heap of Go and, from memory.stat of the cgroup, the
// socket buffers and the dirty pages: the memory that a disk slower than
// the network fills, outside the heap (the brake, next). Every minute while
// a torrent downloads, otherwise once an hour.

// memoryFraction of the limit found is Go's memory limit: 60% until the
// brake is there, since the socket buffers and the dirty pages stay out of
// the heap (about 300 MiB measured).
const memoryFraction = 0.6

// memoryEvery is how often the limit is read again, and the memory told
// while a torrent downloads; memoryIdleEvery, how often it is told when
// none does.
const (
	memoryEvery     = time.Minute
	memoryIdleEvery = time.Hour
)

// procRoot is where /proc and /sys/fs/cgroup are read from; a test gives a
// folder of fake files.
var procRoot = "/"

// setMemoryLimit is Go's (debug.SetMemoryLimit); a test replaces it.
var setMemoryLimit = debug.SetMemoryLimit

// memLimit is a limit of memory found and where it comes from: a cgroup's
// memory.max or /proc/meminfo. Zero bytes: none found.
type memLimit struct {
	bytes int64
	from  string
}

// ownCgroup is the cgroup v2 of the process, from /proc/self/cgroup: the
// path of its "0::" line. Empty without cgroup v2.
func ownCgroup(root string) string {
	b, err := os.ReadFile(filepath.Join(root, "proc/self/cgroup"))
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(b), "\n") {
		if p, ok := strings.CutPrefix(line, "0::"); ok && strings.HasPrefix(p, "/") {
			return path.Clean(p)
		}
	}
	return ""
}

// cgroupFile is a file of a cgroup v2, under /sys/fs/cgroup.
func cgroupFile(root, cg, name string) string {
	return filepath.Join(root, "sys/fs/cgroup", filepath.FromSlash(cg), name)
}

// findMemoryLimit is the lowest of memory.max of the process's cgroup and
// of its ancestors that can be read, and MemTotal of /proc/meminfo.
func findMemoryLimit(root string) memLimit {
	var best memLimit
	take := func(n int64, from string) {
		if n > 0 && (best.bytes == 0 || n < best.bytes) {
			best = memLimit{n, from}
		}
	}
	if cg := ownCgroup(root); cg != "" {
		for p := cg; ; p = path.Dir(p) {
			b, err := os.ReadFile(cgroupFile(root, p, "memory.max"))
			if err == nil {
				if n, err := strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64); err == nil { // "max": none
					take(n, "memory.max of the cgroup "+p)
				}
			}
			if p == "/" {
				break
			}
		}
	}
	if b, err := os.ReadFile(filepath.Join(root, "proc/meminfo")); err == nil {
		for _, line := range strings.Split(string(b), "\n") {
			if rest, ok := strings.CutPrefix(line, "MemTotal:"); ok {
				f := strings.Fields(rest)
				if len(f) == 2 && f[1] == "kB" {
					if n, err := strconv.ParseInt(f[0], 10, 64); err == nil {
						take(n<<10, "MemTotal of /proc/meminfo")
					}
				}
			}
		}
	}
	return best
}

// memoryWatch is the state of memoryLoop: the limit found last, whether
// GOMEMLIMIT is set, and whether a memory.stat not readable was told.
type memoryWatch struct {
	found      memLimit
	manual     bool
	statWarned bool
	told       time.Time // the last line of the memory
	// rateMax and rateUpMax are the peaks of the minute just gone, taken
	// by memoryMinute for the line (ratePeak); 0 for a line told otherwise.
	rateMax, rateUpMax int64
}

// due reports whether the memory is told now: while a torrent downloads,
// or memoryIdleEvery after the last line.
func (w *memoryWatch) due(downloading bool, now time.Time) bool {
	return downloading || now.Sub(w.told) >= memoryIdleEvery
}

// newMemoryWatch reads GOMEMLIMIT once: the runtime reads it at the start.
func newMemoryWatch() *memoryWatch {
	return &memoryWatch{manual: os.Getenv("GOMEMLIMIT") != ""}
}

// check reads the limit again; the first time, and when it changed, sets
// Go's memory limit (unless GOMEMLIMIT is set) and tells both. With no
// limit found Go's is left as it is.
func (w *memoryWatch) check(e *Engine, first bool) {
	found := findMemoryLimit(procRoot)
	if !first && found == w.found {
		return
	}
	w.found = found
	e.memLimit.Store(found.bytes)
	goLimit, goFrom := setMemoryLimit(-1), "GOMEMLIMIT"
	switch {
	case w.manual:
	case found.bytes > 0:
		goLimit, goFrom = int64(float64(found.bytes)*memoryFraction), fmt.Sprintf("%.0f%% of the limit found", memoryFraction*100)
		setMemoryLimit(goLimit)
	default:
		goFrom = "none: no limit found"
	}
	from, goMiB := found.from, any(mib(goLimit))
	if found.bytes == 0 {
		from = "none found"
	}
	if goLimit == math.MaxInt64 {
		goMiB = "none"
	}
	msg := "embedded: memory limit"
	if !first {
		msg = "embedded: memory limit changed"
	}
	e.log().Info(msg, "limit_mib", mib(found.bytes), "from", from, "go_limit_mib", goMiB, "go_limit_from", goFrom)
}

// tell logs the memory: the heap of Go (live: what the last collection
// kept; total: the objects, garbage not yet collected too; held: what Go
// holds from the system, the heap free and the stacks too) and, from
// memory.stat of the cgroup, anon, the socket buffers, the cache of the
// files and its dirty pages, all from the same read: the dirty pages are a
// part of the cache.
//
// With them the speed of the checks of the pieces downloaded in the last
// minute (checks_mib_s, checksMeter; since the start on the first line), to
// know how fast the checks go on the machine.
func (w *memoryWatch) tell(e *Engine, now time.Time) {
	s := []metrics.Sample{
		{Name: "/gc/heap/live:bytes"},
		{Name: "/memory/classes/heap/objects:bytes"},
		{Name: "/memory/classes/total:bytes"},
		{Name: "/memory/classes/heap/released:bytes"},
	}
	metrics.Read(s)
	attrs := []any{
		"heap_live_mib", mib(int64(s[0].Value.Uint64())),
		"heap_total_mib", mib(int64(s[1].Value.Uint64())),
		"go_held_mib", mib(int64(s[2].Value.Uint64() - s[3].Value.Uint64())),
	}
	if st, err := cgroupStat(procRoot); err == nil {
		attrs = append(attrs, "anon_mib", mib(st["anon"]), "sock_mib", mib(st["sock"]), "file_mib", mib(st["file"]),
			"dirty_mib", mib(st["file_dirty"]), "writeback_mib", mib(st["file_writeback"]))
	} else if !w.statWarned {
		w.statWarned = true
		e.log().Info("embedded: memory.stat of the cgroup not readable: the memory without the socket buffers and the dirty pages", "err", err)
	}
	w.told = now
	attrs = append(attrs, "checks_mib_s", e.checks.rate(now, e.checked.Load()),
		"rate_max_mib_s", mibRate(w.rateMax), "rate_up_max_mib_s", mibRate(w.rateUpMax))
	e.log().Info("embedded: memory", attrs...)
}

// mibRate is a speed in bytes per second in MiB/s, to a tenth.
func mibRate(bps int64) float64 { return math.Round(float64(bps)/(1<<20)*10) / 10 }

// ratePeak is the highest total speed of the torrents, in and out, since
// it was last taken (rate_max_mib_s and rate_up_max_mib_s of the line of
// the memory): the sum of the speeds of all the torrents at every sample
// (sampler), the number the page shows in that second (the window of 5 s,
// speedWindow). No lock: a compare and swap.
type ratePeak struct{ down, up atomic.Int64 }

func (p *ratePeak) note(down, up int64) {
	raise := func(v *atomic.Int64, n int64) {
		for old := v.Load(); n > old && !v.CompareAndSwap(old, n); old = v.Load() {
		}
	}
	raise(&p.down, down)
	raise(&p.up, up)
}

// take returns the peaks and starts again from 0.
func (p *ratePeak) take() (down, up int64) { return p.down.Swap(0), p.up.Swap(0) }

// checksMeter is the one measure of the speed of the checks of the pieces
// downloaded (checks_mib_s of the lines of the memory and of the brake): a
// sample of e.checked at the start and at every minute of memoryLoop,
// whether or not the line of the memory is written. The speed is from the
// sample before the last one: at a minute of memoryLoop over the minute
// just gone, between two over the last one to two minutes, and over the
// time since the start before the second minute. Never from a line written
// hours before (outcome 355: the line after an hour at rest told the bytes
// of its first minute over 23 minutes).
type checksMeter struct {
	mu         sync.Mutex
	prev, last checkSample
}

type checkSample struct {
	at      time.Time
	checked int64
}

// sample takes the sample of now: the first one is both.
func (m *checksMeter) sample(now time.Time, checked int64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s := checkSample{at: now, checked: checked}
	if m.last.at.IsZero() {
		m.prev, m.last = s, s
		return
	}
	m.prev, m.last = m.last, s
}

// rate is the speed of the checks from the sample before the last one to
// now; 0 with no sample.
func (m *checksMeter) rate(now time.Time, checked int64) float64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.prev.at.IsZero() {
		return 0
	}
	return checksRate(checked-m.prev.checked, now.Sub(m.prev.at))
}

// cgroupStat is memory.stat of the process's cgroup v2.
func cgroupStat(root string) (map[string]int64, error) {
	cg := ownCgroup(root)
	if cg == "" {
		return nil, fmt.Errorf("no cgroup v2 in %s", filepath.Join(root, "proc/self/cgroup"))
	}
	b, err := os.ReadFile(cgroupFile(root, cg, "memory.stat"))
	if err != nil {
		return nil, err
	}
	out := map[string]int64{}
	sc := bufio.NewScanner(bytes.NewReader(b))
	for sc.Scan() {
		if k, v, ok := strings.Cut(sc.Text(), " "); ok {
			if n, err := strconv.ParseInt(v, 10, 64); err == nil {
				out[k] = n
			}
		}
	}
	return out, nil
}

// MemoryInUse is the memory in use of the process's cgroup v2, ffmpeg and the
// other children included, and its limit (findMemoryLimit; 0: none found). Used
// is anon plus the socket buffers: not the cache of the files, which the system
// gives back when somebody needs it and would make the memory look always full.
// ok is false without cgroup v2. It needs no engine.
func MemoryInUse() (used, limit int64, ok bool) {
	st, err := cgroupStat(procRoot)
	if err != nil {
		return 0, 0, false
	}
	anon, ok := st["anon"]
	if !ok {
		return 0, 0, false
	}
	return anon + st["sock"], findMemoryLimit(procRoot).bytes, true
}

// mib is a number of bytes in MiB, rounded.
func mib(n int64) int64 { return (n + 1<<19) >> 20 }

// memoryLoop reads the limit again every minute, and sets Go's memory
// limit again when it changed, takes the sample of the speed of the checks
// (checksMeter), and tells the memory when due. The first check and the
// first sample are New's, before the torrents are restored.
func (e *Engine) memoryLoop(w *memoryWatch) {
	defer e.wg.Done()
	tick := time.NewTicker(memoryEvery)
	defer tick.Stop()
	for {
		select {
		case <-e.stop:
			return
		case <-tick.C:
		}
		e.memoryMinute(w)
	}
}

// memoryMinute is a minute of memoryLoop.
func (e *Engine) memoryMinute(w *memoryWatch) {
	now := e.now()
	e.checks.sample(now, e.checked.Load())
	// every minute, the line or not: the peak is always of the minute just gone
	w.rateMax, w.rateUpMax = e.peaks.take()
	w.check(e, false)
	if w.due(e.downloading(), now) {
		w.tell(e, now)
	}
}

// downloading reports whether a torrent downloads: one that counts for the
// queue (queue.go) and is not waiting in it.
func (e *Engine) downloading() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, en := range e.entries {
		if en.counts() && !en.queued {
			return true
		}
	}
	return false
}
