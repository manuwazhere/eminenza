package embedded

import (
	"net"
	"testing"
	"time"

	"github.com/anacrolix/torrent"
)

// The proof that the port is open is one kind only: TCP over IPv4 from an
// address of the Internet. 11.0.0.1 and 2a00::1 stand for the real ones.
func TestOriginOfAnIncomingConnection(t *testing.T) {
	for _, c := range []struct {
		network, remote string
		want            origin
	}{
		{"tcp", "11.0.0.1:51413", fromOutside},
		{"tcp4", "11.0.0.1:51413", fromOutside},
		{"tcp", "[::ffff:11.0.0.1]:51413", fromOutside},
		{"tcp", "100.63.255.255:1", fromOutside},
		{"tcp", "100.128.0.0:1", fromOutside},
		{"tcp", "172.32.0.1:1", fromOutside},
		{"udp", "11.0.0.1:51413", fromElsewhere},
		{"udp4", "[::ffff:11.0.0.1]:51413", fromElsewhere},
		{"", "11.0.0.1:51413", fromElsewhere},
		{"tcp", "[2a00::1]:51413", fromIPv6},
		{"udp", "[2a00::1]:51413", fromIPv6},
		{"tcp", "192.168.50.20:1", fromElsewhere},
		{"tcp", "[::ffff:192.168.50.20]:1", fromElsewhere},
		{"tcp", "10.0.0.1:1", fromElsewhere},
		{"tcp", "172.16.0.1:1", fromElsewhere},
		{"tcp", "127.0.0.1:1", fromElsewhere},
		{"tcp", "169.254.1.1:1", fromElsewhere},
		{"tcp", "100.64.0.1:1", fromElsewhere},
		{"tcp", "100.127.255.255:1", fromElsewhere},
		{"tcp", "224.0.0.1:1", fromElsewhere},
		{"tcp", "239.1.1.1:1", fromElsewhere},
		{"tcp", "0.0.0.0:1", fromElsewhere},
		{"tcp", "0.1.2.3:1", fromElsewhere},
		{"tcp", "192.0.2.7:1", fromElsewhere},
		{"tcp", "198.51.100.7:1", fromElsewhere},
		{"tcp", "203.0.113.7:1", fromElsewhere},
		{"tcp", "198.18.0.1:1", fromElsewhere},
		{"tcp", "240.0.0.1:1", fromElsewhere},
		{"tcp", "255.255.255.255:1", fromElsewhere},
		{"tcp", "[::1]:1", fromElsewhere},
		{"tcp", "[fe80::1%eth0]:1", fromElsewhere},
		{"tcp", "[fd00::1]:1", fromElsewhere},
		{"tcp", "[ff02::1]:1", fromElsewhere},
		{"tcp", "[2001:db8::1]:1", fromElsewhere},
		{"tcp", "", fromElsewhere},
		{"tcp", "un.nome:1", fromElsewhere},
	} {
		if got := originOf(c.network, c.remote); got != c.want {
			t.Errorf("originOf(%q, %q) = %d, want %d", c.network, c.remote, got, c.want)
		}
	}
}

// The callback of the library goes through originOf, and each kind has its own
// time: one that proves nothing never moves the one that does.
func TestHandshakesAreKeptApart(t *testing.T) {
	e := newEngine(t, testConfig(t))
	come := func(d torrent.PeerSource, a net.Addr) {
		e.onHandshake(&torrent.PeerConn{Discovery: d, Network: a.Network(), RemoteAddr: a}, torrent.InfoHash{})
	}
	check := func(what string, good, v6, other bool) {
		t.Helper()
		ns := netStats(t, e)
		if ns.LastIncoming.IsZero() == good || ns.LastIncomingV6.IsZero() == v6 || ns.LastIncomingOther.IsZero() == other {
			t.Errorf("%s: %v, %v, %v", what, ns.LastIncoming, ns.LastIncomingV6, ns.LastIncomingOther)
		}
	}
	public, v6 := net.IPv4(11, 0, 0, 1), net.ParseIP("2a00::1")
	come(torrent.PeerSourceTracker, &net.TCPAddr{IP: public, Port: 1})
	check("we dialed", false, false, false)
	come(torrent.PeerSourceIncoming, &net.TCPAddr{IP: v6, Port: 1})
	check("IPv6", false, true, false)
	come(torrent.PeerSourceIncoming, &net.UDPAddr{IP: public, Port: 1})
	check("uTP", false, true, true)
	come(torrent.PeerSourceIncoming, &net.TCPAddr{IP: public, Port: 1})
	check("TCP over IPv4", true, true, true)
	was := netStats(t, e).LastIncoming
	time.Sleep(2 * time.Millisecond)
	come(torrent.PeerSourceIncoming, &net.TCPAddr{IP: net.IPv4(192, 168, 1, 20), Port: 1})
	if e.incoming.last(fromOutside) != was || !e.incoming.last(fromElsewhere).After(was) {
		t.Error("a device of the home moved the proof")
	}
}
