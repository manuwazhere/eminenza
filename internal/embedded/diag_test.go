package embedded

import (
	"bytes"
	"fmt"
	"reflect"
	"runtime/pprof"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/anacrolix/torrent"
	pp "github.com/anacrolix/torrent/peer_protocol"
)

// The requests seen on every connection of the tests, for the diagnosis of
// a download that stops with a seed connected (NOTES): from the library's
// public callbacks, the leecher's requests sent, chunks received and
// requests deleted, and the messages each side reads (requests, cancels,
// choke and interest).
type reqEvent struct {
	at   time.Time
	what string
	req  string
}

var rec = struct {
	sync.Mutex
	byPeer map[*torrent.Peer][]reqEvent
}{byPeer: map[*torrent.Peer][]reqEvent{}}

func record(p *torrent.Peer, what, req string) {
	rec.Lock()
	rec.byPeer[p] = append(rec.byPeer[p], reqEvent{time.Now(), what, req})
	rec.Unlock()
}

// forgetRecords empties the requests seen. A test that makes many clients
// one after the other (the bisection probe) calls it after each run: the
// records are keyed by *torrent.Peer, and kept they hold every connection,
// its torrent and its client (77 MB in 300 runs). It empties the records of
// every client: only the probes call it, and none of them runs in parallel
// (the tests of the default build do, and each reads the records of its own
// peers only).
func forgetRecords() {
	rec.Lock()
	clear(rec.byPeer)
	rec.Unlock()
}

func reqString(index, begin, length pp.Integer) string {
	return fmt.Sprintf("piece %d begin %d len %d", index, begin, length)
}

// testLibConfig changes the library's configuration of every engine the
// tests make (newWithClock, newTest, newEngine): the callbacks of the
// diagnosis, set here, and what a test adds (noTrackers). The engine has no
// hook of its own: New passes none.
var testLibConfig func(*torrent.ClientConfig)

// newWithClock is New with the clock given and testLibConfig.
func newWithClock(cfg Config, now func() time.Time) (*Engine, error) {
	return newEngineWith(cfg, now, testLibConfig)
}

// newTest is New with testLibConfig.
func newTest(cfg Config) (*Engine, error) {
	return newWithClock(cfg, time.Now)
}

func init() {
	// The brake measures the cgroup of the process: in the tests, the one of
	// the session that runs them, with whatever else it writes. Nothing
	// outside the heap here; the tests of the brake give their own.
	outsideHeap = func() (int64, bool) { return 0, true }
	testLibConfig = func(cfg *torrent.ClientConfig) {
		cb := &cfg.Callbacks
		cb.SentRequest = append(cb.SentRequest, func(ev torrent.PeerRequestEvent) {
			record(ev.Peer, "sent request", reqString(ev.Index, ev.Begin, ev.Length))
		})
		cb.DeletedRequest = append(cb.DeletedRequest, func(ev torrent.PeerRequestEvent) {
			record(ev.Peer, "deleted request", reqString(ev.Index, ev.Begin, ev.Length))
		})
		cb.ReceivedRequested = append(cb.ReceivedRequested, func(ev torrent.PeerMessageEvent) {
			m := ev.Message
			record(ev.Peer, "received chunk", reqString(m.Index, m.Begin, pp.Integer(len(m.Piece))))
		})
		prev := cb.ReadMessage
		cb.ReadMessage = func(pc *torrent.PeerConn, m *pp.Message) {
			if prev != nil {
				prev(pc, m)
			}
			switch m.Type {
			case pp.Request:
				record(pc, "read request", reqString(m.Index, m.Begin, m.Length))
			case pp.Cancel:
				record(pc, "read cancel", reqString(m.Index, m.Begin, m.Length))
			case pp.Reject:
				record(pc, "read reject", reqString(m.Index, m.Begin, m.Length))
			case pp.Choke, pp.Unchoke, pp.Interested, pp.NotInterested:
				record(pc, "read "+m.Type.String(), "")
			}
		}
	}
}

