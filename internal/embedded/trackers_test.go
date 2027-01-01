package embedded

import (
	"context"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/net/dns/dnsmessage"

	"github.com/manuwazhere/eminenza/internal/download"
)

// nameServer is a DNS server on loopback that a test turns: mute, broken
// (SERVFAIL), or answering the names ending in .test with an address.
type nameServer struct {
	addr string
	mu   sync.Mutex
	mode string             // "mute", "broken", "ok"
	ip   [4]byte            // the answer
	also [][4]byte          // more addresses in it: the first changes at every answer
	at   map[string][4]byte // names with an address of their own
	slow map[string]string  // names with a mode of their own
	seen map[string]int     // the names asked
	kind map[string]int     // the questions, as "name A" and "name AAAA"
	six  map[string]bool    // when set: those also have ::1, the others have no IPv6 address, and every name has the answer but those of dead.test
}

func newNameServer(t *testing.T, mode string) *nameServer {
	t.Helper()
	pc, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { pc.Close() })
	s := &nameServer{addr: pc.LocalAddr().String(), mode: mode, ip: [4]byte{127, 0, 0, 1}, slow: map[string]string{}, seen: map[string]int{}, kind: map[string]int{}}
	go func() {
		buf := make([]byte, 512)
		for {
			n, src, err := pc.ReadFrom(buf)
			if err != nil {
				return
			}
			var p dnsmessage.Parser
			h, err := p.Start(buf[:n])
			if err != nil {
				continue
			}
			q, err := p.Question()
			if err != nil {
				continue
			}
			name := strings.TrimSuffix(q.Name.String(), ".")
			s.mu.Lock()
			s.seen[name]++
			s.kind[name+" "+strings.TrimPrefix(q.Type.String(), "Type")]++
			six := s.six
			mode, ips := s.mode, append([][4]byte{s.ip}, s.also...)
			if own, ok := s.at[name]; ok {
				ips = [][4]byte{own}
			}
			turn := s.seen[name] % len(ips)
			ips = append(ips[turn:len(ips):len(ips)], ips[:turn]...)
			if m := s.slow[name]; m != "" {
				mode = m
			}
			s.mu.Unlock()
			if mode == "mute" {
				continue
			}
			rh := dnsmessage.Header{ID: h.ID, Response: true, Authoritative: true}
			found := mode == "ok" && (six != nil && s.known(name) || six == nil && strings.HasSuffix(name, ".test")) && q.Type == dnsmessage.TypeA
			nodata := mode == "ok" && six != nil && s.known(name) && q.Type == dnsmessage.TypeAAAA
			switch {
			case mode == "broken":
				rh.RCode = dnsmessage.RCodeServerFailure
			case mode == "refused": // as a Pi-hole does over its limit of questions
				rh.RCode = dnsmessage.RCodeRefused
			case !found && !nodata:
				rh.RCode = dnsmessage.RCodeNameError
			}
			b := dnsmessage.NewBuilder(nil, rh)
			b.StartQuestions()
			b.Question(q)
			b.StartAnswers()
			if found {
				for _, ip := range ips {
					b.AResource(dnsmessage.ResourceHeader{Name: q.Name, Class: dnsmessage.ClassINET, TTL: 60}, dnsmessage.AResource{A: ip})
				}
			}
			if nodata && six[name] {
				b.AAAAResource(dnsmessage.ResourceHeader{Name: q.Name, Class: dnsmessage.ClassINET, TTL: 60}, dnsmessage.AAAAResource{AAAA: [16]byte(net.IPv6loopback)})
			}
			if out, err := b.Finish(); err == nil {
				pc.WriteTo(out, src)
			}
		}
	}()
	return s
}

// known says whether a name exists, with six set: not the ones of dead.test,
// nor those the resolver makes up with the search domain of the machine.
func (s *nameServer) known(name string) bool {
	return !strings.Contains(name, "dead.test") && !strings.Contains(name, ".test.")
}

func (s *nameServer) set(mode string) {
	s.mu.Lock()
	s.mode = mode
	s.mu.Unlock()
}

// asked are the names of trackers asked (those of the DHT are not .test).
func (s *nameServer) asked() (names []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for n := range s.seen {
		if strings.HasSuffix(n, ".test") {
			names = append(names, n)
		}
	}
	slices.Sort(names)
	return names
}

