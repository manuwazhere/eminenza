package embedded

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/anacrolix/torrent/metainfo"

	"github.com/manuwazhere/eminenza/internal/dnscache"
	"github.com/manuwazhere/eminenza/internal/download"
)

// asSystemDNS puts dns in the place of the DNS of the system until the end
// of the test, which is not parallel.
func asSystemDNS(t *testing.T, dns *nameServer) {
	t.Helper()
	systemDNSAt.Store(&dns.addr)
	t.Cleanup(func() { systemDNSAt.Store(nil) })
}

// systemConfig is an engine as in the app with TORRENT_BIND and TORRENT_DNS
// empty: online, the names asked to the DNS of the system.
func systemConfig(t *testing.T) Config {
	cfg := onlineConfig(t, "", nameTimes{})
	cfg.Bind = ""
	return cfg
}

// loadTorrent is a .torrent of a file of its own, with trackers and web seeds.
func loadTorrent(t *testing.T, i int, trackers, webseeds []string) []byte {
	t.Helper()
	mi, err := metainfo.Load(bytes.NewReader(makeTorrent(t, t.TempDir(), fmt.Sprintf("Film%02d.mkv", i), 16<<10, map[string]int{"": 64 << 10})))
	if err != nil {
		t.Fatal(err)
	}
	for _, tr := range trackers {
		mi.AnnounceList = append(mi.AnnounceList, []string{tr})
	}
	mi.UrlList = webseeds
	var b bytes.Buffer
	if err := mi.Write(&b); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// TestDNSLoad measures the questions to the DNS of the system after a start
// with 36 torrents of ten trackers each, by what asks them: some trackers
// answer, some are mute, one has no name any more. It takes the time given:
//
//	DNSLOAD_FOR=2m go test ./internal/embedded -run TestDNSLoad -v
func TestDNSLoad(t *testing.T) {
	span, err := time.ParseDuration(os.Getenv("DNSLOAD_FOR"))
	if err != nil {
		t.Skip("DNSLOAD_FOR is not set")
	}
	dns := newNameServer(t, "ok")
	dns.six = map[string]bool{"udp0.test": true, "udp4.test": true, "web0.test": true}
	asSystemDNS(t, dns)
	good, _ := udpTracker(t)
	// Never read, and at an address of its own: a tracker that fails has the
	// names of its address asked again.
	dns.at = map[string][4]byte{"udp3.test": {127, 0, 0, 2}, "udp4.test": {127, 0, 0, 3}}
	pc, err := net.ListenPacket("udp4", "0.0.0.0:0")
	if err != nil {
		t.Fatal(err)
	}
	defer pc.Close()
	mute := pc.LocalAddr().(*net.UDPAddr).Port
	announce := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, "d8:intervali1800e5:peers0:e") })
	web, tls := httptest.NewServer(announce), httptest.NewTLSServer(announce)
	defer web.Close()
	defer tls.Close()
	port := func(s *httptest.Server) int { return s.Listener.Addr().(*net.TCPAddr).Port }
	shared := []string{
		fmt.Sprintf("udp://udp0.test:%d/announce", good), fmt.Sprintf("udp://udp1.test:%d/announce", good),
		fmt.Sprintf("udp://udp2.test:%d/announce", good), fmt.Sprintf("udp://udp3.test:%d/announce", mute),
		fmt.Sprintf("udp://udp4.test:%d/announce", mute), "udp://udp5.dead.test:80/announce",
		fmt.Sprintf("http://web0.test:%d/announce", port(web)), fmt.Sprintf("http://web1.test:%d/announce", port(web)),
		fmt.Sprintf("https://web2.test:%d/announce", port(tls)),
	}
	e := newEngine(t, systemConfig(t))
	for i := range 36 {
		trs := append(slices.Clone(shared), fmt.Sprintf("udp://udp%d.test:%d/announce", 10+i/6, good))
		var seeds []string
		if i < 4 {
			seeds = []string{fmt.Sprintf("http://seed.test:%d/", port(web))}
		}
		if err := e.Add(context.Background(), download.AddOptions{Files: []download.TorrentFile{{Data: loadTorrent(t, i, trs, seeds)}}}); err != nil {
			t.Fatal(err)
		}
	}
	time.Sleep(span)
	dns.mu.Lock()
	defer dns.mu.Unlock()
	by, all := map[string]int{}, 0
	for name, n := range dns.seen {
		what := "DHT"
		switch {
		case strings.HasPrefix(name, "udp") && strings.Contains(name, ".test"):
			what = "UDP trackers"
		case strings.HasPrefix(name, "web"):
			what = "HTTP trackers"
		case strings.HasPrefix(name, "seed"):
			what = "web seeds"
		}
		by[what] += n
		all += n
	}
	t.Logf("in %s: %d questions; %v", span, all, by)
	for _, name := range slices.Sorted(func(yield func(string) bool) {
		for n := range dns.kind {
			if !yield(n) {
				return
			}
		}
	}) {
		t.Logf("%4d %s", dns.kind[name], name)
	}
}

