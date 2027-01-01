package embedded

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/indexer"
)

// The panel of a torrent added by hand (any role, not only those of the
// requests): its files, its pieces all done once complete, its peer while
// one is connected; a hash the engine does not have is ErrNoTorrent.
func TestDetailOfATorrentAddedByHand(t *testing.T) {
	t.Parallel()
	s, _, hs := seeder(t, "Film", map[string]int{"film.mkv": 1 << 20, "extra/info.nfo": 1000})
	l := newEngine(t, testConfig(t))
	ctx := context.Background()
	if err := l.AddManual(ctx, download.AddOptions{URLs: []string{magnetTo(hs.V1, "Film", peerAddr(t, s))}}); err != nil {
		t.Fatal(err)
	}
	waitFor := func(ok func(TorrentDetail) bool) TorrentDetail {
		t.Helper()
		deadline := time.Now().Add(30 * time.Second)
		for {
			d, err := l.Detail(ctx, hs.V1)
			if err == nil && ok(d) {
				return d
			}
			if time.Now().After(deadline) {
				t.Fatalf("detail = %+v, %v", d, err)
			}
			time.Sleep(50 * time.Millisecond)
		}
	}
	d := waitFor(func(d TorrentDetail) bool { return d.Torrent.Progress == 1 })
	if d.Torrent.Role != download.RoleManual || len(d.Files) != 2 {
		t.Errorf("role %s, files %+v; want manual with 2 files", d.Torrent.Role, d.Files)
	}
	pieces := 0
	for _, r := range d.Pieces {
		if !r.Done {
			t.Errorf("a run not done in a complete torrent: %+v", r)
		}
		pieces += r.Length
	}
	if want := (1<<20 + 1000 + 256<<10 - 1) / (256 << 10); pieces != want {
		t.Errorf("pieces in the runs = %d, want %d", pieces, want)
	}
	if d.FromPeers < 1<<20 {
		t.Errorf("from peers = %d, want the data", d.FromPeers)
	}
	if len(d.Peers) > 0 && d.Peers[0].Source != "M" {
		t.Errorf("peer %+v, want found by the magnet (M)", d.Peers[0])
	}
	if _, err := l.Detail(ctx, "0123456789abcdef0123456789abcdef01234567"); !errors.Is(err, download.ErrNoTorrent) {
		t.Errorf("detail of a hash not there = %v, want ErrNoTorrent", err)
	}
}

// The brake tells when it was last put on and how many times in the last
// minute; older times are dropped.
func TestBrakeOfTheLastMinute(t *testing.T) {
	var mu sync.Mutex
	now := time.Date(2026, 11, 15, 18, 0, 0, 0, time.UTC)
	clock := func() time.Time { mu.Lock(); defer mu.Unlock(); return now }
	e, err := newWithClock(testConfig(t), clock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { e.Close() })
	if last, n := e.Brake(); !last.IsZero() || n != 0 {
		t.Fatalf("never on: %v, %d", last, n)
	}
	at := func(d time.Duration) time.Time { return time.Date(2026, 11, 15, 18, 0, 0, 0, time.UTC).Add(d) }
	for _, d := range []time.Duration{0, 30 * time.Second, 50 * time.Second} {
		e.mu.Lock()
		e.noteBrakeOn(at(d))
		e.mu.Unlock()
	}
	mu.Lock()
	now = at(70 * time.Second)
	mu.Unlock()
	if last, n := e.Brake(); !last.Equal(at(50*time.Second)) || n != 2 {
		t.Errorf("at 70 s: last %v, %d in the last minute; want 50 s and 2", last, n)
	}
	e.mu.Lock()
	e.noteBrakeOn(at(95 * time.Second))
	kept := len(e.brakeOns)
	e.mu.Unlock()
	if kept != 2 {
		t.Errorf("times kept = %d, want those of the last minute (50 s and 95 s)", kept)
	}
}

