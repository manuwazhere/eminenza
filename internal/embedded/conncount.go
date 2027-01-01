package embedded

import (
	"net"
	"net/netip"
	"slices"
	"strings"
	"sync"

	"github.com/anacrolix/torrent"
)

// ConnKind is a kind of connection with a peer: who opened it, over what,
// on which family of addresses.
type ConnKind struct {
	Direction string // "in" or "out"
	Transport string // "tcp" or "utp"
	Family    string // "v4" or "v6"
}

// ConnCount is what the engine saw of one kind of connection since the
// last reset.
type ConnCount struct {
	Total    int // opened (handshake done, added to a torrent)
	Peak     int // most open at once
	WithData int // that brought at least one useful block
}

// connCounter counts the connections with the peers from the library's
// public callbacks, for a diagnosis of the spike: it only records, the
// library's behaviour does not change. The callbacks are called with the
// library's lock held, so it never calls back into the library.
type connCounter struct {
	mu     sync.Mutex
	open   map[*torrent.PeerConn]ConnKind
	data   map[*torrent.PeerConn]bool // the connections of open that brought data
	now    map[ConnKind]int
	counts map[ConnKind]*ConnCount
}

func newConnCounter() *connCounter {
	c := &connCounter{}
	c.reset()
	return c
}

// reset starts the counts again; the connections open now count as opened
// from here.
func (c *connCounter) reset() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.counts = map[ConnKind]*ConnCount{}
	c.now = map[ConnKind]int{}
	c.data = map[*torrent.PeerConn]bool{}
	if c.open == nil {
		c.open = map[*torrent.PeerConn]ConnKind{}
	}
	for _, k := range c.open {
		c.opened(k)
	}
}

func (c *connCounter) opened(k ConnKind) {
	n := c.counts[k]
	if n == nil {
		n = &ConnCount{}
		c.counts[k] = n
	}
	n.Total++
	c.now[k]++
	n.Peak = max(n.Peak, c.now[k])
}

func (c *connCounter) install(cb *torrent.Callbacks) {
	cb.PeerConnAdded = append(cb.PeerConnAdded, func(pc *torrent.PeerConn) {
		k := kindOf(pc)
		c.mu.Lock()
		c.open[pc] = k
		c.opened(k)
		c.mu.Unlock()
	})
	prev := cb.PeerConnClosed
	cb.PeerConnClosed = func(pc *torrent.PeerConn) {
		if prev != nil {
			prev(pc)
		}
		c.mu.Lock()
		if k, ok := c.open[pc]; ok {
			delete(c.open, pc)
			delete(c.data, pc)
			c.now[k]--
		}
		c.mu.Unlock()
	}
	cb.ReceivedUsefulData = append(cb.ReceivedUsefulData, func(ev torrent.ReceivedUsefulDataEvent) {
		// The source of the data is a *PeerConn or a web seed (never opened here).
		pc, isConn := ev.Source.TryAsPeerConn()
		if !isConn {
			return
		}
		c.mu.Lock()
		if k, ok := c.open[pc]; ok && !c.data[pc] {
			c.data[pc] = true
			c.counts[k].WithData++
		}
		c.mu.Unlock()
	})
}

func (c *connCounter) snapshot() map[ConnKind]ConnCount {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make(map[ConnKind]ConnCount, len(c.counts))
	for k, n := range c.counts {
		out[k] = *n
	}
	return out
}

// kindOf reads the kind of a connection from exported fields: an incoming
// one has the discovery "I"; the network says tcp or udp (uTP); the family
// comes from the remote address, an IPv4 mapped in IPv6 being v4.
func kindOf(pc *torrent.PeerConn) ConnKind {
	k := ConnKind{Direction: "out", Transport: "tcp", Family: "?"}
	if pc.Discovery == torrent.PeerSourceIncoming {
		k.Direction = "in"
	}
	if strings.HasPrefix(pc.Network, "udp") {
		k.Transport = "utp"
	}
	if pc.RemoteAddr != nil {
		host, _, err := net.SplitHostPort(pc.RemoteAddr.String())
		if a, perr := netip.ParseAddr(host); err == nil && perr == nil {
			k.Family = map[bool]string{true: "v4", false: "v6"}[a.Unmap().Is4()]
		}
	}
	return k
}

// CountConns starts the counts of the connections again (with Config.
// CountConns; otherwise it does nothing).
func (e *Engine) CountConns() {
	if e.conns != nil {
		e.conns.reset()
	}
}

// ConnCounts is what the engine saw of the connections since the last
// CountConns, by kind, sorted; nil without Config.CountConns.
func (e *Engine) ConnCounts() ([]ConnKind, map[ConnKind]ConnCount) {
	if e.conns == nil {
		return nil, nil
	}
	m := e.conns.snapshot()
	ks := make([]ConnKind, 0, len(m))
	for k := range m {
		ks = append(ks, k)
	}
	slices.SortFunc(ks, func(a, b ConnKind) int {
		return strings.Compare(a.Direction+a.Transport+a.Family, b.Direction+b.Transport+b.Family)
	})
	return ks, m
}