// udpTracker is a UDP tracker (BEP 15) on loopback with no peers to give;
// it returns its port and the hashes announced to it.
func udpTracker(t *testing.T) (port int, announced func(hash string) bool) {
	t.Helper()
	pc, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	return pc.LocalAddr().(*net.UDPAddr).Port, serveTracker(t, pc)
}

// serveTracker is udpTracker on a socket.
func serveTracker(t *testing.T, pc net.PacketConn) (announced func(hash string) bool) {
	t.Cleanup(func() { pc.Close() })
	var mu sync.Mutex
	hashes := map[string]bool{}
	go func() {
		buf := make([]byte, 2048)
		for {
			n, src, err := pc.ReadFrom(buf)
			if err != nil {
				return
			}
			if n < 16 {
				continue
			}
			action, tid := binary.BigEndian.Uint32(buf[8:]), binary.BigEndian.Uint32(buf[12:])
			out := binary.BigEndian.AppendUint32(nil, action)
			out = binary.BigEndian.AppendUint32(out, tid)
			switch {
			case action == 0:
				out = binary.BigEndian.AppendUint64(out, 42)
			case action == 1 && n >= 36:
				mu.Lock()
				hashes[hex.EncodeToString(buf[16:36])] = true
				mu.Unlock()
				out = binary.BigEndian.AppendUint32(out, 1800)
				out = binary.BigEndian.AppendUint64(out, 0)
			default:
				continue
			}
			pc.WriteTo(out, src)
		}
	}()
	return func(hash string) bool {
		mu.Lock()
		defer mu.Unlock()
		return hashes[strings.ToLower(hash)]
	}
}

// onlineConfig is testConfig with the trackers on and the DNS given.
func onlineConfig(t *testing.T, dns string, times nameTimes) Config {
	cfg := testConfig(t)
	cfg.Offline, cfg.DNS = false, dns
	cfg.hooks.names = times
	return cfg
}

func fakeMagnet(i int, trackers ...string) (hash, magnet string) {
	hash = fmt.Sprintf("%040x", 0xabc000+i)
	magnet = "magnet:?xt=urn:btih:" + hash + "&dn=Film"
	for _, tr := range trackers {
		magnet += "&tr=" + tr
	}
	return hash, magnet
}

func addMagnet(t *testing.T, e *Engine, magnet string) {
	t.Helper()
	if err := e.Add(context.Background(), download.AddOptions{URLs: []string{magnet}}); err != nil {
		t.Fatal(err)
	}
}

func trackerStates(t *testing.T, e *Engine, hash string) []download.TrackerState {
	t.Helper()
	d, err := e.Detail(context.Background(), hash)
	if err != nil {
		t.Fatal(err)
	}
	var out []download.TrackerState
	for _, tr := range d.Trackers {
		out = append(out, tr.State)
	}
	return out
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(20 * time.Second); !ok(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("not in 20 s: %s", what)
		}
	}
}

func quick(t *testing.T, what string, f func()) {
	t.Helper()
	start := time.Now()
	f()
	if took := time.Since(start); took > 5*time.Second {
		t.Errorf("%s took %v", what, took)
	}
}

// With a DNS that does not answer, no add, start or stop waits for it; the
// names are asked eight at once, each once however many torrents have it,
// and every tracker is in the panel.
func TestNothingWaitsForTheNames(t *testing.T) {
	t.Parallel()
	dns := newNameServer(t, "mute")
	cfg := onlineConfig(t, dns.addr, nameTimes{})
	e := newEngine(t, cfg)
	var trs []string
	for i := range 12 {
		trs = append(trs, fmt.Sprintf("udp://t%02d.test:80/announce", i))
	}
	var hash string
	quick(t, "15 adds", func() {
		for i := range 15 {
			var m string
			hash, m = fakeMagnet(i, trs...)
			addMagnet(t, e, m)
		}
	})
	eventually(t, "eight names asked", func() bool { return len(dns.asked()) == nameLookups })
	time.Sleep(200 * time.Millisecond)
	if got := dns.asked(); len(got) != nameLookups {
		t.Errorf("%d names asked at once, want %d", len(got), nameLookups)
	}
	if got := trackerStates(t, e, hash); len(got) != 12 || got[0] != download.TrackerResolving {
		t.Errorf("states = %q, want 12 being resolved", got)
	}
	quick(t, "Close with the lookups running", func() { e.Close() })
	quick(t, "New", func() { e = newEngine(t, cfg) })
	if l, err := e.List(context.Background()); err != nil || len(l) != 15 {
		t.Errorf("%d torrents after the start, %v", len(l), err)
	}
	quick(t, "Close", func() { e.Close() })
}

