//go:build spikeprobe

package embedded

import (
	"bytes"
	"context"
	"fmt"
	"runtime"
	"runtime/pprof"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/anacrolix/torrent/metainfo"
	"github.com/anacrolix/torrent/storage"

	"github.com/manuwazhere/eminenza/internal/download"
)

// TestRecordsAfterDelete: after Delete with the files, the records of the
// pieces of the torrent are still in the bolt database of the state.
func TestRecordsAfterDelete(t *testing.T) {
	cfg := testConfig(t)
	data := makeTorrent(t, cfg.DownloadDir, "Film", 64<<10, map[string]int{"": 8 << 20})
	hs := mustHashes(t, data)
	e, err := newTest(cfg)
	if err != nil {
		t.Fatal(err)
	}
	e.Add(context.Background(), download.AddOptions{Files: []download.TorrentFile{{Data: data}}})
	waitFor(t, e, hs.V1, 20*time.Second, func(tor download.Torrent) bool { return tor.Progress == 1 && tor.State != download.StateSettling })
	en, _ := e.find("test", hs.V1)
	ih, n := en.t.InfoHash(), en.t.NumPieces()
	if err := e.Delete(context.Background(), hs.V1, true); err != nil {
		t.Fatal(err)
	}
	e.Close()
	pc, err := storage.NewBoltPieceCompletion(cfg.StateDir)
	if err != nil {
		t.Fatal(err)
	}
	defer pc.Close()
	records, complete := 0, 0
	for i := range n {
		c, _ := pc.Get(metainfo.PieceKey{InfoHash: ih, Index: i})
		if c.Ok {
			records++
		}
		if c.Complete {
			complete++
		}
	}
	t.Logf("after Delete with the files: %d records of %d pieces in bolt, %d marked complete", records, n, complete)
}

// TestGoroutinesAfterDeletes: the same torrent downloaded and deleted
// three times, as speed does; the goroutines left after each, and the
// stacks of those left at the end that were not there before.
func TestGoroutinesAfterDeletes(t *testing.T) {
	s, data, hs := seeder(t, "Film", map[string]int{"": 32 << 20})
	_ = data
	l := newEngine(t, testConfig(t))
	time.Sleep(2 * time.Second)
	before := stacks()
	t.Logf("goroutines at rest: %d", runtime.NumGoroutine())
	for run := 1; run <= 3; run++ {
		l.Add(context.Background(), download.AddOptions{URLs: []string{magnetTo(hs.V1, "Film", peerAddr(t, s))}})
		waitFor(t, l, hs.V1, 60*time.Second, func(tor download.Torrent) bool { return tor.Progress == 1 })
		if err := l.Delete(context.Background(), hs.V1, true); err != nil {
			t.Fatal(err)
		}
		time.Sleep(3 * time.Second)
		t.Logf("after run %d and its removal: %d goroutines", run, runtime.NumGoroutine())
	}
	after := stacks()
	var grew []string
	for k, n := range after {
		if d := n - before[k]; d > 0 {
			grew = append(grew, fmt.Sprintf("+%d (%d before)\n%s", d, before[k], k))
		}
	}
	sort.Strings(grew)
	t.Logf("stacks that grew: %d\n%s", len(grew), strings.Join(grew, "\n----\n"))
}

// stacks counts the goroutines by stack, from the goroutine profile
// (debug=1: one record per distinct stack, with its count).
func stacks() map[string]int {
	var b bytes.Buffer
	pprof.Lookup("goroutine").WriteTo(&b, 1)
	out := map[string]int{}
	for _, rec := range strings.Split(b.String(), "\n\n")[1:] {
		head, rest, _ := strings.Cut(rec, "\n")
		var n int
		fmt.Sscanf(head, "%d @", &n)
		// The functions only, without addresses and lines: the same code.
		var fns []string
		for _, l := range strings.Split(rest, "\n") {
			if f := strings.Fields(l); len(f) >= 3 && f[0] == "#" {
				fns = append(fns, f[2])
			}
		}
		if len(fns) > 0 {
			out[strings.Join(fns, "\n")] += n
		}
	}
	return out
}
