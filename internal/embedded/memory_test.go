package embedded

import (
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// fakeProc writes fake files of /proc and /sys/fs/cgroup under a folder,
// and makes it the procRoot of the test.
func fakeProc(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	writeFake(t, root, files)
	old := procRoot
	procRoot = root
	t.Cleanup(func() { procRoot = old })
	return root
}

func writeFake(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for name, body := range files {
		p := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

const (
	cgService = "0::/system.slice/eminenza.service\n"
	cgScope   = "0::/user.slice/user-0.slice/session-12.scope\n"
)

func meminfo(kb string) string {
	return "MemTotal:       " + kb + " kB\nMemFree:          100000 kB\n"
}

// The limit is the lowest of memory.max of the cgroup and of its ancestors
// and MemTotal: memory.max numeric (Docker, a service with MemoryMax),
// "max" with meminfo (the server: the cap is on the host, lxcfs shows it in
// meminfo), neither (none found).
func TestFindMemoryLimit(t *testing.T) {
	const gib = 1 << 30
	for _, c := range []struct {
		name  string
		files map[string]string
		want  memLimit
	}{
		{"memory.max numeric, on an ancestor", map[string]string{
			"proc/self/cgroup": cgService,
			"sys/fs/cgroup/system.slice/eminenza.service/memory.max": "max\n",
			"sys/fs/cgroup/system.slice/memory.max":                  "536870912\n",
			"proc/meminfo":                                           meminfo("8388608"),
		}, memLimit{512 << 20, "memory.max of the cgroup /system.slice"}},
		{"memory.max numeric, the lowest wins", map[string]string{
			"proc/self/cgroup": cgService,
			"sys/fs/cgroup/system.slice/eminenza.service/memory.max": "314572800\n",
			"sys/fs/cgroup/system.slice/memory.max":                  "536870912\n",
			"proc/meminfo":                                           meminfo("8388608"),
		}, memLimit{300 << 20, "memory.max of the cgroup /system.slice/eminenza.service"}},
		{"memory.max numeric at the root of a cgroup namespace (Docker)", map[string]string{
			"proc/self/cgroup":         "0::/\n",
			"sys/fs/cgroup/memory.max": "268435456\n",
			"proc/meminfo":             meminfo("8388608"),
		}, memLimit{256 << 20, "memory.max of the cgroup /"}},
		{"max everywhere, meminfo (the server)", map[string]string{
			"proc/self/cgroup": cgScope,
			"sys/fs/cgroup/user.slice/user-0.slice/session-12.scope/memory.max": "max\n",
			"sys/fs/cgroup/user.slice/user-0.slice/memory.max":                  "max\n",
			"sys/fs/cgroup/user.slice/memory.max":                               "max\n",
			"proc/meminfo":                                                      meminfo("1048576"),
		}, memLimit{1 * gib, "MemTotal of /proc/meminfo"}},
		{"memory.max over the RAM: the RAM", map[string]string{
			"proc/self/cgroup": cgService,
			"sys/fs/cgroup/system.slice/eminenza.service/memory.max": "17179869184\n",
			"proc/meminfo": meminfo("2097152"),
		}, memLimit{2 * gib, "MemTotal of /proc/meminfo"}},
		{"cgroup v1 only: meminfo", map[string]string{
			"proc/self/cgroup": "4:memory:/lxc/108\n1:name=systemd:/lxc/108\n",
			"proc/meminfo":     meminfo("1048576"),
		}, memLimit{1 * gib, "MemTotal of /proc/meminfo"}},
		{"neither", map[string]string{}, memLimit{}},
		{"neither readable: max, no meminfo", map[string]string{
			"proc/self/cgroup": cgService,
			"sys/fs/cgroup/system.slice/eminenza.service/memory.max": "max\n",
		}, memLimit{}},
	} {
		root := t.TempDir()
		writeFake(t, root, c.files)
		if got := findMemoryLimit(root); got != c.want {
			t.Errorf("%s: %+v, want %+v", c.name, got, c.want)
		}
	}
}

// The memory of Stato: anon and the socket buffers, never the cache of the
// files; no cgroup v2, no number; without a limit the number alone.
func TestMemoryInUse(t *testing.T) {
	const stat = "anon 300000000\nfile 700000000\nsock 20000000\nfile_dirty 5000000\n"
	old := procRoot
	t.Cleanup(func() { procRoot = old })
	for _, c := range []struct {
		name        string
		files       map[string]string
		used, limit int64
		ok          bool
	}{
		{"a service with a limit", map[string]string{"proc/self/cgroup": cgService, "sys/fs/cgroup/system.slice/eminenza.service/memory.stat": stat,
			"sys/fs/cgroup/system.slice/eminenza.service/memory.max": "max\n", "proc/meminfo": meminfo("1048576")}, 320000000, 1 << 30, true},
		{"no limit", map[string]string{"proc/self/cgroup": cgService, "sys/fs/cgroup/system.slice/eminenza.service/memory.stat": stat}, 320000000, 0, true},
		{"cgroup v1", map[string]string{"proc/self/cgroup": "4:memory:/lxc/108\n", "proc/meminfo": meminfo("1048576")}, 0, 0, false},
		{"no controller of the memory", map[string]string{"proc/self/cgroup": cgService, "sys/fs/cgroup/system.slice/eminenza.service/memory.stat": "", "proc/meminfo": meminfo("1048576")}, 0, 0, false},
	} {
		procRoot = t.TempDir()
		writeFake(t, procRoot, c.files)
		if used, limit, ok := MemoryInUse(); used != c.used || limit != c.limit || ok != c.ok {
			t.Errorf("%s: %d of %d, %v; want %d of %d, %v", c.name, used, limit, ok, c.used, c.limit, c.ok)
		}
	}
}

// fakeGoLimit replaces setMemoryLimit: the limit set, and every value set.
type fakeGoLimit struct {
	cur int64
	set []int64
}

func (f *fakeGoLimit) install(t *testing.T) {
	old := setMemoryLimit
	f.cur = math.MaxInt64
	setMemoryLimit = func(n int64) int64 {
		prev := f.cur
		if n >= 0 {
			f.cur = n
			f.set = append(f.set, n)
		}
		return prev
	}
	t.Cleanup(func() { setMemoryLimit = old })
}

// Go's memory limit is 60% of the limit found, set at the start and again
// when the limit changes, each told on one line; GOMEMLIMIT set is left as
// it is; with no limit found Go's is not touched.
func TestMemoryLimitSet(t *testing.T) {
	t.Run("found, then changed", func(t *testing.T) {
		root := fakeProc(t, map[string]string{"proc/self/cgroup": cgScope, "proc/meminfo": meminfo("1048576")})
		var f fakeGoLimit
		f.install(t)
		rec := recordLog(t)
		e, w := &Engine{}, &memoryWatch{}
		w.check(e, true)
		if len(f.set) != 1 || f.set[0] != 644245094 {
			t.Fatalf("Go's limit set to %v, want 60%% of 1 GiB", f.set)
		}
		r := rec.recs[len(rec.recs)-1]
		if r.Message != "embedded: memory limit" || recAttr(r, "limit_mib") != "1024" || recAttr(r, "from") != "MemTotal of /proc/meminfo" ||
			recAttr(r, "go_limit_mib") != "614" || recAttr(r, "go_limit_from") != "60% of the limit found" {
			t.Errorf("line at the start: %s %v", r.Message, attrsOf(r))
		}

		w.check(e, false)
		if len(f.set) != 1 || len(rec.recs) != 1 {
			t.Errorf("the same limit: set %v, lines %v; want nothing new", f.set, rec.messages())
		}

		writeFake(t, root, map[string]string{"proc/meminfo": meminfo("2097152")}) // Proxmox gave 2 GiB
		w.check(e, false)
		if len(f.set) != 2 || f.set[1] != 1288490188 {
			t.Errorf("Go's limit after the change: %v, want 60%% of 2 GiB", f.set)
		}
		r = rec.recs[len(rec.recs)-1]
		if r.Message != "embedded: memory limit changed" || recAttr(r, "limit_mib") != "2048" {
			t.Errorf("line of the change: %s %v", r.Message, attrsOf(r))
		}
	})
	t.Run("GOMEMLIMIT wins", func(t *testing.T) {
		fakeProc(t, map[string]string{"proc/self/cgroup": cgScope, "proc/meminfo": meminfo("1048576")})
		var f fakeGoLimit
		f.install(t)
		f.cur = 700 << 20 // the runtime read GOMEMLIMIT=700MiB
		rec := recordLog(t)
		w := &memoryWatch{manual: true}
		w.check(&Engine{}, true)
		if len(f.set) != 0 {
			t.Errorf("Go's limit set to %v over GOMEMLIMIT", f.set)
		}
		r := rec.recs[len(rec.recs)-1]
		if recAttr(r, "limit_mib") != "1024" || recAttr(r, "go_limit_mib") != "700" || recAttr(r, "go_limit_from") != "GOMEMLIMIT" {
			t.Errorf("line: %v", attrsOf(r))
		}
	})
	t.Run("none found", func(t *testing.T) {
		fakeProc(t, map[string]string{})
		var f fakeGoLimit
		f.install(t)
		rec := recordLog(t)
		(&memoryWatch{}).check(&Engine{}, true)
		if len(f.set) != 0 {
			t.Errorf("Go's limit set to %v with no limit found", f.set)
		}
		r := rec.recs[len(rec.recs)-1]
		if recAttr(r, "from") != "none found" || recAttr(r, "go_limit_mib") != "none" || recAttr(r, "go_limit_from") != "none: no limit found" {
			t.Errorf("line: %v", attrsOf(r))
		}
	})
}

// The line of every minute: the heap of Go and, from memory.stat of the
// process's cgroup, anon, the socket buffers and the dirty pages; without
// memory.stat, the heap only, and the reason told once.
func TestTellMemory(t *testing.T) {
	fakeProc(t, map[string]string{
		"proc/self/cgroup": cgScope,
		"sys/fs/cgroup/user.slice/user-0.slice/session-12.scope/memory.stat": "anon 536870912\nfile 1073741824\nsock 314572800\nfile_dirty 104857600\nfile_writeback 20971520\n",
	})
	rec := recordLog(t)
	(&memoryWatch{}).tell(&Engine{}, time.Now())
	r := rec.recs[0]
	for k, want := range map[string]string{"anon_mib": "512", "sock_mib": "300", "file_mib": "1024", "dirty_mib": "100", "writeback_mib": "20"} {
		if got := recAttr(r, k); got != want {
			t.Errorf("%s = %q, want %s", k, got, want)
		}
	}
	if recAttr(r, "heap_live_mib") == "" || recAttr(r, "heap_total_mib") == "" || recAttr(r, "go_held_mib") == "" {
		t.Errorf("no heap in %v", attrsOf(r))
	}

	fakeProc(t, map[string]string{})
	rec = recordLog(t)
	w := &memoryWatch{}
	w.tell(&Engine{}, time.Now())
	w.tell(&Engine{}, time.Now())
	if got := rec.messages(); len(got) != 3 || got[0] != "embedded: memory.stat of the cgroup not readable: the memory without the socket buffers and the dirty pages" {
		t.Errorf("without memory.stat: %v, want the reason once, then two lines", got)
	}
	if recAttr(rec.recs[2], "sock_mib") != "" || recAttr(rec.recs[2], "heap_live_mib") == "" {
		t.Errorf("line without memory.stat: %v", attrsOf(rec.recs[2]))
	}
}

// The line of the memory: every minute while a torrent downloads, once an
// hour when none does, the first one at the first minute.
func TestMemoryDue(t *testing.T) {
	t.Parallel()
	start := time.Date(2026, 11, 14, 15, 0, 0, 0, time.UTC)
	w := &memoryWatch{}
	if !w.due(false, start) {
		t.Error("the first line, with nothing downloading, not due")
	}
	w.told = start
	for _, c := range []struct {
		after       time.Duration
		downloading bool
		want        bool
	}{
		{time.Minute, true, true},
		{time.Minute, false, false},
		{59 * time.Minute, false, false},
		{time.Hour, false, true},
	} {
		if got := w.due(c.downloading, start.Add(c.after)); got != c.want {
			t.Errorf("%v after the last line, downloading %v: due %v, want %v", c.after, c.downloading, got, c.want)
		}
	}
}

// attrsOf is the attributes of a record, for the messages.
func attrsOf(r slog.Record) map[string]string {
	out := map[string]string{}
	r.Attrs(func(a slog.Attr) bool { out[a.Key] = a.Value.String(); return true })
	return out
}
