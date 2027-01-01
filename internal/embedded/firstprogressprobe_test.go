//go:build spikeprobe

package embedded

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/indexer"
)

const firstProgressChild = "EMINENZA_FIRSTPROGRESS_CHILD"

// What the engine reports of a torrent just added from a magnet, every
// 200 ms: state, progress, speed, the useful bytes arrived (the library's
// count) and the pieces queued for their check. When is the first progress
// above 0, and how long after the first data? Two cases: nothing on the
// disk, and the file there already at its full size with 10% of its data
// (a download killed halfway). Run with the file storage of the process
// (mmap in the tests) and in a child process with classic.
func TestFirstProgressProbe(t *testing.T) {
	classic := os.Getenv(firstProgressChild) != ""
	if !classic {
		t.Run("classic", func(t *testing.T) {
			cmd := exec.Command(os.Args[0], "-test.run=^TestFirstProgressProbe$", "-test.count=1", "-test.v")
			cmd.Env = append(os.Environ(), firstProgressChild+"=1", "TORRENT_STORAGE_DEFAULT_FILE_IO=classic")
			out, err := cmd.CombinedOutput()
			t.Logf("child with classic:\n%s", out)
			if err != nil {
				t.Fatalf("child: %v", err)
			}
		})
	}
	for _, partial := range []bool{false, true} {
		t.Run(fmt.Sprintf("partial=%v", partial), func(t *testing.T) { firstProgress(t, classic, partial) })
	}
}

func firstProgress(t *testing.T, classic, partial bool) {
	const piece = 256 << 10
	cfg := testConfig(t)
	data := makeTorrent(t, cfg.DownloadDir, "Film", piece, map[string]int{"": 512 * piece})
	hs, err := indexer.TorrentHashes(data)
	if err != nil {
		t.Fatal(err)
	}
	cfg.UploadLimit = 20 << 20 // 20 MiB/s: about 6 s for the 128 MiB
	s := newEngine(t, cfg)
	ctx := context.Background()
	if err := s.Add(ctx, download.AddOptions{Files: []download.TorrentFile{{Data: data}}}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, s, hs.V1, 60*time.Second, func(tor download.Torrent) bool { return tor.Progress == 1 })

	lcfg := testConfig(t)
	if partial {
		src, err := os.ReadFile(filepath.Join(cfg.DownloadDir, "Film"))
		if err != nil {
			t.Fatal(err)
		}
		f, err := os.Create(filepath.Join(lcfg.DownloadDir, "Film"))
		if err != nil {
			t.Fatal(err)
		}
		f.Write(src[:len(src)/10])
		f.Truncate(int64(len(src)))
		f.Close()
	}
	l := newEngine(t, lcfg)
	start := time.Now()
	if err := l.Add(ctx, download.AddOptions{URLs: []string{magnetTo(hs.V1, "Film", peerAddr(t, s))}}); err != nil {
		t.Fatal(err)
	}
	var firstData, firstProgress time.Duration
	for time.Since(start) < 60*time.Second {
		got, err := l.Get(ctx, hs.V1)
		if err != nil {
			t.Fatal(err)
		}
		en, _ := l.findAny(hs.V1)
		st := en.t.Stats()
		useful := st.BytesReadUsefulData.Int64()
		queued, complete := 0, 0
		if infoOf(en.t) != nil {
			for _, r := range en.t.PieceStateRuns() {
				if r.QueuedForHash || r.Hashing {
					queued += r.Length
				}
				if r.Complete {
					complete += r.Length
				}
			}
		}
		el := time.Since(start)
		if useful > 0 && firstData == 0 {
			firstData = el
		}
		if got.Progress > 0 && firstProgress == 0 {
			firstProgress = el
		}
		t.Logf("%6.1fs %-8s %-11s progress %5.1f%% speed %8s useful %6.1f MiB queued for check %3d complete %3d",
			el.Seconds(), got.State, got.Detail, got.Progress*100, fmt.Sprint(got.DLSpeed/1000)+"kB/s", float64(useful)/(1<<20), queued, complete)
		if got.Progress == 1 {
			break
		}
		time.Sleep(200 * time.Millisecond)
	}
	t.Logf("classic %v, partial %v: first data at %v, first progress above 0 at %v (%v after the first data)",
		classic, partial, firstData.Round(time.Millisecond), firstProgress.Round(time.Millisecond), (firstProgress - firstData).Round(time.Millisecond))
}
