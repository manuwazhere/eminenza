package embedded

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/anacrolix/torrent"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/svcerr"
)

const (
	msgBindDown    = "embedded: bind address not available: the engine is down and tries again"
	msgBindBack    = "embedded: bind address available, engine started"
	msgBindStill   = "embedded: bind address still not available: the engine is down"
	msgNotStarted  = "embedded: bind address available but the engine could not start: it stays down until the service restarts"
	msgEngineReady = "embedded engine ready"
)

// fakeBind replaces bindIP: it fails (bind unavailable) the first fails
// times, then answers 127.0.0.1, and counts the calls. Nothing of the
// machine's interfaces is touched; the retry is fast.
func fakeBind(t *testing.T, fails int64) *atomic.Int64 {
	t.Helper()
	var calls atomic.Int64
	oldIP, oldEvery, oldRemind := bindIP, bindRetryEvery, bindReminderEvery
	bindIP = func(bind string) (net.IP, error) {
		if calls.Add(1) <= fails {
			return nil, fmt.Errorf("bind %s: %w", bind, ErrBindUnavailable)
		}
		return net.IPv4(127, 0, 0, 1).To4(), nil
	}
	bindRetryEvery = 20 * time.Millisecond
	t.Cleanup(func() { bindIP, bindRetryEvery, bindReminderEvery = oldIP, oldEvery, oldRemind })
	return &calls
}

// levelRecords are the records of a level with the message.
func (r *recorder) levelRecords(level slog.Level, msg string) []slog.Record {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []slog.Record
	for _, rec := range r.recs {
		if rec.Level == level && rec.Message == msg {
			out = append(out, rec)
		}
	}
	return out
}

// has says whether a record with the message (any level) was made.
func (r *recorder) has(msg string) bool {
	for _, m := range r.messages() {
		if m == msg {
			return true
		}
	}
	return false
}

