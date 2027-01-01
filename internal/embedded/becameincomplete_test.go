package embedded

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/download"
)

// A torrent complete once, found damaged by «Ricontrolla», is not complete:
// a removal planned as not complete goes, also before the next sample of
// the engine (its full still true). The guard looked at full too and
// refused it as complete, a false 409 of the Download section for up to a
// second (found by the fourth review of 21 November, note 3). The sampler
// is held, so that full stays the one of the last sample. The same for the
// requests (DeleteIncomplete) and for the Download section (RemoveAs).
func TestRemovePlannedIncompleteOfOneNoLongerComplete(t *testing.T) {
	const pieces = 16
	for _, tc := range []struct {
		name   string
		add    func(e *Engine, data []byte) error
		remove func(e *Engine, hash string) error
	}{
		{"requests", func(e *Engine, data []byte) error {
			return e.Add(context.Background(), download.AddOptions{Files: []download.TorrentFile{{Data: data}}})
		}, func(e *Engine, hash string) error {
			return e.DeleteIncomplete(context.Background(), hash, false)
		}},
		{"download section", func(e *Engine, data []byte) error {
			return e.AddManual(context.Background(), download.AddOptions{Files: []download.TorrentFile{{Data: data}}})
		}, func(e *Engine, hash string) error {
			return e.RemoveAs(context.Background(), hash, Manual, false, true)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := testConfig(t)
			data := makeTorrent(t, cfg.DownloadDir, "Film", 64<<10, map[string]int{"": pieces << 16})
			e := newEngine(t, cfg)
			if err := tc.add(e, data); err != nil {
				t.Fatal(err)
			}
			hash := mustHashes(t, data).V1
			en, err := e.findAny(hash)
			if err != nil {
				t.Fatal(err)
			}
			waitAnyRole(t, e, hash, func(tor download.Torrent) bool {
				return tor.Progress == 1 && !tor.Checking && tor.State != download.StateSettling
			})
			full := func() bool {
				e.mu.Lock()
				defer e.mu.Unlock()
				return en.full
			}
			for deadline := time.Now().Add(10 * time.Second); !full(); time.Sleep(10 * time.Millisecond) {
				if time.Now().After(deadline) {
					t.Fatal("the sampler never saw the torrent complete")
				}
			}

			// The sampler held from its next turn: always let go, by the
			// cleanup (before the close of the engine, registered earlier)
			// or by the close itself.
			release, held := make(chan struct{}), make(chan struct{}, 1)
			hook := func() {
				select {
				case held <- struct{}{}:
				default:
				}
				select {
				case <-release:
				case <-e.stop:
				}
			}
			e.cfg.hooks.sample.Store(&hook)
			t.Cleanup(func() {
				e.cfg.hooks.sample.Store(nil)
				close(release)
			})
			select {
			case <-held:
			case <-time.After(10 * time.Second):
				t.Fatal("the sampler was not held")
			}

			path := filepath.Join(cfg.DownloadDir, "Film")
			f, err := os.OpenFile(path, os.O_WRONLY, 0)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := f.WriteAt([]byte("damaged"), 0); err != nil {
				t.Fatal(err)
			}
			if err := f.Close(); err != nil {
				t.Fatal(err)
			}
			if err := e.Recheck(context.Background(), hash); err != nil {
				t.Fatal(err)
			}
			waitAnyRole(t, e, hash, func(tor download.Torrent) bool { return !tor.Checking && tor.Progress < 1 })
			got := e.torrentOf(en)
			if got.Progress != float64(pieces-1)/pieces {
				t.Fatalf("after the check = %+v, want one piece lost", got)
			}
			if !full() {
				t.Fatal("full went false with the sampler held: nothing is tested")
			}

			if err := tc.remove(e, hash); err != nil {
				t.Fatalf("removal planned as not complete = %v, want done", err)
			}
			if _, err := e.findAny(hash); err == nil {
				t.Error("the torrent is still there")
			}
			if _, err := os.Stat(path); err != nil {
				t.Errorf("its file (kept) = %v", err)
			}
		})
	}
}
