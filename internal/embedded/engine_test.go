package embedded

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/anacrolix/dht/v2"
	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/bencode"
	"github.com/anacrolix/torrent/metainfo"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/download/downloadtest"
	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/svcerr"
)

// testConfig is an engine on loopback, bound to 127.0.0.1 (so the bind of
// option A is in every test), with nothing that reaches the network.
func testConfig(t *testing.T) Config {
	return Config{
		DownloadDir: t.TempDir(),
		StateDir:    t.TempDir(),
		Bind:        "127.0.0.1",
		DNS:         "127.0.0.1:1", // never asked: offline, and trackers by address
		Offline:     true,
		DB:          testDB(t),
		hooks:       &testHooks{},
	}
}

// testDB is a database of the app in a folder of the test, closed at its
// end (after the engines, closed by cleanups registered later). An engine
// restarted with the same Config finds its torrents in it.
func testDB(t *testing.T) *store.Store {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "eminenza.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

// engines are the engines of each test, for the diagnosis of a wait that
// times out: the state of all of them, seeders included.
var (
	enginesMu sync.Mutex
	engines   = map[*testing.T][]*Engine{}
)

func track(t *testing.T, e *Engine) {
	enginesMu.Lock()
	engines[t] = append(engines[t], e)
	enginesMu.Unlock()
	t.Cleanup(func() {
		enginesMu.Lock()
		delete(engines, t)
		enginesMu.Unlock()
	})
}

func newEngine(t *testing.T, cfg Config) *Engine {
	t.Helper()
	e, err := newTest(cfg)
	if err != nil {
		t.Fatal(err)
	}
	track(t, e)
	t.Cleanup(func() {
		if err := e.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	})
	return e
}

// makeTorrent writes files of random content under dir/name and returns the
// .torrent: one file when files has one entry named "", else a folder.
func makeTorrent(t *testing.T, dir, name string, pieceLength int64, files map[string]int) []byte {
	t.Helper()
	root := filepath.Join(dir, name)
	for rel, size := range files {
		p := root
		if rel != "" {
			p = filepath.Join(root, filepath.FromSlash(rel))
		}
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		data := make([]byte, size)
		rand.Read(data)
		if err := os.WriteFile(p, data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	info := metainfo.Info{PieceLength: pieceLength}
	if err := info.BuildFromFilePath(root); err != nil {
		t.Fatal(err)
	}
	ib, err := bencode.Marshal(info)
	if err != nil {
		t.Fatal(err)
	}
	mi := metainfo.MetaInfo{InfoBytes: ib}
	var b bytes.Buffer
	if err := mi.Write(&b); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// peerAddr is the address of the engine's peers, for x.pe in a magnet.
func peerAddr(t *testing.T, e *Engine) string {
	for _, a := range e.ListenAddrs() {
		if a.Network() == "tcp" {
			return a.String()
		}
	}
	t.Fatalf("no tcp listener in %v", e.ListenAddrs())
	return ""
}

func magnetTo(hash, name, peer string) string {
	return "magnet:?xt=urn:btih:" + hash + "&dn=" + name + "&x.pe=" + peer
}

// waitFor polls the torrent until ok or the time is up.
func waitFor(t *testing.T, e *Engine, hash string, d time.Duration, ok func(download.Torrent) bool) download.Torrent {
	t.Helper()
	deadline := time.Now().Add(d)
	var last download.Torrent
	for time.Now().Before(deadline) {
		got, err := e.Get(context.Background(), hash)
		if err == nil {
			last = got
			if ok(got) {
				return got
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("timed out; last state %+v\n%s\n%s\n%s\n%s", last, diagnose(e, hash), requestsReport(t), statusOfAll(t), libraryGoroutines())
	return last
}

// waitWithPeer is waitFor for a download whose only source is a peer added
// by hand: the peer is added again every second while waiting, as DHT or a
// tracker would announce it again. Under load the one connection can drop
// before the last block, and with no announce nothing would bring it back.
func waitWithPeer(t *testing.T, e *Engine, hash, addr string, d time.Duration, ok func(download.Torrent) bool) download.Torrent {
	t.Helper()
	addPeer(t, e, hash, addr)
	deadline := time.Now().Add(d)
	next := time.Now().Add(time.Second)
	var last download.Torrent
	for time.Now().Before(deadline) {
		got, err := e.Get(context.Background(), hash)
		if err == nil {
			last = got
			if ok(got) {
				return got
			}
		}
		if time.Now().After(next) {
			addPeer(t, e, hash, addr)
			next = time.Now().Add(time.Second)
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("timed out; last state %+v\n%s\n%s\n%s\n%s", last, diagnose(e, hash), requestsReport(t), statusOfAll(t), libraryGoroutines())
	return last
}

// checkPiecesOnDisk reads every piece of a torrent back from its files and
// checks it against the SHA-1 of the .torrent (v1): how many are right,
// how many right but not complete for our completion, how many complete
// for it but wrong. Independent of the completion, which the library also
// reads.
func checkPiecesOnDisk(e *Engine, t *torrent.Torrent) (good, lost, wrong int) {
	info := infoOf(t)
	if info == nil || len(info.Pieces) == 0 {
		return
	}
	ih := t.InfoHash()
	var paths []string
	for _, f := range t.Files() {
		paths = append(paths, filepath.Join(e.cfg.DownloadDir, filepath.FromSlash(filePath(info, f))))
	}
	data := make([]byte, 0, info.TotalLength())
	for _, p := range paths {
		b, _ := os.ReadFile(p) // a file not there reads as nothing: its pieces are wrong
		data = append(data, b...)
	}
	for i := range info.NumPieces() {
		begin := int64(i) * info.PieceLength
		end := min(begin+info.PieceLength, info.TotalLength())
		right := false
		if end <= int64(len(data)) {
			sum := sha1.Sum(data[begin:end])
			right = string(sum[:]) == string(info.Pieces[i*20:i*20+20])
		}
		c, _ := e.pc.Get(metainfo.PieceKey{InfoHash: ih, Index: i})
		complete := c.Ok && c.Complete
		switch {
		case right && !complete:
			good++
			lost++
		case right:
			good++
		case complete:
			wrong++
		}
	}
	return
}

// statusOfAll is the library's status (peers with their flags, requests)
// of every engine of the test, for a wait that timed out.
func statusOfAll(t *testing.T) string {
	enginesMu.Lock()
	es := append([]*Engine(nil), engines[t]...)
	enginesMu.Unlock()
	var b strings.Builder
	for i, e := range es {
		fmt.Fprintf(&b, "=== engine %d of the test, listening on %v\n", i, e.ListenAddrs())
		e.writeStatus(&b)
	}
	return b.String()
}

// diagnose says, for a wait that timed out, how many pieces are complete
// for our completion (completion.go) and for the library (the state of
// each piece, and its own count), the peers and the limiter's tokens: if
// the counts differ, the cause is our layer.
func diagnose(e *Engine, hash string) string {
	var b strings.Builder
	en, err := e.findAny(hash)
	if err != nil {
		return "diagnosis: " + err.Error()
	}
	t := en.t
	if infoOf(t) == nil {
		return "diagnosis: no metadata yet"
	}
	n, ih := t.NumPieces(), t.InfoHash()
	ours, lib, libPartial := 0, 0, 0
	for i := range n {
		if c, err := e.pc.Get(metainfo.PieceKey{InfoHash: ih, Index: i}); err == nil && c.Ok && c.Complete {
			ours++
		}
		ps := t.PieceState(i)
		if ps.Complete {
			lib++
		}
		if ps.Partial {
			libPartial++
		}
	}
	stats := t.Stats()
	fmt.Fprintf(&b, "diagnosis: %d pieces; complete for our completion %d, for the library %d (piece state) and %d (its count); partial %d",
		n, ours, lib, stats.PiecesComplete, libPartial)
	if ours != lib {
		b.WriteString("; THE COUNTS DIFFER: the cause is our completion")
	}
	good, lost, wrong := checkPiecesOnDisk(e, t)
	fmt.Fprintf(&b, "\non the disk: %d pieces with the right SHA-1; %d of them NOT complete for us (a mark lost by our layer); %d complete for us with wrong data", good, lost, wrong)
	d, _ := e.Diagnose(context.Background(), hash)
	fmt.Fprintf(&b, "\npeers %v, bad pieces %d, from peers %d bytes", d.Peers, d.BadPieces, d.FromPeers)
	if e.dl != nil {
		fmt.Fprintf(&b, "\ndownload limiter: %.0f tokens, limit %.0f B/s, burst %d", e.dl.Tokens(), float64(e.dl.Limit()), e.dl.Burst())
	}
	return b.String()
}

// seeder is an engine with the data of the torrent already there.
func seeder(t *testing.T, name string, files map[string]int) (*Engine, []byte, indexer.Hashes) {
	t.Helper()
	cfg := testConfig(t)
	data := makeTorrent(t, cfg.DownloadDir, name, 256<<10, files)
	hs, err := indexer.TorrentHashes(data)
	if err != nil {
		t.Fatal(err)
	}
	s := newEngine(t, cfg)
	if err := s.Add(context.Background(), download.AddOptions{Files: []download.TorrentFile{{Data: data}}}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, s, hs.Primary(), 20*time.Second, func(tor download.Torrent) bool { return tor.Progress == 1 && tor.State == download.StateActive })
	return s, data, hs
}

func sameFile(t *testing.T, a, b string) {
	t.Helper()
	da, err := os.ReadFile(a)
	if err != nil {
		t.Fatal(err)
	}
	db, err := os.ReadFile(b)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(da, db) {
		t.Errorf("%s and %s differ", a, b)
	}
}

// A magnet with only the seeder's address: the metadata comes from the
// seeder, then every piece, on loopback.
func TestSwarmMagnetoDue(t *testing.T) {
	t.Parallel()
	s, _, hs := seeder(t, "Film", map[string]int{"film.mkv": 3<<20 + 123, "extra/info.nfo": 1000})
	l := newEngine(t, testConfig(t))
	ctx := context.Background()
	if err := l.Add(ctx, download.AddOptions{URLs: []string{magnetTo(hs.V1, "Film", peerAddr(t, s))}}); err != nil {
		t.Fatal(err)
	}
	got := waitFor(t, l, hs.V1, 30*time.Second, func(tor download.Torrent) bool { return tor.Progress == 1 })
	if got.State != download.StateActive || got.Detail != "seeding" {
		t.Errorf("complete torrent state %v (%s), want active (seeding)", got.State, got.Detail)
	}
	if got.Name != "Film" || got.ContentPath != filepath.Join(l.SaveRoot(), "Film") || got.SavePath != l.SaveRoot() {
		t.Errorf("complete torrent = %+v", got)
	}
	if !download.FilesRemovable(l.SaveRoot(), got.ContentPath) {
		t.Errorf("content path %s not removable under %s", got.ContentPath, l.SaveRoot())
	}
	files, err := l.Files(ctx, hs.V1)
	if err != nil || len(files) != 2 {
		t.Fatalf("Files = %+v, %v", files, err)
	}
	for _, f := range files {
		if !strings.HasPrefix(f.Name, "Film/") || f.Progress != 1 || !f.Wanted {
			t.Errorf("file %+v", f)
		}
		sameFile(t, filepath.Join(s.SaveRoot(), f.Name), filepath.Join(l.SaveRoot(), f.Name))
	}
}

// A magnet added paused fetches no piece.
func TestPausedDoesNotDownload(t *testing.T) {
	t.Parallel()
	s, _, hs := seeder(t, "Film", map[string]int{"": 1 << 20})
	l := newEngine(t, testConfig(t))
	if err := l.Add(context.Background(), download.AddOptions{URLs: []string{magnetTo(hs.V1, "Film", peerAddr(t, s))}, Paused: true}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(3 * time.Second)
	got, err := l.Get(context.Background(), hs.V1)
	if err != nil {
		t.Fatal(err)
	}
	if got.State != download.StatePaused || got.Progress != 0 {
		t.Errorf("paused torrent after 3 s = %+v, want paused at 0", got)
	}
	en, _ := l.find("test", hs.V1)
	if st := en.t.Stats(); st.BytesReadUsefulData.Int64() != 0 {
		n := st.BytesReadUsefulData.Int64()
		t.Errorf("paused torrent read %d bytes of data", n)
	}
	t.Logf("paused magnet: metadata %v", got.State != download.StateMeta && got.Size > 0)
}

// A hybrid torrent (downloadtest.HybridTorrent) is a valid one: its data
// pass the check, and a v1 magnet of it learns the v2 hash with the metadata.
//
// Divergence found by the spike, closed in phase 2: anacrolix reads the
// files of a v2 or hybrid torrent from the file tree only, so a torrent of
// one file would be kept as name/name (a folder); the engine keeps it as
// name, as qBittorrent (libtorrent) does (singleV2), and deletes it there.
func TestHybridIsValid(t *testing.T) {
	t.Parallel()
	content := []byte("contenuto di prova")
	data, err := downloadtest.HybridTorrent("ibrido.mkv", content)
	if err != nil {
		t.Fatal(err)
	}
	hs, _ := indexer.TorrentHashes(data)
	cfg := testConfig(t)
	if err := os.WriteFile(filepath.Join(cfg.DownloadDir, "ibrido.mkv"), content, 0o644); err != nil {
		t.Fatal(err)
	}
	s := newEngine(t, cfg)
	if err := s.Add(context.Background(), download.AddOptions{Files: []download.TorrentFile{{Data: data}}}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, s, hs.V2, 10*time.Second, func(tor download.Torrent) bool { return tor.Progress == 1 })

	l := newEngine(t, testConfig(t))
	if err := l.Add(context.Background(), download.AddOptions{URLs: []string{magnetTo(hs.V1, "ibrido", peerAddr(t, s))}}); err != nil {
		t.Fatal(err)
	}
	got := waitFor(t, l, hs.V1, 20*time.Second, func(tor download.Torrent) bool { return tor.Progress == 1 })
	if got.InfoHashV2 != hs.V2 {
		t.Errorf("v2 hash after the metadata = %q, want %q", got.InfoHashV2, hs.V2)
	}
	if _, err := l.Get(context.Background(), hs.V2); err != nil {
		t.Errorf("Get(v2) after the metadata: %v", err)
	}
	files, err := l.Files(context.Background(), hs.V1)
	if err != nil || len(files) != 1 || files[0].Name != "ibrido.mkv" {
		t.Errorf("files of the hybrid = %+v, %v; want ibrido.mkv", files, err)
	}
	content2 := filepath.Join(l.SaveRoot(), "ibrido.mkv")
	if st, err := os.Stat(content2); err != nil || !st.Mode().IsRegular() || got.ContentPath != content2 {
		t.Errorf("content path %q, on the disk %v, %v; want the file %s", got.ContentPath, st, err, content2)
	}
	sameFile(t, filepath.Join(cfg.DownloadDir, "ibrido.mkv"), content2)
	if !download.FilesRemovable(l.SaveRoot(), got.ContentPath) {
		t.Errorf("content path %s not removable under %s", got.ContentPath, l.SaveRoot())
	}
	if err := l.Delete(context.Background(), hs.V1, true); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(content2); !os.IsNotExist(err) {
		t.Errorf("file after Delete with the files: %v, want gone", err)
	}
	if _, err := os.Stat(l.SaveRoot()); err != nil {
		t.Errorf("DOWNLOAD_DIR after Delete: %v, want it kept", err)
	}
}

// A torrent added by hand is not the app's: never listed, refused by Get,
// Files and Delete; adding it again, as the app's, is refused.
func TestManualIsNotOurs(t *testing.T) {
	t.Parallel()
	e := newEngine(t, testConfig(t))
	ctx := context.Background()
	h := strings.Repeat("d", 40)
	if err := e.AddManual(ctx, download.AddOptions{URLs: []string{"magnet:?xt=urn:btih:" + h}}); err != nil {
		t.Fatal(err)
	}
	if list, err := e.List(ctx); err != nil || len(list) != 0 {
		t.Errorf("List = %+v, %v; want nothing", list, err)
	}
	if _, err := e.Get(ctx, h); !errors.Is(err, download.ErrNotOurs) {
		t.Errorf("Get err = %v", err)
	}
	if _, err := e.Files(ctx, h); !errors.Is(err, download.ErrNotOurs) {
		t.Errorf("Files err = %v", err)
	}
	if err := e.Delete(ctx, h, true); !errors.Is(err, download.ErrNotOurs) {
		t.Errorf("Delete err = %v", err)
	}
	if err := e.Add(ctx, download.AddOptions{URLs: []string{"magnet:?xt=urn:btih:" + h}}); !errors.Is(err, download.ErrRejected) {
		t.Errorf("Add of the manual torrent err = %v, want ErrRejected", err)
	}
}

// Delete with the files removes the files of the torrent and the folders
// left empty, nothing else, and forgets the completed pieces; without, the
// files stay.
func TestDeleteFiles(t *testing.T) {
	t.Parallel()
	cfg := testConfig(t)
	data := makeTorrent(t, cfg.DownloadDir, "Serie", 64<<10, map[string]int{"S01/e1.mkv": 200 << 10, "S01/e2.mkv": 100 << 10})
	keepData := makeTorrent(t, cfg.DownloadDir, "Altro", 64<<10, map[string]int{"": 70 << 10})
	stranger := filepath.Join(cfg.DownloadDir, "Serie", "mio.txt")
	os.WriteFile(stranger, []byte("non del torrent"), 0o644)
	hs, _ := indexer.TorrentHashes(data)
	ks, _ := indexer.TorrentHashes(keepData)
	e := newEngine(t, cfg)
	ctx := context.Background()
	if err := e.Add(ctx, download.AddOptions{Files: []download.TorrentFile{{Data: data}, {Data: keepData}}}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, e, hs.V1, 10*time.Second, func(tor download.Torrent) bool { return tor.Progress == 1 })
	waitFor(t, e, ks.V1, 10*time.Second, func(tor download.Torrent) bool { return tor.Progress == 1 })
	var deletes []downloadtest.Delete
	e.onDelete = func(h string, files bool) { deletes = append(deletes, downloadtest.Delete{Hash: h, Files: files}) }

	if err := e.Delete(ctx, ks.V1, false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(cfg.DownloadDir, "Altro")); err != nil {
		t.Errorf("files deleted without deleteFiles: %v", err)
	}
	if err := e.Delete(ctx, hs.V1, true); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"Serie/S01/e1.mkv", "Serie/S01/e2.mkv", "Serie/S01"} {
		if _, err := os.Stat(filepath.Join(cfg.DownloadDir, p)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s still there: %v", p, err)
		}
	}
	if _, err := os.Stat(stranger); err != nil {
		t.Errorf("a file not of the torrent was deleted: %v", err)
	}
	if len(deletes) != 2 || deletes[0] != (downloadtest.Delete{Hash: ks.V1}) || deletes[1] != (downloadtest.Delete{Hash: hs.V1, Files: true}) {
		t.Errorf("deletes = %+v", deletes)
	}
	// Added again, nothing is complete: the completed pieces were forgotten.
	if err := e.Add(ctx, download.AddOptions{Files: []download.TorrentFile{{Data: data}}, Paused: true}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(500 * time.Millisecond)
	if got, err := e.Get(ctx, hs.V1); err != nil || got.Progress != 0 {
		t.Errorf("added again after the delete: %+v, %v; want progress 0", got, err)
	}
}

// A bind that is not there: the engine starts, and answers every call with
// a service error, never as a torrent missing.
func TestBindUnavailable(t *testing.T) {
	t.Parallel()
	for _, bind := range []string{"203.0.113.7", "nessuna-interfaccia0"} {
		cfg := testConfig(t)
		cfg.Bind = bind
		e := newEngine(t, cfg)
		_, err := e.Get(context.Background(), strings.Repeat("a", 40))
		var se *svcerr.Error
		if !errors.As(err, &se) || se.Kind != svcerr.Unreachable || !errors.Is(err, ErrBindUnavailable) {
			t.Errorf("bind %s: Get err = %v, want Unreachable for the bind", bind, err)
		}
		if err := e.Add(context.Background(), download.AddOptions{URLs: []string{"magnet:?xt=urn:btih:" + strings.Repeat("a", 40)}}); !errors.As(err, &se) {
			t.Errorf("bind %s: Add err = %v", bind, err)
		}
	}
}

// Close ends the engine while a torrent is waiting for metadata that never
// come; then every call is a service error and Close again does nothing.
func TestCloseWhileFetchingMetadata(t *testing.T) {
	t.Parallel()
	e, err := newTest(testConfig(t))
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
	got, err := e.Get(context.Background(), h)
	if err != nil || got.State != download.StateMeta {
		t.Errorf("magnet with no peer = %+v, %v; want meta", got, err)
	}
	done := make(chan error)
	go func() { done <- e.Close() }()
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("Close: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Close did not end")
	}
	var se *svcerr.Error
	if _, err := e.List(context.Background()); !errors.As(err, &se) {
		t.Errorf("List after Close err = %v", err)
	}
	if err := e.Close(); err != nil {
		t.Errorf("Close again: %v", err)
	}
}

// The bind is on every listener: TCP ours, uTP the library's, same port.
// uTP is on here (TORRENT_UTP): off by default.
func TestListenersOnTheBind(t *testing.T) {
	t.Parallel()
	cfg := testConfig(t)
	cfg.UTP = true
	e := newEngine(t, cfg)
	addrs := e.ListenAddrs()
	nets := map[string]bool{}
	for _, a := range addrs {
		h, _, _ := net.SplitHostPort(a.String())
		if h != "127.0.0.1" {
			t.Errorf("listener on %s, want 127.0.0.1", a)
		}
		nets[a.Network()] = true
	}
	if !nets["tcp"] || !nets["udp"] {
		t.Errorf("listeners %v, want tcp and udp", addrs)
	}
	_, p1, _ := net.SplitHostPort(addrs[0].String())
	for _, a := range addrs[1:] {
		if _, p, _ := net.SplitHostPort(a.String()); p != p1 {
			t.Errorf("listeners on different ports: %v", addrs)
		}
	}
	if port, _ := strconv.Atoi(p1); port == 0 {
		t.Errorf("port 0 in %v", addrs)
	}
}

// The state of a torrent with its metadata. Checking with nothing on the
// disk is active, not settling: nothing to wait for (decision of the spike,
// session 2); with data, settling, which stops the import at 100%.
func TestDecideState(t *testing.T) {
	t.Parallel()
	const size = 100
	recent, old := time.Second, stallAfter+time.Second
	for _, c := range []struct {
		name string
		in   stateInput
		want download.State
	}{
		{"missing files win", stateInput{missing: true, paused: true, checking: true, onDisk: true, done: size, size: size}, download.StateError},
		{"paused wins", stateInput{paused: true, checking: true, onDisk: true, done: size, size: size}, download.StatePaused},
		{"paused wins over a recheck", stateInput{paused: true, verifying: true, done: size, size: size}, download.StatePaused},
		{"a recheck asked for settles", stateInput{verifying: true, done: size / 2, size: size, sinceAdded: recent}, download.StateSettling},
		{"a recheck asked for, nothing queued yet", stateInput{verifying: true, done: size, size: size}, download.StateSettling},
		{"seeding done at the maximum", stateInput{seedDone: true, done: size, size: size}, download.StatePaused},
		{"seeding done, a check of data first", stateInput{seedDone: true, checking: true, onDisk: true, done: size, size: size}, download.StateSettling},
		{"a pause wins over seeding done", stateInput{paused: true, seedDone: true, done: size, size: size}, download.StatePaused},
		{"checking, nothing on disk", stateInput{checking: true, size: size, sinceActivity: old, sinceAdded: recent}, download.StateActive},
		{"checking again data on disk", stateInput{checking: true, rechecking: true, onDisk: true, size: size, sinceAdded: recent}, download.StateSettling},
		{"pieces just downloaded queued for their check", stateInput{checking: true, onDisk: true, done: 10, size: size, sinceActivity: recent, sinceAdded: old}, download.StateActive},
		{"checking at 100%", stateInput{checking: true, onDisk: true, done: size, size: size}, download.StateSettling},
		{"complete", stateInput{onDisk: true, done: size, size: size, sinceActivity: old, sinceAdded: old}, download.StateActive},
		{"receiving", stateInput{onDisk: true, done: 10, size: size, sinceActivity: recent, sinceAdded: old}, download.StateActive},
		{"just added", stateInput{size: size, sinceActivity: old, sinceAdded: recent}, download.StateActive},
		{"nothing for long", stateInput{onDisk: true, done: 10, size: size, sinceActivity: old, sinceAdded: old}, download.StateStalled},
		{"checking, nothing on disk, for long", stateInput{checking: true, size: size, sinceActivity: old, sinceAdded: old}, download.StateStalled},
	} {
		if got, detail := decideState(c.in); got != c.want {
			t.Errorf("%s: %v (%s), want %v", c.name, got, detail, c.want)
		}
	}
}

// A .torrent whose data are nowhere is not settling while the library
// queues its first check; with the data on the disk it settles, then seeds.
func TestSettlingOnlyWithData(t *testing.T) {
	t.Parallel()
	cfg := testConfig(t)
	data := makeTorrent(t, t.TempDir(), "Altrove", 256<<10, map[string]int{"": 8 << 20})
	hs, _ := indexer.TorrentHashes(data)
	e := newEngine(t, cfg)
	if err := e.Add(context.Background(), download.AddOptions{Files: []download.TorrentFile{{Data: data}}}); err != nil {
		t.Fatal(err)
	}
	for range 20 {
		got, err := e.Get(context.Background(), hs.V1)
		if err != nil || got.State == download.StateSettling {
			t.Fatalf("no data on the disk: %+v, %v; want not settling", got, err)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func mustHashes(t *testing.T, data []byte) indexer.Hashes {
	t.Helper()
	hs, err := indexer.TorrentHashes(data)
	if err != nil {
		t.Fatal(err)
	}
	return hs
}

func TestVerifiedBytes(t *testing.T) {
	t.Parallel()
	ranges := [][2]int64{{0, 100}, {200, 250}}
	for _, c := range []struct{ begin, end, want int64 }{
		{0, 300, 150}, {50, 220, 70}, {100, 200, 0}, {240, 1000, 10}, {0, 0, 0},
	} {
		if got := verifiedBytes(ranges, c.begin, c.end); got != c.want {
			t.Errorf("[%d,%d) = %d, want %d", c.begin, c.end, got, c.want)
		}
	}
}

// Regression (spike, session 2): reading a torrent while its metadata come
// from a peer. Info() is set before the library is done with the length and
// the files, read by other methods without its lock; the engine waits for
// GotInfo (infoOf). Without it, go test -race finds a race here.
func TestReadWhileMetadataArrive(t *testing.T) {
	t.Parallel()
	for i := range 5 {
		s, _, hs := seeder(t, "Film"+strconv.Itoa(i), map[string]int{"a.mkv": 1 << 20, "b.mkv": 1 << 20})
		l := newEngine(t, testConfig(t))
		stop := make(chan struct{})
		done := make(chan struct{})
		go func() {
			defer close(done)
			for {
				select {
				case <-stop:
					return
				default:
				}
				l.List(context.Background())
				got, _ := l.Get(context.Background(), hs.V1)
				l.Files(context.Background(), hs.V1)
				if got.Size > 0 {
					// The metadata are in: the window of the race is over.
					// Reading on without a pause starves the library's
					// lock under -race, and the download stops.
					return
				}
			}
		}()
		if err := l.Add(context.Background(), download.AddOptions{URLs: []string{magnetTo(hs.V1, "Film", peerAddr(t, s))}}); err != nil {
			t.Fatal(err)
		}
		waitFor(t, l, hs.V1, 30*time.Second, func(tor download.Torrent) bool { return tor.Progress == 1 })
		close(stop)
		<-done
	}
}

// The progress counts checked pieces only: while pieces are coming, the
// bytes done are always whole pieces (or the whole torrent), never the
// chunks written to a piece not checked yet; 100% means every piece checked.
func TestProgressCountsCheckedPiecesOnly(t *testing.T) {
	t.Parallel()
	const piece = 4 << 20
	const size = 5*piece + 12345
	cfg := testConfig(t)
	data := makeTorrent(t, cfg.DownloadDir, "Film", piece, map[string]int{"": size})
	cfg.UploadLimit = 2 << 20
	s := newEngine(t, cfg)
	hs := mustHashes(t, data)
	if err := s.Add(context.Background(), download.AddOptions{Files: []download.TorrentFile{{Data: data}}}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, s, hs.V1, 20*time.Second, func(tor download.Torrent) bool { return tor.Progress == 1 })

	l := newEngine(t, testConfig(t))
	if err := l.Add(context.Background(), download.AddOptions{URLs: []string{magnetTo(hs.V1, "Film", peerAddr(t, s))}}); err != nil {
		t.Fatal(err)
	}
	samples, partial, complete := 0, 0, false
	deadline := time.Now().Add(120 * time.Second)
	for time.Now().Before(deadline) {
		got, err := l.Get(context.Background(), hs.V1)
		if err != nil {
			t.Fatal(err)
		}
		done := int64(got.Progress*size + 0.5)
		if got.Size > 0 {
			samples++
			if r := done % piece; r != 0 && r != size%piece { // whole pieces, the short last one maybe among them
				t.Fatalf("progress %d bytes: not whole pieces of %d", done, piece)
			}
			// Read a moment later: a piece may have been checked since.
			files, _ := l.Files(context.Background(), hs.V1)
			if len(files) == 1 {
				fdone := int64(files[0].Progress*size + 0.5)
				if r := fdone % piece; (r != 0 && r != size%piece) || fdone < done {
					t.Fatalf("file progress %d bytes after torrent %d: not whole pieces", fdone, done)
				}
			}
			if en, _ := l.find("test", hs.V1); en.t.BytesCompleted() != done {
				partial++ // the library counts chunks not checked yet
			}
		}
		if got.Progress == 1 {
			complete = true
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !complete {
		t.Fatalf("not complete in time after %d samples\n%s", samples, diagnose(l, hs.V1))
	}
	if partial == 0 {
		t.Fatalf("never saw chunks of a piece not checked yet in %d samples: the test proves nothing", samples)
	}
	t.Logf("%d samples, %d with chunks not checked yet", samples, partial)
}

// With the bind and port 0, a TCP port already taken (the port the uTP
// socket got) makes the engine try another, as the library does for its
// own sockets; TCP and uTP end on the same port. A fixed port taken leaves
// the engine down. (Seen on Linux: "bind: address already in use".) uTP is on here
// (TORRENT_UTP): off by default.
func TestListenerRetriesATakenPort(t *testing.T) {
	failures := 2
	listenTCP = func(network, addr string) (net.Listener, error) {
		if failures > 0 {
			failures--
			return nil, &net.OpError{Op: "listen", Net: network, Err: os.NewSyscallError("bind", syscall.EADDRINUSE)}
		}
		return net.Listen(network, addr)
	}
	t.Cleanup(func() { listenTCP = net.Listen })
	cfg := testConfig(t)
	cfg.UTP = true
	e := newEngine(t, cfg)
	if failures != 0 {
		t.Fatalf("%d failures left: not retried", failures)
	}
	ports := map[string]bool{}
	for _, a := range e.ListenAddrs() {
		_, p, _ := net.SplitHostPort(a.String())
		ports[p] = true
	}
	if len(ports) != 1 || len(e.ListenAddrs()) != 2 {
		t.Errorf("listeners %v, want tcp and udp on one port", e.ListenAddrs())
	}

	failures = 1
	cfg = testConfig(t)
	cfg.UTP = true
	cfg.Port = freePort(t)
	wantPortDown(t, newEngine(t, cfg), cfg.Port, syscall.EADDRINUSE)
}

// freePort is a port free in TCP and UDP on 127.0.0.1, for a moment.
func freePort(t *testing.T) int {
	t.Helper()
	for range 20 {
		l, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		p := l.Addr().(*net.TCPAddr).Port
		l.Close()
		if u, err := net.ListenPacket("udp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(p))); err == nil {
			u.Close()
			return p
		}
	}
	t.Fatal("no free port")
	return 0
}

// New has no hook on the library's configuration: what the tests change
// (testLibConfig) reaches only the engines they make with newTest.
func TestNewHasNoTestHook(t *testing.T) {
	called := false
	prev := testLibConfig
	testLibConfig = func(*torrent.ClientConfig) { called = true }
	t.Cleanup(func() { testLibConfig = prev })
	e, err := New(testConfig(t))
	if err != nil {
		t.Fatal(err)
	}
	e.Close()
	if called {
		t.Error("New applied the tests' change of the library's configuration")
	}
	e, err = newTest(testConfig(t))
	if err != nil {
		t.Fatal(err)
	}
	e.Close()
	if !called {
		t.Error("newTest did not apply it")
	}
}

// noTrackers turns trackers, PEX and web seeds off for the engines of the
// test: online for the DHT, they stay on loopback (the starting nodes of the
// DHT are asked of a DNS that does not answer).
func noTrackers(t *testing.T) {
	prev := testLibConfig
	testLibConfig = func(cfg *torrent.ClientConfig) {
		if prev != nil {
			prev(cfg)
		}
		cfg.DisableTrackers, cfg.DisablePEX, cfg.DisableWebseeds = true, true, true
	}
	t.Cleanup(func() { testLibConfig = prev })
}

// onlyDHT returns the only DHT server of the engine.
func onlyDHT(t *testing.T, e *Engine) *dht.Server {
	t.Helper()
	ds := e.cl.DhtServers()
	if len(ds) != 1 {
		t.Fatalf("%d DHT servers, want 1", len(ds))
	}
	return ds[0].(torrent.AnacrolixDhtServerWrapper).Server
}

// ownDHT returns the address of the only DHT server of the engine.
func ownDHT(t *testing.T, e *Engine) *net.UDPAddr {
	t.Helper()
	return onlyDHT(t, e).Addr().(*net.UDPAddr)
}

// With the bind and uTP off the DHT runs on a UDP socket of ours, on the
// port of the TCP listener (the one it announces): port 0 and a fixed
// port. Close frees it.
func TestOwnDHTOnTheBind(t *testing.T) {
	noTrackers(t)
	for _, fixed := range []bool{false, true} {
		cfg := testConfig(t)
		cfg.Offline = false
		if fixed {
			cfg.Port = freePort(t)
		}
		e, err := newTest(cfg)
		if err != nil {
			t.Fatal(err)
		}
		addrs := e.ListenAddrs()
		if len(addrs) != 1 || addrs[0].Network() != "tcp" {
			e.Close()
			t.Fatalf("port %d: listeners %v, want one tcp", cfg.Port, addrs)
		}
		tcp := addrs[0].(*net.TCPAddr)
		udp := ownDHT(t, e)
		if !tcp.IP.Equal(net.ParseIP("127.0.0.1")) || !udp.IP.Equal(net.ParseIP("127.0.0.1")) {
			t.Errorf("port %d: tcp %s, DHT %s, want both on the bind 127.0.0.1", cfg.Port, tcp, udp)
		}
		if tcp.Port == 0 || udp.Port != tcp.Port || (fixed && tcp.Port != cfg.Port) {
			t.Errorf("port %d: tcp %s, DHT %s, want one port", cfg.Port, tcp, udp)
		}
		if err := e.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
		pc, err := net.ListenPacket("udp4", udp.String())
		if err != nil {
			t.Errorf("port %d: the DHT socket %s still open after Close: %v", cfg.Port, udp, err)
		} else {
			pc.Close()
		}
	}
}

// Two engines answer each other's DHT pings on the sockets of ours.
func TestOwnDHTAnswers(t *testing.T) {
	noTrackers(t)
	var es []*Engine
	for range 2 {
		cfg := testConfig(t)
		cfg.Offline = false
		es = append(es, newEngine(t, cfg))
	}
	res := onlyDHT(t, es[0]).PingQueryInput(ownDHT(t, es[1]), dht.QueryInput{})
	if res.Err != nil {
		t.Fatalf("DHT ping from engine 0 to engine 1: %v", res.Err)
	}
}

// With uTP off and port 0, a TCP port taken on the port the UDP socket got
// makes the engine try another, both sockets again on one port; a fixed
// port taken leaves the engine down.
func TestOwnDHTRetriesATakenPort(t *testing.T) {
	noTrackers(t)
	failures := 2
	listenTCP = func(network, addr string) (net.Listener, error) {
		if failures > 0 {
			failures--
			return nil, &net.OpError{Op: "listen", Net: network, Err: os.NewSyscallError("bind", syscall.EADDRINUSE)}
		}
		return net.Listen(network, addr)
	}
	t.Cleanup(func() { listenTCP = net.Listen })
	cfg := testConfig(t)
	cfg.Offline = false
	e := newEngine(t, cfg)
	if failures != 0 {
		t.Fatalf("%d failures left: not retried", failures)
	}
	if tcp, udp := e.ListenAddrs()[0].(*net.TCPAddr), ownDHT(t, e); tcp.Port != udp.Port {
		t.Errorf("tcp %s, DHT %s, want one port", tcp, udp)
	}

	failures = 1
	cfg = testConfig(t)
	cfg.Offline = false
	cfg.Port = freePort(t)
	wantPortDown(t, newEngine(t, cfg), cfg.Port, syscall.EADDRINUSE)
}

// uTP is off by default: the engine listens and connects in TCP only, and a
// download still completes.
func TestUTPOffByDefault(t *testing.T) {
	t.Parallel()
	s, _, hs := seeder(t, "Film", map[string]int{"": 1 << 20})
	l := newEngine(t, testConfig(t))
	for _, a := range l.ListenAddrs() {
		if a.Network() != "tcp" {
			t.Errorf("listener %s %s with uTP off", a.Network(), a)
		}
	}
	if len(l.ListenAddrs()) == 0 {
		t.Fatal("no listener")
	}
	if err := l.Add(context.Background(), download.AddOptions{URLs: []string{magnetTo(hs.V1, "Film", peerAddr(t, s))}}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, l, hs.V1, 30*time.Second, func(tor download.Torrent) bool { return tor.Progress == 1 })
	d, _ := l.Diagnose(context.Background(), hs.V1)
	for _, p := range d.Peers {
		if !strings.HasPrefix(p, "tcp") {
			t.Errorf("peer %s with uTP off", p)
		}
	}
	n := 0
	for _, c := range d.Sources {
		n += c
	}
	if n != len(d.Peers) {
		t.Errorf("sources %v for %d peers", d.Sources, len(d.Peers))
	}
}

// With UTP the engine listens on uTP too, next to TCP.
func TestUTPOn(t *testing.T) {
	t.Parallel()
	cfg := testConfig(t)
	cfg.UTP = true
	e := newEngine(t, cfg)
	var nets []string
	for _, a := range e.ListenAddrs() {
		nets = append(nets, a.Network())
	}
	if !slices.Contains(nets, "tcp") || !slices.Contains(nets, "udp") {
		t.Errorf("listeners %v with uTP on, want tcp and udp", nets)
	}
}

// plainHandshake sends a plain BitTorrent handshake for the hash to the
// engine and says whether the engine answered with its own.
func plainHandshake(t *testing.T, e *Engine, hash string) bool {
	t.Helper()
	ih, err := hex.DecodeString(hash)
	if err != nil {
		t.Fatal(err)
	}
	c, err := net.DialTimeout("tcp", peerAddr(t, e), 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	msg := append([]byte("\x13BitTorrent protocol"), make([]byte, 8)...)
	msg = append(append(msg, ih...), []byte("-EM0000-plainprobe00")...)
	if _, err := c.Write(msg); err != nil {
		t.Fatal(err)
	}
	c.SetReadDeadline(time.Now().Add(5 * time.Second))
	got := make([]byte, 68)
	_, err = io.ReadFull(c, got)
	return err == nil && bytes.Equal(got[:20], msg[:20]) && bytes.Equal(got[28:48], ih)
}

// The three positions of the encryption: prefer and plain-first answer a
// plain handshake, require does not; a leecher that requires it still
// downloads from a seeder with the default.
func TestEncryption(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		enc   Encryption
		plain bool
	}{{"", true}, {EncryptionPrefer, true}, {EncryptionPlainFirst, true}, {EncryptionRequire, false}} {
		cfg := testConfig(t)
		cfg.Encryption = c.enc
		data := makeTorrent(t, cfg.DownloadDir, "Film", 256<<10, map[string]int{"": 1 << 20})
		hs, err := indexer.TorrentHashes(data)
		if err != nil {
			t.Fatal(err)
		}
		s := newEngine(t, cfg)
		if err := s.Add(context.Background(), download.AddOptions{Files: []download.TorrentFile{{Data: data}}}); err != nil {
			t.Fatal(err)
		}
		waitFor(t, s, hs.V1, 20*time.Second, func(tor download.Torrent) bool { return tor.Progress == 1 && tor.State == download.StateActive })
		if got := plainHandshake(t, s, hs.V1); got != c.plain {
			t.Errorf("encryption %q: plain handshake answered %t, want %t", c.enc, got, c.plain)
		}
	}

	s, _, hs := seeder(t, "Film", map[string]int{"": 1 << 20})
	cfg := testConfig(t)
	cfg.Encryption = EncryptionRequire
	l := newEngine(t, cfg)
	if err := l.Add(context.Background(), download.AddOptions{URLs: []string{magnetTo(hs.V1, "Film", peerAddr(t, s))}}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, l, hs.V1, 30*time.Second, func(tor download.Torrent) bool { return tor.Progress == 1 })
}

// With CountConns the engine counts its connections by direction, transport
// and family: the leecher dials out over TCP on IPv4 and gets data, the
// seeder sees the same connection coming in. Without it, nothing is
// counted.
func TestConnCounts(t *testing.T) {
	t.Parallel()
	scfg := testConfig(t)
	scfg.CountConns = true
	data := makeTorrent(t, scfg.DownloadDir, "Film", 256<<10, map[string]int{"": 1 << 20})
	hs, err := indexer.TorrentHashes(data)
	if err != nil {
		t.Fatal(err)
	}
	s := newEngine(t, scfg)
	if err := s.Add(context.Background(), download.AddOptions{Files: []download.TorrentFile{{Data: data}}}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, s, hs.V1, 20*time.Second, func(tor download.Torrent) bool { return tor.Progress == 1 && tor.State == download.StateActive })
	cfg := testConfig(t)
	cfg.CountConns = true
	l := newEngine(t, cfg)
	if err := l.Add(context.Background(), download.AddOptions{URLs: []string{magnetTo(hs.V1, "Film", peerAddr(t, s))}}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, l, hs.V1, 30*time.Second, func(tor download.Torrent) bool { return tor.Progress == 1 })

	out := ConnKind{Direction: "out", Transport: "tcp", Family: "v4"}
	ks, m := l.ConnCounts()
	if c := m[out]; c.Total < 1 || c.Peak < 1 || c.WithData < 1 {
		t.Errorf("leecher %v = %+v (all: %v %v), want one at least, with data", out, c, ks, m)
	}
	in := ConnKind{Direction: "in", Transport: "tcp", Family: "v4"}
	_, sm := s.ConnCounts()
	if c := sm[in]; c.Total < 1 || c.WithData != 0 {
		t.Errorf("seeder %v = %+v (all: %v), want one at least, no data received", in, c, sm)
	}
	// After a reset the connections still open count as opened, without
	// data until some comes.
	l.CountConns()
	_, m = l.ConnCounts()
	if c := m[out]; c.Total != c.Peak || c.WithData != 0 {
		t.Errorf("after the reset %v = %+v", out, c)
	}

	plain := newEngine(t, testConfig(t))
	if ks, m := plain.ConnCounts(); ks != nil || m != nil {
		t.Errorf("without CountConns: %v %v", ks, m)
	}
}
