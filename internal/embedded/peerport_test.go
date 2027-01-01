package embedded

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/svcerr"
	"github.com/manuwazhere/eminenza/internal/upnp"
)

// line is a router that opens only some ports: of a line that shares its
// address.
type line struct {
	mu       sync.Mutex
	from, to int // the ports it opens
	away     bool
	hang     bool          // a request is made and never answered
	slow     time.Duration // of a removal
	rules    map[string]upnp.Rule
	searches int
	read     map[int]bool // the ports looked at
	deletes  int
	onAdd    func(port int)
}

func (l *line) find(context.Context) ([]upnp.Router, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.searches++
	if l.away {
		return nil, nil
	}
	return []upnp.Router{l}, nil
}

func (l *line) Name() string                                   { return "router" }
func (l *line) LocalIP() (string, error)                       { return "192.0.2.2", nil }
func (l *line) CanAny() bool                                   { return false }
func (l *line) AddAny(context.Context, upnp.Rule) (int, error) { return 0, upnp.ErrAnswer }

func key(p upnp.Proto, port int) string { return string(p) + " " + strconv.Itoa(port) }

func (l *line) Mapping(_ context.Context, p upnp.Proto, external int) (upnp.Entry, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.read[external] = true
	r, ok := l.rules[key(p, external)]
	if !ok {
		return upnp.Entry{}, &upnp.Error{Code: upnp.CodeNoSuchEntry}
	}
	return upnp.Entry{Client: r.Client, Port: r.Port, Enabled: true, Desc: r.Desc, Lease: r.Lease}, nil
}

func (l *line) Add(ctx context.Context, r upnp.Rule) error {
	l.mu.Lock()
	if r.External < l.from || r.External > l.to {
		l.mu.Unlock()
		return &upnp.Error{Code: upnp.CodeConflict}
	}
	l.rules[key(r.Proto, r.External)] = r
	hang, onAdd := l.hang, l.onAdd
	l.mu.Unlock()
	if onAdd != nil {
		onAdd(r.External)
	}
	if hang {
		<-ctx.Done()
		return ctx.Err()
	}
	return nil
}

func (l *line) Delete(_ context.Context, p upnp.Proto, external int) error {
	l.mu.Lock()
	slow := l.slow
	l.mu.Unlock()
	time.Sleep(slow)
	l.mu.Lock()
	defer l.mu.Unlock()
	l.deletes++
	delete(l.rules, key(p, external))
	return nil
}

// ports are the ports open now, and has whether one is.
func (l *line) ports() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Sorted(maps.Keys(l.rules))
}

// again forgets what was asked.
func (l *line) again() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.searches, l.deletes, l.read = 0, 0, map[int]bool{}
}

func lineConfig(t *testing.T, from, to int) (Config, *line) {
	l := &line{from: from, to: to, rules: map[string]upnp.Rule{}, read: map[int]bool{}}
	cfg := testConfig(t)
	cfg.Bind, cfg.DNS, cfg.UPnP = "", "", true
	cfg.PortFile = filepath.Join(t.TempDir(), PortFileName)
	cfg.hooks.routers = l.find
	cfg.hooks.routerTimes = upnp.Times{Renew: 10 * time.Millisecond, Retry: 10 * time.Millisecond, Close: 200 * time.Millisecond}
	return cfg, l
}

func portKept(t *testing.T, cfg Config) string {
	t.Helper()
	b, err := os.ReadFile(cfg.PortFile)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	return string(b)
}

func keptAs(port int) string { return fmt.Sprintf("{\"port\":%d}\n", port) }

