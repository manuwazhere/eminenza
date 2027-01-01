package dnscache

import (
	"context"
	"errors"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

var (
	refused = &net.DNSError{Err: "server misbehaving", IsTemporary: true}
	missing = &net.DNSError{Err: "no such host", IsNotFound: true}
	a, b    = net.IPv4(192, 0, 2, 1), net.IPv4(192, 0, 2, 2)
)

// fake is a DNS a test turns.
type fake struct {
	asked atomic.Int32
	mu    sync.Mutex
	ips   []net.IP
	err   error
	takes time.Duration
}

func (f *fake) set(ips []net.IP, err error, takes time.Duration) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ips, f.err, f.takes = ips, err, takes
}

func (f *fake) lookup(ctx context.Context, _, _ string) ([]net.IP, error) {
	f.asked.Add(1)
	f.mu.Lock()
	ips, err, takes := f.ips, f.err, f.takes
	f.mu.Unlock()
	select {
	case <-time.After(takes):
		return ips, err
	case <-ctx.Done():
		return nil, &net.DNSError{Err: ctx.Err().Error(), IsTimeout: true}
	}
}

// Dials at the same time and those of the next ten minutes are one question.
func TestOneQuestionForAll(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := &fake{}
		f.set([]net.IP{a}, nil, time.Second)
		c := New(f.lookup, "ip", nil, Times{})
		var wg sync.WaitGroup
		for i := range 50 {
			wg.Go(func() {
				host := []string{"web.test", "WEB.test"}[i%2]
				if ips, err := c.Addrs(t.Context(), host); err != nil || !ips[0].Equal(a) {
					t.Errorf("%v, %v", ips, err)
				}
			})
		}
		wg.Wait()
		time.Sleep(9 * time.Minute)
		c.Addrs(t.Context(), "web.test")
		if n := f.asked.Load(); n != 1 {
			t.Errorf("asked %d times, want 1", n)
		}
		time.Sleep(2 * time.Minute)
		c.Addrs(t.Context(), "web.test")
		if n := f.asked.Load(); n != 2 {
			t.Errorf("asked %d times after the ten minutes, want 2", n)
		}
	})
}

// The last addresses stay while the DNS refuses or is mute, which holds a dial
// two seconds and not the whole lookup; not when it says the name is gone. A
// DNS that failed is left alone for a while.
func TestTheLastAddresses(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := &fake{}
		f.set([]net.IP{a}, nil, 0)
		c := New(f.lookup, "ip", nil, Times{})
		addrs := func(want net.IP, wantErr error, wantTook time.Duration) {
			t.Helper()
			start := time.Now()
			ips, err := c.Addrs(t.Context(), "web.test")
			if took := time.Since(start); took != wantTook {
				t.Errorf("took %s, want %s", took, wantTook)
			}
			if wantErr != nil {
				if !errors.Is(err, wantErr) || ips != nil {
					t.Errorf("%v, %v; want %v", ips, err, wantErr)
				}
			} else if err != nil || len(ips) != 1 || !ips[0].Equal(want) {
				t.Errorf("%v, %v; want %v", ips, err, want)
			}
		}
		addrs(a, nil, 0)
		f.set(nil, refused, 0)
		time.Sleep(time.Hour)
		addrs(a, nil, 0)
		addrs(a, nil, 0)
		if n := f.asked.Load(); n != 2 {
			t.Errorf("asked %d times, want 2: refused a moment ago", n)
		}
		f.set(nil, nil, time.Hour) // mute
		time.Sleep(time.Minute)
		addrs(a, nil, 2*time.Second)
		time.Sleep(10 * time.Second) // the lookup ends
		addrs(a, nil, 0)
		f.set([]net.IP{b}, nil, 0)
		time.Sleep(time.Minute)
		addrs(b, nil, 0)
		f.set(nil, missing, 0)
		time.Sleep(time.Hour)
		addrs(nil, missing, 0)
		n := f.asked.Load()
		time.Sleep(4 * time.Minute)
		addrs(nil, missing, 0)
		if f.asked.Load() != n {
			t.Error("a name that is not there was asked again within five minutes")
		}
	})
}

