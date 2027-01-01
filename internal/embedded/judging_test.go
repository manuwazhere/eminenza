package embedded

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/store"
)

// holdJudgement holds checkForeign where it has found files on the disk,
// before its check (testHookForeignStart): reached is closed when it gets
// there, release lets it go on (also at the end of the test).
func holdJudgement(t *testing.T) (reached <-chan struct{}, release func()) {
	t.Helper()
	at, gate := make(chan struct{}), make(chan struct{})
	var once, open sync.Once
	testHookForeignStart = func() {
		once.Do(func() { close(at) })
		<-gate
	}
	release = func() { open.Do(func() { close(gate) }) }
	t.Cleanup(func() { release(); testHookForeignStart = func() {} })
	return at, release
}

// libraryIdle waits until the library checks no piece of the torrent: its
// own first check, if any, is over.
func libraryIdle(t *testing.T, e *Engine, hash string) {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for {
		en, err := e.findAny(hash)
		if err != nil {
			t.Fatal(err)
		}
		if checking, _ := pieceChecks(en.t.PieceStateRuns(), false); !checking {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("the library still checks pieces of %s", hash)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// heldAsChecking checks a torrent whose files on the disk are not judged
// yet: shown as checking, and not removed (ErrChecking).
func heldAsChecking(t *testing.T, e *Engine, hash, when string) {
	t.Helper()
	got, err := e.Get(context.Background(), hash)
	if err != nil {
		t.Fatal(err)
	}
	if !got.Checking || got.State != download.StateSettling || got.Detail != "checking" {
		t.Errorf("%s: %s %q, checking %v, progress %v; want settling, checking, until the judgement", when, got.State, got.Detail, got.Checking, got.Progress)
	}
	if err := e.RemoveAs(context.Background(), hash, "", true, false); !errors.Is(err, download.ErrChecking) {
		t.Errorf("%s: RemoveAs = %v, want ErrChecking", when, err)
	}
}

// A .torrent added with its files on the disk is shown as checking from
// its add until checkForeign has judged them (judging; message 052). The
// library's own first check is off for a torrent to be judged ((B)): here
// it is at 0% before the judgement, and only the completion of its pieces
// kept from an earlier run brings it to 100% before checkForeign
// (TestNotJudgedAtAStartIsNotCompleteBeforeItsJudgement; message 075).
// Held where checkForeign has found the files, once the library checks no
// piece: still checking, not removed; judged, it seeds.
func TestNotCompleteBeforeItsFilesAreJudged(t *testing.T) {
	cfg := testConfig(t)
	data := makeTorrent(t, cfg.DownloadDir, "Y", 64<<10, map[string]int{"film.mkv": 1 << 20})
	hash := mustHashes(t, data).V1
	reached, release := holdJudgement(t)
	e := open(t, cfg)
	if err := e.Add(context.Background(), download.AddOptions{Files: []download.TorrentFile{{Data: data}}}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-reached:
	case <-time.After(20 * time.Second):
		t.Fatal("checkForeign did not find the files")
	}
	libraryIdle(t, e, hash)
	heldAsChecking(t, e, hash, "before the judgement")
	release()
	got := waitFor(t, e, hash, 20*time.Second, func(tor download.Torrent) bool { return !tor.Checking })
	if got.State != download.StateActive || got.Detail != "seeding" || got.Progress != 1 {
		t.Errorf("judged: %s %q, progress %v; want seeding, complete", got.State, got.Detail, got.Progress)
	}
}

// A torrent of the database not judged (no owned_at: a crash before its
// mark, or a row from before the migration to owned_at) whose pieces the
// library kept as complete from an earlier run is at 100% at once at the
// start, before checkForeign judges its files: shown as checking until
// then, not removed (message 057). Before judging, a monitor could import
// a file not judged yet there.
func TestNotJudgedAtAStartIsNotCompleteBeforeItsJudgement(t *testing.T) {
	cfg := testConfig(t)
	ctx := context.Background()
	data := makeTorrent(t, cfg.DownloadDir, "Y", 64<<10, map[string]int{"film.mkv": 1 << 20})
	hash := mustHashes(t, data).V1
	e := open(t, cfg)
	if err := e.Add(ctx, download.AddOptions{Files: []download.TorrentFile{{Data: data}}}); err != nil {
		t.Fatal(err)
	}
	settled(t, e, hash, 1)
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	rows := savedRows(t, cfg)
	if len(rows) != 1 || rows[0].OwnedAt.IsZero() {
		t.Fatalf("rows = %+v, want one judged", rows)
	}
	// The same row, not judged: the completion of its pieces stays in the
	// library's database.
	r := rows[0]
	r.OwnedAt = time.Time{}
	if err := cfg.DB.DeleteEngineTorrent(ctx, hash, store.EngineMoved{}); err != nil {
		t.Fatal(err)
	}
	keepRow(t, cfg, r)

	reached, release := holdJudgement(t)
	e = open(t, cfg)
	select {
	case <-reached:
	case <-time.After(20 * time.Second):
		t.Fatal("checkForeign did not find the files")
	}
	waitFor(t, e, hash, 20*time.Second, func(tor download.Torrent) bool { return tor.Progress == 1 })
	libraryIdle(t, e, hash)
	heldAsChecking(t, e, hash, "at the start, before the judgement")
	release()
	got := waitFor(t, e, hash, 20*time.Second, func(tor download.Torrent) bool { return !tor.Checking })
	if got.State != download.StateActive || got.Detail != "seeding" || got.Progress != 1 {
		t.Errorf("judged: %s %q, progress %v; want seeding, complete", got.State, got.Detail, got.Progress)
	}
	if rows := savedRows(t, cfg); len(rows) != 1 || rows[0].OwnedAt.IsZero() {
		t.Errorf("rows = %+v, want it judged again", rows)
	}
}
