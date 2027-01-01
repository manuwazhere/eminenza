//go:build spikeprobe

package embedded

import (
	"net"
	"testing"

	"github.com/anacrolix/dht/v2"
	"github.com/anacrolix/torrent"
)

// TestDHTWithoutUTP: with uTP off (the default) and the DHT on (not
// Offline), on the bind, the engine runs the DHT on a UDP socket of its own,
// on the port of its TCP listener; two engines answer each other's DHT
// pings. Nothing leaves loopback: no trackers, and the starting nodes are
// asked of a DNS that does not answer.
func TestDHTWithoutUTP(t *testing.T) {
	prev := testLibConfig
	testLibConfig = func(cfg *torrent.ClientConfig) {
		if prev != nil {
			prev(cfg)
		}
		cfg.DisableTrackers, cfg.DisablePEX, cfg.DisableWebseeds = true, true, true
	}
	t.Cleanup(func() { testLibConfig = prev })
	var es []*Engine
	for range 2 {
		cfg := testConfig(t)
		cfg.Offline = false
		es = append(es, newEngine(t, cfg))
	}
	var addrs []*net.UDPAddr
	for i, e := range es {
		for _, a := range e.ListenAddrs() {
			t.Logf("engine %d listener %s %s", i, a.Network(), a)
		}
		ds := e.cl.DhtServers()
		if len(ds) != 1 {
			t.Fatalf("engine %d: %d DHT servers", i, len(ds))
		}
		s := ds[0].(torrent.AnacrolixDhtServerWrapper).Server
		t.Logf("engine %d DHT on %s %s", i, s.Addr().Network(), s.Addr())
		addrs = append(addrs, s.Addr().(*net.UDPAddr))
	}
	s0 := es[0].cl.DhtServers()[0].(torrent.AnacrolixDhtServerWrapper).Server
	res := s0.PingQueryInput(addrs[1], dht.QueryInput{})
	if res.Err != nil {
		t.Fatalf("DHT ping from engine 0 to engine 1: %v", res.Err)
	}
	t.Logf("DHT ping answered by %x; engine 0 now knows %d nodes", res.Reply.R.ID, s0.Stats().GoodNodes)
}

// TestBindPortWithoutUTP: with the bind, a fixed port and uTP on or off,
// which port do our TCP listener and the DHT take?
func TestBindPortWithoutUTP(t *testing.T) {
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := l.Addr().(*net.TCPAddr).Port
	l.Close()
	for _, noUTP := range []bool{false, true} {
		cfg := testConfig(t)
		cfg.Offline, cfg.UTP, cfg.Port = false, !noUTP, port
		e := newEngine(t, cfg)
		for _, a := range e.ListenAddrs() {
			t.Logf("uTP off %t, port %d: listener %s %s", noUTP, port, a.Network(), a)
		}
		for _, s := range e.cl.DhtServers() {
			t.Logf("uTP off %t, port %d: DHT on %s", noUTP, port, s.(torrent.AnacrolixDhtServerWrapper).Server.Addr())
		}
		e.Close()
	}
}
