package embedded

import (
	"context"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/metainfo"

	"github.com/manuwazhere/eminenza/internal/download"
)

// The library counts the check of a piece done before it marks the piece
// (v1.61.0), so a check of the whole torrent can end while its last piece
// is still being marked. «Ricontrolla» stays checking until every mark is
// done, as checkForeign does: when Checking turns false the progress is
// the one the check found. A piece found whole is complete by then (copied:
// without the wait the torrent showed 15/16, downloading, and the check of
// a torrent stopped for a missing file read the same). A piece found
// damaged is not complete by then: a torrent at 100% and not checking may
// be imported; that held already, a check at 100% being settling
// (settlingCheck), and is kept here.
func TestRecheckEndsAfterTheMarks(t *testing.T) {
	const pieces = 16
	for _, tc := range []struct {
		name string
		// complete: the torrent added with its file there (complete) or
		// without it (copied afterwards); then the file is changed.
		complete bool
		change   func(t *testing.T, path string, src []byte)
		mark     bool // the mark that is slow: complete or not
		want     float64
	}{
		{"damaged", true, func(t *testing.T, path string, src []byte) {
			f, err := os.OpenFile(path, os.O_WRONLY, 0)
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			if _, err := f.WriteAt([]byte{^src[len(src)-1]}, int64(len(src)-1)); err != nil {
				t.Fatal(err)
			}
		}, false, float64(pieces-1) / pieces},
		{"copied", false, func(t *testing.T, path string, src []byte) {
			if err := os.WriteFile(path, src, 0o644); err != nil {
				t.Fatal(err)
			}
		}, true, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := testConfig(t)
			made := t.TempDir()
			data := makeTorrent(t, made, "Film", 64<<10, map[string]int{"": pieces << 16})
			src, err := os.ReadFile(filepath.Join(made, "Film"))
			if err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(cfg.DownloadDir, "Film")
			if tc.complete {
				if err := os.WriteFile(path, src, 0o644); err != nil {
					t.Fatal(err)
				}
			}
			e := newEngine(t, cfg)
			ctx := context.Background()
			if err := e.Add(ctx, download.AddOptions{Files: []download.TorrentFile{{Data: data}}}); err != nil {
				t.Fatal(err)
			}
			hash := mustHashes(t, data).V1
			en, err := e.findAny(hash)
			if err != nil {
				t.Fatal(err)
			}
			firstCheckOver(t, e, hash, en.t)
			if got, _ := e.Get(ctx, hash); tc.complete != (got.Progress == 1) {
				t.Fatalf("before the change = %+v, want complete %t", got, tc.complete)
			}
			tc.change(t, path, src)

			ih, last := en.t.InfoHash(), en.t.NumPieces()-1
			var slowed atomic.Int32
			hook := func(pk metainfo.PieceKey, complete bool) {
				if pk.InfoHash == ih && pk.Index == last && complete == tc.mark {
					slowed.Add(1)
					time.Sleep(time.Second)
				}
			}
			testHookMarkPiece.Store(&hook)
			t.Cleanup(func() { testHookMarkPiece.Store(nil) })
			if err := e.Recheck(ctx, hash); err != nil {
				t.Fatal(err)
			}
			got := waitFor(t, e, hash, 10*time.Second, func(tor download.Torrent) bool { return !tor.Checking })
			if got.Progress != tc.want {
				t.Errorf("when the check ends = %+v, want progress %.4f", got, tc.want)
			}
			if slowed.Load() == 0 {
				t.Error("the mark of the last piece was never slowed: nothing was tested")
			}
			time.Sleep(1500 * time.Millisecond)
			if got, _ := e.Get(ctx, hash); got.Progress != tc.want {
				t.Errorf("after the marks = %+v, want progress %.4f", got, tc.want)
			}
		})
	}
}

// firstCheckOver waits until the first check of a torrent is over: the
// engine no longer checking it (checkForeign) nor settling, its judgement
// over (judging: with no first check of the library, the first check is
// the judgement's), and no piece queued, hashing or marking.
func firstCheckOver(t *testing.T, e *Engine, hash string, tor *torrent.Torrent) {
	t.Helper()
	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		got, err := e.Get(context.Background(), hash)
		busy := err != nil || got.Checking || got.State == download.StateSettling
		if en, ferr := e.findAny(hash); ferr == nil {
			e.mu.Lock()
			// judging ends before own and DownloadAll: the end of whenInfo
			// too, or a Recheck would wait for its end (message 070, D46).
			busy = busy || en.judging || en.inWhenInfo
			e.mu.Unlock()
		}
		for i := range tor.NumPieces() {
			ps := tor.PieceState(i)
			busy = busy || ps.Hashing || ps.QueuedForHash || ps.Marking
		}
		if !busy {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("first check of the torrent not over in 20 s")
		}
	}
}
