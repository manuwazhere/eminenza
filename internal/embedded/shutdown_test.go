package embedded

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"syscall"
	"testing"
	"time"

	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/metainfo"
	"go.etcd.io/bbolt"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/store"
)

const shutPiece = 256 << 10

// shutTorrent writes a torrent of one file of four pieces under the
// download folder and returns its hashes and .torrent.
func shutTorrent(t *testing.T, cfg Config, name string) (indexer.Hashes, []byte) {
	t.Helper()
	data := makeTorrent(t, cfg.DownloadDir, name, shutPiece, map[string]int{"": 4 * shutPiece})
	hs, err := indexer.TorrentHashes(data)
	if err != nil {
		t.Fatal(err)
	}
	return hs, data
}

// spoil writes zeros in a piece of the file of a torrent, as a piece lost in
// a crash, and gives the file the time of change mtime: the engine is not
// told.
func spoil(t *testing.T, cfg Config, name string, piece int, mtime time.Time) {
	t.Helper()
	p := filepath.Join(cfg.DownloadDir, name)
	f, err := os.OpenFile(p, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteAt(make([]byte, 1000), int64(piece)*shutPiece+100); err != nil {
		t.Fatal(err)
	}
	f.Close()
	if err := os.Chtimes(p, mtime, mtime); err != nil {
		t.Fatal(err)
	}
}

func readMark(t *testing.T, cfg Config) shutdownMark {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(cfg.StateDir, shutdownFile))
	if err != nil {
		t.Fatal(err)
	}
	var m shutdownMark
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func writeMark(t *testing.T, cfg Config, m shutdownMark) {
	t.Helper()
	data, _ := json.Marshal(m)
	if err := os.WriteFile(filepath.Join(cfg.StateDir, shutdownFile), data, 0o600); err != nil {
		t.Fatal(err)
	}
}

// setComplete changes the time a torrent kept in the database was first
// complete, the engine closed.
func setComplete(t *testing.T, cfg Config, v1 string, at time.Time) {
	t.Helper()
	rows := savedRows(t, cfg)
	for i := range rows {
		if rows[i].V1 == v1 {
			rows[i].CompleteAt = at
		}
	}
	if err := cfg.DB.SaveEngineTorrents(context.Background(), rows, store.EngineMoved{}); err != nil {
		t.Fatal(err)
	}
}

// open starts an engine on the folders of cfg, closed at the end of the test
// if the test does not close it.
func open(t *testing.T, cfg Config) *Engine {
	t.Helper()
	e, err := newTest(cfg)
	if err != nil {
		t.Fatal(err)
	}
	track(t, e)
	t.Cleanup(func() { e.Close() })
	return e
}

// settled waits until the torrent is checked and at the progress.
func settled(t *testing.T, e *Engine, hash string, progress float64) {
	t.Helper()
	waitFor(t, e, hash, 20*time.Second, func(tor download.Torrent) bool {
		return tor.State != download.StateSettling && tor.Progress == progress
	})
}

// stays checks that the torrent is at the progress, and still after a while
// (no check of its pieces started meanwhile).
func stays(t *testing.T, e *Engine, hash string, progress float64) {
	t.Helper()
	settled(t, e, hash, progress)
	time.Sleep(time.Second)
	if got, err := e.Get(context.Background(), hash); err != nil || got.Progress != progress || got.State == download.StateSettling {
		t.Errorf("%s after a second = %+v, %v; want still at %.2f, not checking", hash, got, err, progress)
	}
}

// Close leaves the mark of a clean close with its time; the next start
// writes it back as not clean, keeping that time.
func TestShutdownMark(t *testing.T) {
	t.Parallel()
	cfg := testConfig(t)
	e := open(t, cfg)
	before := time.Now()
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	m := readMark(t, cfg)
	if !m.Clean || m.Closed.Before(before) {
		t.Fatalf("mark after Close = %+v, want clean with the time of the close", m)
	}
	// Not clean already while the engine starts (the hook runs in start).
	var during shutdownMark
	e2, err := newEngineWith(cfg, time.Now, func(*torrent.ClientConfig) { during = readMark(t, cfg) })
	if err != nil {
		t.Fatal(err)
	}
	if during.Clean || !during.Closed.Equal(m.Closed) {
		t.Errorf("mark while starting = %+v, want not clean, closed %v", during, m.Closed)
	}
	if got := readMark(t, cfg); got.Clean || !got.Closed.Equal(m.Closed) {
		t.Errorf("mark while running = %+v, want not clean, closed %v", got, m.Closed)
	}
	if err := e2.Close(); err != nil {
		t.Fatal(err)
	}
}

// A start that fails puts the mark back as it was: nothing ran.
func TestFailedStartKeepsTheMark(t *testing.T) {
	t.Parallel()
	cfg := testConfig(t)
	e := open(t, cfg)
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	m := readMark(t, cfg)
	cfg.Port = freePort(t)
	busy, err := net.Listen("tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(cfg.Port)))
	if err != nil {
		t.Fatal(err)
	}
	defer busy.Close()
	wantPortDown(t, newEngine(t, cfg), cfg.Port, syscall.EADDRINUSE)
	if got := readMark(t, cfg); got.Clean != m.Clean || !got.Closed.Equal(m.Closed) {
		t.Errorf("mark after a failed start = %+v, want %+v", got, m)
	}
}

// After a stop that was not clean the engine checks again from the disk the
// torrents that may have lost pieces: one not complete, one complete after
// the last clean close, one with a file changed after it. The others, and
// all of them after a clean close, are trusted: a piece spoiled on the disk
// is not seen.
func TestUncleanStopChecksAgain(t *testing.T) {
	t.Parallel()
	cfg := testConfig(t)
	ctx := context.Background()
	names := []string{"Uno", "Due", "Tre", "Quattro"}
	hs := map[string]string{}
	e := open(t, cfg)
	// Quattro is added with nothing on the disk, so that it is judged its
	// own at once (owned_at); its file comes after with a piece spoiled,
	// checked again: a download of its own, never complete. Added over the
	// spoiled file it would be in conflict (checkForeign) and judged again
	// at every start: until the third review of 20 November this test
	// passed only because every row was trusted at the start.
	aside := filepath.Join(t.TempDir(), "Quattro")
	for _, n := range names {
		h, data := shutTorrent(t, cfg, n)
		hs[n] = h.V1
		if n == "Quattro" {
			if err := os.Rename(filepath.Join(cfg.DownloadDir, n), aside); err != nil {
				t.Fatal(err)
			}
		}
		if err := e.Add(ctx, download.AddOptions{Files: []download.TorrentFile{{Data: data}}}); err != nil {
			t.Fatal(err)
		}
	}
	for deadline := time.Now().Add(20 * time.Second); savedRow(t, cfg, hs["Quattro"]).OwnedAt.IsZero(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("Quattro never judged")
		}
	}
	src, err := os.ReadFile(aside)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cfg.DownloadDir, "Quattro"), src, 0o644); err != nil {
		t.Fatal(err)
	}
	spoil(t, cfg, "Quattro", 3, time.Now()) // never complete
	if err := e.Recheck(ctx, hs["Quattro"]); err != nil {
		t.Fatal(err)
	}
	for _, n := range names[:3] {
		settled(t, e, hs[n], 1)
	}
	if got := waitFor(t, e, hs["Quattro"], 20*time.Second, func(tor download.Torrent) bool {
		return tor.State != download.StateSettling && !tor.Checking && tor.Progress == 0.75
	}); got.Conflict || got.State == download.StateError {
		t.Fatalf("Quattro before the stop = %v (%s), want a download of its own", got.State, got.Detail)
	}
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}

	// Pieces lost on the disk, the engine down.
	now := time.Now()
	old := now.Add(-72 * time.Hour)
	spoil(t, cfg, "Uno", 1, now) // changed after the last clean close
	spoil(t, cfg, "Due", 1, old)
	spoil(t, cfg, "Tre", 1, old)
	spoil(t, cfg, "Quattro", 0, old)

	// A clean close: nothing is checked again.
	e = open(t, cfg)
	for _, n := range names[:3] {
		stays(t, e, hs[n], 1)
	}
	stays(t, e, hs["Quattro"], 0.75)
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}

	// Not clean, the last clean close a day ago: Uno has a file changed
	// after it, Due became complete after it, Quattro is not complete; Tre,
	// complete before and untouched since, is trusted.
	setComplete(t, cfg, hs["Uno"], now.Add(-48*time.Hour))
	setComplete(t, cfg, hs["Tre"], now.Add(-48*time.Hour))
	writeMark(t, cfg, shutdownMark{Clean: false, Closed: now.Add(-24 * time.Hour)})
	e = open(t, cfg)
	settled(t, e, hs["Uno"], 0.75)
	settled(t, e, hs["Due"], 0.75)
	stays(t, e, hs["Tre"], 1)
	settled(t, e, hs["Quattro"], 0.5)
}

