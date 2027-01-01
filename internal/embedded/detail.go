package embedded

import (
	"context"
	"sync"
	"time"

	"github.com/manuwazhere/eminenza/internal/download"
)

// TorrentDetail is what the panel of one torrent of the Download section
// shows, whatever its role. It is read only for the torrent open, every few
// seconds: the files, the peers and the pieces cost more than a line of the
// list.
type TorrentDetail struct {
	Torrent  download.Torrent
	Files    []download.File // none before the metadata
	Peers    []Peer
	Trackers []download.Tracker // as given, by tier, none left out
	// Pieces are the runs of the states of the pieces, in order; none
	// before the metadata.
	Pieces []PieceRun
	// BadPieces failed their check; Banned are the addresses the library
	// bans after bad data, for the whole client.
	BadPieces int64
	Banned    int
	// Useful bytes received from peers and from web seeds (HTTP).
	FromPeers, FromWebSeeds int64
}

// Peer is a connected peer: its address, and where the library found it
// (Tr a tracker, Hg and Ha the DHT, X PEX, I incoming, M the magnet).
type Peer struct {
	Addr   string
	Source string
	// Client is the name the peer gives in its extended handshake (v),
	// empty when it gives none; PeerID is the one of its handshake, for the
	// name when there is no Client.
	Client string
	PeerID [20]byte
	// Network is the network of the connection: tcp or utp (with a 4 or a
	// 6 at the end when the library knows it).
	Network string
	// Progress is the part of the pieces it has, 0 to 1 (0 before the
	// metadata).
	Progress float64
	// Received are the useful bytes of data received from it, Sent the
	// bytes of data sent to it, over the whole connection.
	Received, Sent int64
	// Down and Up are the speeds of now, in bytes per second: the bytes
	// since the reading before over the time between them (peerRates).
	Down, Up float64
}

// PieceRun is a run of pieces in the same state: Done (checked and
// complete), Partial (some of its data there, or being checked), or
// neither.
type PieceRun struct {
	Done, Partial bool
	Length        int
}

// Detail reads the panel of a torrent of any role. It waits for the reading
// until ctx ends (reads.go).
func (e *Engine) Detail(ctx context.Context, hash string) (TorrentDetail, error) {
	const op = "torrent detail"
	return shared(ctx, e, op, "detail "+hash, func() (TorrentDetail, error) {
		en, err := e.control(op, hash)
		if err != nil {
			return TorrentDetail{}, err
		}
		d := TorrentDetail{Torrent: e.torrentOf(en), Files: e.filesOf(en)}
		t := en.t
		pieces := 0
		if infoOf(t) != nil {
			pieces = t.NumPieces()
		}
		// Locks of the library only, one at a time (Stats takes the read lock
		// of the torrent): none of ours is held here.
		for _, pc := range t.PeerConns() {
			st := pc.Stats()
			p := Peer{Addr: pc.RemoteAddr.String(), Source: string(pc.Discovery), PeerID: pc.PeerID, Network: pc.Network,
				Received: st.BytesReadUsefulData.Int64(), Sent: st.BytesWrittenData.Int64()}
			if v, ok := pc.PeerClientName.Load().(string); ok {
				p.Client = v
			}
			if pieces > 0 {
				p.Progress = min(float64(st.RemotePieceCount)/float64(pieces), 1)
			}
			d.Peers = append(d.Peers, p)
		}
		e.rates.speeds(hash, d.Peers, e.now())
		d.Trackers = e.trackersOf(en)
		if infoOf(t) != nil {
			for _, r := range t.PieceStateRuns() {
				d.Pieces = append(d.Pieces, PieceRun{Done: r.Complete && r.Ok && !r.Hashing && !r.QueuedForHash && !r.Marking,
					Partial: r.Partial || r.Hashing || r.QueuedForHash || r.Checking || r.Marking, Length: r.Length})
			}
		}
		stats := t.Stats()
		d.BadPieces = stats.PiecesDirtiedBad.Int64()
		d.FromPeers = stats.PeerConns.BytesReadUsefulData.Int64()
		d.FromWebSeeds = stats.WebSeeds.BytesReadUsefulData.Int64()
		d.Banned = len(e.cl.BadPeerIPs())
		return d, nil
	})
}

// brakeWindow is how far back Brake counts the times the brake was put on.
const brakeWindow = time.Minute

// Brake returns when the brake was last put on (zero: never) and how many
// times in the last minute: for the status bar of the Download section.
func (e *Engine) Brake() (last time.Time, lastMinute int) {
	now := e.now()
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, at := range e.brakeOns {
		if now.Sub(at) < brakeWindow {
			lastMinute++
		}
	}
	if n := len(e.brakeOns); n > 0 {
		last = e.brakeOns[n-1]
	}
	return last, lastMinute
}

// noteBrakeOn keeps the time the brake was put on, and those of the last
// minute before it. Under mu.
func (e *Engine) noteBrakeOn(now time.Time) {
	keep := e.brakeOns[:0]
	for _, at := range e.brakeOns {
		if now.Sub(at) < brakeWindow {
			keep = append(keep, at)
		}
	}
	e.brakeOns = append(keep, now)
}

// peerRates are the speeds of the peers of the panel: the bytes of every
// peer at the reading before, by torrent and address. Its own small mutex,
// never mu: it is taken after the library is read, for the arithmetic only.
type peerRates struct {
	mu   sync.Mutex
	seen map[string]map[string]peerSample // hash → address → the reading before
}

type peerSample struct {
	at             time.Time
	received, sent int64
	down, up       float64
}

const (
	// rateMinGap: two readings nearer than this keep the speeds of the one
	// before (the difference over so short a time says little).
	rateMinGap = time.Second
	// rateForget: a sample older than this goes, with the peers gone and
	// the torrents removed.
	rateForget = 30 * time.Second
)

// speeds writes Down and Up of peers, read at now, from the bytes of the
// reading before; a peer seen for the first time has 0.
func (r *peerRates) speeds(hash string, peers []Peer, now time.Time) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for h, m := range r.seen {
		for a, s := range m {
			if now.Sub(s.at) > rateForget {
				delete(m, a)
			}
		}
		if len(m) == 0 {
			delete(r.seen, h)
		}
	}
	if r.seen == nil {
		r.seen = map[string]map[string]peerSample{}
	}
	m := r.seen[hash]
	if m == nil {
		m = map[string]peerSample{}
		r.seen[hash] = m
	}
	for i := range peers {
		p := &peers[i]
		prev, ok := m[p.Addr]
		if ok && now.Sub(prev.at) < rateMinGap && p.Received >= prev.received && p.Sent >= prev.sent {
			p.Down, p.Up = prev.down, prev.up
			continue
		}
		next := peerSample{at: now, received: p.Received, sent: p.Sent}
		if ok && p.Received >= prev.received && p.Sent >= prev.sent {
			dt := now.Sub(prev.at).Seconds()
			next.down = float64(p.Received-prev.received) / dt
			next.up = float64(p.Sent-prev.sent) / dt
		}
		p.Down, p.Up = next.down, next.up
		m[p.Addr] = next
	}
}
