package embedded

import (
	"context"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/anacrolix/dht/v2"
	"github.com/anacrolix/torrent"

	"github.com/manuwazhere/eminenza/internal/upnp"
)

// house is a network with one router, and how many times it was searched.
type house struct {
	mu       sync.Mutex
	searches int
	rules    map[upnp.Proto]upnp.Rule
	silent   bool
}

func (h *house) find(context.Context) ([]upnp.Router, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.searches++
	return []upnp.Router{h}, nil
}

func (h *house) Name() string             { return "router" }
func (h *house) LocalIP() (string, error) { return "192.0.2.2", nil }
func (h *house) CanAny() bool             { return false }

func (h *house) AddAny(context.Context, upnp.Rule) (int, error) { return 0, upnp.ErrAnswer }

func (h *house) Mapping(ctx context.Context, p upnp.Proto, external int) (upnp.Entry, error) {
	h.mu.Lock()
	silent := h.silent
	r, ok := h.rules[p]
	h.mu.Unlock()
	if silent {
		<-ctx.Done()
		return upnp.Entry{}, ctx.Err()
	}
	if !ok || r.External != external {
		return upnp.Entry{}, &upnp.Error{Code: upnp.CodeNoSuchEntry}
	}
	return upnp.Entry{Client: r.Client, Port: r.Port, Enabled: true, Desc: r.Desc}, nil
}

func (h *house) Add(_ context.Context, r upnp.Rule) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.rules[r.Proto] = r
	return nil
}

func (h *house) Delete(_ context.Context, p upnp.Proto, _ int) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(h.rules, p)
	return nil
}

func upnpConfig(t *testing.T) (Config, *house) {
	h := &house{rules: map[upnp.Proto]upnp.Rule{}}
	cfg := testConfig(t)
	cfg.Bind, cfg.DNS, cfg.UPnP = "", "", true
	cfg.hooks.routers, cfg.hooks.routerTimes = h.find, upnp.Times{Close: 200 * time.Millisecond}
	return cfg, h
}

// onLoopback keeps an engine without a bind on 127.0.0.1, with the library's
// port forwarding seen off.
func onLoopback(t *testing.T, more func(*torrent.ClientConfig)) func(*torrent.ClientConfig) {
	return func(tc *torrent.ClientConfig) {
		if !tc.NoDefaultPortForwarding {
			t.Error("the library opens the port by itself")
		}
		tc.ListenHost = func(string) string { return "127.0.0.1" }
		tc.DisableIPv6 = true
		if more != nil {
			more(tc)
		}
	}
}

func upnpEngine(t *testing.T, cfg Config, more func(*torrent.ClientConfig)) *Engine {
	t.Helper()
	e, err := newEngineWith(cfg, time.Now, onLoopback(t, more))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { e.Close() })
	return e
}

func routerAnswer(t *testing.T, e *Engine) upnp.Status {
	t.Helper()
	for end := time.Now().Add(2 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		if st := netStats(t, e).Router; st.State == upnp.Answered {
			return st
		}
	}
	t.Fatalf("the router never answered: %+v", e.portStatus())
	return upnp.Status{}
}

// With port 0 the port asked for is the one the engine really has; UDP too
// with uTP, or with the DHT alone, and only then. Close removes them.
func TestPortOpenedOnTheRouter(t *testing.T) {
	for name, c := range map[string]struct {
		utp  bool
		more func(*torrent.ClientConfig)
		udp  bool
	}{
		"TCP alone": {},
		"uTP":       {utp: true, udp: true},
		"DHT without uTP": {udp: true, more: func(tc *torrent.ClientConfig) {
			tc.NoDHT = false
			tc.DhtStartingNodes = func(string) dht.StartingNodesGetter { return func() ([]dht.Addr, error) { return nil, nil } }
		}},
	} {
		t.Run(name, func(t *testing.T) {
			cfg, h := upnpConfig(t)
			cfg.UTP = c.utp
			e := upnpEngine(t, cfg, c.more)
			st := routerAnswer(t, e)
			port := e.listenPort()
			if port == 0 || st.Port != port || st.TCP.Outcome != upnp.Open || st.TCP.External != port || (st.UDP.Outcome == upnp.Open) != c.udp {
				t.Errorf("port %d: %+v", port, st)
			}
			if c.udp {
				// The UDP port really used is the same.
				l, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: port})
				if err == nil {
					l.Close()
					t.Errorf("nothing listens on UDP %d", port)
				}
			}
			h.mu.Lock()
			if r := h.rules[upnp.TCP]; r.Port != port || r.Client != "192.0.2.2" {
				t.Errorf("rule = %+v", r)
			}
			h.mu.Unlock()
			if err := e.Close(); err != nil {
				t.Error(err)
			}
			if len(h.rules) != 0 {
				t.Errorf("rules left = %v", h.rules)
			}
		})
	}
}

// With an interface chosen, or UPnP off, no router is ever looked for.
func TestNoRouterSearchedWithTheBind(t *testing.T) {
	for _, c := range []struct {
		bind string
		upnp bool
		want upnp.State
	}{{"127.0.0.1", true, upnp.Bound}, {"", false, upnp.Off}} {
		cfg, h := upnpConfig(t)
		cfg.Bind, cfg.UPnP = c.bind, c.upnp
		if c.bind != "" {
			cfg.DNS = "127.0.0.1:1"
		}
		lib := onLoopback(t, nil)
		e, err := newEngineWith(cfg, time.Now, lib)
		if err != nil {
			t.Fatal(err)
		}
		time.Sleep(50 * time.Millisecond)
		if st := netStats(t, e).Router; st != (upnp.Status{State: c.want}) || e.port != nil {
			t.Errorf("%+v: %+v", c, st)
		}
		if err := e.Close(); err != nil {
			t.Error(err)
		}
		if h.searches != 0 {
			t.Errorf("%+v: searched %d times", c, h.searches)
		}
	}
}

// A router that does not answer does not hold Close, whose mark is written.
func TestCloseWithTheRouterSilent(t *testing.T) {
	cfg, h := upnpConfig(t)
	e := upnpEngine(t, cfg, nil)
	routerAnswer(t, e)
	h.mu.Lock()
	h.silent = true
	h.mu.Unlock()
	start := time.Now()
	if err := e.Close(); err != nil {
		t.Error(err)
	}
	if d := time.Since(start); d > time.Second {
		t.Errorf("Close took %v", d)
	}
	if !readMark(t, cfg).Clean {
		t.Error("the mark of a clean close is not there")
	}
}

// Without the router of a test there is none: offline, and in a test binary
// (upnp.Discover refuses there).
func TestNoRouterOffline(t *testing.T) {
	cfg, _ := upnpConfig(t)
	cfg.hooks = nil
	if e := upnpEngine(t, cfg, nil); e.port != nil || e.portStatus() != (upnp.Status{}) {
		t.Errorf("status = %+v", e.portStatus())
	}
}
