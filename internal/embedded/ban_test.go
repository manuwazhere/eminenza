package embedded

import (
	"context"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/anacrolix/torrent"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/indexer"
)

// banChild is set in the process that TestBadPieceBansThePeer starts again
// with the classic file storage.
const banChild = "EMINENZA_TEST_BAN_CHILD"

// A peer that sends a piece with wrong data is banned, and the piece counts
// as bad. With the classic file storage (the app's) this needs the patch
// classic-short-write of the library: without it the check of the piece
// reads it with a "short write", taken for an error of the disk, and the
// library blames nobody. The test runs with the file storage of the process
// (mmap in the tests) and again in a child process with classic.
//
// The seeder is given as a peer found by a tracker: the library trusts the
// peers of a magnet's x.pe, and never bans a trusted one.
func TestBadPieceBansThePeer(t *testing.T) {
	classic := os.Getenv(banChild) != ""
	if !classic {
		t.Run("classic", func(t *testing.T) {
			cmd := exec.Command(os.Args[0], "-test.run=^TestBadPieceBansThePeer$", "-test.count=1", "-test.v")
			cmd.Env = append(os.Environ(), banChild+"=1")
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("child with classic: %v\n%s", err, out)
			}
			t.Logf("child with classic:\n%s", out)
		})
	}
	rec := recordLog(t)
	cfg := testConfig(t)
	data := makeTorrent(t, cfg.DownloadDir, "Film", 256<<10, map[string]int{"": 2 << 20})
	hs, err := indexer.TorrentHashes(data)
	if err != nil {
		t.Fatal(err)
	}
	s := newEngine(t, cfg)
	ctx := context.Background()
	if err := s.Add(ctx, download.AddOptions{Files: []download.TorrentFile{{Data: data}}}); err != nil {
		t.Fatal(err)
	}
	// Seeding, not only complete: its files were on the disk before it, so
	// the engine checks its pieces on them (checkForeign) before it seeds;
	// a piece spoiled during that check would put it in conflict.
	waitFor(t, s, hs.V1, 20*time.Second, func(tor download.Torrent) bool {
		return tor.Progress == 1 && tor.State == download.StateActive
	})
	// The seeder's first piece goes bad on its disk, after its check: it
	// sends it as it is. In place, without a truncate (mmap).
	f, err := os.OpenFile(filepath.Join(cfg.DownloadDir, "Film"), os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteAt(make([]byte, 100), 1000); err != nil {
		t.Fatal(err)
	}
	f.Close()

	l := newEngine(t, testConfig(t))
	if err := l.Add(ctx, download.AddOptions{URLs: []string{"magnet:?xt=urn:btih:" + hs.V1 + "&dn=Film"}}); err != nil {
		t.Fatal(err)
	}
	en, err := l.find("test", hs.V1)
	if err != nil {
		t.Fatal(err)
	}
	en.t.AddPeers([]torrent.PeerInfo{{Addr: torrent.StringAddr(peerAddr(t, s)), Source: torrent.PeerSourceTracker}})
	var d Diagnosis
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		if d, err = l.Diagnose(ctx, hs.V1); err == nil && len(d.BannedIPs) > 0 {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if len(d.BannedIPs) == 0 || d.BadPieces == 0 {
		t.Fatalf("classic %v: banned %v, bad pieces %d; want the seeder banned for its bad piece", classic, d.BannedIPs, d.BadPieces)
	}
	t.Logf("classic %v: banned %v, bad pieces %d", classic, d.BannedIPs, d.BadPieces)

	// The engine tells of both at WARN, the level our log lets through (the
	// library tells of them below it): its sampler, within a second.
	bad := waitWarn(t, rec, "embedded: pieces with wrong data refused")
	if got := recAttr(bad, "hash"); got != hs.V1 {
		t.Errorf("hash of the refused pieces = %q, want %s", got, hs.V1)
	}
	if got := recAttr(bad, "bad_pieces"); got == "" || got == "0" {
		t.Errorf("bad_pieces = %q", got)
	}
	banned := waitWarn(t, rec, "embedded: peers banned for wrong data")
	if got := recAttr(banned, "addresses"); !strings.Contains(got, "127.0.0.1") {
		t.Errorf("banned addresses = %q, want the seeder's", got)
	}
}

// The refused pieces of a torrent are told at most every peerWarnEvery; the
// ones in between are counted on the next line, and nothing new tells
// nothing.
func TestTellBadPiecesAtMostEveryMinute(t *testing.T) {
	rec := recordLog(t)
	e, en := &Engine{}, &entry{id: "h"}
	start := time.Now()
	e.tellBadPieces(en, 1, start)
	e.tellBadPieces(en, 3, start.Add(10*time.Second))
	e.tellBadPieces(en, 3, start.Add(peerWarnEvery))
	e.tellBadPieces(en, 3, start.Add(3*peerWarnEvery))
	var news []string
	for _, r := range rec.recs {
		news = append(news, recAttr(r, "new"))
	}
	if strings.Join(news, ",") != "1,2" {
		t.Errorf("lines with new = %v, want 1 then 2", news)
	}
}

// recordLog makes the default logger, where the engine logs, a recorder for
// the test.
func recordLog(t *testing.T) *recorder {
	rec := &recorder{}
	old := slog.Default()
	slog.SetDefault(slog.New(rec))
	t.Cleanup(func() { slog.SetDefault(old) })
	return rec
}

// waitWarn waits up to 5 s for a WARN record with the message.
func waitWarn(t *testing.T, rec *recorder, msg string) slog.Record {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		rec.mu.Lock()
		for _, r := range rec.recs {
			if r.Message == msg && r.Level == slog.LevelWarn {
				rec.mu.Unlock()
				return r
			}
		}
		rec.mu.Unlock()
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("no WARN %q in the engine's log: %v", msg, rec.messages())
	return slog.Record{}
}

// recAttr is the value of an attribute of a record, as text.
func recAttr(r slog.Record, key string) string {
	var v string
	r.Attrs(func(a slog.Attr) bool {
		if a.Key == key {
			v = a.Value.String()
		}
		return true
	})
	return v
}

// A peer banned for wrong data stays out, both ways: the leecher does not
// dial it again when a tracker gives it again, and refuses it when it dials
// in. The library keeps the bans by netip.Addr made from the bytes of the
// address, and the same IPv4 makes two keys, a.b.c.d from 4 bytes and
// ::ffff:a.b.c.d from 16: the ban and the checks must agree on the form.
// Without the patch ban-unmapped of the library the seeder banned by the
// leecher (16 bytes) is let in when it dials in (4 bytes).
//
// A banned peer that gets in again sends its bad piece again and is banned
// and dropped again within milliseconds, too fast to see its connection: it
// shows in the pieces refused for wrong data, which go up.
func TestBannedPeerStaysOut(t *testing.T) {
	t.Parallel()
	cfg := testConfig(t)
	data := makeTorrent(t, cfg.DownloadDir, "Film", 256<<10, map[string]int{"": 2 << 20})
	hs, err := indexer.TorrentHashes(data)
	if err != nil {
		t.Fatal(err)
	}
	s := newEngine(t, cfg)
	ctx := context.Background()
	if err := s.Add(ctx, download.AddOptions{Files: []download.TorrentFile{{Data: data}}}); err != nil {
		t.Fatal(err)
	}
	// Seeding, not only complete: its files were on the disk before it, so
	// the engine checks its pieces on them (checkForeign) before it seeds;
	// a piece spoiled during that check would put it in conflict.
	waitFor(t, s, hs.V1, 20*time.Second, func(tor download.Torrent) bool {
		return tor.Progress == 1 && tor.State == download.StateActive
	})
	f, err := os.OpenFile(filepath.Join(cfg.DownloadDir, "Film"), os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteAt(make([]byte, 100), 1000); err != nil {
		t.Fatal(err)
	}
	f.Close()
	sen, err := s.find("test", hs.V1)
	if err != nil {
		t.Fatal(err)
	}
	tracker := func(addr string) []torrent.PeerInfo {
		return []torrent.PeerInfo{{Addr: torrent.StringAddr(addr), Source: torrent.PeerSourceTracker}}
	}
	// leecher adds the torrent from its .torrent: a magnet still without
	// its metadata drops a connection that comes in, banned or not.
	leecher := func() (*Engine, *entry) {
		l := newEngine(t, testConfig(t))
		if err := l.Add(ctx, download.AddOptions{Files: []download.TorrentFile{{Data: data}}}); err != nil {
			t.Fatal(err)
		}
		en, err := l.find("test", hs.V1)
		if err != nil {
			t.Fatal(err)
		}
		// Until it asks for its pieces (whenInfo: DownloadAll, after the
		// check of the files on the disk) the library wants no connection
		// for it: one that comes in is refused («don't want conns right
		// now»), and the seeder does not dial again within the 5 s of
		// gotIn. Found on 20 November: always with the temporary folders
		// on ZFS, sometimes under -race.
		for deadline := time.Now().Add(20 * time.Second); en.t.PieceState(0).Priority == torrent.PiecePriorityNone; time.Sleep(5 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatal("leecher: its torrent did not ask for its pieces within 20 s (DownloadAll in whenInfo): connections to it would be refused")
			}
		}
		return l, en
	}
	bad := func(en *entry) int64 { st := en.t.Stats(); return st.PiecesDirtiedBad.Int64() }
	// gotIn waits up to 5 s for the seeder to be in touch with the leecher:
	// a connection, or a piece refused for wrong data after before.
	gotIn := func(en *entry, before int64) bool {
		for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
			if len(en.t.PeerConns()) > 0 || bad(en) > before {
				return true
			}
		}
		return false
	}

	l, len_ := leecher()
	len_.t.AddPeers(tracker(peerAddr(t, s)))
	var d Diagnosis
	for deadline := time.Now().Add(30 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		if d, err = l.Diagnose(ctx, hs.V1); err == nil && len(d.BannedIPs) > 0 {
			break
		}
	}
	if len(d.BannedIPs) == 0 {
		t.Fatal("the seeder was never banned")
	}
	t.Logf("banned %v", d.BannedIPs)
	for deadline := time.Now().Add(5 * time.Second); len(len_.t.PeerConns()) > 0 && time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
	}
	if n := len(len_.t.PeerConns()); n > 0 {
		t.Fatalf("%d connections still open after the ban", n)
	}

	before := bad(len_)
	len_.t.AddPeers(tracker(peerAddr(t, s)))
	if gotIn(len_, before) {
		t.Errorf("the banned seeder, given again by a tracker, is dialed again: pieces refused %d, then %d", before, bad(len_))
	}

	// The seeder dials in to the leecher and, as a control, to another
	// leecher that banned nobody: that one must hear from it, or the way in
	// is not tried at all.
	other, oen := leecher()
	before, otherBefore := bad(len_), bad(oen)
	sen.t.AddPeers(append(tracker(peerAddr(t, l)), tracker(peerAddr(t, other))...))
	if !gotIn(oen, otherBefore) {
		t.Fatal("control: the seeder never got in to the leecher that banned nobody")
	}
	if gotIn(len_, before) {
		t.Errorf("the banned seeder dialing in is let in: pieces refused %d, then %d", before, bad(len_))
	}
}
