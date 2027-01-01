package embedded

import (
	"context"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/anacrolix/torrent/tracker/udp"

	"github.com/manuwazhere/eminenza/internal/download"
)

// twoAddressTracker is a UDP tracker at 127.0.0.1 and 127.0.0.2, the same
// port, that refuses one torrent. count is how many announces of a torrent
// came, to both.
func twoAddressTracker(t *testing.T, refused string) (port int, count func(hash string) int) {
	t.Helper()
	var mu sync.Mutex
	got := map[string]int{}
	serve := func(pc net.PacketConn) {
		buf := make([]byte, 2048)
		for {
			n, src, err := pc.ReadFrom(buf)
			if err != nil {
				return
			}
			if n < 16 {
				continue
			}
			action, tid := binary.BigEndian.Uint32(buf[8:]), buf[12:16]
			out := binary.BigEndian.AppendUint32(nil, action)
			out = append(out, tid...)
			switch {
			case action == 0:
				out = binary.BigEndian.AppendUint64(out, 42)
			case action == 1 && n >= 36:
				hash := hex.EncodeToString(buf[16:36])
				mu.Lock()
				got[hash]++
				mu.Unlock()
				if hash == refused {
					out = append(binary.BigEndian.AppendUint32(nil, 3), tid...)
					out = append(out, "not registered"...)
					break
				}
				out = binary.BigEndian.AppendUint32(out, 1800)
				out = binary.BigEndian.AppendUint64(out, 0)
			default:
				continue
			}
			pc.WriteTo(out, src)
		}
	}
	for range 20 {
		one, err := net.ListenPacket("udp4", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		port = one.LocalAddr().(*net.UDPAddr).Port
		two, err := net.ListenPacket("udp4", fmt.Sprintf("127.0.0.2:%d", port))
		if err != nil {
			one.Close() // taken there: another port
			continue
		}
		t.Cleanup(func() { one.Close(); two.Close() })
		go serve(one)
		go serve(two)
		return port, func(hash string) int {
			mu.Lock()
			defer mu.Unlock()
			return got[hash]
		}
	}
	t.Fatal("no port free at both addresses")
	return 0, nil
}

// A tracker with two addresses, whose order changes at every answer of the
// DNS, refuses a torrent (outcome 530, 2): that is an answer, so the name is
// not asked again, and the torrent accepted is announced once.
func TestARefusalDoesNotMoveTheTracker(t *testing.T) {
	t.Parallel()
	dns := newNameServer(t, "ok")
	dns.also = [][4]byte{{127, 0, 0, 2}}
	ok, okMagnet := fakeMagnet(1)
	no, noMagnet := fakeMagnet(2)
	port, count := twoAddressTracker(t, no)
	e := newEngine(t, onlineConfig(t, dns.addr, nameTimes{first: 200 * time.Millisecond}))
	tr := fmt.Sprintf("&tr=udp://tracker.test:%d", port)
	addMagnet(t, e, okMagnet+tr)
	addMagnet(t, e, noMagnet+tr)
	eventually(t, "both announced", func() bool { return count(ok) > 0 && count(no) > 0 })
	eventually(t, "the refusal in the panel", func() bool {
		return trackerStates(t, e, no)[0] == download.TrackerFailing && trackerStates(t, e, ok)[0] == download.TrackerAnswered
	})
	at, _ := e.names.place(fmt.Sprintf("udp://tracker.test:%d", port))
	time.Sleep(3 * time.Second)
	if n := count(ok); n != 1 {
		t.Errorf("the torrent accepted was announced %d times, want 1", n)
	}
	if now, _ := e.names.place(fmt.Sprintf("udp://tracker.test:%d", port)); now != at {
		t.Errorf("the tracker went from %s to %s", at, now)
	}
	dns.mu.Lock()
	defer dns.mu.Unlock()
	if n := dns.seen["tracker.test"]; n != 1 {
		t.Errorf("name asked %d times, want 1", n)
	}
}

// The first address of a tracker is mute: the second is used, and announced to.
func TestAMuteAddressLeavesTheOther(t *testing.T) {
	t.Parallel()
	dns := newNameServer(t, "ok")
	dns.ip = [4]byte{127, 0, 0, 3} // nobody there
	port, announced := udpTracker(t)
	e := newEngine(t, onlineConfig(t, dns.addr, nameTimes{first: 50 * time.Millisecond}))
	hash, m := fakeMagnet(1, fmt.Sprintf("udp://tracker.test:%d", port))
	mute := fmt.Sprintf("udp4://127.0.0.3:%d", port)
	addMagnet(t, e, m)
	eventually(t, "the mute address", func() bool { p, _ := e.names.place(fmt.Sprintf("udp4://tracker.test:%d", port)); return p == mute })
	dns.mu.Lock()
	dns.also = [][4]byte{{127, 0, 0, 1}}
	dns.mu.Unlock()
	e.announces.record(hash, mute, errors.New("no answer"))
	eventually(t, "the tracker reached at its other address", func() bool { return announced(hash) })
}

// Which address of an answer is used, and when the name is asked again.
func TestTheAddressInUse(t *testing.T) {
	t.Parallel()
	const a, b, c = "10.0.0.1", "10.0.0.2", "10.0.0.3"
	for _, tc := range []struct {
		name string
		// Each step: the tracker at the address in use answers or not, then
		// the DNS gives these.
		heard   []bool
		answers [][]string
		want    []string
	}{
		{"it answers: it stays, whatever the order", []bool{true, false}, [][]string{{b, a}, {b, a}}, []string{a, a}},
		{"it answers, the name has it no more", []bool{true}, [][]string{{b, c}}, []string{b}},
		{"mute: the other", []bool{false}, [][]string{{a, b}}, []string{b}},
		{"mute, and the only one", []bool{false}, [][]string{{a}}, []string{a}},
		{"each is tried, then again", []bool{false, false, false}, [][]string{{a, b, c}, {a, b, c}, {b, a, c}}, []string{b, c, b}},
		{"mute, then the one that answers stays", []bool{false, true, false}, [][]string{{a, b}, {a, b}, {a, b}}, []string{b, b, b}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var ips []net.IP
			answer := func(list []string) {
				ips = nil
				for _, ip := range list {
					ips = append(ips, net.ParseIP(ip))
				}
			}
			key := nameKey{"tracker.test", "ip4"}
			n := &trackerNames{times: nameTimes{}.orDefaults(), m: map[nameKey]*nameState{key: {}},
				lookup: func(context.Context, string, string) ([]net.IP, error) { return ips, nil }}
			answer([]string{a})
			n.ask(t.Context(), key)
			for i, heard := range tc.heard {
				if heard {
					n.answered(n.m[key].ip)
				}
				answer(tc.answers[i])
				n.ask(t.Context(), key)
				if got := n.m[key].ip; got != tc.want[i] {
					t.Fatalf("step %d: %s in use, want %s", i, got, tc.want[i])
				}
			}
		})
	}

	// With every address mute the torrents change one every 15 minutes, not
	// one a minute; an answer brings the minute back.
	key := nameKey{"tracker.test", "ip4"}
	n := &trackerNames{times: nameTimes{}.orDefaults(), m: map[nameKey]*nameState{key: {}},
		lookup: func(context.Context, string, string) ([]net.IP, error) {
			return []net.IP{net.ParseIP(a), net.ParseIP(b)}, nil
		}}
	s := n.m[key]
	wait := func() time.Duration { n.again(s.ip); return s.next.Sub(s.asked) }
	for i, want := range []time.Duration{time.Minute, time.Minute, 15 * time.Minute, 15 * time.Minute} {
		n.ask(t.Context(), key)
		if got := wait(); got != want {
			t.Errorf("after lookup %d the name is asked again in %s, want %s", i+1, got, want)
		}
	}
	n.answered(s.ip)
	s.next = time.Time{}
	if got := wait(); got != time.Minute {
		t.Errorf("after an answer: %s, want a minute", got)
	}
}

