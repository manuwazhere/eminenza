// Package dnscache remembers the addresses of the names the app connects to.
// Every torrent, tracker and page that needs a name shares one question, and
// a name that was resolved keeps its last addresses while the DNS refuses or
// does not answer (a Pi-hole over its limit of questions refuses them all).
// Only the address dialled comes from here: the host of a request, and the
// name its certificate is checked against, stay those of the caller.
package dnscache

import (
	"context"
	"errors"
	"maps"
	"net"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"time"
)

// Times are the times of a cache; a zero is its default.
type Times struct {
	Lookup   time.Duration // the longest lookup (10 s)
	Keep     time.Duration // how long an answer is used without asking again (10 min)
	Retry    time.Duration // how long a DNS that failed is left alone for that name (30 s)
	Missing  time.Duration // the same for a name the DNS says is not there (5 min)
	Patience time.Duration // how long a dial waits for the DNS when it has an old address (2 s)
}

func (t Times) orDefaults() Times {
	for _, d := range []struct {
		v   *time.Duration
		def time.Duration
	}{{&t.Lookup, 10 * time.Second}, {&t.Keep, 10 * time.Minute}, {&t.Retry, 30 * time.Second}, {&t.Missing, 5 * time.Minute}, {&t.Patience, 2 * time.Second}} {
		if *d.v == 0 {
			*d.v = d.def
		}
	}
	return t
}

// unusedFor is how long a name nobody asks for is remembered.
const unusedFor = 24 * time.Hour

// moved is how old an answer must be for a dial that failed at all its
// addresses to have the name asked again: they may have changed.
const moved = time.Minute

// Cache is safe for concurrent use.
type Cache struct {
	lookup  func(ctx context.Context, network, host string) ([]net.IP, error)
	network string
	stop    <-chan struct{}
	times   Times

	mu sync.Mutex // a leaf: nothing is called with it held
	m  map[string]*entry
}

type entry struct {
	ips    []net.IP  // of the last good answer
	err    error     // of the last lookup; nil: it was good
	asked  time.Time // when the last lookup ended
	next   time.Time // when a dial asks again
	used   time.Time
	flight chan struct{} // closed when the lookup running ends; nil: none runs
}

// New makes a cache that asks lookup, as (*net.Resolver).LookupIP, for the
// addresses of network: "ip4", or "ip" for IPv4 and IPv6 in one lookup. The
// lookups running end when stop is closed (nil: never).
func New(lookup func(ctx context.Context, network, host string) ([]net.IP, error), network string, stop <-chan struct{}, times Times) *Cache {
	return &Cache{lookup: lookup, network: network, stop: stop, times: times.orDefaults(), m: map[string]*entry{}}
}

// entryOf is the entry of a name, made when it is not there. With mu held.
func (c *Cache) entryOf(host string, now time.Time) *entry {
	e := c.m[host]
	if e == nil {
		maps.DeleteFunc(c.m, func(_ string, e *entry) bool { return e.flight == nil && now.Sub(e.used) > unusedFor })
		e = &entry{}
		c.m[host] = e
	}
	e.used = now
	return e
}

// ask starts the lookup of a name, or joins the one running. With mu held;
// the lookup runs without it.
func (c *Cache) ask(host string, e *entry) <-chan struct{} {
	if e.flight != nil {
		return e.flight
	}
	done := make(chan struct{})
	e.flight = done
	ctx, cancel := context.WithTimeout(context.Background(), c.times.Lookup)
	go func() {
		select {
		case <-c.stop:
			cancel()
		case <-ctx.Done():
		}
	}()
	go func() {
		defer cancel()
		ips, err := c.lookup(ctx, c.network, absolute(host))
		if err == nil && len(ips) == 0 {
			err = &net.DNSError{Err: "no address", Name: host, IsNotFound: true}
		}
		c.mu.Lock()
		defer c.mu.Unlock()
		now := time.Now()
		e.asked, e.err, e.flight = now, err, nil
		var de *net.DNSError
		switch {
		case err == nil:
			e.ips, e.next = ips, now.Add(c.times.Keep)
		case errors.As(err, &de) && de.IsNotFound:
			e.ips, e.next = nil, now.Add(c.times.Missing)
		default: // the addresses of before stay
			e.next = now.Add(c.times.Retry)
		}
		close(done)
	}()
	return done
}

// absolute is a name with the dot at its end, which keeps the resolver from
// trying it also under the search domains of the system: with a DNS that
// refuses, these would double the questions, and one with a wildcard would
// answer for a name that is not its own. One without a dot is of the local
// network and stays as it is.
func absolute(host string) string {
	if !strings.Contains(host, ".") || strings.HasSuffix(host, ".") {
		return host
	}
	return host + "."
}

// Lookup gives the addresses of a name from a lookup, good or not, that ended
// at most maxAge ago, asking when there is none. Never an older address.
func (c *Cache) Lookup(ctx context.Context, host string, maxAge time.Duration) ([]net.IP, error) {
	host = strings.ToLower(host)
	c.mu.Lock()
	now := time.Now()
	e := c.entryOf(host, now)
	if e.asked.IsZero() || e.flight != nil || now.Sub(e.asked) > maxAge {
		done := c.ask(host, e)
		c.mu.Unlock()
		select {
		case <-done:
		case <-ctx.Done():
			return nil, &net.DNSError{Err: ctx.Err().Error(), Name: host, IsTimeout: true}
		}
		c.mu.Lock()
	}
	defer c.mu.Unlock()
	if e.err != nil {
		return nil, e.err
	}
	return slices.Clone(e.ips), nil
}