// A name that did not resolve is asked again, and its tracker is reached
// with no restart; meanwhile it is shown as not resolved. The only tracker
// of the torrent is that one.
func TestATrackerComesBackWithTheDNS(t *testing.T) {
	t.Parallel()
	dns := newNameServer(t, "broken")
	port, announced := udpTracker(t)
	e := newEngine(t, onlineConfig(t, dns.addr, nameTimes{first: 50 * time.Millisecond, mute: 200 * time.Millisecond}))
	hash, m := fakeMagnet(1, fmt.Sprintf("udp://tracker.test:%d/announce", port), fmt.Sprintf("udp4://altro.test:%d/announce", port))
	addMagnet(t, e, m)
	unresolved := []download.TrackerState{download.TrackerUnresolved, download.TrackerUnresolved}
	eventually(t, "both not resolved", func() bool { return slices.Equal(trackerStates(t, e, hash), unresolved) })
	if announced(hash) {
		t.Fatal("announced with no name resolved")
	}
	dns.set("ok")
	eventually(t, "the tracker reached", func() bool { return announced(hash) })
	eventually(t, "shown as answered", func() bool {
		return slices.Contains(trackerStates(t, e, hash), download.TrackerAnswered)
	})
}

// The tiers the library ends with are those given, in their order, whatever
// the order of the answers.
func TestTheTiersKeepTheirOrder(t *testing.T) {
	t.Parallel()
	dns := newNameServer(t, "ok")
	dns.slow["primo.test"] = "broken"
	e := newEngine(t, onlineConfig(t, dns.addr, nameTimes{first: 50 * time.Millisecond, mute: 100 * time.Millisecond}))
	hash, m := fakeMagnet(1, "udp://primo.test:1/a", "http://127.0.0.1:1/b", "udp://terzo.test:3/c", "udp://127.0.0.1:4/d")
	addMagnet(t, e, m)
	given := func() [][]string {
		en, err := e.find("test", hash)
		if err != nil {
			t.Fatal(err)
		}
		e.mu.Lock()
		defer e.mu.Unlock()
		return en.given
	}
	flat := func() string { return strings.Join(slices.Concat(given()...), " ") }
	eventually(t, "all but the first", func() bool { return flat() == "http://127.0.0.1:1/b udp://127.0.0.1:3/c udp://127.0.0.1:4/d" })
	dns.mu.Lock()
	delete(dns.slow, "primo.test")
	dns.mu.Unlock()
	eventually(t, "the first in its place", func() bool {
		return flat() == "udp://127.0.0.1:1/a http://127.0.0.1:1/b udp://127.0.0.1:3/c udp://127.0.0.1:4/d"
	})
	if en, _ := e.find("test", hash); !slices.EqualFunc([][]string(en.t.Metainfo().AnnounceList), given(), slices.Equal) {
		t.Errorf("the library has %v", en.t.Metainfo().AnnounceList)
	}
}

// systemDNSAsked counts the questions to the DNS of the system, which no
// test reaches: set once, before any goroutine of the library reads it. A
// test that is not parallel may put a nameServer in its place (systemDNSAt).
var (
	systemDNSAsked atomic.Int32
	systemDNSAt    atomic.Pointer[string]
)

func init() {
	net.DefaultResolver = &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
		if at := systemDNSAt.Load(); at != nil {
			return (&net.Dialer{}).DialContext(ctx, network, *at)
		}
		systemDNSAsked.Add(1)
		return nil, errors.New("the DNS of the system")
	}}
}

