package embedded

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/download"
)

// A removal of the Download section planned as not complete (RemoveAs with
// incomplete) of a torrent complete by now is refused (ErrBecameComplete),
// with or without its files: complete, it may be below the minimum, and
// that needs its own yes (found by the third review of 20 November: the
// guard was there for the requests only). The same torrent planned as
// complete goes, and one really not complete planned so goes too. The
// engine looks only at the state at the removal; the plan that changed in
// between is the test of the web (TestRemoveIncompleteThatCompletedMeanwhile).
func TestRemoveAsPlannedIncompleteThatCompleted(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	for _, files := range []bool{true, false} {
		cfg := testConfig(t)
		e := newEngine(t, cfg)
		complete := makeTorrent(t, cfg.DownloadDir, "Film", 64<<10, map[string]int{"": 1 << 20})
		if err := e.AddManual(ctx, download.AddOptions{Files: []download.TorrentFile{{Data: complete}}}); err != nil {
			t.Fatal(err)
		}
		hash := mustHashes(t, complete).V1
		waitAnyRole(t, e, hash, func(tor download.Torrent) bool { return tor.Progress == 1 && !tor.Checking })
		film := filepath.Join(cfg.DownloadDir, "Film")

		if err := e.RemoveAs(ctx, hash, Manual, files, true); !errors.Is(err, download.ErrBecameComplete) {
			t.Fatalf("files %t: RemoveAs planned not complete = %v, want ErrBecameComplete", files, err)
		}
		if en, err := e.findAny(hash); err != nil || e.torrentOf(en).Progress != 1 {
			t.Errorf("files %t: after the refusal = %v; want still there, complete", files, err)
		}
		if !exists(film) {
			t.Errorf("files %t: the file went with the refusal", files)
		}
		if err := e.RemoveAs(ctx, hash, Manual, files, false); err != nil {
			t.Errorf("files %t: RemoveAs planned complete = %v", files, err)
		}
		if exists(film) == files {
			t.Errorf("files %t: file there after the removal: %t", files, exists(film))
		}

		// Really not complete: nothing on the disk, nothing to download.
		partial := makeTorrent(t, t.TempDir(), "Serie", 64<<10, map[string]int{"": 1 << 20})
		if err := e.AddManual(ctx, download.AddOptions{Files: []download.TorrentFile{{Data: partial}}}); err != nil {
			t.Fatal(err)
		}
		ph := mustHashes(t, partial).V1
		waitAnyRole(t, e, ph, func(tor download.Torrent) bool {
			return tor.State != download.StateSettling && !tor.Checking && tor.Progress == 0
		})
		if err := e.RemoveAs(ctx, ph, Manual, files, true); err != nil {
			t.Errorf("files %t: RemoveAs of one not complete = %v", files, err)
		}
		if _, err := e.findAny(ph); err == nil {
			t.Errorf("files %t: the torrent not complete is still there", files)
		}
	}
}

// waitAnyRole waits until the torrent, of any role (Get shows only those of
// the requests), is as ok wants.
func waitAnyRole(t *testing.T, e *Engine, hash string, ok func(download.Torrent) bool) {
	t.Helper()
	var last download.Torrent
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		en, err := e.findAny(hash)
		if err != nil {
			t.Fatal(err)
		}
		if last = e.torrentOf(en); ok(last) {
			return
		}
	}
	t.Fatalf("timed out; last state %+v", last)
}