func waitUntil(t *testing.T, what string, limit time.Duration, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(limit)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatalf("%s: not within %s", what, limit)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func magnetOf(n int) string {
	return fmt.Sprintf("magnet:?xt=urn:btih:%040x&dn=Prova%d", n+1, n)
}

func retryThreads() int {
	buf := make([]byte, 1<<20)
	buf = buf[:runtime.Stack(buf, true)]
	return strings.Count(string(buf), "(*Engine).startRetry")
}

// The bind is not there at the start: the engine starts down with one
// ERROR and looks for it again; when it is back it starts, one INFO tells
// it, the calls answer, it listens, and the line "ready" comes last, once
// it is up.
func TestBindComesBack(t *testing.T) {
	rec := recordLog(t)
	calls := fakeBind(t, 4)
	cfg := testConfig(t)
	cfg.Bind = "eth9"
	e := newEngine(t, cfg)
	ctx := context.Background()

	var se *svcerr.Error
	if _, err := e.List(ctx); !errors.As(err, &se) || se.Kind != svcerr.Unreachable || !errors.Is(err, ErrBindUnavailable) {
		t.Fatalf("List while down = %v, want Unreachable for the bind", err)
	}
	if err := e.Down(); !errors.Is(err, ErrBindUnavailable) || errors.Is(err, ErrNotStarted) {
		t.Errorf("Down while the bind is not there = %v", err)
	}
	if len(e.ListenAddrs()) != 0 {
		t.Errorf("listens while down: %v", e.ListenAddrs())
	}
	waitUntil(t, "the engine up", 10*time.Second, func() bool { return e.Down() == nil })
	waitUntil(t, "the line ready", 5*time.Second, func() bool { return rec.has(msgEngineReady) })

	if _, err := e.List(ctx); err != nil {
		t.Errorf("List after the bind is back: %v", err)
	}
	if err := e.Add(ctx, download.AddOptions{URLs: []string{magnetOf(1)}, Paused: true}); err != nil {
		t.Errorf("Add after the bind is back: %v", err)
	}
	if len(e.ListenAddrs()) == 0 {
		t.Error("ListenAddrs empty after the bind is back")
	}
	if n := calls.Load(); n < 5 {
		t.Errorf("bindIP called %d times, want 5 or more (4 failures)", n)
	}
	if errs := rec.levelRecords(slog.LevelError, msgBindDown); len(errs) != 1 {
		t.Errorf("ERROR for the missing bind: %d, want 1", len(errs))
	}
	if infos := rec.levelRecords(slog.LevelInfo, msgBindBack); len(infos) != 1 {
		t.Errorf("INFO for the bind back: %d, want 1", len(infos))
	}
	if r := rec.levelRecords(slog.LevelInfo, msgEngineReady); len(r) != 1 {
		t.Fatalf("line ready: %d, want 1", len(r))
	} else {
		var listening any
		r[0].Attrs(func(a slog.Attr) bool {
			if a.Key == "listening" {
				listening = a.Value.Any()
			}
			return true
		})
		if l, ok := listening.([]net.Addr); !ok || len(l) == 0 {
			t.Errorf("ready: listening = %v, want the addresses", listening)
		}
	}
	// The order: the ERROR, the INFO of the bind, then ready.
	var order []string
	for _, m := range rec.messages() {
		if m == msgBindDown || m == msgBindBack || m == msgEngineReady {
			order = append(order, m)
		}
	}
	if strings.Join(order, "|") != msgBindDown+"|"+msgBindBack+"|"+msgEngineReady {
		t.Errorf("order of the lines = %q", order)
	}
}

// While the bind is not there a WARN reminds of it, every bindReminderEvery
// and not at every try; the ERROR is told once.
func TestBindStillMissingReminds(t *testing.T) {
	rec := recordLog(t)
	fakeBind(t, 1<<40)
	bindReminderEvery = 100 * time.Millisecond
	cfg := testConfig(t)
	cfg.Bind = "eth9"
	newEngine(t, cfg)
	waitUntil(t, "a reminder", 5*time.Second, func() bool { return len(rec.levelRecords(slog.LevelWarn, msgBindStill)) >= 2 })
	if errs := rec.levelRecords(slog.LevelError, msgBindDown); len(errs) != 1 {
		t.Errorf("ERROR for the missing bind: %d, want 1", len(errs))
	}
	if rec.has(msgBindBack) || rec.has(msgEngineReady) {
		t.Error("the engine says it is up with no bind")
	}
}

// The torrents of the database come back when the bind does, and the engine
// never shows a part of them: a call answers the error of the bind until
// restore has ended, then lists them all.
func TestBindBackRestoresTheTorrents(t *testing.T) {
	const n = 30
	cfg := testConfig(t)
	first := newEngine(t, cfg)
	ctx := context.Background()
	for i := range n {
		if err := first.Add(ctx, download.AddOptions{URLs: []string{magnetOf(i)}, Paused: true}); err != nil {
			t.Fatal(err)
		}
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}

	fakeBind(t, 3)
	cfg.Bind = "eth9"
	e := newEngine(t, cfg)
	var seen atomic.Int64
	var wg sync.WaitGroup
	bad := make(chan string, 1)
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for e.Down() != nil || seen.Load() < 50 {
				ts, err := e.List(ctx)
				switch {
				case err != nil:
					var se *svcerr.Error
					if !errors.As(err, &se) || se.Kind != svcerr.Unreachable {
						select {
						case bad <- fmt.Sprintf("List error = %v, want Unreachable", err):
						default:
						}
						return
					}
				case len(ts) != n:
					select {
					case bad <- fmt.Sprintf("List shows %d torrents, want none (down) or %d", len(ts), n):
					default:
					}
					return
				default:
					seen.Add(1)
				}
			}
		}()
	}
	wg.Wait()
	select {
	case msg := <-bad:
		t.Fatal(msg)
	default:
	}
	ts, err := e.List(ctx)
	if err != nil || len(ts) != n {
		t.Errorf("List = %d torrents, %v; want %d, all back", len(ts), err, n)
	}
}

// Close while the engine looks for its bind: it returns, the thread of the
// retry is gone, and no mark of a clean close is written (nothing ran).
func TestCloseWhileTheBindIsMissing(t *testing.T) {
	fakeBind(t, 1<<40)
	cfg := testConfig(t)
	cfg.Bind = "eth9"
	before := retryThreads()
	e, err := newTest(cfg)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond) // a few tries
	if retryThreads() != before+1 {
		t.Fatalf("threads of the retry = %d, want %d", retryThreads(), before+1)
	}
	if err := e.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if n := retryThreads(); n != before {
		t.Errorf("threads of the retry after Close = %d, want %d", n, before)
	}
	if _, err := os.Stat(filepath.Join(cfg.StateDir, shutdownFile)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("mark of the stop after Close with no boot: %v, want none", err)
	}
	if err := e.Close(); err != nil {
		t.Errorf("second Close: %v", err)
	}
}

