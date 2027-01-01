package embedded

import (
	"context"
	"errors"
	"fmt"
	"net"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/manuwazhere/eminenza/internal/dnscache"
)

// ErrBindUnavailable: the bind is set but its address is not there (the
// engine looks for it again; app.EngineDownMessage knows it as a cause).
var ErrBindUnavailable = errors.New("bind address not available")

// bindIP finds the IPv4 address of a bind (findBindIP); a variable so that a
// test can make the bind come and go.
var bindIP = findBindIP

// bindRetryEvery is how often an engine whose bind is not there looks for it
// again (startRetry); the tests lower it.
var bindRetryEvery = 5 * time.Second

// portRetryEvery is the same for a port taken by another program.
var portRetryEvery = 30 * time.Second

// bindReminderEvery is how often, while the bind is still not there (or
// the port still taken), a
// WARN says so, so that the log is not filled every bindRetryEvery.
var bindReminderEvery = 5 * time.Minute

// findBindIP returns the IPv4 address of bind: the address itself, or the
// first IPv4 address of the interface with that name.
func findBindIP(bind string) (net.IP, error) {
	if ip := net.ParseIP(bind); ip != nil {
		if ip.To4() == nil {
			return nil, fmt.Errorf("bind %s: only IPv4 is supported", bind)
		}
		// The address must be one of the machine's.
		l, err := net.ListenPacket("udp4", net.JoinHostPort(bind, "0"))
		if err != nil {
			return nil, fmt.Errorf("bind %s: %w", bind, ErrBindUnavailable)
		}
		l.Close()
		return ip.To4(), nil
	}
	ifi, err := net.InterfaceByName(bind)
	if err != nil {
		return nil, fmt.Errorf("bind %s: %w", bind, ErrBindUnavailable)
	}
	addrs, err := ifi.Addrs()
	if err != nil {
		return nil, fmt.Errorf("bind %s: %w", bind, ErrBindUnavailable)
	}
	for _, a := range addrs {
		if n, ok := a.(*net.IPNet); ok && n.IP.To4() != nil {
			return n.IP.To4(), nil
		}
	}
	return nil, fmt.Errorf("bind %s: no IPv4 address: %w", bind, ErrBindUnavailable)
}

// bound is what leaves from the bind address: dials, packets and DNS. With no
// bind it is only the names, asked to TORRENT_DNS or, with that empty too, to
// the DNS of the system.
type bound struct {
	ip       net.IP // nil: no bind
	resolver *net.Resolver
	server   string          // the DNS the resolver asks; empty: those of the system
	dialer   *net.Dialer     // TCP, with the bound resolver
	names    *dnscache.Cache // of the resolver: every name of the engine is asked through it
}

// newBound is for the address ip (nil: no bind) and the names asked to
// dnsServer (empty, only with no bind: to the DNS of the system).
func newBound(ip net.IP, dnsServer string) *bound {
	b := &bound{ip: ip, server: dnsServer}
	defer b.remember(nil)
	if ip == nil && dnsServer == "" {
		b.resolver = net.DefaultResolver
		b.dialer = &net.Dialer{Timeout: 20 * time.Second}
		return b
	}
	b.resolver = &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
		var local net.Addr = &net.UDPAddr{IP: ip}
		if strings.HasPrefix(network, "tcp") {
			local = &net.TCPAddr{IP: ip}
		}
		d := net.Dialer{LocalAddr: local, Timeout: 10 * time.Second}
		return d.DialContext(ctx, network, dnsServer)
	}}
	b.dialer = &net.Dialer{LocalAddr: &net.TCPAddr{IP: ip}, Resolver: b.resolver, Timeout: 20 * time.Second}
	return b
}

// DNS are the servers the engine that runs asks for the names (host:port), in
// the order it asks them; system: they are those of the system, read now, as
// its resolver does. None while the engine does not run.
func (e *Engine) DNS(ctx context.Context) (servers []string, system bool) {
	e.mu.Lock()
	b, down := e.resolving, e.down
	e.mu.Unlock()
	switch {
	case b == nil || down != nil:
		return nil, false
	case b.server != "":
		return []string{b.server}, false
	}
	return systemDNS(ctx), true
}

// systemDNS are the servers of the DNS of the system. The library has no way
// to say them: its resolver is given a name to look up and a dial that notes
// the server and refuses, so that nothing leaves.
func systemDNS(ctx context.Context) []string {
	var mu sync.Mutex
	var servers []string
	r := &net.Resolver{PreferGo: true, Dial: func(_ context.Context, _, server string) (net.Conn, error) {
		mu.Lock()
		defer mu.Unlock()
		if !slices.Contains(servers, server) {
			servers = append(servers, server)
		}
		return nil, errors.New("only the server is wanted")
	}}
	r.LookupIP(ctx, "ip4", "dns.invalid.")
	mu.Lock()
	defer mu.Unlock()
	return servers
}

// remember makes the memory of the names, whose lookups end with stop.
func (b *bound) remember(stop <-chan struct{}) {
	network := "ip"
	if b.ip != nil {
		network = "ip4"
	}
	b.names = dnscache.New(b.resolver.LookupIP, network, stop, dnscache.Times{})
}

// errNoFamily: the name is there, with no address of the family asked.
var errNoFamily = errors.New("no address of this family")

// lookupFamily gives the addresses of network ("ip4" or "ip6") of a name, from
// an answer at most maxAge old. Both families come from one lookup.
func (b *bound) lookupFamily(ctx context.Context, network, host string, maxAge time.Duration) ([]net.IP, error) {
	ips, err := b.names.Lookup(ctx, host, maxAge)
	if err != nil {
		return nil, err
	}
	ips = slices.DeleteFunc(ips, func(ip net.IP) bool { return (ip.To4() != nil) != (network == "ip4") })
	if len(ips) == 0 {
		return nil, fmt.Errorf("%s: %w", host, errNoFamily)
	}
	return ips, nil
}

// dialContext dials TCP, the names from the memory; with the bind from its address only: tcp6 is refused.
func (b *bound) dialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	if network == "tcp" && b.ip != nil {
		network = "tcp4"
	}
	return b.names.DialContext(b.dialer)(ctx, network, addr)
}

// listenPair opens the sockets of the peers on the bind address with uTP
// off: with udp, a UDP socket for the DHT first, on port (0: any), then the
// TCP listener on the same port; without, the TCP listener alone.
func (b *bound) listenPair(port int, udp bool) (net.PacketConn, net.Listener, error) {
	host := b.ip.String()
	if !udp {
		l, err := listenTCP("tcp4", net.JoinHostPort(host, strconv.Itoa(port)))
		return nil, l, err
	}
	pc, err := net.ListenPacket("udp4", net.JoinHostPort(host, strconv.Itoa(port)))
	if err != nil {
		return nil, nil, err
	}
	l, err := listenTCP("tcp4", net.JoinHostPort(host, strconv.Itoa(pc.LocalAddr().(*net.UDPAddr).Port)))
	if err != nil {
		pc.Close()
		return nil, nil, err
	}
	return pc, l, nil
}

// listenPacket is for the UDP trackers: from the bind address, any port.
func (b *bound) listenPacket(network, _ string) (net.PacketConn, error) {
	if network == "udp" || network == "udp6" {
		network = "udp4"
	}
	return net.ListenPacket(network, net.JoinHostPort(b.ip.String(), "0"))
}
