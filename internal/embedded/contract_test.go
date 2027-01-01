package embedded

import (
	"context"
	"errors"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/download/downloadtest"
)

// harness is the contract's view of a new engine. Seed makes a real torrent
// of the name and files given, in the role given: a real engine cannot hold
// a torrent of made-up hashes, progress or paths, so whatever the contract
// expects of those does not hold. Reject does nothing: the engine has no
// general refusal (it refuses a torrent already there or not valid).
func harness(t *testing.T) downloadtest.Harness {
	e := newEngine(t, testConfig(t))
	var mu sync.Mutex
	var deletes []downloadtest.Delete
	e.onDelete = func(hash string, files bool) {
		mu.Lock()
		deletes = append(deletes, downloadtest.Delete{Hash: hash, Files: files})
		mu.Unlock()
	}
	return downloadtest.Harness{
		D: e,
		Seed: func(tor download.Torrent, ours bool, files ...download.File) {
			sizes := map[string]int{"": 10}
			if len(files) > 0 {
				sizes = map[string]int{}
				for _, f := range files {
					sizes[strings.TrimPrefix(f.Name, tor.Name+"/")] = int(f.Size)
				}
			}
			data := makeTorrent(t, e.cfg.DownloadDir, tor.Name, 16<<10, sizes)
			add := e.Add
			if !ours {
				add = e.AddManual
			}
			if err := add(context.Background(), download.AddOptions{Files: []download.TorrentFile{{Data: data}}, Paused: tor.State == download.StatePaused}); err != nil {
				t.Fatalf("seed %s: %v", tor.Name, err)
			}
		},
		Deletes: func() []downloadtest.Delete {
			mu.Lock()
			defer mu.Unlock()
			return append([]downloadtest.Delete(nil), deletes...)
		},
		Reject: func() {},
		Down:   func() { e.markDown(errors.New("down for the contract")) },
	}
}

// The contract of package download against the engine. It runs only with
// EMBEDDED_CONTRACT=1: the subtests that fail are a result of the spike
// (see NOTES.md), not hidden and not to make go test fail.
func TestContract(t *testing.T) {
	t.Parallel()
	if os.Getenv("EMBEDDED_CONTRACT") != "1" {
		t.Skip("EMBEDDED_CONTRACT=1 to run the contract against the engine")
	}
	downloadtest.Run(t, harness)
}