// With TORRENT_DNS and TORRENT_BIND empty, a name is one question of each type
// for every torrent and every announce, whatever the scheme of its tracker, and
// one with no IPv6 address is not looked for elsewhere.
func TestANameIsAskedOnce(t *testing.T) {
	dns := newNameServer(t, "ok")
	dns.six = map[string]bool{"udp0.test": true}
	asSystemDNS(t, dns)
	port, announced := udpTracker(t)
	var webAnnounces atomic.Int32
	web := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		webAnnounces.Add(1)
		fmt.Fprint(w, "d8:intervali1800e5:peers0:e")
	}))
	defer web.Close()
	trs := []string{fmt.Sprintf("udp://udp0.test:%d/announce", port), fmt.Sprintf("udp://udp1.test:%d/announce", port),
		"http://web0.test" + strings.TrimPrefix(web.URL, "http://127.0.0.1") + "/announce"}
	e := newEngine(t, systemConfig(t))
	const torrents = 8
	var hashes []string
	for i := range torrents {
		h, m := fakeMagnet(i, trs...)
		hashes = append(hashes, h)
		addMagnet(t, e, m)
	}
	eventually(t, "every torrent announced to every tracker", func() bool {
		return webAnnounces.Load() >= torrents && !slices.ContainsFunc(hashes, func(h string) bool { return !announced(h) })
	})
	answered := []download.TrackerState{download.TrackerAnswered, download.TrackerAnswered, download.TrackerAnswered}
	for _, h := range hashes { // one row each, though two families are given
		eventually(t, "answered in the panel", func() bool { return slices.Equal(trackerStates(t, e, h), answered) })
	}
	dns.mu.Lock()
	defer dns.mu.Unlock()
	got := map[string]int{}
	for q, n := range dns.kind {
		if strings.Contains(q, ".test") {
			got[q] = n
		}
	}
	want := map[string]int{"udp0.test A": 1, "udp0.test AAAA": 1, "udp1.test A": 1, "udp1.test AAAA": 1, "web0.test A": 1, "web0.test AAAA": 1}
	if !maps.Equal(got, want) {
		t.Errorf("questions = %v, want %v", got, want)
	}
	if known, unknown := e.names.count(); known != 2 || unknown != 0 {
		t.Errorf("%d names resolved and %d not, want 2 and 0", known, unknown)
	}
}

// With no bind a udp:// tracker is announced to over IPv4 and over IPv6, with
// the DNS of the system and with one chosen.
func TestBothFamiliesAreAnnounced(t *testing.T) {
	var four, six net.PacketConn
	for range 20 { // the same port on both
		var err error
		if four, err = net.ListenPacket("udp4", "127.0.0.1:0"); err != nil {
			t.Fatal(err)
		}
		if six, err = net.ListenPacket("udp6", fmt.Sprintf("[::1]:%d", four.LocalAddr().(*net.UDPAddr).Port)); err == nil {
			break
		}
		four.Close()
	}
	if six == nil {
		t.Skip("no IPv6 on this machine")
	}
	port := four.LocalAddr().(*net.UDPAddr).Port
	on4, on6 := serveTracker(t, four), serveTracker(t, six)
	dns := newNameServer(t, "ok")
	dns.six = map[string]bool{"udp0.test": true}
	asSystemDNS(t, dns)
	for i, server := range []string{"", dns.addr} {
		cfg := systemConfig(t)
		cfg.DNS = server
		e := newEngine(t, cfg)
		hash, m := fakeMagnet(i, fmt.Sprintf("udp://udp0.test:%d/announce", port))
		addMagnet(t, e, m)
		eventually(t, "announced over both", func() bool { return on4(hash) && on6(hash) })
		eventually(t, "one row, answered", func() bool {
			return slices.Equal(trackerStates(t, e, hash), []download.TrackerState{download.TrackerAnswered})
		})
	}
}