// With no time of a clean close (a state from before the mark), every
// torrent is checked again, and the log says there was none.
func TestUncleanStopWithoutTimeChecksAll(t *testing.T) {
	rec := recordLog(t)
	cfg := testConfig(t)
	h, data := shutTorrent(t, cfg, "Film")
	e := open(t, cfg)
	if err := e.Add(context.Background(), download.AddOptions{Files: []download.TorrentFile{{Data: data}}}); err != nil {
		t.Fatal(err)
	}
	settled(t, e, h.V1, 1)
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	spoil(t, cfg, "Film", 2, time.Now().Add(-72*time.Hour))
	if err := os.Remove(filepath.Join(cfg.StateDir, shutdownFile)); err != nil {
		t.Fatal(err)
	}
	e = open(t, cfg)
	settled(t, e, h.V1, 0.75)
	w := waitWarn(t, rec, "embedded: the last stop was not clean: torrents that may have lost pieces are checked again")
	if got := recAttr(w, "last_clean_close"); got != "none" {
		t.Errorf("last_clean_close = %q, want none", got)
	}
}

// A database of the completed pieces that does not open is moved aside and
// made again: the engine starts, and every piece is checked from the disk.
func TestBrokenCompletionMovedAside(t *testing.T) {
	t.Parallel()
	cfg := testConfig(t)
	h, data := shutTorrent(t, cfg, "Film")
	e := open(t, cfg)
	if err := e.Add(context.Background(), download.AddOptions{Files: []download.TorrentFile{{Data: data}}}); err != nil {
		t.Fatal(err)
	}
	settled(t, e, h.V1, 1)
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	spoil(t, cfg, "Film", 1, time.Now().Add(-72*time.Hour))
	if err := os.WriteFile(filepath.Join(cfg.StateDir, completionFile), make([]byte, 64<<10), 0o600); err != nil {
		t.Fatal(err)
	}
	e = open(t, cfg)
	settled(t, e, h.V1, 0.75)
	aside, _ := filepath.Glob(filepath.Join(cfg.StateDir, completionFile+".broken-*"))
	if len(aside) != 1 {
		t.Errorf("databases moved aside = %v, want one", aside)
	}
}