// The peers of the panel: the seeder, while it sends, is seen with all its
// pieces, the name of its client and a speed of now from the bytes since the
// reading before (the seeder is slowed down so that the data is still
// coming between two readings).
func TestDetailPeersClientProgressAndSpeed(t *testing.T) {
	t.Parallel()
	cfg := testConfig(t)
	cfg.UploadLimit = 256 << 10
	data := makeTorrent(t, cfg.DownloadDir, "Lento", 256<<10, map[string]int{"lento.mkv": 3 << 20})
	hs, err := indexer.TorrentHashes(data)
	if err != nil {
		t.Fatal(err)
	}
	s := newEngine(t, cfg)
	ctx := context.Background()
	if err := s.Add(ctx, download.AddOptions{Files: []download.TorrentFile{{Data: data}}}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, s, hs.Primary(), 20*time.Second, func(tor download.Torrent) bool { return tor.Progress == 1 && tor.State == download.StateActive })
	l := newEngine(t, testConfig(t))
	if err := l.AddManual(ctx, download.AddOptions{URLs: []string{magnetTo(hs.V1, "Lento", peerAddr(t, s))}}); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(30 * time.Second)
	var first Peer
	for first.Received == 0 {
		d, err := l.Detail(ctx, hs.V1)
		if err == nil && len(d.Peers) == 1 && d.Torrent.Progress < .5 {
			first = d.Peers[0]
			if first.Down != 0 || first.Up != 0 {
				t.Errorf("a peer read for the first time has speeds %v, %v; want 0", first.Down, first.Up)
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("no data from the seeder in the panel: %+v, %v", d, err)
		}
		time.Sleep(20 * time.Millisecond)
	}
	time.Sleep(1500 * time.Millisecond)
	d, err := l.Detail(ctx, hs.V1)
	if err != nil || len(d.Peers) != 1 {
		t.Fatalf("detail = %+v, %v", d, err)
	}
	p := d.Peers[0]
	if p.Progress != 1 {
		t.Errorf("the seeder has %v of the pieces, want 1", p.Progress)
	}
	if p.Client == "" {
		t.Errorf("the seeder has no name of its client: %+v", p)
	}
	if p.Network == "" || p.PeerID == ([20]byte{}) {
		t.Errorf("network %q, peer id %q: want both", p.Network, p.PeerID)
	}
	if p.Received <= first.Received || p.Down <= 0 {
		t.Errorf("received %d then %d, down %v: want more data and a speed", first.Received, p.Received, p.Down)
	}
	if p.Down > 4*float64(cfg.UploadLimit) {
		t.Errorf("down %v B/s from a seeder limited to %d", p.Down, cfg.UploadLimit)
	}
	// the sampler gives the totals of its samples to the peaks of the line of the memory
	if down, _ := l.peaks.take(); down <= 0 {
		t.Errorf("peak in of the leecher %d, want the speed of the data", down)
	}
	if _, up := s.peaks.take(); up <= 0 {
		t.Errorf("peak out of the seeder %d, want the speed of the data", up)
	}
}

// The speeds by difference: the bytes since the reading before over the
// time between them; a reading nearer than a second keeps the speeds of the
// one before; a peer that starts again from fewer bytes (a new connection
// from the same address) starts from 0; the samples of more than 30 s ago
// go, those of other torrents too.
func TestPeerRatesByDifference(t *testing.T) {
	var r peerRates
	t0 := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	read := func(hash string, at time.Duration, peers ...Peer) []Peer {
		r.speeds(hash, peers, t0.Add(at))
		return peers
	}
	if p := read("aa", 0, Peer{Addr: "a", Received: 1000, Sent: 10})[0]; p.Down != 0 || p.Up != 0 {
		t.Errorf("first reading: %v %v", p.Down, p.Up)
	}
	read("bb", 0, Peer{Addr: "x", Received: 1})
	if p := read("aa", 4*time.Second, Peer{Addr: "a", Received: 5000, Sent: 410})[0]; p.Down != 1000 || p.Up != 100 {
		t.Errorf("after 4 s: %v %v, want 1000 100", p.Down, p.Up)
	}
	if p := read("aa", 4500*time.Millisecond, Peer{Addr: "a", Received: 9000, Sent: 410})[0]; p.Down != 1000 || p.Up != 100 {
		t.Errorf("half a second later: %v %v, want those of before", p.Down, p.Up)
	}
	if p := read("aa", 8*time.Second, Peer{Addr: "a", Received: 5000, Sent: 410})[0]; p.Down != 0 || p.Up != 0 {
		t.Errorf("same bytes after 4 s: %v %v, want 0", p.Down, p.Up)
	}
	if p := read("aa", 12*time.Second, Peer{Addr: "a", Received: 100, Sent: 0})[0]; p.Down != 0 || p.Up != 0 {
		t.Errorf("fewer bytes: %v %v, want 0", p.Down, p.Up)
	}
	if p := read("aa", 16*time.Second, Peer{Addr: "a", Received: 4100})[0]; p.Down != 1000 {
		t.Errorf("after the new start: %v, want 1000", p.Down)
	}
	read("aa", 47*time.Second, Peer{Addr: "b"})
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.seen["bb"]; ok {
		t.Error("the samples of a torrent not read for 47 s are still there")
	}
	if _, ok := r.seen["aa"]["a"]; ok || len(r.seen["aa"]) != 1 {
		t.Errorf("samples of aa after 31 s without a: %v", r.seen["aa"])
	}
}
