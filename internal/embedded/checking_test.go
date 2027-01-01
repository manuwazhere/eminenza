package embedded

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/indexer"
)

// Checking is the check that says whether a torrent is complete, whatever
// the state shown: paused or queued, a torrent checks its pieces too.
func TestSettlingCheckWhateverTheState(t *testing.T) {
	t.Parallel()
	const size = 100
	cases := []struct {
		name string
		in   stateInput
		want bool
	}{
		{"paused, checked again", stateInput{paused: true, verifying: true, done: size / 2, size: size}, true},
		{"paused, first check of data there", stateInput{paused: true, checking: true, rechecking: true, onDisk: true, size: size}, true},
		{"queued, first check of data there", stateInput{queued: true, checking: true, rechecking: true, onDisk: true, done: 10, size: size}, true},
		{"missing files, checked again", stateInput{missing: true, verifying: true, size: size}, true},
		{"paused at 100%, a check", stateInput{paused: true, checking: true, onDisk: true, done: size, size: size}, true},
		{"paused, nothing checked", stateInput{paused: true, onDisk: true, done: size / 2, size: size}, false},
		{"downloading, pieces just come queued", stateInput{checking: true, onDisk: true, done: size / 2, size: size}, false},
		{"checking with nothing on the disk", stateInput{checking: true, rechecking: true, size: size}, false},
	}
	for _, c := range cases {
		if got := c.in.settlingCheck(); got != c.want {
			t.Errorf("%s: settlingCheck = %v, want %v", c.name, got, c.want)
		}
		if st, _ := decideState(c.in); (st == download.StateSettling) && !c.in.settlingCheck() {
			t.Errorf("%s: settling without Checking", c.name)
		}
	}
}

// After a stop that was not clean, a complete torrent paused by the person
// is checked again while paused, and a download waiting in the queue is
// checked too: both show Checking, whatever their state, until the check
// is over; meanwhile a removal planned as not complete is refused
// (ErrChecking), as a removal from the Download section (RemoveAs), and
// nothing is touched. Then Checking ends, with the
// paused one complete again.
func TestCheckingWhilePausedOrQueued(t *testing.T) {
	t.Parallel()
	const piece = shutPiece
	cfg := testConfig(t)
	ctx := context.Background()
	// add adds a torrent with its file on the disk. A spoiled one (a piece
	// that never matches) is added with nothing on the disk, so that it is
	// judged its own at once (owned_at), and its file comes after, checked
	// again: a download of its own, not complete. Added over a spoiled file
	// it would be in conflict (checkForeign), and judged again at the
	// start: until the third review of 20 November this test passed only
	// because every row was trusted at the start, the two in conflict too.
	add := func(e *Engine, name string, spoiled bool) indexer.Hashes {
		t.Helper()
		dir := cfg.DownloadDir
		if spoiled {
			dir = t.TempDir()
		}
		data := makeTorrent(t, dir, name, piece, map[string]int{"": 32 * piece})
		hs, err := indexer.TorrentHashes(data)
		if err != nil {
			t.Fatal(err)
		}
		if err := e.Add(ctx, download.AddOptions{Files: []download.TorrentFile{{Data: data}}}); err != nil {
			t.Fatal(err)
		}
		if !spoiled {
			return hs
		}
		for deadline := time.Now().Add(20 * time.Second); savedRow(t, cfg, hs.V1).OwnedAt.IsZero(); time.Sleep(10 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatalf("%s never judged", name)
			}
		}
		src, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(cfg.DownloadDir, name), src, 0o644); err != nil {
			t.Fatal(err)
		}
		spoil(t, cfg, name, 0, time.Now())
		if err := e.Recheck(ctx, hs.V1); err != nil {
			t.Fatal(err)
		}
		return hs
	}
	e := open(t, cfg)
	paused := add(e, "Fermo", false)
	settled(t, e, paused.V1, 1)
	if err := e.Pause(ctx, paused.V1); err != nil {
		t.Fatal(err)
	}
	// Two downloads not complete (a piece spoiled each): with one active
	// download at a time at the start, one of them waits in the queue.
	var waiting []indexer.Hashes
	for _, n := range []string{"Uno", "Due"} {
		waiting = append(waiting, add(e, n, true))
	}
	for _, hs := range waiting {
		got := waitFor(t, e, hs.V1, 20*time.Second, func(tor download.Torrent) bool { return !tor.Checking && tor.Progress < 1 && tor.Progress > 0 })
		if got.Conflict || got.State == download.StateError {
			t.Fatalf("%s before the stop = %v (%s), want a download of its own", hs.V1, got.State, got.Detail)
		}
	}
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	writeMark(t, cfg, shutdownMark{Clean: false})

	cfg.MaxActive = 1
	e = slowChecks(t, cfg, 40*time.Millisecond) // 32 checks, 2 at a time: more than half a second each
	got := waitFor(t, e, paused.V1, 20*time.Second, func(tor download.Torrent) bool { return tor.Checking && tor.Progress < 1 })
	if got.State != download.StatePaused {
		t.Errorf("paused while checked: state %v (%s), want paused", got.State, got.Detail)
	}
	if err := e.DeleteIncomplete(ctx, paused.V1, true); !errors.Is(err, download.ErrChecking) {
		t.Errorf("DeleteIncomplete while checked = %v, want ErrChecking", err)
	}
	if err := e.RemoveAs(ctx, paused.V1, "", true, false); !errors.Is(err, download.ErrChecking) {
		t.Errorf("RemoveAs while checked = %v, want ErrChecking", err)
	}
	if _, err := e.Get(ctx, paused.V1); err != nil {
		t.Errorf("after the refused removals: %v", err)
	}
	if _, err := os.Stat(filepath.Join(cfg.DownloadDir, "Fermo")); err != nil {
		t.Errorf("file after the refused removal: %v", err)
	}
	queued := false
	deadline := time.Now().Add(20 * time.Second)
	for !queued && time.Now().Before(deadline) {
		for _, hs := range waiting {
			tor, err := e.Get(ctx, hs.V1)
			if err == nil && tor.Checking && tor.State == download.StateQueued {
				queued = true
			}
		}
		time.Sleep(5 * time.Millisecond)
	}
	if !queued {
		t.Errorf("no download seen queued while checked")
	}

	// The checks end: Checking with them, paused or queued as they are.
	got = waitFor(t, e, paused.V1, 30*time.Second, func(tor download.Torrent) bool { return !tor.Checking })
	if got.Progress != 1 || got.State != download.StatePaused {
		t.Errorf("paused after the check = %v %.2f, want paused at 100%%", got.State, got.Progress)
	}
	for _, hs := range waiting {
		waitFor(t, e, hs.V1, 30*time.Second, func(tor download.Torrent) bool { return !tor.Checking })
	}
}