// A database locked by another engine is an error, never moved aside.
func TestLockedCompletionNotMoved(t *testing.T) {
	t.Parallel()
	cfg := testConfig(t)
	open(t, cfg)
	cfg2 := cfg
	cfg2.DownloadDir = t.TempDir()
	if e2, err := newTest(cfg2); err == nil {
		e2.Close()
		t.Fatal("a second engine on the same state opened")
	}
	if aside, _ := filepath.Glob(filepath.Join(cfg.StateDir, completionFile+".broken-*")); len(aside) != 0 {
		t.Errorf("databases moved aside = %v, want none", aside)
	}
}

// Only the errors of a file that is not a sound database move it aside.
func TestBrokenDatabase(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		err  error
		want bool
	}{
		{bbolt.ErrInvalid, true},
		{bbolt.ErrChecksum, true},
		{bbolt.ErrVersionMismatch, true},
		{fmt.Errorf("open: %w", bbolt.ErrInvalid), true},
		{bbolt.ErrTimeout, false},
		{fs.ErrPermission, false},
		{syscall.ENOSPC, false},
		{syscall.EIO, false},
		{nil, false},
	} {
		if got := brokenDatabase(c.err); got != c.want {
			t.Errorf("brokenDatabase(%v) = %v, want %v", c.err, got, c.want)
		}
	}
}

// A database that cannot be opened for its permissions is an error, and the
// file stays where it is.
func TestUnreadableCompletionNotMoved(t *testing.T) {
	t.Parallel()
	if os.Geteuid() == 0 {
		t.Skip("root opens the file anyway")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, completionFile)
	c, err := newCompletion(dir)
	if err != nil {
		t.Fatal(err)
	}
	c.Close()
	if err := os.Chmod(path, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(path, 0o600) })
	if c, err := newCompletion(dir); err == nil {
		c.Close()
		t.Fatal("a database without permissions opened")
	}
	if _, err := os.Stat(path); err != nil {
		t.Errorf("database after the error: %v, want it still there", err)
	}
	if aside, _ := filepath.Glob(path + ".broken-*"); len(aside) != 0 {
		t.Errorf("databases moved aside = %v, want none", aside)
	}
}

func TestCheckAgain(t *testing.T) {
	t.Parallel()
	info := &metainfo.Info{Name: "nessuno", Length: 1}
	closed := time.Now().Add(-time.Hour)
	before, after := closed.Add(-time.Hour), closed.Add(time.Minute)
	for _, c := range []struct {
		name     string
		last     lastStop
		complete time.Time
		info     *metainfo.Info
		want     bool
	}{
		{"clean", lastStop{clean: true, closed: closed}, time.Time{}, info, false},
		{"no metadata", lastStop{closed: closed}, time.Time{}, nil, false},
		{"no time of a clean close", lastStop{}, before, info, true},
		{"not complete", lastStop{closed: closed}, time.Time{}, info, true},
		{"complete after", lastStop{closed: closed}, after, info, true},
		{"complete before, no file", lastStop{closed: closed}, before, info, false},
	} {
		if got := checkAgain(c.last, c.complete, c.info, t.TempDir()); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}
