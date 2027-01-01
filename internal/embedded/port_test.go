package embedded

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"os"
	"strconv"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/anacrolix/torrent"

	"github.com/manuwazhere/eminenza/internal/svcerr"
)

// wantPortDown checks an engine that could not have its port: down with the
// port and the cause in the error, every call answered. A port taken is tried
// again; anything else waits for a restart (ErrNotStarted).
func wantPortDown(t *testing.T, e *Engine, port int, cause error) {
	t.Helper()
	down := e.Down()
	var pe *PortError
	if !errors.As(down, &pe) || pe.Port != port || !errors.Is(down, cause) {
		t.Fatalf("Down = %v, want a PortError of %d with %v", down, port, cause)
	}
	if again := cause == syscall.EADDRINUSE; errors.Is(down, ErrNotStarted) == again || pe.Retried() != again {
		t.Errorf("Down = %v: tried again %v, want %v", down, pe.Retried(), again)
	}
	var se *svcerr.Error
	if _, err := e.List(context.Background()); !errors.As(err, &se) || se.Kind != svcerr.Unreachable {
		t.Errorf("List = %v, want Unreachable", err)
	}
	if len(e.ListenAddrs()) != 0 {
		t.Errorf("listens on %v", e.ListenAddrs())
	}
}

// A chosen port that another program has does not make New fail, in each of
// the three ways the engine listens: it stays down, closes at once, leaves
// the mark of the last stop as it was, and starts when the port is free.
func TestPortTakenKeepsTheEngineDown(t *testing.T) {
	for name, change := range map[string]func(*Config){
		"no bind":         func(c *Config) { c.Bind, c.DNS = "", "" },
		"bind and uTP":    func(c *Config) { c.UTP = true },
		"bind, TCP alone": func(*Config) {},
	} {
		t.Run(name, func(t *testing.T) {
			l, err := net.Listen("tcp4", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer l.Close()
			cfg := testConfig(t)
			change(&cfg)
			cfg.Port = l.Addr().(*net.TCPAddr).Port
			before := shutdownMark{Clean: true, Closed: time.Now().Add(-time.Hour).UTC().Truncate(time.Second)}
			writeMark(t, cfg, before)
			e, err := newTest(cfg)
			if err != nil {
				t.Fatalf("New = %v, want an engine that is down", err)
			}
			wantPortDown(t, e, cfg.Port, syscall.EADDRINUSE)
			done := make(chan error, 1)
			go func() { done <- e.Close() }()
			select {
			case err := <-done:
				if err != nil {
					t.Errorf("Close: %v", err)
				}
			case <-time.After(10 * time.Second):
				t.Fatal("Close does not return")
			}
			if m := readMark(t, cfg); !m.Clean || !m.Closed.Equal(before.Closed) {
				t.Errorf("mark of the stop = %+v, want %+v", m, before)
			}
			// Nothing of the first is left open: the same state folder works.
			l.Close()
			if e := newEngine(t, cfg); e.Down() != nil {
				t.Errorf("with the port free: %v", e.Down())
			}
		})
	}
}

// A port the system does not allow (under 1024) is the same.
func TestPortNotAllowedKeepsTheEngineDown(t *testing.T) {
	listenTCP = func(network, addr string) (net.Listener, error) {
		return nil, &net.OpError{Op: "listen", Net: network, Err: os.NewSyscallError("bind", syscall.EACCES)}
	}
	t.Cleanup(func() { listenTCP = net.Listen })
	cfg := testConfig(t)
	cfg.Port = 80
	wantPortDown(t, newEngine(t, cfg), 80, syscall.EACCES)
}

// The port of the web interface is not even tried, free as it is: the
// interface listens after the engine.
func TestPortOfTheWebInterfaceIsNotTaken(t *testing.T) {
	cfg := testConfig(t)
	cfg.Port = freePort(t)
	cfg.WebPort = cfg.Port
	wantPortDown(t, newEngine(t, cfg), cfg.Port, ErrWebPort)
}

// With port 0 the system may give the port of the web interface: the engine
// leaves it and takes another.
func TestAnyPortIsNotThatOfTheWebInterface(t *testing.T) {
	cfg := testConfig(t)
	cfg.WebPort = freePort(t)
	calls := 0
	listenTCP = func(network, addr string) (net.Listener, error) {
		if calls++; calls == 1 {
			addr = net.JoinHostPort("127.0.0.1", strconv.Itoa(cfg.WebPort))
		}
		return net.Listen(network, addr)
	}
	t.Cleanup(func() { listenTCP = net.Listen })
	e := newEngine(t, cfg)
	if e.Down() != nil || calls != 2 || e.listenPort() == cfg.WebPort {
		t.Errorf("down %v, %d tries, port %d (web %d)", e.Down(), calls, e.listenPort(), cfg.WebPort)
	}
	l, err := net.Listen("tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(cfg.WebPort)))
	if err != nil {
		t.Fatalf("the port of the web interface is still taken: %v", err)
	}
	l.Close()
}

const (
	msgPortTaken = "embedded: port taken by another program: the engine is down and tries again"
	msgPortStill = "embedded: port still taken by another program: the engine is down"
	msgPortFree  = "embedded: port free, engine started"
)

// fastPort makes the retry of the port fast; before the engine, which ends
// first.
func fastPort(t *testing.T) {
	t.Helper()
	every, remind := portRetryEvery, bindReminderEvery
	portRetryEvery, bindReminderEvery = 20*time.Millisecond, 100*time.Millisecond
	t.Cleanup(func() { portRetryEvery, bindReminderEvery = every, remind })
}

// takePort listens on a port of 127.0.0.1, in the place of another program.
func takePort(t *testing.T) (net.Listener, int) {
	t.Helper()
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	return l, l.Addr().(*net.TCPAddr).Port
}

// A port taken for a while: the engine starts by itself when it is free, in
// each of the three ways it listens, tells it once, and asks the router for
// the port then, once.
func TestPortFreedStartsTheEngine(t *testing.T) {
	for name, change := range map[string]func(*Config){
		"no bind":         func(*Config) {},
		"bind and uTP":    func(c *Config) { c.Bind, c.DNS, c.UTP = "127.0.0.1", "127.0.0.1:1", true },
		"bind, TCP alone": func(c *Config) { c.Bind, c.DNS = "127.0.0.1", "127.0.0.1:1" },
	} {
		t.Run(name, func(t *testing.T) {
			rec := recordLog(t)
			fastPort(t)
			l, port := takePort(t)
			cfg, h := upnpConfig(t)
			change(&cfg)
			cfg.Port = port
			writeMark(t, cfg, shutdownMark{Clean: true, Closed: time.Now().Add(-time.Hour).UTC()})
			e := upnpEngine(t, cfg, nil)
			var ups atomic.Int64
			e.SetOnUp(func() { ups.Add(1) })
			wantPortDown(t, e, port, syscall.EADDRINUSE)
			waitUntil(t, "the reminder", 10*time.Second, func() bool { return rec.has(msgPortStill) })
			wantPortDown(t, e, port, syscall.EADDRINUSE)
			if m := readMark(t, cfg); !m.Clean {
				t.Error("the mark of the last stop has changed while the engine waits")
			}
			h.mu.Lock()
			if h.searches != 0 {
				t.Errorf("router searched %d times with the engine down", h.searches)
			}
			h.mu.Unlock()
			l.Close()
			waitUntil(t, "the engine up", 10*time.Second, func() bool { return ups.Load() > 0 })
			if e.Down() != nil || e.listenPort() != port {
				t.Errorf("down %v, port %d, want %d", e.Down(), e.listenPort(), port)
			}
			want := 0
			if cfg.Bind == "" {
				routerAnswer(t, e)
				want = 1
			}
			time.Sleep(10 * portRetryEvery)
			h.mu.Lock()
			if h.searches != want || len(h.rules) != want {
				t.Errorf("router searched %d times, rules %v, want %d", h.searches, h.rules, want)
			}
			h.mu.Unlock()
			if n := ups.Load(); n != 1 {
				t.Errorf("onUp called %d times", n)
			}
			if a, b := len(rec.levelRecords(slog.LevelError, msgPortTaken)), len(rec.levelRecords(slog.LevelInfo, msgPortFree)); a != 1 || b != 1 {
				t.Errorf("%d lines of the port taken, %d of the port free, want 1 and 1", a, b)
			}
			if err := e.Close(); err != nil {
				t.Error(err)
			}
			if !readMark(t, cfg).Clean {
				t.Error("no mark of a clean close")
			}
		})
	}
}

// The bind comes back with the port taken: the engine waits for the port too.
func TestBindBackWithThePortTaken(t *testing.T) {
	fastPort(t)
	l, port := takePort(t)
	fakeBind(t, 2)
	cfg := testConfig(t)
	cfg.Bind, cfg.Port = "eth9", port
	e := newEngine(t, cfg)
	if err := e.Down(); !errors.Is(err, ErrBindUnavailable) {
		t.Fatalf("Down = %v", err)
	}
	waitUntil(t, "the port found taken", 10*time.Second, func() bool { return errors.Is(e.Down(), syscall.EADDRINUSE) })
	wantPortDown(t, e, port, syscall.EADDRINUSE)
	l.Close()
	waitUntil(t, "the engine up", 10*time.Second, func() bool { return e.Down() == nil })
}

// Close while the port is waited for returns at once; while the start that
// follows runs, it waits for it, and nothing is left: no router asked, the
// port free, the engine closed.
func TestCloseWhileThePortIsWaitedFor(t *testing.T) {
	closed := func(t *testing.T, e *Engine, during func()) {
		t.Helper()
		done := make(chan error, 1)
		go func() { done <- e.Close() }()
		during()
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("Close: %v", err)
			}
		case <-time.After(10 * time.Second):
			t.Fatal("Close does not return")
		}
		if err := e.Down(); err == nil || err.Error() != "engine closed" {
			t.Errorf("Down = %v, want engine closed", err)
		}
	}
	t.Run("waiting", func(t *testing.T) {
		_, port := takePort(t)
		cfg := testConfig(t)
		cfg.Port = port
		e := newEngine(t, cfg) // the real 30 seconds
		start := time.Now()
		closed(t, e, func() {})
		if d := time.Since(start); d > 5*time.Second {
			t.Errorf("Close took %v", d)
		}
	})
	t.Run("starting", func(t *testing.T) {
		fastPort(t)
		l, port := takePort(t)
		cfg, h := upnpConfig(t)
		cfg.Port = port
		var starts atomic.Int64
		in, out := make(chan struct{}), make(chan struct{})
		e := upnpEngine(t, cfg, func(*torrent.ClientConfig) {
			if starts.Add(1) == 2 {
				close(in)
				<-out
			}
		})
		l.Close()
		select {
		case <-in:
		case <-time.After(10 * time.Second):
			t.Fatal("no second start")
		}
		closed(t, e, func() {
			waitUntil(t, "Close begun", 5*time.Second, func() bool { return e.Down().Error() == "engine closed" })
			close(out)
		})
		h.mu.Lock()
		defer h.mu.Unlock()
		if h.searches != 0 || e.port != nil {
			t.Errorf("router searched %d times by a closed engine", h.searches)
		}
		l, err := net.Listen("tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
		if err != nil {
			t.Fatalf("the port is still taken: %v", err)
		}
		l.Close()
	})
}

// The same port on another address than the web interface's is no conflict:
// the address of the bind decides, that of an interface too.
func TestPortOfTheWebInterfaceOnAnotherAddress(t *testing.T) {
	for _, c := range []struct {
		web, bind string
		conflict  bool
	}{
		{"127.0.0.1", "127.0.0.2", false}, {"127.0.0.1", "127.0.0.1", true}, {"127.0.0.1", "lo", true},
		{"127.0.0.2", "lo", false}, {"0.0.0.0", "127.0.0.2", true}, {"::", "127.0.0.2", true}, {"127.0.0.1", "", true},
	} {
		cfg := testConfig(t)
		cfg.Port = freePort(t)
		cfg.WebPort, cfg.WebHost, cfg.Bind = cfg.Port, c.web, c.bind
		e := newEngine(t, cfg)
		if c.conflict {
			wantPortDown(t, e, cfg.Port, ErrWebPort)
			continue
		}
		l, err := net.Listen("tcp4", net.JoinHostPort(c.web, strconv.Itoa(cfg.Port)))
		if e.Down() != nil || err != nil {
			t.Errorf("web on %s, engine on %s: down %v, web %v", c.web, c.bind, e.Down(), err)
			continue
		}
		l.Close()
	}
}