// An address that answered and then died, still given by the DNS, stays for
// two hours from its last answer, a refusal included, then leaves its place at
// an announce that failed; the silence alone does nothing (message 538, 2).
func TestAnAddressThatDiedLeavesItsPlace(t *testing.T) {
	t.Parallel()
	const a, b = "10.0.0.1", "10.0.0.2"
	const answers, refuses, fails, lookup = "answers", "refuses", "fails", "lookup"
	type step struct {
		after time.Duration
		what  string // of the tracker at a, or only a lookup of the name
	}
	for _, tc := range []struct {
		name  string
		steps []step
		want  string
	}{
		{"mute for an hour", []step{{0, answers}, {30 * time.Minute, fails}, {30 * time.Minute, fails}}, a},
		{"mute for over two hours", []step{{0, answers}, {time.Hour, fails}, {61 * time.Minute, fails}}, b},
		{"a refusal starts the time again", []step{{0, answers}, {time.Hour, refuses}, {90 * time.Minute, fails}}, a},
		{"over two hours from the refusal", []step{{0, answers}, {time.Hour, refuses}, {121 * time.Minute, fails}}, b},
		{"silence, and no announce failed", []step{{0, answers}, {5 * time.Hour, lookup}}, a},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				key := nameKey{"tracker.test", "ip4"}
				ips := []net.IP{net.ParseIP(a)}
				n := &trackerNames{times: nameTimes{}.orDefaults(), m: map[nameKey]*nameState{key: {}},
					lookup: func(context.Context, string, string) ([]net.IP, error) { return ips, nil }}
				n.ask(t.Context(), key)
				ips = []net.IP{net.ParseIP(b), net.ParseIP(a)}
				log := newAnnounceLog()
				log.answered = n.answered
				for _, s := range tc.steps {
					time.Sleep(s.after)
					switch at := "udp4://" + a + ":1"; s.what {
					case answers:
						log.record("h", at, nil)
					case refuses:
						log.record("h", at, udp.ErrorResponse{Message: "not registered"})
					case fails:
						log.record("h", at, errors.New("no answer"))
						n.again(<-log.failed)
						n.ask(t.Context(), key)
					case lookup:
						n.ask(t.Context(), key)
					}
				}
				if got := n.m[key].ip; got != tc.want {
					t.Errorf("%s in use, want %s", got, tc.want)
				}
			})
		})
	}
}
