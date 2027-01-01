package embedded

import (
	"context"
	"strings"
	"testing"
	"time"

	g "github.com/anacrolix/generics"
	"github.com/anacrolix/torrent/metainfo"

	"github.com/manuwazhere/eminenza/internal/download"
)

// The tests close hundreds of engines: a short quiet before the database of
// the pieces closes keeps the suite quick. The tests of the close itself
// put the real one back (realCloseQuiet).
func init() { closeQuiet = 10 * time.Millisecond }

func realCloseQuiet(t *testing.T) {
	old := closeQuiet
	closeQuiet = 200 * time.Millisecond
	t.Cleanup(func() { closeQuiet = old })
}

// Close right after an add, with the library still checking the pieces of
// files already on the disk: no piece state reaches a database already
// closed (the library's ERROR "database not open"), twenty times in a row.
func TestCloseRightAfterAdd(t *testing.T) {
	realCloseQuiet(t)
	rec := recordLog(t)
	for range 20 {
		cfg := testConfig(t)
		data := makeTorrent(t, cfg.DownloadDir, "Film", 64<<10, map[string]int{"": 1 << 20})
		e, err := newTest(cfg)
		if err != nil {
			t.Fatal(err)
		}
		if err := e.Add(context.Background(), download.AddOptions{Files: []download.TorrentFile{{Data: data}}}); err != nil {
			t.Fatal(err)
		}
		if err := e.Close(); err != nil {
			t.Fatal(err)
		}
	}
	for _, m := range rec.messages() {
		if strings.Contains(m, "marking piece") || strings.Contains(m, "after the database of the pieces was closed") {
			t.Errorf("log: %q", m)
		}
	}
}

// A check again cut by the close: its pieces were forgotten in the
// database before it began, so the piece spoiled on the disk, not checked
// yet, is not known after a clean stop, and the library checks it at the
// start: not complete, never trusted complete.
func TestRecheckCutByTheClose(t *testing.T) {
	realCloseQuiet(t)
	cfg := testConfig(t)
	const pieces = 32
	data := makeTorrent(t, cfg.DownloadDir, "Film", shutPiece, map[string]int{"": pieces * shutPiece})
	hs := mustHashes(t, data)
	e := open(t, cfg)
	ctx := context.Background()
	if err := e.Add(ctx, download.AddOptions{Files: []download.TorrentFile{{Data: data}}}); err != nil {
		t.Fatal(err)
	}
	settled(t, e, hs.V1, 1)
	spoil(t, cfg, "Film", pieces-1, time.Now().Add(-72*time.Hour)) // the last piece, checked last
	if err := e.Recheck(ctx, hs.V1); err != nil {
		t.Fatal(err)
	}
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	if m := readMark(t, cfg); !m.Clean {
		t.Fatalf("mark = %+v, want a clean close", m)
	}
	e = open(t, cfg)
	settled(t, e, hs.V1, float64(pieces-1)/pieces)
}

// A torrent removed while it is checked again, between two pieces of the
// check: the library must not keep its lock (tenth patch), so the engine
// still answers and closes. Ten times, with small pieces so that the
// removal often falls between two of them.
func TestRemoveDuringRecheckLeavesTheEngineFree(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	for i := range 10 {
		cfg := testConfig(t)
		data := makeTorrent(t, cfg.DownloadDir, "Film", 16<<10, map[string]int{"": 16 << 20})
		hs := mustHashes(t, data)
		e, err := newTest(cfg)
		if err != nil {
			t.Fatal(err)
		}
		if err := e.Add(ctx, download.AddOptions{Files: []download.TorrentFile{{Data: data}}}); err != nil {
			t.Fatal(err)
		}
		settled(t, e, hs.V1, 1)
		if err := e.Recheck(ctx, hs.V1); err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Duration(i) * time.Millisecond) // the check well under way
		if err := e.Delete(ctx, hs.V1, false); err != nil {
			t.Fatal(err)
		}
		done := make(chan error, 1)
		go func() {
			_, err := e.ListAll(ctx)
			if err == nil {
				err = e.Close()
			}
			done <- err
		}()
		select {
		case err := <-done:
			if err != nil {
				t.Fatal(err)
			}
		case <-time.After(20 * time.Second):
			t.Fatalf("round %d: the engine still stuck 20 s after removing a torrent being checked again", i)
		}
	}
}

