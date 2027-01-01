//go:build spikeprobe

package embedded

import (
	"context"
	"net"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/metainfo"
)

const probeHash = "0123456789abcdef0123456789abcdef01234567"

func probeConfig(t *testing.T, host string) *torrent.ClientConfig {
	cfg := torrent.NewDefaultClientConfig()
	cfg.DataDir = t.TempDir()
	cfg.ListenHost = func(string) string { return host }
	cfg.ListenPort = 0
	cfg.NoDHT, cfg.DisableTrackers, cfg.NoDefaultPortForwarding = true, true, true
	cfg.DisableIPv6, cfg.DisableWebtorrent, cfg.DisableWebseeds = true, true, true
	return cfg
}

// boundClient is option A: built-in TCP off, our TCP listener and dialer
// bound to the address. uTP keeps the built-in socket, bound by ListenHost.
func boundClient(t *testing.T, bind string, utp bool) *torrent.Client {
	cfg := probeConfig(t, bind)
	cfg.DisableTCP = true
	cfg.DisableUTP = !utp
	cl, err := torrent.NewClient(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cl.Close() })
	port := 0
	if utp {
		port = cl.LocalPort()
	}
	l, err := net.Listen("tcp4", net.JoinHostPort(bind, strconv.Itoa(port)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	cl.AddListener(l)
	cl.AddDialer(torrent.NetworkDialer{Network: "tcp4", Dialer: &net.Dialer{LocalAddr: &net.TCPAddr{IP: net.ParseIP(bind)}}})
	return cl
}

// TestBindProbeDefault: the default configuration (the problem found).
func TestBindProbeDefault(t *testing.T) {
	bind := os.Getenv("SPIKE_BIND")
	cfg := probeConfig(t, bind)
	cfg.DisableUTP = true
	cl, err := torrent.NewClient(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer cl.Close()
	t.Logf("default: bind %s, outgoing TCP from %s", bind, tcpSource(t, cl))
}

// TestBindProbeTCP: option A, outgoing TCP to a plain listener on 127.0.0.1.
func TestBindProbeTCP(t *testing.T) {
	bind := os.Getenv("SPIKE_BIND")
	cl := boundClient(t, bind, false)
	t.Logf("listeners %v", addrs(cl))
	src := tcpSource(t, cl)
	t.Logf("option A: bind %s, outgoing TCP from %s", bind, src)
	if h, _, _ := net.SplitHostPort(src); h != bind {
		t.Errorf("outgoing TCP from %s, want %s", src, bind)
	}
}

// TestBindProbeUTP: option A, outgoing uTP to a second client on 127.0.0.1
// that only speaks uTP; it reports where the connection came from.
func TestBindProbeUTP(t *testing.T) {
	bind := os.Getenv("SPIKE_BIND")
	cfgB := probeConfig(t, "127.0.0.1")
	cfgB.DisableTCP = true
	b, err := torrent.NewClient(cfgB)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	tb, _ := b.AddTorrentInfoHash(metainfo.NewHashFromHex(probeHash))

	a := boundClient(t, bind, true)
	t.Logf("listeners %v", addrs(a))
	ta, _ := a.AddTorrentInfoHash(metainfo.NewHashFromHex(probeHash))
	ta.AddPeers([]torrent.PeerInfo{{Addr: &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: b.LocalPort()}, Trusted: true}})
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		for _, pc := range tb.PeerConns() {
			src := pc.RemoteAddr.String()
			t.Logf("option A: bind %s, outgoing uTP from %s (%s)", bind, src, pc.Network)
			if h, _, _ := net.SplitHostPort(src); h != bind {
				t.Errorf("outgoing uTP from %s, want %s", src, bind)
			}
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("no uTP connection")
}

// TestBindProbeDNS: a resolver whose queries leave from the bind address,
// to a DNS server given by address (SPIKE_DNS); here a fake on 127.0.0.1
// that reports the source of the query.
func TestBindProbeDNS(t *testing.T) {
	bind := os.Getenv("SPIKE_BIND")
	pc, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer pc.Close()
	got := make(chan string, 1)
	go func() {
		buf := make([]byte, 512)
		_, from, err := pc.ReadFrom(buf)
		if err == nil {
			got <- from.String()
		}
	}()
	server := pc.LocalAddr().String()
	r := &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
		var local net.Addr = &net.UDPAddr{IP: net.ParseIP(bind)}
		if network == "tcp" || network == "tcp4" {
			local = &net.TCPAddr{IP: net.ParseIP(bind)}
		}
		d := net.Dialer{LocalAddr: local}
		return d.DialContext(ctx, network, server)
	}}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	go r.LookupIPAddr(ctx, "tracker.example.org")
	select {
	case src := <-got:
		t.Logf("bound resolver: bind %s, DNS query from %s", bind, src)
		if h, _, _ := net.SplitHostPort(src); h != bind {
			t.Errorf("DNS query from %s, want %s", src, bind)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("no DNS query")
	}
}

func tcpSource(t *testing.T, cl *torrent.Client) string {
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	got := make(chan string, 1)
	go func() {
		c, err := l.Accept()
		if err == nil {
			got <- c.RemoteAddr().String()
			c.Close()
		}
	}()
	tor, _ := cl.AddTorrentInfoHash(metainfo.NewHashFromHex(probeHash))
	tor.AddPeers([]torrent.PeerInfo{{Addr: l.Addr().(*net.TCPAddr), Trusted: true}})
	select {
	case a := <-got:
		return a
	case <-time.After(10 * time.Second):
		t.Fatal("no connection")
	}
	return ""
}

func addrs(cl *torrent.Client) []string {
	var out []string
	for _, l := range cl.Listeners() {
		out = append(out, l.Addr().Network()+" "+l.Addr().String())
	}
	return out
}