// requestsReport says, for every connection of every engine of the test,
// what happened to its requests: the last events with their time since
// the torrent was added and since its metadata came, the leecher's
// requests still outstanding (sent, not received, not deleted), the
// requests this side read and not cancelled, and the requests sitting in
// the two queues of the library's server of a seeder (unread: not read
// from the disk yet; ready: read, waiting for the writer), read with
// reflect from unexported fields, read only.
func requestsReport(t *testing.T) string {
	enginesMu.Lock()
	es := append([]*Engine(nil), engines[t]...)
	enginesMu.Unlock()
	var b strings.Builder
	for i, e := range es {
		entries, _ := e.snapshot("diagnosis")
		for _, en := range entries {
			e.mu.Lock()
			added, infoAt := en.added, en.infoAt
			e.mu.Unlock()
			fmt.Fprintf(&b, "=== engine %d, torrent %s: added %s, metadata %s\n", i, en.id, added.Format("15:04:05.000"), since(infoAt, added))
			for _, pc := range en.t.PeerConns() {
				rec.Lock()
				evs := slices.Clone(rec.byPeer[pc])
				rec.Unlock()
				outstanding := map[string]bool{}
				readNotCancelled := map[string]bool{}
				for _, ev := range evs {
					switch ev.what {
					case "sent request":
						outstanding[ev.req] = true
					case "received chunk", "deleted request":
						delete(outstanding, ev.req)
					case "read request":
						readNotCancelled[ev.req] = true
					case "read cancel":
						delete(readNotCancelled, ev.req)
					}
				}
				fmt.Fprintf(&b, "  conn %s: %d events\n", pc.RemoteAddr, len(evs))
				for _, ev := range evs[max(0, len(evs)-14):] {
					fmt.Fprintf(&b, "    %s (+%s from metadata) %s %s\n", ev.at.Format("15:04:05.000"), sinceDur(ev.at, infoAt), ev.what, ev.req)
				}
				fmt.Fprintf(&b, "    outstanding requests of this side: %v\n", keys(outstanding))
				fmt.Fprintf(&b, "    requests read from the peer, not cancelled: %v\n", keys(readNotCancelled))
				unread, ready := serverQueues(pc)
				fmt.Fprintf(&b, "    library's server queues: unread %v, ready %v\n", unread, ready)
			}
		}
	}
	return b.String()
}

func since(t, from time.Time) string {
	if t.IsZero() {
		return "not yet"
	}
	return "+" + t.Sub(from).Round(time.Millisecond).String()
}

func sinceDur(t, from time.Time) string {
	if from.IsZero() {
		return "?"
	}
	return t.Sub(from).Round(time.Millisecond).String()
}

func keys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

// serverQueues reads the requests in the unexported unreadPeerRequests and
// readyPeerRequests of a connection, with reflect, read only.
func serverQueues(pc *torrent.PeerConn) (unread, ready []string) {
	v := reflect.ValueOf(pc).Elem()
	read := func(name string) []string {
		f := v.FieldByName(name)
		if !f.IsValid() || f.Kind() != reflect.Map {
			return []string{"(field " + name + " not found)"}
		}
		var out []string
		for _, k := range f.MapKeys() {
			out = append(out, reqString(pp.Integer(k.FieldByName("Index").Uint()), pp.Integer(k.FieldByName("Begin").Uint()), pp.Integer(k.FieldByName("Length").Uint())))
		}
		slices.Sort(out)
		return out
	}
	return read("unreadPeerRequests"), read("readyPeerRequests")
}

// libraryGoroutines is the stacks of the goroutines of the library
// (debug=2), for a wait that timed out.
func libraryGoroutines() string {
	var b bytes.Buffer
	pprof.Lookup("goroutine").WriteTo(&b, 2)
	var out []string
	for _, g := range strings.Split(b.String(), "\n\n") {
		if strings.Contains(g, "anacrolix/torrent.") {
			out = append(out, g)
		}
	}
	return fmt.Sprintf("%d goroutines of the library:\n%s", len(out), strings.Join(out, "\n\n"))
}
