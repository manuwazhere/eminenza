package embedded

import (
	"context"
	"net"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/net/dns/dnsmessage"

	"github.com/manuwazhere/eminenza/internal/config"
)

// configFromEnv is the configuration of the engine as the app reads it.
func configFromEnv(getenv func(string) string) (Config, error) {
	ac, err := config.Load(getenv)
	if err != nil {
		return Config{}, err
	}
	c := FromConfig(ac)
	return c, c.check()
}

func TestConfigFromEnv(t *testing.T) {
	t.Parallel()
	env := map[string]string{
		"DOWNLOAD_DIR": "/dl", "TORRENT_STATE_DIR": "/state", "TORRENT_BIND": "eth0", "TORRENT_DNS": "10.0.0.1:53",
		"TORRENT_PORT": "51413", "TORRENT_DOWNLOAD_KIB": "1000", "TORRENT_UPLOAD_KIB": "200",
		"TORRENT_MAX_CONNS_PER_TORRENT": "40", "TORRENT_MAX_CONNS": "120",
		"TORRENT_UTP": "true", "TORRENT_ENCRYPTION": "require",
	}
	c, err := configFromEnv(func(k string) string { return env[k] })
	if err != nil {
		t.Fatal(err)
	}
	want := Config{PortFile: "data/peer-port.json", DownloadDir: "/dl", StateDir: "/state", Bind: "eth0", DNS: "10.0.0.1:53", Port: 51413, WebPort: 8787,
		DownloadLimit: 1000 * 1024, UploadLimit: 200 * 1024, MaxConnsPerTorrent: 40, SeedConns: 10, MaxConns: 120, UTP: true, Encryption: EncryptionRequire,
		SeedRatioMin: 1}
	if c != want {
		t.Errorf("config = %+v\nwant     %+v", c, want)
	}
	if c.UPnP {
		t.Error("UPnP on by default")
	}
	c, err = configFromEnv(func(k string) string { return map[string]string{"DOWNLOAD_DIR": "/dl", "TORRENT_STATE_DIR": "/s"}[k] })
	if err != nil {
		t.Fatal(err)
	}
	if c.UTP || c.Encryption != EncryptionPrefer {
		t.Errorf("defaults: uTP %t, encryption %q; want off and the library's", c.UTP, c.Encryption)
	}
	if c.MaxConnsPerTorrent != 80 || c.SeedConns != 10 || c.MaxConns != 400 {
		t.Errorf("defaults: %d connections per torrent, %d per seed, %d in all; want 80, 10 and 400", c.MaxConnsPerTorrent, c.SeedConns, c.MaxConns)
	}
	for name, bad := range map[string]map[string]string{
		"no dirs":             {},
		"bind no dns":         {"DOWNLOAD_DIR": "/dl", "TORRENT_STATE_DIR": "/s", "TORRENT_BIND": "eth0"},
		"dns name no port":    {"DOWNLOAD_DIR": "/dl", "TORRENT_STATE_DIR": "/s", "TORRENT_BIND": "eth0", "TORRENT_DNS": "dns.example"},
		"port":                {"DOWNLOAD_DIR": "/dl", "TORRENT_STATE_DIR": "/s", "TORRENT_PORT": "70000"},
		"negative limit":      {"DOWNLOAD_DIR": "/dl", "TORRENT_STATE_DIR": "/s", "TORRENT_UPLOAD_KIB": "-1"},
		"upnp":                {"DOWNLOAD_DIR": "/dl", "TORRENT_STATE_DIR": "/s", "TORRENT_UPNP": "si"},
		"utp":                 {"DOWNLOAD_DIR": "/dl", "TORRENT_STATE_DIR": "/s", "TORRENT_UTP": "si"},
		"encryption":          {"DOWNLOAD_DIR": "/dl", "TORRENT_STATE_DIR": "/s", "TORRENT_ENCRYPTION": "always"},
		"conns per torrent 0": {"DOWNLOAD_DIR": "/dl", "TORRENT_STATE_DIR": "/s", "TORRENT_MAX_CONNS_PER_TORRENT": "0"},
		"conns negative":      {"DOWNLOAD_DIR": "/dl", "TORRENT_STATE_DIR": "/s", "TORRENT_MAX_CONNS": "-1"},
		"seed conns 0":        {"DOWNLOAD_DIR": "/dl", "TORRENT_STATE_DIR": "/s", "TORRENT_SEED_CONNS": "0"},
	} {
		if _, err := configFromEnv(func(k string) string { return bad[k] }); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

// The budget of connections (decided on 13 November): seeds at most half
// of the global cap (all of it with nothing downloading), each at most the
// cap per seed; downloads what the seeds leave, each at most the cap per
// torrent; never under 1; no global cap: the caps per torrent.
func TestConnsBudget(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ global, seeds, downloads, seed, download int }{
		{0, 3, 2, 10, 50},    // no global cap
		{0, 300, 20, 10, 50}, // no global cap, however many
		{200, 0, 0, 10, 50},  // nothing
		{200, 0, 3, 10, 50},  // no seed: 200/3, at most the cap per torrent
		{200, 0, 8, 10, 25},  // 200/8
		{200, 5, 0, 10, 50},  // nothing downloading: 200/5, at most the cap per seed
		{200, 30, 0, 6, 50},  // nothing downloading: the seeds take all the cap, 200/30
		{200, 5, 8, 10, 18},  // seeds 5×10, downloads (200-50)/8
		{200, 20, 8, 5, 12},  // seeds half, 100/20; downloads (200-100)/8
		{200, 150, 8, 1, 6},  // over 100 seeds: 1 each, over their half; downloads (200-150)/8
		{200, 250, 2, 1, 1},  // more seeds than the cap: 1 each, and 1 per download
		{120, 0, 3, 10, 40},  // 120/3
		{6, 0, 10, 10, 1},    // more downloads than the global cap: 1 each
	} {
		seed, download := connsBudget(50, 10, c.global, c.seeds, c.downloads)
		if seed != c.seed || download != c.download {
			t.Errorf("connsBudget(50, 10, %d, %d seeds, %d downloads) = %d, %d; want %d, %d",
				c.global, c.seeds, c.downloads, seed, download, c.seed, c.download)
		}
	}
}

// TORRENT_DNS may be an IP address alone, for port 53; a name needs its port.
func TestDNSServer(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{
		"10.0.0.1:53": "10.0.0.1:53", "10.0.0.1": "10.0.0.1:53", "10.0.0.1:5353": "10.0.0.1:5353",
		"dns.example:53": "dns.example:53", "fd00::1": "[fd00::1]:53", "[fd00::1]:53": "[fd00::1]:53",
		"dns.example": "", "10.0.0.1:": "", ":53": "",
		"10.0.0.1:abc": "", "10.0.0.1:0": "", "10.0.0.1:65536": "", "10.0.0.1:+53": "",
	} {
		got, err := dnsServer(in)
		if want == "" {
			if err == nil {
				t.Errorf("dnsServer(%q) = %q, want an error", in, got)
			}
			continue
		}
		if err != nil || got != want {
			t.Errorf("dnsServer(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
}

// fakeDNS answers A queries for names ending in .test with 10.1.2.3, and
// NXDOMAIN to the others, recording where each query came from.
func fakeDNS(t *testing.T) (addr string, from func() []string) {
	pc, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { pc.Close() })
	srcs := make(chan string, 100)
	go func() {
		buf := make([]byte, 512)
		for {
			n, src, err := pc.ReadFrom(buf)
			if err != nil {
				return
			}
			srcs <- src.String()
			var p dnsmessage.Parser
			h, err := p.Start(buf[:n])
			if err != nil {
				continue
			}
			q, err := p.Question()
			if err != nil {
				continue
			}
			rh := dnsmessage.Header{ID: h.ID, Response: true, Authoritative: true}
			found := strings.HasSuffix(q.Name.String(), ".test.") && q.Type == dnsmessage.TypeA
			if !found {
				rh.RCode = dnsmessage.RCodeNameError
			}
			resp := dnsmessage.NewBuilder(nil, rh)
			resp.StartQuestions()
			resp.Question(q)
			resp.StartAnswers()
			if found {
				resp.AResource(dnsmessage.ResourceHeader{Name: q.Name, Class: dnsmessage.ClassINET, TTL: 60}, dnsmessage.AResource{A: [4]byte{10, 1, 2, 3}})
			}
			out, err := resp.Finish()
			if err == nil {
				pc.WriteTo(out, src)
			}
		}
	}()
	return pc.LocalAddr().String(), func() []string {
		var out []string
		for {
			select {
			case s := <-srcs:
				out = append(out, s)
			default:
				return out
			}
		}
	}
}

// UDP trackers by name are given to the library by address, resolved by
// the bound resolver; the tiers given keep the names.
func TestResolveUDPTrackers(t *testing.T) {
	t.Parallel()
	dns, from := fakeDNS(t)
	b := newBound(net.ParseIP("127.0.0.1"), dns)
	given := [][]string{
		{"udp://tracker.test:6969/announce", "http://web.test/announce"},
		{"udp://nowhere.invalid:1337/announce"},
		{"udp://10.9.9.9:80/announce"},
	}
	keep := [][]string{slices.Clone(given[0]), slices.Clone(given[1]), slices.Clone(given[2])}
	n := newTrackerNames(b, nameTimes{})
	now := time.Now()
	n.need([][][]string{given}, now)
	keys, _ := n.due(now, nameLookups, time.Minute)
	for _, key := range keys {
		n.ask(context.Background(), key)
	}
	got := n.tiers(given)
	want := [][]string{
		{"udp://10.1.2.3:6969/announce", "http://web.test/announce"},
		{"udp://10.9.9.9:80/announce"},
	}
	if !slices.EqualFunc(got, want, slices.Equal) {
		t.Errorf("trackers = %v, want %v", got, want)
	}
	if !slices.EqualFunc(given, keep, slices.Equal) {
		t.Errorf("the tiers given changed: %v", given)
	}
	srcs := from()
	if len(srcs) == 0 {
		t.Fatal("no DNS query")
	}
	for _, s := range srcs {
		if h, _, _ := net.SplitHostPort(s); h != "127.0.0.1" {
			t.Errorf("DNS query from %s, want the bind address", s)
		}
	}
}