// Close while boot runs (held in the library's configuration, which start
// calls): Close waits for it, the engine ends closed and not up, with
// nobody left.
func TestCloseWhileBootRuns(t *testing.T) {
	fakeBind(t, 1)
	cfg := testConfig(t)
	cfg.Bind = "eth9"
	before := retryThreads()
	inBoot, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	e, err := newEngineWith(cfg, time.Now, func(c *torrent.ClientConfig) {
		testLibConfig(c)
		once.Do(func() { close(inBoot) })
		<-release
	})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-inBoot:
	case <-time.After(10 * time.Second):
		t.Fatal("boot did not start")
	}
	closed := make(chan error, 1)
	go func() { closed <- e.Close() }()
	select {
	case err := <-closed:
		t.Fatalf("Close returned while boot ran: %v", err)
	case <-time.After(150 * time.Millisecond):
	}
	close(release)
	select {
	case err := <-closed:
		if err != nil {
			t.Errorf("Close: %v", err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("Close did not return after boot ended")
	}
	if err := e.Down(); err == nil || !strings.Contains(err.Error(), "closed") {
		t.Errorf("Down after Close = %v, want the engine closed, never up", err)
	}
	if _, err := e.List(context.Background()); err == nil {
		t.Error("List after Close: no error")
	}
	if n := retryThreads(); n != before {
		t.Errorf("threads of the retry after Close = %d, want %d", n, before)
	}
}

// The whole API is called while boot starts and restore runs: with -race, no
// read of what boot publishes goes unordered, and every call answers an
// error of the engine down or works.
func TestAPIWhileBootStarts(t *testing.T) {
	cfg := testConfig(t)
	first := newEngine(t, cfg)
	ctx := context.Background()
	for i := range 10 {
		if err := first.Add(ctx, download.AddOptions{URLs: []string{magnetOf(i)}, Paused: true}); err != nil {
			t.Fatal(err)
		}
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	fakeBind(t, 5)
	cfg.Bind = "eth9"
	e := newEngine(t, cfg)
	var wg sync.WaitGroup
	for g := range 6 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			after := 0
			for after < 20 {
				if e.Down() == nil {
					after++
				}
				hash := fmt.Sprintf("%040x", 1+g)
				e.List(ctx)
				e.Get(ctx, hash)
				e.Files(ctx, hash)
				e.Pause(ctx, hash)
				e.ListenAddrs()
				e.RateLimits()
				e.SetRateLimits(ctx, 0, 0)
				e.SetMaxActive(ctx, 0)
				e.SetSeedRatios(ctx, 1, 0)
				e.NetStats(ctx)
				e.SaveRoot()
				// writeStatus is not called: the library's WriteStatus races
				// with its own timers (a diagnosis tool, not ours).
				e.AddManual(ctx, download.AddOptions{URLs: []string{magnetOf(100 + g)}, Paused: true})
			}
		}()
	}
	wg.Wait()
	if err := e.Down(); err != nil {
		t.Errorf("Down at the end = %v", err)
	}
}

// A bind that comes back but a start that fails (here the state folder
// cannot be made): one ERROR, the engine down with ErrNotStarted, no other
// try (bindIP is not asked again), and Close is clean.
func TestBootFailsAfterTheBindIsBack(t *testing.T) {
	rec := recordLog(t)
	calls := fakeBind(t, 2)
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
	waitUntil(t, "the ERROR of the start", 10*time.Second, func() bool { return len(rec.levelRecords(slog.LevelError, msgNotStarted)) > 0 })
	waitUntil(t, "the thread of the retry gone", 5*time.Second, func() bool { return retryThreads() == 0 })
	n := calls.Load()
	time.Sleep(15 * bindRetryEvery)
	if got := calls.Load(); got != n {
		t.Errorf("bindIP asked %d times after the failed start, want no other try (%d)", got-n, n)
	}
	if errs := rec.levelRecords(slog.LevelError, msgNotStarted); len(errs) != 1 {
		t.Errorf("ERROR of the failed start: %d, want 1", len(errs))
	}
	if err := e.Down(); !errors.Is(err, ErrNotStarted) {
		t.Errorf("Down = %v, want ErrNotStarted inside", err)
	}
	if rec.has(msgBindBack) || rec.has(msgEngineReady) {
		t.Error("the engine says it is up after a start that failed")
	}
	var se *svcerr.Error
	if _, err := e.List(context.Background()); !errors.As(err, &se) || se.Kind != svcerr.Unreachable {
		t.Errorf("List = %v, want Unreachable", err)
	}
	if err := e.Close(); err != nil {
		t.Errorf("Close: %v", err)
	}
}

// A bind that is not an IPv4 address does not come back: down with
// ErrNotStarted at once, no thread, no try. Not parallel (message 429): it
// counts the threads of the retry of the whole process, which the parallel
// tests with a bind that is missing (TestBindUnavailable) start.
func TestBindNotIPv4StaysDown(t *testing.T) {
	cfg := testConfig(t)
	cfg.Bind = "::1"
	before := retryThreads()
	e := newEngine(t, cfg)
	if err := e.Down(); !errors.Is(err, ErrNotStarted) {
		t.Errorf("Down = %v, want ErrNotStarted inside", err)
	}
	if retryThreads() != before {
		t.Error("a thread of the retry for a bind that cannot come back")
	}
}

