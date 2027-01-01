package embedded

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/anacrolix/torrent"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/svcerr"
)

// savedRows reads the torrents the engine of cfg kept in the database.
func savedRows(t *testing.T, cfg Config) []store.EngineTorrent {
	t.Helper()
	rows, err := cfg.DB.EngineTorrents(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return rows
}

// savedRow is the row of the torrent with the hash; it fails the test when
// there is none.
func savedRow(t *testing.T, cfg Config, hash string) store.EngineTorrent {
	t.Helper()
	for _, r := range savedRows(t, cfg) {
		if r.Hash == hash {
			return r
		}
	}
	t.Fatalf("torrent %s not in the database", hash)
	return store.EngineTorrent{}
}

// addPeer gives a torrent of the engine a peer, as DHT or a tracker would
// after a restart (the kept .torrent has no x.pe).
func addPeer(t *testing.T, e *Engine, hash, addr string) {
	t.Helper()
	en, err := e.find("test", hash)
	if err != nil {
		t.Fatal(err)
	}
	a, err := net.ResolveTCPAddr("tcp4", addr)
	if err != nil {
		t.Fatal(err)
	}
	en.t.AddPeers([]torrent.PeerInfo{{Addr: a, Trusted: true}})
}

// Restarted halfway, the engine adds its torrents again as they were and
// downloads only what was missing: the completed pieces are in bolt.
func TestRestartHalfway(t *testing.T) {
	t.Parallel()
	const size = 16 << 20
	cfg := testConfig(t)
	data := makeTorrent(t, cfg.DownloadDir, "Film", 256<<10, map[string]int{"": size})
	cfg.UploadLimit = 2 << 20
	s := newEngine(t, cfg)
	ctx := context.Background()
	if err := s.Add(ctx, download.AddOptions{Files: []download.TorrentFile{{Data: data}}}); err != nil {
		t.Fatal(err)
	}
	hs := mustHashes(t, data)
	waitFor(t, s, hs.V1, 20*time.Second, func(tor download.Torrent) bool { return tor.Progress == 1 })

	lcfg := testConfig(t)
	l, err := newTest(lcfg)
	if l != nil {
		track(t, l) // seen by the diagnosis of a wait that times out
	}
	if err != nil {
		t.Fatal(err)
	}
	if err := l.Add(ctx, download.AddOptions{URLs: []string{magnetTo(hs.V1, "Film", peerAddr(t, s))}}); err != nil {
		t.Fatal(err)
	}
	if err := l.AddManual(ctx, download.AddOptions{URLs: []string{"magnet:?xt=urn:btih:" + strings.Repeat("e", 40) + "&dn=Mai"}, Paused: true}); err != nil {
		t.Fatal(err)
	}
	before := waitFor(t, l, hs.V1, 30*time.Second, func(tor download.Torrent) bool { return tor.Progress >= 0.3 })
	// Progress counts checked pieces only: what the restart must keep. The
	// chunks of pieces not complete yet are downloaded again, as with any
	// client.
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	if before.Progress >= 0.95 {
		t.Fatalf("not halfway: %.2f", before.Progress)
	}
	doneBefore := int64(before.Progress * size)

	if rows := savedRows(t, lcfg); len(rows) != 2 {
		t.Fatalf("torrents in the database = %+v, want 2", rows)
	}
	if r := savedRow(t, lcfg, hs.V1); r.Metainfo == nil || r.Role != string(Managed) || r.Downloaded < doneBefore {
		t.Errorf("row of the magnet = role %s, metainfo %d bytes, downloaded %d; want managed, its .torrent kept, at least %d downloaded",
			r.Role, len(r.Metainfo), r.Downloaded, doneBefore)
	}

	l2 := newEngine(t, lcfg)
	got, err := l2.Get(ctx, hs.V1)
	if err != nil {
		t.Fatal(err)
	}
	// The check of the pieces on the disk may take a moment.
	got = waitFor(t, l2, hs.V1, 10*time.Second, func(tor download.Torrent) bool {
		return tor.State != download.StateSettling && tor.Progress > 0
	})
	if int64(got.Progress*size) < doneBefore {
		t.Errorf("after the restart progress %.3f, before %.3f: pieces lost", got.Progress, before.Progress)
	}
	if _, err := l2.Get(ctx, strings.Repeat("e", 40)); err == nil {
		t.Error("manual torrent listed after the restart")
	}
	en, err := l2.findAny(strings.Repeat("e", 40))
	if err != nil || en.role != Manual || !en.paused || infoOf(en.t) != nil {
		t.Errorf("manual paused magnet after the restart = %+v, %v", en, err)
	}
	waitWithPeer(t, l2, hs.V1, peerAddr(t, s), 30*time.Second, func(tor download.Torrent) bool { return tor.Progress == 1 })
	en, _ = l2.find("test", hs.V1)
	stats := en.t.Stats()
	read := stats.BytesReadUsefulData.Int64()
	if missing := size - doneBefore; read > missing+256<<10 {
		t.Errorf("after the restart %d bytes downloaded, only %d were missing", read, missing)
	}
	t.Logf("before %.0f%%, after the restart %d bytes downloaded for %d missing", before.Progress*100, read, size-doneBefore)
	sameFile(t, filepath.Join(cfg.DownloadDir, "Film"), filepath.Join(lcfg.DownloadDir, "Film"))
}

// The database keeps the trackers by name and the time added; the role and
// the pause come back.
func TestStateKeepsNamesAndTimes(t *testing.T) {
	t.Parallel()
	cfg := testConfig(t)
	at := time.Date(2026, 11, 2, 21, 0, 0, 0, time.UTC)
	e, err := newWithClock(cfg, func() time.Time { return at })
	if e != nil {
		track(t, e) // seen by the diagnosis of a wait that times out
	}
	if err != nil {
		t.Fatal(err)
	}
	h := strings.Repeat("d", 40)
	tr := "udp://tracker.example.org:6969/announce"
	if err := e.Add(context.Background(), download.AddOptions{URLs: []string{"magnet:?xt=urn:btih:" + h + "&tr=" + tr}, Paused: true}); err != nil {
		t.Fatal(err)
	}
	e.Close()
	rows := savedRows(t, cfg)
	if len(rows) != 1 {
		t.Fatalf("torrents in the database = %+v", rows)
	}
	sv := rows[0]
	if sv.Hash != h || sv.V1 != h || sv.Role != string(Managed) || !sv.Paused || !sv.AddedAt.Equal(at) || len(sv.Trackers) != 1 || sv.Trackers[0][0] != tr ||
		!strings.HasPrefix(sv.Magnet, "magnet:") || sv.Metainfo != nil {
		t.Errorf("saved torrent = %+v", sv)
	}
	e2 := newEngine(t, cfg)
	got, err := e2.Get(context.Background(), h)
	if err != nil || got.State != download.StatePaused {
		t.Errorf("after the restart = %+v, %v", got, err)
	}
	en, _ := e2.find("test", h)
	if !en.added.Equal(at) || en.trackers[0][0] != tr {
		t.Errorf("entry after the restart = %+v", en)
	}
}

// clock is a clock moved by hand.
type clock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *clock) Add(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.mu.Unlock()
}