// With TORRENT_BIND, or with TORRENT_DNS alone, no name reaches the DNS of
// the system, whatever the scheme of the tracker.
func TestNoNameReachesTheSystemDNS(t *testing.T) {
	before := systemDNSAsked.Load()
	web := httptest.NewServer(http.NotFoundHandler())
	defer web.Close()
	for _, bind := range []string{"127.0.0.1", ""} {
		dns := newNameServer(t, "ok")
		port, announced := udpTracker(t)
		cfg := onlineConfig(t, dns.addr, nameTimes{})
		cfg.Bind = bind
		e := newEngine(t, cfg)
		p := fmt.Sprint(port)
		hash, m := fakeMagnet(1, "udp4://quattro.test:"+p, "UDP4://MAIUSCOLO.test:"+p, "udp6://sei.test:"+p, "udp://semplice.test:"+p,
			"udp://[::1]:"+p, "http://web.test"+strings.TrimPrefix(web.URL, "http://127.0.0.1")+"/announce", "udp4://senzaporta.test")
		addMagnet(t, e, m)
		eventually(t, "the tracker reached", func() bool { return announced(hash) })
		want := []string{"maiuscolo.test", "quattro.test", "semplice.test", "web.test"}
		if bind == "" {
			want = []string{"maiuscolo.test", "quattro.test", "sei.test", "semplice.test", "web.test"}
		}
		eventually(t, "every name asked to our DNS", func() bool { return slices.Equal(dns.asked(), want) })
		got := trackerStates(t, e, hash)
		if bind != "" && (got[2] != download.TrackerNoIPv6 || got[4] != download.TrackerNoIPv6) || got[6] != download.TrackerInvalid {
			t.Errorf("bind %q: states = %q", bind, got)
		}
		time.Sleep(300 * time.Millisecond)
		e.Close()
		if n := systemDNSAsked.Load() - before; n != 0 {
			t.Fatalf("bind %q: %d questions to the DNS of the system", bind, n)
		}
	}
}

// A torrent removed while its names are being resolved gets no trackers;
// one removed while the library gets them is dropped only after.
func TestATorrentRemovedWhileItsNamesResolve(t *testing.T) {
	var gave atomic.Int32
	entered, leave := make(chan struct{}), make(chan struct{})
	prev := testHookGiveTrackers
	testHookGiveTrackers = func() {
		if gave.Add(1) == 1 {
			close(entered)
			<-leave
		}
	}
	defer func() { testHookGiveTrackers = prev }()
	dns := newNameServer(t, "broken")
	e := newEngine(t, onlineConfig(t, dns.addr, nameTimes{first: 50 * time.Millisecond, mute: 50 * time.Millisecond}))
	gone, m := fakeMagnet(1, "udp://uno.test:1")
	addMagnet(t, e, m)
	eventually(t, "its name asked", func() bool { return len(dns.asked()) == 1 })
	if err := e.Delete(context.Background(), gone, false); err != nil {
		t.Fatal(err)
	}
	dns.set("ok")
	time.Sleep(300 * time.Millisecond)
	if gave.Load() != 0 {
		t.Fatal("trackers given to a torrent removed")
	}

	hash, m := fakeMagnet(2, "udp://due.test:1")
	addMagnet(t, e, m)
	<-entered
	en, err := e.find("test", hash)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- e.Delete(context.Background(), hash, false) }()
	eventually(t, "taken out", func() bool { _, err := e.find("test", hash); return err != nil })
	time.Sleep(100 * time.Millisecond)
	select {
	case <-en.t.Closed():
		t.Error("dropped while the library got its trackers")
	default:
	}
	close(leave)
	if err := <-done; err != nil {
		t.Error(err)
	}
}

// A tracker that fails has its name asked again: it may have moved.
func TestATrackerThatMoved(t *testing.T) {
	t.Parallel()
	dns := newNameServer(t, "ok")
	dns.ip = [4]byte{127, 0, 0, 2} // nobody there
	port, announced := udpTracker(t)
	e := newEngine(t, onlineConfig(t, dns.addr, nameTimes{first: 50 * time.Millisecond}))
	hash, m := fakeMagnet(1, fmt.Sprintf("udp://tracker.test:%d", port))
	addMagnet(t, e, m)
	old := fmt.Sprintf("udp4://127.0.0.2:%d", port)
	eventually(t, "the old address", func() bool { p, _ := e.names.place(fmt.Sprintf("udp4://tracker.test:%d", port)); return p == old })
	dns.mu.Lock()
	dns.ip = [4]byte{127, 0, 0, 1}
	dns.mu.Unlock()
	e.announces.record(hash, old, errors.New("no answer"))
	eventually(t, "the tracker reached at its new address", func() bool { return announced(hash) })
}