// While a torrent is checked again, its pieces forgotten in the database,
// the library does not fetch them again from a seeder connected: it keeps
// them complete in memory until each is checked.
func TestRecheckFetchesNothing(t *testing.T) {
	t.Parallel()
	s, _, hs := seeder(t, "Film", map[string]int{"": 8 << 20})
	l := newEngine(t, testConfig(t))
	ctx := context.Background()
	if err := l.Add(ctx, download.AddOptions{URLs: []string{magnetTo(hs.V1, "Film", peerAddr(t, s))}}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, l, hs.V1, 30*time.Second, func(tor download.Torrent) bool { return tor.Progress == 1 && tor.State != download.StateSettling })
	en, _ := l.find("test", hs.V1)
	st := en.t.Stats()
	read := st.BytesReadUsefulData.Int64()
	if err := l.Recheck(ctx, hs.V1); err != nil {
		t.Fatal(err)
	}
	waitFor(t, l, hs.V1, 30*time.Second, func(tor download.Torrent) bool { return tor.State != download.StateSettling })
	st = en.t.Stats()
	if n := st.BytesReadUsefulData.Int64() - read; n != 0 {
		t.Errorf("%d bytes fetched again during the check", n)
	}
	if got, _ := l.Get(ctx, hs.V1); got.Progress != 1 {
		t.Errorf("after the check = %+v, want complete", got)
	}
}

// Close tells what is left to write and each of its phases with its time.
func TestCloseTellsItsPhases(t *testing.T) {
	rec := recordLog(t)
	cfg := testConfig(t)
	data := makeTorrent(t, cfg.DownloadDir, "Film", 64<<10, map[string]int{"": 1 << 20})
	e := open(t, cfg)
	if err := e.Add(context.Background(), download.AddOptions{Files: []download.TorrentFile{{Data: data}}}); err != nil {
		t.Fatal(err)
	}
	settled(t, e, mustHashes(t, data).V1, 1)
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	var phases []string
	var closing, closed bool
	rec.mu.Lock()
	for _, r := range rec.recs {
		switch r.Message {
		case "embedded: closing":
			closing = recAttr(r, "torrents") == "1" && recAttr(r, "unflushed_bytes") != ""
		case "embedded: close phase":
			if recAttr(r, "took") == "" {
				t.Errorf("phase %s without its time", recAttr(r, "phase"))
			}
			phases = append(phases, recAttr(r, "phase"))
		case "embedded: closed":
			closed = recAttr(r, "clean") == "true" && recAttr(r, "took") != ""
		}
	}
	rec.mu.Unlock()
	want := "save the torrents,close the library,flush the files,close the database of the pieces,write the mark of a clean close"
	if !closing || !closed || strings.Join(phases, ",") != want {
		t.Errorf("closing %t, closed %t, phases %v; want %s", closing, closed, phases, want)
	}
}

// After the close the completion drops a piece state with no error, tells
// of the first with one WARN, and reads nothing known.
func TestCompletionAfterTheClose(t *testing.T) {
	realCloseQuiet(t)
	rec := recordLog(t)
	c, err := newCompletion(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ih := metainfo.Hash{1}
	if err := c.Set(metainfo.PieceKey{InfoHash: ih, Index: 0}, g.Some(true)); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	if took := time.Since(start); took < closeQuiet/2 {
		t.Errorf("Close took %s right after a write, want it to wait for the quiet", took)
	}
	for i := range 3 {
		if err := c.Set(metainfo.PieceKey{InfoHash: ih, Index: i}, g.Some(false)); err != nil {
			t.Errorf("Set after the close: %v", err)
		}
	}
	if err := c.Forget(ih); err != nil {
		t.Errorf("Forget after the close: %v", err)
	}
	if got, err := c.Get(metainfo.PieceKey{InfoHash: metainfo.Hash{2}, Index: 0}); err != nil || got.Ok {
		t.Errorf("Get after the close = %+v, %v; want not known, no error", got, err)
	}
	if n := c.dropped.Load(); n != 3 {
		t.Errorf("dropped = %d, want 3", n)
	}
	warns := 0
	for _, m := range rec.messages() {
		if strings.Contains(m, "after the database of the pieces was closed") {
			warns++
		}
	}
	if warns != 1 {
		t.Errorf("%d WARN, want one", warns)
	}
}
