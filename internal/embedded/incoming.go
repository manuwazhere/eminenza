package embedded

import (
	"net"
	"net/netip"
	"strings"
	"sync/atomic"
	"time"

	"github.com/anacrolix/torrent"
)

// What a connection a peer opened to us says of the port. The library marks it
// as found by "I" (PeerSourceIncoming) before its handshake, and calls
// CompletedHandshake after it, without its lock.

// origin is where an incoming connection comes from, and what it proves.
type origin int

const (
	fromOutside   origin = iota // TCP over IPv4 from a public address: the port is open
	fromIPv6                    // a public IPv6 address: it says nothing of the port over IPv4
	fromElsewhere               // the home, or uTP over IPv4: a peer we wrote to first gets in with the port closed
	origins
)

// notPublic are the blocks that are no address of a peer on the Internet and
// that netip does not know as such.
var notPublic = func() (out []netip.Prefix) {
	for _, s := range []string{
		"0.0.0.0/8", "100.64.0.0/10" /* CGNAT */, "192.0.0.0/24", "192.0.2.0/24", "192.88.99.0/24",
		"198.18.0.0/15", "198.51.100.0/24", "203.0.113.0/24", "240.0.0.0/4",
		"2001:db8::/32", "3fff::/20",
	} {
		out = append(out, netip.MustParsePrefix(s))
	}
	return out
}()

// ipv6Internet is what is given out of IPv6.
var ipv6Internet = netip.MustParsePrefix("2000::/3")

// publicAddr reports whether a, not mapped, is an address of the Internet.
func publicAddr(a netip.Addr) bool {
	if !a.IsGlobalUnicast() || a.IsPrivate() || a.Is6() && !ipv6Internet.Contains(a) {
		return false
	}
	for _, p := range notPublic {
		if p.Contains(a) {
			return false
		}
	}
	return true
}

// originOf judges an incoming connection from its network ("tcp", or "udp" for
// uTP) and its remote address, "host:port". An IPv4 address mapped in IPv6 is
// IPv4. What is not understood proves nothing.
func originOf(network, remote string) origin {
	host, _, err := net.SplitHostPort(remote)
	if err != nil {
		return fromElsewhere
	}
	a, err := netip.ParseAddr(host)
	if err != nil {
		return fromElsewhere
	}
	a = a.Unmap().WithZone("")
	switch {
	case !publicAddr(a):
		return fromElsewhere
	case a.Is6():
		return fromIPv6
	case strings.HasPrefix(network, "tcp"):
		return fromOutside
	}
	return fromElsewhere
}

// incoming are the times of the last incoming connection of each origin, in
// Unix nanoseconds; 0: none.
type incoming [origins]atomic.Int64

func (in *incoming) last(o origin) time.Time {
	if ns := in[o].Load(); ns != 0 {
		return time.Unix(0, ns)
	}
	return time.Time{}
}

// onHandshake notes the time of a connection a peer opened to us, once its
// handshake is complete. The library's callback, without its lock.
func (e *Engine) onHandshake(pc *torrent.PeerConn, _ torrent.InfoHash) {
	if pc.Discovery != torrent.PeerSourceIncoming {
		return
	}
	remote := ""
	if pc.RemoteAddr != nil {
		remote = pc.RemoteAddr.String()
	}
	e.incoming[originOf(pc.Network, remote)].Store(e.now().UnixNano())
}