// The waits of a name that fails: a DNS that does not answer is tried
// again within minutes, a name that is not there more and more rarely.
func TestTheWaitsOfANameThatFails(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		err  error
		want []time.Duration
	}{
		{&net.DNSError{IsTimeout: true}, []time.Duration{time.Minute, 2 * time.Minute, 3 * time.Minute, 3 * time.Minute}},
		{&net.DNSError{IsNotFound: true}, []time.Duration{time.Minute, 2 * time.Minute, 4 * time.Minute, 8 * time.Minute, 15 * time.Minute, 15 * time.Minute}},
	} {
		n := newTrackerNames(newBound(net.IPv4(127, 0, 0, 1), "127.0.0.1:1"), nameTimes{})
		n.lookup = func(context.Context, string, string) ([]net.IP, error) { return nil, c.err }
		key := nameKey{"a.test", "ip4"}
		n.m[key] = &nameState{}
		for i, want := range c.want {
			n.ask(context.Background(), key)
			if got := n.m[key].wait; got != want {
				t.Errorf("%v: wait %d = %v, want %v", c.err, i+1, got, want)
			}
		}
		// An address had before is not lost.
		n.m[key].ip = "127.0.0.9"
		n.ask(context.Background(), key)
		if p, _ := n.place("udp://a.test:1"); p != "udp://127.0.0.9:1" {
			t.Errorf("%v: after a failure the tracker is %q", c.err, p)
		}
	}
}

// A disk that does not answer holds the removal that looks at it, not the
// engine.
func TestAMuteDiskDoesNotHoldTheEngine(t *testing.T) {
	t.Parallel()
	cfg := testConfig(t)
	data := makeTorrent(t, t.TempDir(), "Film", 256<<10, map[string]int{"film.mkv": 1 << 20})
	e := newEngine(t, cfg)
	if err := e.Add(context.Background(), download.AddOptions{Files: []download.TorrentFile{{Data: data}}, Paused: true}); err != nil {
		t.Fatal(err)
	}
	l, err := e.List(context.Background())
	if err != nil || len(l) != 1 {
		t.Fatal(l, err)
	}
	en, err := e.find("test", l[0].Hash)
	if err != nil {
		t.Fatal(err)
	}
	eventually(t, "whenInfo ended", func() bool { e.mu.Lock(); defer e.mu.Unlock(); return !en.inWhenInfo })
	e.mu.Lock()
	en.judging = true // the disk matters to a removal
	e.mu.Unlock()
	entered, leave := make(chan struct{}), make(chan struct{})
	var once atomic.Bool
	hook := func() {
		if once.CompareAndSwap(false, true) {
			close(entered)
			<-leave
		}
	}
	cfg.hooks.stat.Store(&hook)
	done := make(chan error, 1)
	go func() { done <- e.DeleteIncomplete(context.Background(), l[0].Hash, true) }()
	<-entered
	free := make(chan struct{})
	go func() { e.mu.Lock(); e.mu.Unlock(); close(free) }() //nolint:staticcheck // only whether it is free
	select {
	case <-free:
	case <-time.After(3 * time.Second):
		t.Error("the lock of the engine is held while the disk does not answer")
	}
	close(leave)
	<-done
}

// A name the DNS blocks (0.0.0.0) gives no address to contact, not even the
// one of before, says so, and is asked again.
func TestANameBlockedByTheDNS(t *testing.T) {
	answer := []net.IP{net.IPv4(192, 0, 2, 7)}
	n := &trackerNames{lookup: func(context.Context, string, string) ([]net.IP, error) { return answer, nil },
		times: nameTimes{}.orDefaults(), m: map[nameKey]*nameState{}}
	const tr = "udp://bloccato.example:80/announce"
	_, key, _ := n.read(tr)
	n.need([][][]string{{{tr}}}, time.Now())
	n.ask(context.Background(), key)
	if p, state := n.place(tr); p == "" || state != download.TrackerPending {
		t.Fatalf("before: %q, %q", p, state)
	}
	answer = []net.IP{net.IPv4zero}
	n.ask(context.Background(), key)
	if p, state := n.place(tr); p != "" || state != download.TrackerBlocked {
		t.Errorf("blocked: %q, %q", p, state)
	}
	if n.m[key].next.IsZero() {
		t.Error("a blocked name is not asked again")
	}
}
