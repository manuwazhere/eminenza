package embedded

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/store"
)

// retiringSetup is an engine with a complete torrent "Film" of two files of
// 512 KiB, retiring, that already sent sent bytes (its row), restarted
// with the minimum given and no maximum.
func retiringSetup(t *testing.T, sent int64, minimum float64) (*Engine, Config, string) {
	t.Helper()
	cfg := testConfig(t)
	data := makeTorrent(t, cfg.DownloadDir, "Film", 64<<10, map[string]int{"a.mkv": 512 << 10, "b.mkv": 512 << 10})
	hs := mustHashes(t, data)
	e := open(t, cfg)
	if err := e.Add(context.Background(), download.AddOptions{Files: []download.TorrentFile{{Data: data}}}); err != nil {
		t.Fatal(err)
	}
	settled(t, e, hs.V1, 1)
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	setRole(t, cfg, hs.V1, Retiring, sent)
	cfg.SeedRatioMin = minimum
	return open(t, cfg), cfg, hs.V1
}

// waitGone waits up to 5 s until the torrent is no more in the engine.
func waitGone(t *testing.T, e *Engine, hash string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, err := e.findAny(hash); errors.Is(err, download.ErrNoTorrent) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("retiring torrent %s still there", hash)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// stillThere checks that the torrent is in the engine after more rounds of
// the sampler than a removal needs.
func stillThere(t *testing.T, e *Engine, hash string) {
	t.Helper()
	time.Sleep(time.Duration(retireRounds+1) * time.Second)
	if _, err := e.findAny(hash); err != nil {
		t.Fatalf("retiring torrent removed: %v", err)
	}
}

// Retire makes a complete torrent of the requests retiring: List and Get
// show it no more, the role is kept; one added by hand is not retired.
func TestRetire(t *testing.T) {
	t.Parallel()
	cfg := testConfig(t)
	ctx := context.Background()
	data := makeTorrent(t, cfg.DownloadDir, "Film", 64<<10, map[string]int{"": 256 << 10})
	other := makeTorrent(t, cfg.DownloadDir, "Altro", 64<<10, map[string]int{"": 256 << 10})
	h, manual := mustHashes(t, data).V1, mustHashes(t, other).V1
	e := open(t, cfg)
	e.Add(ctx, download.AddOptions{Files: []download.TorrentFile{{Data: data}}})
	e.AddManual(ctx, download.AddOptions{Files: []download.TorrentFile{{Data: other}}})
	settled(t, e, h, 1)
	if err := e.Retire(ctx, h); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Get(ctx, h); !errors.Is(err, download.ErrNotOurs) {
		t.Errorf("Get of a retiring torrent: %v, want ErrNotOurs", err)
	}
	if err := e.Retire(ctx, manual); err == nil || errors.Is(err, ErrNotComplete) {
		t.Errorf("Retire of a torrent added by hand: %v, want refused for its role", err)
	}
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	if r := savedRow(t, cfg, h); r.Role != string(Retiring) {
		t.Errorf("row = %s, want retiring", r.Role)
	}
}

// A torrent not complete is not retired (ErrNotComplete) and stays one of
// the requests: a magnet without its metadata, a download halfway.
func TestRetireRefusesNotComplete(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e := newEngine(t, testConfig(t))
	magnet := strings.Repeat("d", 40)
	if err := e.Add(ctx, download.AddOptions{URLs: []string{"magnet:?xt=urn:btih:" + magnet}}); err != nil {
		t.Fatal(err)
	}
	if err := e.Retire(ctx, magnet); !errors.Is(err, ErrNotComplete) {
		t.Errorf("Retire of a magnet without metadata: %v, want ErrNotComplete", err)
	}

	scfg := testConfig(t)
	data := makeTorrent(t, scfg.DownloadDir, "Film", 256<<10, map[string]int{"": 8 << 20})
	hs := mustHashes(t, data)
	scfg.UploadLimit = 1 << 20 // the download lasts long enough
	s := newEngine(t, scfg)
	if err := s.Add(ctx, download.AddOptions{Files: []download.TorrentFile{{Data: data}}}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, s, hs.V1, 20*time.Second, func(tor download.Torrent) bool { return tor.Progress == 1 })
	l := newEngine(t, testConfig(t))
	if err := l.Add(ctx, download.AddOptions{URLs: []string{magnetTo(hs.V1, "Film", peerAddr(t, s))}}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, l, hs.V1, 30*time.Second, func(tor download.Torrent) bool { return tor.Progress > 0.1 })
	if err := l.Retire(ctx, hs.V1); !errors.Is(err, ErrNotComplete) {
		t.Errorf("Retire of a download halfway: %v, want ErrNotComplete", err)
	}
	if got, err := l.Get(ctx, hs.V1); err != nil || got.Role != download.RoleManaged {
		t.Errorf("after the refusal = %+v, %v; want still one of the requests", got, err)
	}
}

// Seeding, a retiring torrent reaches the minimum: it goes with its files,
// and an INFO says it with the ratio, the minimum and the path.
func TestRetiringRemovedAtTheMinimum(t *testing.T) {
	rec := recordLog(t)
	e, cfg, h := retiringSetup(t, 0, 1)
	stillThere(t, e, h) // ratio 0
	if !leechFor(t, e, h, 20*time.Second) {
		t.Fatal("no leecher got the torrent")
	}
	waitGone(t, e, h)
	// The torrent leaves the list first; its row and its files go in the
	// same removal, a moment later (the row with the totals of all time, in
	// one transaction): wait for the removal to end.
	deadline := time.Now().Add(10 * time.Second)
	for {
		_, err := os.Stat(filepath.Join(cfg.DownloadDir, "Film"))
		rows := savedRows(t, cfg)
		if os.IsNotExist(err) && len(rows) == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("10 s after the torrent left the list: files %v (want removed), rows %+v (want none)", err, rows)
		}
		time.Sleep(20 * time.Millisecond)
	}
	w := waitInfo(t, rec, "embedded: retiring torrent removed at the minimum ratio")
	if recAttr(w, "hash") != h || recAttr(w, "minimum") != "1" || recAttr(w, "files_removed") != filepath.Join(cfg.DownloadDir, "Film") {
		t.Errorf("INFO = hash %s, minimum %s, files %s", recAttr(w, "hash"), recAttr(w, "minimum"), recAttr(w, "files_removed"))
	}
	if r, err := strconv.ParseFloat(recAttr(w, "ratio"), 64); err != nil || r < 1 {
		t.Errorf("ratio told = %s, want at least the minimum", recAttr(w, "ratio"))
	}
}