// Addrs gives the addresses to dial for a name: those known while they are
// recent, else those of a new lookup, else, when the DNS refuses or is mute,
// the last it gave.
func (c *Cache) Addrs(ctx context.Context, host string) ([]net.IP, error) {
	host = strings.ToLower(host)
	c.mu.Lock()
	now := time.Now()
	e := c.entryOf(host, now)
	if !now.Before(e.next) {
		done := c.ask(host, e)
		var enough <-chan time.Time
		if len(e.ips) > 0 {
			t := time.NewTimer(c.times.Patience)
			defer t.Stop()
			enough = t.C
		}
		c.mu.Unlock()
		select {
		case <-done:
		case <-enough: // the lookup goes on for the next dial
		case <-ctx.Done():
			return nil, &net.DNSError{Err: ctx.Err().Error(), Name: host, IsTimeout: true}
		}
		c.mu.Lock()
	}
	defer c.mu.Unlock()
	if len(e.ips) > 0 {
		return slices.Clone(e.ips), nil
	}
	return nil, e.err
}

// failed has a name asked again at the next dial, after one that reached none
// of its addresses.
func (c *Cache) failed(host string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := time.Now()
	if e := c.m[strings.ToLower(host)]; e != nil && e.err == nil && now.Sub(e.asked) > moved {
		e.next = now
	}
}

// DialContext is the DialContext of d with the names resolved here.
func (c *Cache) DialContext(d *net.Dialer) func(ctx context.Context, network, addr string) (net.Conn, error) {
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(addr)
		if err != nil || host == "" {
			return d.DialContext(ctx, network, addr)
		}
		if _, err := netip.ParseAddr(host); err == nil {
			return d.DialContext(ctx, network, addr)
		}
		if d.Timeout > 0 { // of the name and of every address together
			var cancel context.CancelFunc
			ctx, cancel = context.WithTimeout(ctx, d.Timeout)
			defer cancel()
		}
		ips, err := c.Addrs(ctx, host)
		if err != nil {
			return nil, &net.OpError{Op: "dial", Net: network, Err: err}
		}
		// As the standard library does (RFC 6555): the family of the first
		// address, and the other one beside it when the first is slow.
		var first, other []string
		for _, ip := range ips {
			is4 := ip.To4() != nil
			if is4 && strings.HasSuffix(network, "6") || !is4 && strings.HasSuffix(network, "4") {
				continue
			}
			at := net.JoinHostPort(ip.String(), port)
			if len(first) == 0 || is4 == (net.ParseIP(hostOf(first[0])).To4() != nil) {
				first = append(first, at)
			} else {
				other = append(other, at)
			}
		}
		if len(first) == 0 {
			return nil, &net.OpError{Op: "dial", Net: network, Err: &net.DNSError{Err: "no address of this family", Name: host, IsNotFound: true}}
		}
		conn, err := dialBoth(ctx, d, network, first, other)
		if err != nil && !errors.Is(ctx.Err(), context.Canceled) {
			c.failed(host)
		}
		return conn, err
	}
}

func hostOf(addr string) string {
	host, _, _ := net.SplitHostPort(addr)
	return host
}

// otherFamilyAfter is how long the first family is alone (net.Dialer's).
const otherFamilyAfter = 300 * time.Millisecond

// dialBoth dials the addresses of first, and those of other too once first
// failed or is slow; the first connection wins.
func dialBoth(ctx context.Context, d *net.Dialer, network string, first, other []string) (net.Conn, error) {
	if len(other) == 0 {
		return dialEach(ctx, d, network, first)
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	type result struct {
		conn net.Conn
		err  error
	}
	results := make(chan result)
	start := func(addrs []string) {
		conn, err := dialEach(ctx, d, network, addrs)
		select {
		case results <- result{conn, err}:
		case <-ctx.Done(): // the other one won
			if conn != nil {
				conn.Close()
			}
		}
	}
	go start(first)
	slow := time.NewTimer(otherFamilyAfter)
	defer slow.Stop()
	var firstErr error
	for running, both := 1, false; ; {
		select {
		case <-slow.C:
		case <-ctx.Done():
			return nil, &net.OpError{Op: "dial", Net: network, Err: ctx.Err()}
		case r := <-results:
			if r.err == nil {
				return r.conn, nil
			}
			if firstErr == nil {
				firstErr = r.err
			}
			if running--; both && running == 0 {
				return nil, firstErr
			}
		}
		if !both {
			both = true
			running++
			go start(other)
		}
	}
}

// dialEach dials the addresses one after the other, each with its share of
// the time left, at least two seconds.
func dialEach(ctx context.Context, d *net.Dialer, network string, addrs []string) (net.Conn, error) {
	var firstErr error
	for i, addr := range addrs {
		actx, cancel := ctx, context.CancelFunc(func() {})
		if end, ok := ctx.Deadline(); ok {
			share := max(time.Until(end)/time.Duration(len(addrs)-i), 2*time.Second)
			actx, cancel = context.WithTimeout(ctx, share)
		}
		conn, err := d.DialContext(actx, network, addr)
		cancel()
		if err == nil {
			return conn, nil
		}
		if firstErr == nil {
			firstErr = err
		}
		if ctx.Err() != nil {
			break
		}
	}
	return nil, firstErr
}