// restore is all of it with the bind back: a .torrent left in the state
// folder with no row comes in by hand too (addLeftovers, which adds while
// the engine is still down).
func TestBindBackAddsTheLeftovers(t *testing.T) {
	fakeBind(t, 2)
	cfg := testConfig(t)
	cfg.Bind = "eth9"
	leftover := makeTorrent(t, cfg.DownloadDir, "Rimasto", 64<<10, map[string]int{"": 64 << 10})
	dir := filepath.Join(cfg.StateDir, "torrents")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "copiato.torrent"), leftover, 0o600); err != nil {
		t.Fatal(err)
	}
	e := newEngine(t, cfg)
	waitUntil(t, "the engine up", 10*time.Second, func() bool { return e.Down() == nil })
	if en, err := e.findAny(mustHashes(t, leftover).V1); err != nil || en.role != Manual {
		t.Errorf("leftover = %+v, %v; want it back, manual", en, err)
	}
}

// failingRestore is a database whose reading of the torrents fails once
// armed: restore, the first to read them after the library started, fails.
type failingRestore struct {
	Persister
	armed atomic.Bool
}

func (f *failingRestore) EngineTorrents(ctx context.Context) ([]store.EngineTorrent, error) {
	if f.armed.Load() {
		return nil, errors.New("database gone")
	}
	return f.Persister.EngineTorrents(ctx)
}

// armAtStart arms the database when the library's client is configured,
// which is after the reads of the start and before restore.
func (f *failingRestore) armAtStart(c *torrent.ClientConfig) {
	testLibConfig(c)
	f.armed.Store(true)
}

func notCleanMark(t *testing.T, cfg Config) shutdownMark {
	t.Helper()
	m := shutdownMark{Clean: false, Closed: time.Now().Add(-48 * time.Hour).Truncate(time.Second)}
	writeMark(t, cfg, m)
	return m
}

// A boot whose restore failed, after the bind came back, leaves the mark of
// its start (not clean, the old time of close) when the engine is closed:
// its torrents were not judged nor brought back, and the next start must
// not trust them.
func TestNoCleanMarkAfterABootThatFailed(t *testing.T) {
	rec := recordLog(t)
	fakeBind(t, 1)
	cfg := testConfig(t)
	cfg.Bind = "eth9"
	db := &failingRestore{Persister: cfg.DB}
	cfg.DB = db
	before := notCleanMark(t, cfg)
	e, err := newEngineWith(cfg, time.Now, db.armAtStart)
	if err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "the ERROR of the start", 10*time.Second, func() bool { return len(rec.levelRecords(slog.LevelError, msgNotStarted)) > 0 })
	if err := e.Down(); !errors.Is(err, ErrNotStarted) {
		t.Fatalf("Down = %v, want ErrNotStarted inside", err)
	}
	if err := e.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if got := readMark(t, cfg); got.Clean || !got.Closed.Equal(before.Closed) {
		t.Errorf("mark after Close = %+v, want not clean, closed %v as before", got, before.Closed)
	}
}

// The synchronous start (the bind is there) whose restore fails ends with
// an error, as always, and does not leave the mark of a clean close either.
func TestNoCleanMarkAfterAStartWhoseRestoreFailed(t *testing.T) {
	t.Parallel()
	cfg := testConfig(t)
	db := &failingRestore{Persister: cfg.DB}
	cfg.DB = db
	before := notCleanMark(t, cfg)
	if e, err := newEngineWith(cfg, time.Now, db.armAtStart); err == nil {
		e.Close()
		t.Fatal("the start with a restore that fails gave no error")
	}
	if got := readMark(t, cfg); got.Clean || !got.Closed.Equal(before.Closed) {
		t.Errorf("mark after the failed start = %+v, want not clean, closed %v as before", got, before.Closed)
	}
}

// An engine whose bind never came back changes nothing in the mark of the
// last stop: the file is the same bytes after Close (a regression test: Close
// has left before the mark since the client does not exist).
func TestMarkUntouchedWhenTheBindNeverCameBack(t *testing.T) {
	fakeBind(t, 1<<40)
	cfg := testConfig(t)
	cfg.Bind = "eth9"
	notCleanMark(t, cfg)
	path := filepath.Join(cfg.StateDir, shutdownFile)
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	e, err := newTest(cfg)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond)
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != string(want) {
		t.Errorf("mark after Close = %q, %v; want the same bytes as before, %q", got, err, want)
	}
}