func writePort(t *testing.T, cfg Config, text string) {
	t.Helper()
	if err := os.WriteFile(cfg.PortFile, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func closeEngine(t *testing.T, e *Engine) {
	t.Helper()
	if err := e.Close(); err != nil {
		t.Error(err)
	}
}

// The first start listens on a port that the router opens, whose rule is never
// closed meanwhile, and the next start takes the same one at once.
func TestThePortTheRouterOpensIsKept(t *testing.T) {
	cfg, l := lineConfig(t, 32768, 40959)
	e := upnpEngine(t, cfg, nil)
	port := e.listenPort()
	if st := routerAnswer(t, e); port < 32768 || port > 40959 || !st.Accepted() || st.Next != 0 {
		t.Fatalf("port %d: %+v", port, st)
	}
	if got := l.ports(); !slices.Equal(got, []string{key(upnp.TCP, port)}) || l.deletes != 0 || len(l.read) > 8 {
		t.Errorf("rules %v, %d deleted, looked at %v", got, l.deletes, l.read)
	}
	if got := portKept(t, cfg); got != keptAs(port) {
		t.Errorf("kept %q, want %d", got, port)
	}
	closeEngine(t, e)
	if got := l.ports(); len(got) != 0 {
		t.Errorf("rules left %v", got)
	}

	l.again()
	e = upnpEngine(t, cfg, nil)
	routerAnswer(t, e)
	if e.listenPort() != port || len(l.read) != 1 || l.searches != 1 {
		t.Errorf("port %d, want %d; %d searches, looked at %v", e.listenPort(), port, l.searches, l.read)
	}
	closeEngine(t, e)
}

// The port kept is taken here, or is that of the web interface: another is
// searched before listening. So with a file that cannot be used.
func TestThePortKeptCannotBeUsed(t *testing.T) {
	const (
		cannot = "embedded: the port of the last time cannot be read: another is searched"
		inUse  = "embedded: the port of the last time is taken here, or is the one of the web interface: another is searched"
	)
	_, taken := takePort(t)
	web := freePort(t)
	for name, c := range map[string]struct {
		file string
		warn bool
	}{
		"taken": {file: keptAs(taken)}, "web": {file: keptAs(web)},
		"spoiled": {"{", true}, "empty": {"", true}, "no port": {"{}", true}, "80": {keptAs(80), true}, "70000": {keptAs(70000), true},
	} {
		t.Run(name, func(t *testing.T) {
			rec := recordLog(t)
			cfg, l := lineConfig(t, 1024, 65535)
			cfg.WebPort = web
			writePort(t, cfg, c.file)
			e := upnpEngine(t, cfg, nil)
			st, port := routerAnswer(t, e), e.listenPort()
			if !st.Accepted() || port == taken || port == web || portKept(t, cfg) != keptAs(port) {
				t.Errorf("port %d, kept %q: %+v", port, portKept(t, cfg), st)
			}
			if n, m := len(rec.levelRecords(slog.LevelWarn, cannot)), len(rec.levelRecords(slog.LevelWarn, inUse)); n+m != 1 || (n == 1) != c.warn || l.read[taken] || l.read[web] {
				t.Errorf("%d and %d lines, looked at %v", n, m, l.read)
			}
			closeEngine(t, e)
		})
	}
}

// The port kept is refused: the engine listens on it all the same, one search
// finds another, whose trial is closed, for the next start.
func TestThePortKeptIsRefused(t *testing.T) {
	cfg, l := lineConfig(t, 8192, 16383)
	old := freePort(t) // of the system: over the range
	writePort(t, cfg, keptAs(old))
	e := upnpEngine(t, cfg, nil)
	waitUntil(t, "another port", 5*time.Second, func() bool { return netStats(t, e).Router.Next != 0 })
	time.Sleep(100 * time.Millisecond) // other rounds
	st := netStats(t, e).Router
	if e.listenPort() != old || st.Port != old || !st.Rejected() || st.Next < 8192 || st.Next > 16383 || portKept(t, cfg) != keptAs(st.Next) {
		t.Errorf("port %d, kept %q: %+v", e.listenPort(), portKept(t, cfg), st)
	}
	l.mu.Lock()
	if len(l.read) > 9 || l.searches != 2 || len(l.rules) != 0 {
		t.Errorf("%d searches, looked at %v, rules %v", l.searches, l.read, l.rules)
	}
	l.mu.Unlock()
	// Opened now, it does not take the place of the one found.
	l.mu.Lock()
	l.from, l.to = 1024, 65535
	l.mu.Unlock()
	waitUntil(t, "the port of today open", 5*time.Second, func() bool { return netStats(t, e).Router.Accepted() })
	time.Sleep(50 * time.Millisecond)
	if portKept(t, cfg) != keptAs(st.Next) {
		t.Errorf("kept %q, want %d", portKept(t, cfg), st.Next)
	}
	// One asked for by the person: the port of today stays open, and today.
	res, err := e.SearchPort(context.Background())
	if now := netStats(t, e).Router; err != nil || res.Outcome != upnp.Found || res.Port == old || res.Port == st.Next || now.Next != res.Port || !now.Accepted() {
		t.Errorf("%+v, %v: %+v", res, err, now)
	}
	if got := l.ports(); !slices.Equal(got, []string{key(upnp.TCP, old)}) {
		t.Errorf("rules %v", got)
	}
	closeEngine(t, e)
	e = upnpEngine(t, cfg, nil)
	if e.listenPort() != res.Port {
		t.Errorf("at the next start %d, want %d", e.listenPort(), res.Port)
	}
	closeEngine(t, e)
}

// None opened: any port, not kept, and no other search follows.
func TestNoPortIsOpened(t *testing.T) {
	cfg, l := lineConfig(t, 0, 0)
	e := upnpEngine(t, cfg, nil)
	st := routerAnswer(t, e)
	time.Sleep(100 * time.Millisecond)
	l.mu.Lock()
	if n := len(l.read); e.listenPort() == 0 || !st.Rejected() || n > 9 || l.searches != 2 || portKept(t, cfg) != "" {
		t.Errorf("port %d, %+v; %d searches, looked at %d, kept %q", e.listenPort(), st, l.searches, n, portKept(t, cfg))
	}
	l.mu.Unlock()
	closeEngine(t, e)
}

// No router at the start: any port, and it is kept once a router opens it.
func TestTheRouterComesLater(t *testing.T) {
	cfg, l := lineConfig(t, 1024, 65535)
	l.away = true
	e := upnpEngine(t, cfg, nil)
	port := e.listenPort()
	if port == 0 || portKept(t, cfg) != "" {
		t.Errorf("port %d, kept %q", port, portKept(t, cfg))
	}
	l.mu.Lock()
	l.away = false
	l.mu.Unlock()
	waitUntil(t, "the port kept", 5*time.Second, func() bool { return portKept(t, cfg) == keptAs(port) })
	closeEngine(t, e)
}

// A port that somebody chose, a bind or UPnP off: nothing is searched, and the
// file stays as it is.
func TestAPortNotOfTheEngine(t *testing.T) {
	for name, change := range map[string]func(*Config){
		"a port":   func(c *Config) { c.Port = freePort(t) },
		"a bind":   func(c *Config) { c.Bind, c.DNS = "127.0.0.1", "127.0.0.1:1" },
		"UPnP off": func(c *Config) { c.UPnP = false },
	} {
		t.Run(name, func(t *testing.T) {
			cfg, l := lineConfig(t, 8192, 16383) // it refuses the port chosen
			change(&cfg)
			writePort(t, cfg, keptAs(9000))
			e := upnpEngine(t, cfg, nil)
			if cfg.Port != 0 {
				routerAnswer(t, e)
			}
			time.Sleep(50 * time.Millisecond)
			if _, err := e.SearchPort(context.Background()); !errors.Is(err, ErrPortChosen) {
				t.Errorf("SearchPort: %v", err)
			}
			l.mu.Lock()
			if e.listenPort() == 9000 || cfg.Port != 0 && e.listenPort() != cfg.Port || len(l.read) > 1 || portKept(t, cfg) != keptAs(9000) {
				t.Errorf("port %d, looked at %v, kept %q", e.listenPort(), l.read, portKept(t, cfg))
			}
			l.mu.Unlock()
			closeEngine(t, e)
		})
	}
}

// The port found is taken before the engine listens on it: any other, and the
// rule of the one found is closed.
func TestThePortFoundIsTakenMeanwhile(t *testing.T) {
	cfg, l := lineConfig(t, 1024, 65535)
	var other net.Listener
	l.onAdd = func(port int) {
		if other == nil {
			other, _ = net.Listen("tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
		}
	}
	e := upnpEngine(t, cfg, nil)
	if other == nil {
		t.Fatal("nothing asked of the router")
	}
	defer other.Close()
	routerAnswer(t, e)
	if port := e.listenPort(); e.Down() != nil || port == other.Addr().(*net.TCPAddr).Port || !slices.Equal(l.ports(), []string{key(upnp.TCP, port)}) {
		t.Errorf("down %v, port %d, rules %v", e.Down(), port, l.ports())
	}
	closeEngine(t, e)
}

// A stop while a port is searched: before the engine listens, it goes on and
// starts at once; while it runs, Close is as short as ever. The rule asked for
// goes in both.
func TestStopDuringTheSearch(t *testing.T) {
	short := func(t *testing.T, l *line, start time.Time) {
		t.Helper()
		if d := time.Since(start); d > 3*time.Second {
			t.Errorf("it took %v", d)
		}
		if got := l.ports(); len(got) != 0 {
			t.Errorf("rules left %v", got)
		}
	}
	t.Run("starting", func(t *testing.T) {
		cfg, l := lineConfig(t, 1024, 65535)
		stopping := make(chan struct{})
		cfg.Stopping, l.hang = stopping, true
		var once sync.Once
		l.onAdd = func(int) { once.Do(func() { close(stopping) }) }
		start := time.Now()
		e := upnpEngine(t, cfg, nil)
		closeEngine(t, e)
		short(t, l, start)
		if portKept(t, cfg) != "" {
			t.Errorf("kept %q", portKept(t, cfg))
		}
	})
	t.Run("running", func(t *testing.T) {
		cfg, l := lineConfig(t, 8192, 16383)
		old := freePort(t)
		writePort(t, cfg, keptAs(old))
		in := make(chan struct{})
		var once sync.Once
		l.hang, l.onAdd = true, func(int) { once.Do(func() { close(in) }) }
		e := upnpEngine(t, cfg, nil)
		select {
		case <-in:
		case <-time.After(5 * time.Second):
			t.Fatal("no search")
		}
		if _, err := e.SearchPort(context.Background()); !errors.Is(err, ErrPortSearch) {
			t.Errorf("a second search: %v", err)
		}
		start := time.Now()
		closeEngine(t, e)
		short(t, l, start)
		if portKept(t, cfg) != keptAs(old) {
			t.Errorf("kept %q", portKept(t, cfg))
		}
	})
}

// «Cambia porta» with a port written: one that the router opens, whose trial
// is closed; nothing is kept, and the port of today stays open.
func TestAnotherPortForOneWritten(t *testing.T) {
	cfg, l := lineConfig(t, 1024, 65535)
	cfg.Port = freePort(t)
	e := upnpEngine(t, cfg, nil)
	if st := routerAnswer(t, e); !st.Accepted() || !st.Chosen {
		t.Fatalf("%+v", st)
	}
	res, err := e.AnotherPort(context.Background(), 9000, true)
	if err != nil || res.Outcome != upnp.Found || res.Port == cfg.Port || res.Port == 9000 || res.Port < 1024 {
		t.Errorf("%+v, %v", res, err)
	}
	if st := netStats(t, e).Router; st.Next != 0 || portKept(t, cfg) != "" || e.listenPort() != cfg.Port || !st.Accepted() {
		t.Errorf("kept %q, port %d: %+v", portKept(t, cfg), e.listenPort(), st)
	}
	if got := l.ports(); !slices.Equal(got, []string{key(upnp.TCP, cfg.Port)}) {
		t.Errorf("rules %v", got)
	}
	// None accepted: nothing changes either.
	l.mu.Lock()
	l.from, l.to = cfg.Port, cfg.Port
	l.mu.Unlock()
	if res, err := e.AnotherPort(context.Background(), cfg.Port, true); err != nil || res.Outcome != upnp.NoneAccepted || portKept(t, cfg) != "" {
		t.Errorf("%+v, %v", res, err)
	}
	if skip := e.notThese([]int{9000, cfg.Port}); !skip(9000) || !skip(cfg.Port) {
		t.Error("the port written, or the one of today, may be proposed")
	}
	closeEngine(t, e)
}

// 0 written while the engine runs on a port chosen, or with UPnP off: the one
// found is kept for when the settings are saved, and is not the one of the
// next start as they are now. Stopped meanwhile, the trial is closed.
func TestAnotherPortForZeroWritten(t *testing.T) {
	for name, change := range map[string]func(*Config){
		"a port": func(c *Config) { c.Port = freePort(t) }, "UPnP off": func(c *Config) { c.UPnP = false },
	} {
		t.Run(name, func(t *testing.T) {
			cfg, l := lineConfig(t, 1024, 65535)
			change(&cfg)
			e := upnpEngine(t, cfg, nil)
			res, err := e.AnotherPort(context.Background(), 0, true)
			if err != nil || res.Outcome != upnp.Found || portKept(t, cfg) != keptAs(res.Port) || e.portStatus().Next != 0 {
				t.Errorf("%+v, %v, kept %q: %+v", res, err, portKept(t, cfg), e.portStatus())
			}
			if got := l.ports(); slices.Contains(got, key(upnp.TCP, res.Port)) {
				t.Errorf("rules %v", got)
			}

			in := make(chan struct{})
			var once sync.Once
			l.mu.Lock()
			l.slow = 150 * time.Millisecond // Close waits for it
			l.hang, l.onAdd = true, func(port int) {
				if port != cfg.Port {
					once.Do(func() { close(in) })
				}
			}
			l.mu.Unlock()
			ended := make(chan upnp.SearchResult, 1)
			go func() {
				res, _ := e.AnotherPort(context.Background(), 0, true)
				ended <- res
			}()
			<-in
			closeEngine(t, e)
			if got := l.ports(); len(got) != 0 {
				t.Errorf("rules left %v", got)
			}
			if res := <-ended; res.Outcome != upnp.Interrupted {
				t.Errorf("%+v", res)
			}
		})
	}
}

// The page closed: the search ends, its trial is closed, nothing is kept, and
// another may start.
func TestAnotherPortStoppedByThePage(t *testing.T) {
	cfg, l := lineConfig(t, 1024, 65535)
	cfg.UPnP = false
	e := upnpEngine(t, cfg, nil)
	ctx, cancel := context.WithCancel(context.Background())
	l.hang, l.onAdd = true, func(int) { cancel() }
	start := time.Now()
	res, err := e.AnotherPort(ctx, 0, true)
	if err != nil || res.Outcome != upnp.Interrupted || len(l.ports()) != 0 || portKept(t, cfg) != "" || time.Since(start) > 3*time.Second {
		t.Errorf("%+v, %v; rules %v, kept %q, in %v", res, err, l.ports(), portKept(t, cfg), time.Since(start))
	}
	l.mu.Lock()
	l.hang, l.onAdd = false, nil
	l.mu.Unlock()
	if res, err := e.AnotherPort(context.Background(), 9000, true); err != nil || res.Outcome != upnp.Found {
		t.Errorf("%+v, %v", res, err)
	}
	closeEngine(t, e)
}

// UPnP off in the page, or an engine with a bind: a port free here, and no
// router is asked. An engine that is down gives none.
func TestAnotherPortWithNoRouter(t *testing.T) {
	for name, c := range map[string]struct {
		change func(*Config)
		router bool
	}{
		"UPnP off in the page": {func(*Config) {}, false},
		"a bind":               {func(c *Config) { c.Bind, c.DNS = "127.0.0.1", "127.0.0.1:1" }, true},
	} {
		t.Run(name, func(t *testing.T) {
			cfg, l := lineConfig(t, 1024, 65535)
			cfg.Port = freePort(t)
			c.change(&cfg)
			e := upnpEngine(t, cfg, nil)
			time.Sleep(50 * time.Millisecond)
			l.again()
			res, err := e.AnotherPort(context.Background(), 0, c.router)
			if err != nil || res.Outcome != upnp.FreeHere || res.Port < freeFrom || res.Port >= freeTo || portKept(t, cfg) != "" {
				t.Errorf("%+v, %v, kept %q", res, err, portKept(t, cfg))
			}
			l.mu.Lock()
			if l.searches != 0 || len(l.read) > 1 || l.read[res.Port] {
				t.Errorf("%d searches, looked at %v", l.searches, l.read)
			}
			l.mu.Unlock()
			closeEngine(t, e)
			for _, router := range []bool{true, false} {
				var down *svcerr.Error
				if _, err := e.AnotherPort(context.Background(), 0, router); !errors.As(err, &down) || down.Kind != svcerr.Unreachable {
					t.Errorf("closed: %v", err)
				}
			}
		})
	}
}