// Cases 2 and 1: paused below the minimum it stays; the minimum lowered
// with SetSeedRatios while it is paused, it is at the minimum and goes.
func TestRetiringPaused(t *testing.T) {
	t.Parallel()
	const size = 1 << 20
	e, cfg, h := retiringSetup(t, size*3/2, 2) // ratio 1.5
	ctx := context.Background()
	if err := e.Pause(ctx, h); err != nil {
		t.Fatal(err)
	}
	stillThere(t, e, h)
	if err := e.SetSeedRatios(ctx, 1, 0); err != nil {
		t.Fatal(err)
	}
	waitGone(t, e, h)
	waitPathGone(t, filepath.Join(cfg.DownloadDir, "Film"))
}

// Cases 4 and 3: with a file missing below the minimum it stays in error;
// the minimum lowered, it goes with the files left.
func TestRetiringWithAMissingFile(t *testing.T) {
	const size = 1 << 20
	checkFilesAlways(t)
	e, cfg, h := retiringSetup(t, size*3/2, 2)
	ctx := context.Background()
	if err := os.Remove(filepath.Join(cfg.DownloadDir, "Film", "a.mkv")); err != nil {
		t.Fatal(err)
	}
	en, _ := e.findAny(h)
	deadline := time.Now().Add(5 * time.Second)
	for e.torrentOf(en).State != download.StateError {
		if time.Now().After(deadline) {
			t.Fatal("not in error with a file missing")
		}
		time.Sleep(50 * time.Millisecond)
	}
	stillThere(t, e, h)
	if got := e.torrentOf(en); got.State != download.StateError {
		t.Errorf("below the minimum with a file missing = %v, want still in error", got.State)
	}
	if err := e.SetSeedRatios(ctx, 1, 0); err != nil {
		t.Fatal(err)
	}
	waitGone(t, e, h)
	waitPathGone(t, filepath.Join(cfg.DownloadDir, "Film"))
}

// Another torrent with the same content path (a row of the database): the
// retiring torrent goes at the minimum, its files stay, with a WARN.
func TestRetiringKeepsSharedFiles(t *testing.T) {
	rec := recordLog(t)
	cfg := testConfig(t)
	data := makeTorrent(t, cfg.DownloadDir, "Film", 64<<10, map[string]int{"": 1 << 20})
	hs := mustHashes(t, data)
	e := open(t, cfg)
	if err := e.Add(context.Background(), download.AddOptions{Files: []download.TorrentFile{{Data: data}}}); err != nil {
		t.Fatal(err)
	}
	settled(t, e, hs.V1, 1)
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	setRole(t, cfg, hs.V1, Retiring, 2<<20)
	other := strings.Repeat("c", 40)
	keepRow(t, cfg, store.EngineTorrent{Hash: other, V1: other, Role: "manual", Magnet: "magnet:?xt=urn:btih:" + other,
		ContentPath: filepath.Join(cfg.DownloadDir, "Film")})
	cfg.SeedRatioMin = 1
	e = open(t, cfg)
	waitGone(t, e, hs.V1)
	waitWarn(t, rec, "embedded: files of a retiring torrent left: another torrent has them")
	if _, err := os.Stat(filepath.Join(cfg.DownloadDir, "Film")); err != nil {
		t.Errorf("shared files: %v, want kept", err)
	}
}

// waitInfo waits up to 5 s for an INFO record with the message.
func waitInfo(t *testing.T, rec *recorder, msg string) slog.Record {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		rec.mu.Lock()
		for _, r := range rec.recs {
			if r.Message == msg {
				rec.mu.Unlock()
				return r
			}
		}
		rec.mu.Unlock()
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("no record %q in the engine's log: %v", msg, rec.messages())
	return slog.Record{}
}

// waitPathGone waits for the files of a removal that is ending: the torrent
// leaves the list first, its files go a moment later in the same removal.
func waitPathGone(t *testing.T, path string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		_, err := os.Stat(path)
		if os.IsNotExist(err) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("10 s after the torrent left the list: %s: %v, want removed", path, err)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// The files of a retiring torrent are shared with another when the content
// paths are the same place: the same path, or one inside the other.
func TestSamePlace(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		a, b string
		want bool
	}{
		{"/dl/Film", "/dl/Film", true},
		{"/dl/Film/", "/dl/Film", true},
		{"/dl/Film", "/dl/Film/film.mkv", true},
		{"/dl/Film/film.mkv", "/dl/Film", true},
		{"/dl/Film", "/dl/Film 2", false},
		{"/dl/Film", "/dl/Filmato", false},
		{"/dl/Film", "/dl/Altro", false},
		{"/dl", "/dl/Film", true},
	} {
		if got := samePlace(c.a, c.b); got != c.want {
			t.Errorf("samePlace(%q, %q) = %v, want %v", c.a, c.b, got, c.want)
		}
	}
}