// A magnet nobody answers stays meta, however long: never stalled by the
// engine (the monitor decides, by STALL_HOURS), with its time added as the
// last activity; after a restart it is a magnet again.
func TestMagnetNeverResolves(t *testing.T) {
	t.Parallel()
	cfg := testConfig(t)
	c := &clock{now: time.Date(2026, 11, 2, 22, 0, 0, 0, time.UTC)}
	e, err := newWithClock(cfg, c.Now)
	if e != nil {
		track(t, e) // seen by the diagnosis of a wait that times out
	}
	if err != nil {
		t.Fatal(err)
	}
	h := strings.Repeat("e", 40)
	if err := e.Add(context.Background(), download.AddOptions{URLs: []string{magnetTo(h, "Mai", "127.0.0.1:9")}}); err != nil {
		t.Fatal(err)
	}
	added := c.Now()
	c.Add(7 * time.Hour)
	time.Sleep(1100 * time.Millisecond) // a sample of the sampler
	got, err := e.Get(context.Background(), h)
	if err != nil || got.State != download.StateMeta || got.LastActivity != added.Unix() || got.ContentPath != "" || got.Size != 0 {
		t.Errorf("after 7 hours = %+v, %v; want meta, last activity when added", got, err)
	}
	if files, err := e.Files(context.Background(), h); err != nil || len(files) != 0 {
		t.Errorf("files before the metadata = %+v, %v", files, err)
	}
	e.Close()
	e2 := newEngine(t, cfg)
	if got, err := e2.Get(context.Background(), h); err != nil || got.State != download.StateMeta {
		t.Errorf("after the restart = %+v, %v", got, err)
	}
}