// Lookup joins a lookup running, takes a recent answer, and never gives the
// address of before.
func TestLookupIsNeverOld(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := &fake{}
		f.set([]net.IP{a}, nil, time.Second)
		c := New(f.lookup, "ip", nil, Times{})
		var wg sync.WaitGroup
		for range 2 {
			wg.Go(func() { c.Lookup(t.Context(), "udp.test", time.Second) })
		}
		wg.Wait()
		c.Lookup(t.Context(), "udp.test", time.Second)
		if n := f.asked.Load(); n != 1 {
			t.Errorf("asked %d times, want 1", n)
		}
		f.set(nil, refused, 0)
		time.Sleep(2 * time.Second)
		if ips, err := c.Lookup(t.Context(), "udp.test", time.Second); !errors.Is(err, refused) {
			t.Errorf("%v, %v; want the refusal", ips, err)
		}
	})
}

// The lookups running end with stop.
func TestStopEndsTheLookups(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := &fake{}
		f.set(nil, nil, time.Hour)
		stop := make(chan struct{})
		c := New(f.lookup, "ip", stop, Times{})
		start := time.Now()
		time.AfterFunc(time.Second, func() { close(stop) })
		if _, err := c.Addrs(t.Context(), "web.test"); err == nil || time.Since(start) != time.Second {
			t.Errorf("%v after %s", err, time.Since(start))
		}
	})
}

// A dial goes through every address of the name, of the network asked.
func TestDialTriesEveryAddress(t *testing.T) {
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	_, port, _ := net.SplitHostPort(l.Addr().String())
	here, nobody := net.IPv4(127, 0, 0, 1), net.IPv4(127, 0, 0, 2)
	for _, tc := range []struct {
		name, network string
		ips           []net.IP
		ok            bool
	}{
		{"the second", "tcp", []net.IP{nobody, here}, true},
		{"the other family", "tcp", []net.IP{net.IPv6loopback, nobody, here}, true},
		{"the first family", "tcp", []net.IP{here, net.IPv6loopback}, true},
		{"only IPv4", "tcp4", []net.IP{net.IPv6loopback, here}, true},
		{"only IPv6", "tcp6", []net.IP{net.IPv6loopback, here}, false},
		{"none of the family", "tcp6", []net.IP{here}, false},
		{"none answers", "tcp", []net.IP{nobody, net.IPv6loopback}, false},
	} {
		f := &fake{}
		f.set(tc.ips, nil, 0)
		c := New(f.lookup, "ip", nil, Times{})
		conn, err := c.DialContext(&net.Dialer{Timeout: 5 * time.Second})(t.Context(), tc.network, "web.test:"+port)
		if (err == nil) != tc.ok {
			t.Errorf("%s: %v", tc.name, err)
		}
		if conn != nil {
			conn.Close()
		}
	}
}

// A name whose addresses all fail is asked again, once its answer is a minute old.
func TestAnAddressThatFailsIsAskedAgain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := &fake{}
		f.set([]net.IP{a}, nil, 0)
		c := New(f.lookup, "ip", nil, Times{})
		for _, step := range []struct {
			after time.Duration
			want  int32
		}{{0, 1}, {30 * time.Second, 1}, {31 * time.Second, 2}} {
			time.Sleep(step.after)
			c.Addrs(t.Context(), "web.test")
			c.failed("web.test")
			c.Addrs(t.Context(), "web.test")
			if n := f.asked.Load(); n != step.want {
				t.Errorf("asked %d times, want %d", n, step.want)
			}
		}
	})
}

// A name is asked as it is, never under the search domains of the system: one
// with a wildcard would answer for it while its own DNS refuses.
func TestNoSearchDomains(t *testing.T) {
	var got string
	c := New(func(_ context.Context, _, host string) ([]net.IP, error) { got = host; return []net.IP{a}, nil }, "ip", nil, Times{})
	for host, want := range map[string]string{"web.test": "web.test.", "WEB2.test.": "web2.test.", "solver": "solver", "localhost": "localhost"} {
		if _, err := c.Addrs(t.Context(), host); err != nil || got != want {
			t.Errorf("%s: asked %q, want %q; %v", host, got, want, err)
		}
	}
}