// A DNS that refuses every question after the names are known stops nothing:
// a torrent added then is announced, and the addresses stay.
func TestARefusingDNSLeavesTheAddresses(t *testing.T) {
	dns := newNameServer(t, "ok")
	dns.six = map[string]bool{}
	asSystemDNS(t, dns)
	port, announced := udpTracker(t)
	cfg := systemConfig(t)
	cfg.hooks.names = nameTimes{first: 2 * time.Second} // shorter, a slow answer is still recent for the next question
	e := newEngine(t, cfg)
	tr := fmt.Sprintf("udp://udp0.test:%d/announce", port)
	first, m := fakeMagnet(1, tr)
	addMagnet(t, e, m)
	eventually(t, "the first announced", func() bool { return announced(first) })
	dns.set("refused")
	asked := func() int { dns.mu.Lock(); defer dns.mu.Unlock(); return dns.seen["udp0.test"] }
	before := asked()
	e.announces.record(first, fmt.Sprintf("udp4://127.0.0.1:%d/announce", port), errors.New("no answer"))
	eventually(t, "the name asked again", func() bool { return asked() > before })
	time.Sleep(100 * time.Millisecond)
	second, m := fakeMagnet(2, tr)
	addMagnet(t, e, m)
	eventually(t, "the second announced", func() bool { return announced(second) })
}

// What the library gets of a tracker whose name has one family, both or none.
func TestTheFamiliesOfAName(t *testing.T) {
	t.Parallel()
	const tr = "udp://a.test:80/announce"
	v4, v6 := net.IPv4(192, 0, 2, 7), net.ParseIP("2001:db8::7")
	for _, tc := range []struct {
		name  string
		ips   []net.IP
		err   error
		want  []string
		state download.TrackerState
	}{
		{"both", []net.IP{v4, v6}, nil, []string{"udp4://192.0.2.7:80/announce", "udp6://[2001:db8::7]:80/announce"}, download.TrackerPending},
		{"IPv4", []net.IP{v4}, nil, []string{"udp4://192.0.2.7:80/announce"}, download.TrackerPending},
		{"IPv6", []net.IP{v6}, nil, []string{"udp6://[2001:db8::7]:80/announce"}, download.TrackerPending},
		{"blocked", []net.IP{net.IPv4zero}, nil, nil, download.TrackerBlocked},
		{"refused", nil, &net.DNSError{Err: "server misbehaving"}, nil, download.TrackerUnresolved},
	} {
		b := newBound(nil, "127.0.0.1:1")
		b.names = dnscache.New(func(context.Context, string, string) ([]net.IP, error) { return tc.ips, tc.err }, "ip", nil, dnscache.Times{})
		n := newTrackerNames(b, nameTimes{})
		if got, state := n.places(tr); got != nil || state != download.TrackerResolving {
			t.Errorf("%s: before the answer %q, %q", tc.name, got, state)
		}
		now := time.Now()
		n.need([][][]string{{{tr}}}, now)
		keys, _ := n.due(now, 8, time.Hour)
		if len(keys) != 2 {
			t.Fatalf("%s: %v to ask, want both families", tc.name, keys)
		}
		for _, key := range keys {
			n.ask(t.Context(), key)
		}
		if got, state := n.places(tr); !slices.Equal(got, tc.want) || state != tc.state {
			t.Errorf("%s: %q, %q; want %q, %q", tc.name, got, state, tc.want, tc.state)
		}
		// Only a failure of the name itself is tried again within a minute.
		if _, wait := n.due(now, 8, time.Hour); tc.err == nil && len(tc.want) == 1 && wait < 14*time.Minute {
			t.Errorf("%s: the family that is not there is asked again in %s", tc.name, wait)
		}
	}
}