// Metadata that come late: meta until a peer with them shows up, then the
// torrent has its size, files and content path, downloads, and its .torrent
// is kept in the database for the next start.
func TestMetadataLate(t *testing.T) {
	t.Parallel()
	s, _, hs := seeder(t, "Film", map[string]int{"": 1 << 20})
	cfg := testConfig(t)
	l := newEngine(t, cfg)
	if err := l.Add(context.Background(), download.AddOptions{URLs: []string{"magnet:?xt=urn:btih:" + hs.V1 + "&dn=Film"}}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(2 * time.Second)
	if got, err := l.Get(context.Background(), hs.V1); err != nil || got.State != download.StateMeta {
		t.Fatalf("with no peer = %+v, %v; want meta", got, err)
	}
	if r := savedRow(t, cfg, hs.V1); r.Metainfo != nil || r.ContentPath != "" {
		t.Errorf("before the metadata: metainfo %d bytes, content path %q; want none", len(r.Metainfo), r.ContentPath)
	}
	got := waitWithPeer(t, l, hs.V1, peerAddr(t, s), 30*time.Second, func(tor download.Torrent) bool { return tor.Progress == 1 })
	if got.Size != 1<<20 || got.ContentPath != filepath.Join(cfg.DownloadDir, "Film") {
		t.Errorf("after the metadata = %+v", got)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		r := savedRow(t, cfg, hs.V1)
		if r.Metainfo != nil {
			if h, err := indexer.TorrentHashes(r.Metainfo); err != nil || h.V1 != hs.V1 || r.ContentPath != got.ContentPath {
				t.Errorf("kept metainfo of %v (%v), content path %q; want the torrent's, %q", h, err, r.ContentPath, got.ContentPath)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the .torrent of the magnet was not kept")
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// Blocked from pieces and peers: the only peer has part of the torrent.
// While the rest comes nothing, the availability of the missing pieces is
// 0 (below 1: nowhere), and after stallAfter without data the torrent is
// stalled: what the monitor needs to call it blocked.
func TestStalledWithPiecesNowhere(t *testing.T) {
	t.Parallel()
	scfg := testConfig(t)
	data := makeTorrent(t, scfg.DownloadDir, "Serie", 64<<10, map[string]int{"e1.mkv": 1 << 20, "e2.mkv": 1 << 20})
	os.Remove(filepath.Join(scfg.DownloadDir, "Serie", "e2.mkv")) // the seeder has e1 only
	hs := mustHashes(t, data)
	s := newEngine(t, scfg)
	if err := s.Add(context.Background(), download.AddOptions{Files: []download.TorrentFile{{Data: data}}}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, s, hs.V1, 20*time.Second, func(tor download.Torrent) bool { return tor.State != download.StateSettling && tor.Progress > 0.4 })

	c := &clock{now: time.Date(2026, 11, 2, 23, 0, 0, 0, time.UTC)}
	l, err := newWithClock(testConfig(t), c.Now)
	if l != nil {
		track(t, l) // seen by the diagnosis of a wait that times out
	}
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	if err := l.Add(context.Background(), download.AddOptions{URLs: []string{magnetTo(hs.V1, "Serie", peerAddr(t, s))}}); err != nil {
		t.Fatal(err)
	}
	got := waitFor(t, l, hs.V1, 30*time.Second, func(tor download.Torrent) bool {
		return tor.Progress > 0.4 && tor.Availability >= 0 && tor.Availability < 1
	})
	if got.State != download.StateActive {
		t.Errorf("just after the data = %v (%s), want active", got.State, got.Detail)
	}
	time.Sleep(1500 * time.Millisecond) // the last data sampled
	c.Add(stallAfter + time.Minute)
	got = waitFor(t, l, hs.V1, 5*time.Second, func(tor download.Torrent) bool { return tor.State == download.StateStalled })
	if got.Availability != 0 || got.Progress >= 1 || got.NumSeeds != 0 {
		t.Errorf("blocked = %+v; want availability 0, not complete, no seed", got)
	}
	t.Logf("blocked at %.0f%%, availability %.2f, %s", got.Progress*100, got.Availability, got.Detail)
}

// With a seed connected the availability of the missing pieces is 1 or more.
func TestAvailabilityWithASeed(t *testing.T) {
	t.Parallel()
	cfg := testConfig(t)
	data := makeTorrent(t, cfg.DownloadDir, "Film", 256<<10, map[string]int{"": 8 << 20})
	cfg.UploadLimit = 2 << 20
	s := newEngine(t, cfg)
	hs := mustHashes(t, data)
	s.Add(context.Background(), download.AddOptions{Files: []download.TorrentFile{{Data: data}}})
	waitFor(t, s, hs.V1, 20*time.Second, func(tor download.Torrent) bool { return tor.Progress == 1 })
	l := newEngine(t, testConfig(t))
	l.Add(context.Background(), download.AddOptions{URLs: []string{magnetTo(hs.V1, "Film", peerAddr(t, s))}})
	got := waitFor(t, l, hs.V1, 30*time.Second, func(tor download.Torrent) bool { return tor.Progress > 0 && tor.Availability >= 0 })
	if got.Progress < 1 && (got.Availability < 1 || got.NumSeeds != 1) {
		t.Errorf("downloading from a seed = %+v; want availability 1 or more, 1 seed", got)
	}
}

// The seeding counters: bytes sent and time since first complete, by the
// clock given; both come back after a restart.
func TestSeedingCounters(t *testing.T) {
	t.Parallel()
	const size = 2 << 20
	cfg := testConfig(t)
	data := makeTorrent(t, cfg.DownloadDir, "Film", 64<<10, map[string]int{"": size})
	hs := mustHashes(t, data)
	c := &clock{now: time.Date(2026, 11, 3, 8, 0, 0, 0, time.UTC)}
	s, err := newWithClock(cfg, c.Now)
	if s != nil {
		track(t, s) // seen by the diagnosis of a wait that times out
	}
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	s.Add(ctx, download.AddOptions{Files: []download.TorrentFile{{Data: data}}})
	waitFor(t, s, hs.V1, 20*time.Second, func(tor download.Torrent) bool { return tor.Progress == 1 })
	time.Sleep(1500 * time.Millisecond) // the sampler notes the first complete
	sd, err := s.Seeding(ctx, hs.V1)
	if err != nil || sd.Uploaded != 0 || sd.For != 0 || sd.Size != size {
		t.Fatalf("seeding before any peer = %+v, %v", sd, err)
	}
	l := newEngine(t, testConfig(t))
	l.Add(ctx, download.AddOptions{URLs: []string{magnetTo(hs.V1, "Film", peerAddr(t, s))}})
	waitFor(t, l, hs.V1, 30*time.Second, func(tor download.Torrent) bool { return tor.Progress == 1 })
	c.Add(3 * time.Hour)
	sd, _ = s.Seeding(ctx, hs.V1)
	if sd.Uploaded < size || sd.For != 3*time.Hour || sd.Ratio() < 1 {
		t.Errorf("after one leecher = %+v (ratio %.2f); want all sent, 3 h", sd, sd.Ratio())
	}
	sent := sd.Uploaded
	s.Close()
	s2, err := newWithClock(cfg, c.Now)
	if s2 != nil {
		track(t, s2) // seen by the diagnosis of a wait that times out
	}
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	c.Add(time.Hour)
	sd, err = s2.Seeding(ctx, hs.V1)
	if err != nil || sd.Uploaded != sent || sd.For != 4*time.Hour {
		t.Errorf("after the restart = %+v, %v; want %d sent, 4 h", sd, err, sent)
	}
}

// The download limit holds on the swarm: 8 MiB at 2 MiB/s take about 4 s
// (the burst of the limiter lets a little more through at the start).
func TestDownloadLimit(t *testing.T) {
	const size = 8 << 20
	s, _, hs := seeder(t, "Film", map[string]int{"": size})
	cfg := testConfig(t)
	cfg.DownloadLimit = 2 << 20
	l := newEngine(t, cfg)
	start := time.Now()
	l.Add(context.Background(), download.AddOptions{URLs: []string{magnetTo(hs.V1, "Film", peerAddr(t, s))}})
	// Not waitFor: a download stopped by the limiter (seen once under
	// go test -race ./..., not reproduced; NOTES) gets a diagnosis before
	// failing.
	for deadline := time.Now().Add(60 * time.Second); ; {
		got, err := l.Get(context.Background(), hs.V1)
		if err == nil && got.Progress == 1 {
			break
		}
		if time.Now().After(deadline) {
			var b strings.Builder
			d, _ := l.Diagnose(context.Background(), hs.V1)
			fmt.Fprintf(&b, "leecher: %+v, %v\npeers %v, bad pieces %d, from peers %d bytes\n%s\n", got, err, d.Peers, d.BadPieces, d.FromPeers, diagnose(l, hs.V1))
			if en, err := l.find("test", hs.V1); err == nil {
				for _, r := range en.t.PieceStateRuns() {
					fmt.Fprintf(&b, "pieces: %d %+v\n", r.Length, r.PieceState)
				}
			}
			l.writeStatus(&b)
			b.WriteString("seeder:\n")
			s.writeStatus(&b)
			t.Fatalf("not complete in 60 s with a download limit\n%s", b.String())
		}
		time.Sleep(50 * time.Millisecond)
	}
	took := time.Since(start)
	rate := float64(size) / took.Seconds()
	t.Logf("8 MiB in %s: %.2f MiB/s with a limit of 2", took.Round(10*time.Millisecond), rate/(1<<20))
	if rate > 1.25*float64(cfg.DownloadLimit) {
		t.Errorf("%.2f MiB/s, over the limit of 2 MiB/s", rate/(1<<20))
	}
}

// The upload limit holds on the swarm: the seeder sends 8 MiB at 2 MiB/s.
func TestUploadLimit(t *testing.T) {
	const size = 8 << 20
	cfg := testConfig(t)
	data := makeTorrent(t, cfg.DownloadDir, "Film", 256<<10, map[string]int{"": size})
	cfg.UploadLimit = 2 << 20
	s := newEngine(t, cfg)
	hs := mustHashes(t, data)
	s.Add(context.Background(), download.AddOptions{Files: []download.TorrentFile{{Data: data}}})
	waitFor(t, s, hs.V1, 20*time.Second, func(tor download.Torrent) bool { return tor.Progress == 1 })
	l := newEngine(t, testConfig(t))
	start := time.Now()
	l.Add(context.Background(), download.AddOptions{URLs: []string{magnetTo(hs.V1, "Film", peerAddr(t, s))}})
	waitFor(t, l, hs.V1, 60*time.Second, func(tor download.Torrent) bool { return tor.Progress == 1 })
	rate := float64(size) / time.Since(start).Seconds()
	t.Logf("sent at %.2f MiB/s with a limit of 2", rate/(1<<20))
	if rate > 1.25*float64(cfg.UploadLimit) {
		t.Errorf("%.2f MiB/s, over the limit of 2 MiB/s", rate/(1<<20))
	}
}

// The limit of connections per torrent holds: four seeders, two peers.
func TestConnectionLimit(t *testing.T) {
	const size = 32 << 20
	cfg := testConfig(t)
	data := makeTorrent(t, cfg.DownloadDir, "Film", 256<<10, map[string]int{"": size})
	hs := mustHashes(t, data)
	var peers []string
	for i := range 4 {
		scfg := testConfig(t)
		if i == 0 {
			scfg.DownloadDir = cfg.DownloadDir
		} else if err := os.Link(filepath.Join(cfg.DownloadDir, "Film"), filepath.Join(scfg.DownloadDir, "Film")); err != nil {
			t.Fatal(err)
		}
		scfg.UploadLimit = 1 << 20 // the download lasts long enough to look
		s := newEngine(t, scfg)
		s.Add(context.Background(), download.AddOptions{Files: []download.TorrentFile{{Data: data}}})
		waitFor(t, s, hs.V1, 30*time.Second, func(tor download.Torrent) bool { return tor.Progress == 1 })
		peers = append(peers, peerAddr(t, s))
	}
	lcfg := testConfig(t)
	lcfg.MaxConnsPerTorrent = 2
	l := newEngine(t, lcfg)
	l.Add(context.Background(), download.AddOptions{URLs: []string{magnetTo(hs.V1, "Film", peers[0])}})
	waitFor(t, l, hs.V1, 30*time.Second, func(tor download.Torrent) bool { return tor.Size > 0 })
	for _, p := range peers[1:] {
		addPeer(t, l, hs.V1, p)
	}
	en, _ := l.find("test", hs.V1)
	most := 0
	for range 30 {
		most = max(most, len(en.t.PeerConns()))
		time.Sleep(100 * time.Millisecond)
	}
	if most != 2 {
		t.Errorf("at most %d peers connected, want 2 (the limit)", most)
	}
}

// libraryCap reads the cap of peers the library has for a torrent: setting
// it returns the one before, which is then put back. Only for torrents
// without peers (offline, no seeder), where setting it drops nothing.
func libraryCap(tor *torrent.Torrent) int {
	n := tor.SetMaxEstablishedConns(0)
	tor.SetMaxEstablishedConns(n)
	return n
}

// The global cap of connections is shared out among the active torrents
// when one comes in or goes; a paused one does not count. Without a global
// cap every torrent has the cap per torrent.
func TestConnectionBudget(t *testing.T) {
	t.Parallel()
	magnet := func() string {
		var h [20]byte
		rand.Read(h[:])
		return "magnet:?xt=urn:btih:" + hex.EncodeToString(h[:])
	}
	caps := func(e *Engine) map[string]int {
		e.mu.Lock()
		ens := slices.Clone(e.entries)
		e.mu.Unlock()
		out := map[string]int{}
		for _, en := range ens {
			out[en.hash()] = libraryCap(en.t)
		}
		return out
	}
	add := func(e *Engine, paused bool) string {
		m := magnet()
		if err := e.Add(context.Background(), download.AddOptions{URLs: []string{m}, Paused: paused}); err != nil {
			t.Fatal(err)
		}
		return strings.TrimPrefix(m, "magnet:?xt=urn:btih:")
	}

	cfg := testConfig(t)
	cfg.MaxConnsPerTorrent = 7
	e := newEngine(t, cfg)
	add(e, false)
	for h, n := range caps(e) {
		if n != 7 {
			t.Errorf("no global cap: %s has %d, want the cap per torrent 7", h, n)
		}
	}

	cfg = testConfig(t)
	cfg.MaxConns = 6
	e = newEngine(t, cfg)
	var hs []string
	for range 3 {
		hs = append(hs, add(e, false))
	}
	paused := add(e, true)
	for h, n := range caps(e) {
		if h != paused && n != 2 {
			t.Errorf("3 active, global 6: %s has %d, want 2", h, n)
		}
	}
	if err := e.Delete(context.Background(), hs[0], false); err != nil {
		t.Fatal(err)
	}
	for h, n := range caps(e) {
		if h != paused && n != 3 {
			t.Errorf("2 active after a delete, global 6: %s has %d, want 3", h, n)
		}
	}
}

// The global cap is shared between seeds and downloads (connsBudget): 3
// seeds with a cap per seed of 10 and a global cap of 12 have 2 each while
// a torrent downloads (their half, 6), which has the other 6; with nothing
// downloading they have 4 each (all the cap). A torrent queued has 0, and
// does not count; a seed whose seeding is done at the maximum ratio has 0,
// and its share again when it seeds again.
func TestConnectionBudgetSeeds(t *testing.T) {
	t.Parallel()
	cfg := testConfig(t)
	cfg.MaxConns, cfg.SeedConns, cfg.MaxActive = 12, 10, 1
	e := newEngine(t, cfg)
	ctx := context.Background()
	var seeds []string
	for _, name := range []string{"S1", "S2", "S3"} {
		data := makeTorrent(t, cfg.DownloadDir, name, 64<<10, map[string]int{"": 256 << 10})
		h := mustHashes(t, data).V1
		if err := e.Add(ctx, download.AddOptions{Files: []download.TorrentFile{{Data: data}}}); err != nil {
			t.Fatal(err)
		}
		settled(t, e, h, 1)
		complete(t, e, h)
		seeds = append(seeds, h)
	}
	dl, queued := strings.Repeat("d", 40), strings.Repeat("e", 40)
	for _, h := range []string{dl, queued} {
		if err := e.Add(ctx, download.AddOptions{URLs: []string{"magnet:?xt=urn:btih:" + h}}); err != nil {
			t.Fatal(err)
		}
	}
	caps := func(step string, want map[string]int) {
		t.Helper()
		for h, n := range want {
			en, err := e.findAny(h)
			if err != nil {
				t.Fatal(err)
			}
			if got := libraryCap(en.t); got != n {
				t.Errorf("%s: %s has %d peers at most, want %d", step, h[:4], got, n)
			}
		}
	}
	caps("3 seeds, 1 download, 1 queued", map[string]int{seeds[0]: 2, seeds[1]: 2, seeds[2]: 2, dl: 6, queued: 0})

	s3, err := e.findAny(seeds[2])
	if err != nil {
		t.Fatal(err)
	}
	e.mu.Lock()
	s3.uploadedBase = 3 * s3.t.Length() // ratio 3, as if sent in the runs before
	e.mu.Unlock()
	if err := e.SetSeedRatios(ctx, 1, 2); err != nil {
		t.Fatal(err)
	}
	caps("seeding of S3 done at the maximum 2", map[string]int{seeds[0]: 3, seeds[1]: 3, seeds[2]: 0, dl: 6})
	if err := e.SetSeedRatios(ctx, 1, 0); err != nil {
		t.Fatal(err)
	}
	caps("no maximum: S3 seeds again", map[string]int{seeds[0]: 2, seeds[1]: 2, seeds[2]: 2, dl: 6})

	for _, h := range []string{dl, queued} {
		if err := e.Remove(ctx, h, true); err != nil {
			t.Fatal(err)
		}
	}
	caps("nothing downloading", map[string]int{seeds[0]: 4, seeds[1]: 4, seeds[2]: 4})
}

// Close with downloads going and calls coming: it ends in time, every
// call meanwhile and after answers at once (never waits on the engine),
// with a service error once closed, and the state is saved.
func TestCloseWithActiveDownloads(t *testing.T) {
	t.Parallel()
	const size = 16 << 20
	scfg := testConfig(t)
	var datas [][]byte
	for i := range 3 {
		datas = append(datas, makeTorrent(t, scfg.DownloadDir, "Film"+strconv.Itoa(i), 256<<10, map[string]int{"": size}))
	}
	scfg.UploadLimit = 1 << 20
	s := newEngine(t, scfg)
	for _, d := range datas {
		s.Add(context.Background(), download.AddOptions{Files: []download.TorrentFile{{Data: d}}})
		waitFor(t, s, mustHashes(t, d).V1, 30*time.Second, func(tor download.Torrent) bool { return tor.Progress == 1 })
	}
	lcfg := testConfig(t)
	l, err := newTest(lcfg)
	if l != nil {
		track(t, l) // seen by the diagnosis of a wait that times out
	}
	if err != nil {
		t.Fatal(err)
	}
	for i, d := range datas {
		l.Add(context.Background(), download.AddOptions{URLs: []string{magnetTo(mustHashes(t, d).V1, "Film"+strconv.Itoa(i), peerAddr(t, s))}})
	}
	waitFor(t, l, mustHashes(t, datas[0]).V1, 30*time.Second, func(tor download.Torrent) bool { return tor.Progress > 0.05 })

	stop := make(chan struct{})
	slowest := make(chan time.Duration, 1)
	go func() {
		var most time.Duration
		defer func() { slowest <- most }()
		for {
			select {
			case <-stop:
				return
			default:
			}
			start := time.Now()
			l.List(context.Background())
			l.Get(context.Background(), mustHashes(t, datas[1]).V1)
			most = max(most, time.Since(start))
		}
	}()
	start := time.Now()
	if err := l.Close(); err != nil {
		t.Errorf("Close: %v", err)
	}
	took := time.Since(start)
	close(stop)
	most := <-slowest
	t.Logf("Close took %s; the slowest List+Get meanwhile %s", took.Round(time.Millisecond), most.Round(time.Millisecond))
	if took > 10*time.Second {
		t.Errorf("Close took %s", took)
	}
	if most > time.Second {
		t.Errorf("a call waited %s during Close", most)
	}
	var se *svcerr.Error
	if _, err := l.List(context.Background()); !errors.As(err, &se) {
		t.Errorf("List after Close: %v", err)
	}
	rows := savedRows(t, lcfg)
	if len(rows) != 3 {
		t.Errorf("torrents in the database after Close = %+v, want 3", rows)
	}
	if r := savedRow(t, lcfg, mustHashes(t, datas[0]).V1); r.Downloaded < size/20 {
		t.Errorf("bytes downloaded saved by Close = %d, want at least the 5%% seen", r.Downloaded)
	}
}

// A restart does not check again the pieces the state says complete: the
// completion is in bolt, and the files are there with their size.
func TestRestartDoesNotCheckAgain(t *testing.T) {
	t.Parallel()
	const size = 32 << 20
	cfg := testConfig(t)
	data := makeTorrent(t, cfg.DownloadDir, "Film", 256<<10, map[string]int{"": size})
	hs := mustHashes(t, data)
	e, err := newTest(cfg)
	if e != nil {
		track(t, e) // seen by the diagnosis of a wait that times out
	}
	if err != nil {
		t.Fatal(err)
	}
	e.Add(context.Background(), download.AddOptions{Files: []download.TorrentFile{{Data: data}}})
	waitFor(t, e, hs.V1, 20*time.Second, func(tor download.Torrent) bool { return tor.Progress == 1 && tor.State != download.StateSettling })
	en, _ := e.find("test", hs.V1)
	first := en.t.Stats()
	e.Close()

	start := time.Now()
	e2 := newEngine(t, cfg)
	waitFor(t, e2, hs.V1, 20*time.Second, func(tor download.Torrent) bool { return tor.Progress == 1 && tor.State != download.StateSettling })
	took := time.Since(start)
	en, _ = e2.find("test", hs.V1)
	again := en.t.Stats()
	t.Logf("first start: %d bytes hashed; after the restart: %d bytes hashed, complete in %s",
		first.BytesHashed.Int64(), again.BytesHashed.Int64(), took.Round(time.Millisecond))
	if n := again.BytesHashed.Int64(); n != 0 {
		t.Errorf("after the restart %d bytes hashed again, want 0", n)
	}
}
