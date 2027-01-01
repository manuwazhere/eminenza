//go:build spikeprobe

package embedded

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"runtime/metrics"
	"runtime/pprof"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/anacrolix/torrent"
	"golang.org/x/time/rate"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/indexer"
)

// Where does the memory go when the disk is slower than the network? Point
// 0 of the brake (14 November). Seeders on loopback, without limits; one
// leecher whose storage is the diskModel of flushlagprobe (writes wait over
// MEMPROBE_DIRTY_MIB dirty, written back at MEMPROBE_DISK_MBS). Every second
// the heap of Go, the RSS of the process and the pieces of the leecher by
// state; heap profiles in MEMPROBE_OUT at 25, 50 and 75% of the data in.
// No testLibConfig: its records of the requests grow with the download.
//
//	MEMPROBE_SEEDERS (6), MEMPROBE_MIB (1024), MEMPROBE_PIECE_KIB (256),
//	MEMPROBE_DISK_MBS (20), MEMPROBE_DIRTY_MIB (64), MEMPROBE_READ_MBS (0, no
//	limit: the speed of the checks and of the uploads), MEMPROBE_CONSUMERS
//	(0: engines that download only from the leecher), MEMPROBE_WEBSEED (empty:
//	none; set: the seeder's file served on loopback), MEMPROBE_OUT (none)
func TestMemProbe(t *testing.T) {
	env := func(k string, d int) int {
		if v, err := strconv.Atoi(os.Getenv(k)); err == nil {
			return v
		}
		return d
	}
	nSeeders, mib, pieceKiB := env("MEMPROBE_SEEDERS", 6), env("MEMPROBE_MIB", 1024), env("MEMPROBE_PIECE_KIB", 256)
	diskMBs, dirtyMiB, out := env("MEMPROBE_DISK_MBS", 20), env("MEMPROBE_DIRTY_MIB", 64), os.Getenv("MEMPROBE_OUT")
	size := int64(mib) << 20
	piece := int64(pieceKiB) << 10
	t.Logf("file io %q, %d seeders, %d MiB, pieces %d KiB, disk %d MB/s, dirty limit %d MiB, GOMAXPROCS %d",
		os.Getenv("TORRENT_STORAGE_DEFAULT_FILE_IO"), nSeeders, mib, pieceKiB, diskMBs, dirtyMiB, runtime.GOMAXPROCS(0))

	ctx := context.Background()
	src := testConfig(t)
	data := makeTorrent(t, src.DownloadDir, "Film", piece, map[string]int{"": int(size)})
	hs, err := indexer.TorrentHashes(data)
	if err != nil {
		t.Fatal(err)
	}
	var peers []string
	for i := range nSeeders {
		cfg := src
		if i > 0 {
			cfg = testConfig(t)
			if err := os.Link(filepath.Join(src.DownloadDir, "Film"), filepath.Join(cfg.DownloadDir, "Film")); err != nil {
				t.Fatal(err)
			}
		}
		s, err := newEngineWith(cfg, time.Now, nil)
		if err != nil {
			t.Fatal(err)
		}
		track(t, s)
		t.Cleanup(func() { s.Close() })
		if err := s.Add(ctx, download.AddOptions{Files: []download.TorrentFile{{Data: data}}}); err != nil {
			t.Fatal(err)
		}
		waitFor(t, s, hs.V1, 300*time.Second, func(tor download.Torrent) bool { return tor.Progress == 1 })
		peers = append(peers, peerAddr(t, s))
	}
	runtime.GC()
	t.Logf("seeders ready: %s", memLine())

	m := &diskModel{base: 9 * time.Millisecond, disk: float64(diskMBs) * 1e6, limit: int64(dirtyMiB) << 20, pieces: size / piece, stop: make(chan struct{})}
	if r := env("MEMPROBE_READ_MBS", 0); r > 0 {
		m.read = rate.NewLimiter(rate.Limit(r*1e6), 1<<20)
	}
	go m.drain()
	defer close(m.stop)
	oldFsync := fsyncFile
	fsyncFile = func(string) error { m.fsync(); return nil }
	defer func() { fsyncFile = oldFsync }()
	webseed := os.Getenv("MEMPROBE_WEBSEED") != ""
	l, err := newEngineWith(testConfig(t), time.Now, func(tc *torrent.ClientConfig) {
		m.inner = tc.DefaultStorage
		tc.DefaultStorage = m
		tc.DisableWebseeds = !webseed
	})
	if err != nil {
		t.Fatal(err)
	}
	track(t, l)
	t.Cleanup(func() { l.Close() })
	if err := l.Add(ctx, download.AddOptions{Files: []download.TorrentFile{{Data: data}}}); err != nil {
		t.Fatal(err)
	}
	en, err := l.find("test", hs.V1)
	if err != nil {
		t.Fatal(err)
	}
	// The check of the pieces at the add first: the library asks for no
	// piece until it is checked, and with slow reads the checks of the
	// pieces downloaded would hold back the ones of the add.
	for deadline := time.Now().Add(time.Minute); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
		checking := false
		for _, r := range en.t.PieceStateRuns() {
			checking = checking || r.QueuedForHash || r.Hashing
		}
		if !checking {
			break
		}
	}
	var pis []torrent.PeerInfo
	for _, p := range peers {
		pis = append(pis, torrent.PeerInfo{Addr: torrent.StringAddr(p), Source: torrent.PeerSourceTracker})
	}
	en.t.AddPeers(pis)
	if webseed {
		// A webseed on loopback, HTTP/1.1 (the bind's dialer turns HTTP/2
		// off, as in production), serving the seeder's file with ranges.
		file := filepath.Join(src.DownloadDir, "Film")
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.ServeFile(w, r, file) }))
		t.Cleanup(srv.Close)
		en.t.AddWebSeeds([]string{srv.URL + "/Film"})
	}
	// Consumers: engines on a fast storage that download only from the
	// leecher, so that it uploads, reading from its slow disk.
	for range env("MEMPROBE_CONSUMERS", 0) {
		c, err := newEngineWith(testConfig(t), time.Now, nil)
		if err != nil {
			t.Fatal(err)
		}
		track(t, c)
		t.Cleanup(func() { c.Close() })
		if err := c.Add(ctx, download.AddOptions{Files: []download.TorrentFile{{Data: data}}}); err != nil {
			t.Fatal(err)
		}
		cen, err := c.find("test", hs.V1)
		if err != nil {
			t.Fatal(err)
		}
		cen.t.AddPeers([]torrent.PeerInfo{{Addr: torrent.StringAddr(peerAddr(t, l)), Source: torrent.PeerSourceTracker}})
	}

	start := time.Now()
	profiled := map[int]bool{}
	var peakHeap uint64
	for time.Since(start) < 15*time.Minute {
		st := en.t.Stats()
		in := st.BytesReadUsefulData.Int64()
		var partial, queued, hashing, complete int
		for _, r := range en.t.PieceStateRuns() {
			switch {
			case r.Complete:
				complete += r.Length
			case r.Hashing || r.Marking:
				hashing += r.Length
			case r.QueuedForHash:
				queued += r.Length
			case r.Partial:
				partial += r.Length
			}
		}
		heap := heapObjects()
		peakHeap = max(peakHeap, heap)
		up, ws := st.BytesWrittenData.Int64(), st.WebSeeds.BytesReadUsefulData.Int64()
		t.Logf("%5.0fs up %6.1f MiB, webseed %6.1f MiB, in %6.1f MiB, complete %5d, partial %4d, queued for hash %4d, hashing %2d, dirty %5.1f MiB, conns %d; %s",
			time.Since(start).Seconds(), float64(up)/(1<<20), float64(ws)/(1<<20), float64(in)/(1<<20), complete, partial, queued, hashing, float64(m.dirty.Load())/(1<<20), len(en.t.PeerConns()), memLine())
		for _, q := range []int{25, 50, 75} {
			if out != "" && !profiled[q] && in*100 >= size*int64(q) {
				profiled[q] = true
				f, err := os.Create(filepath.Join(out, fmt.Sprintf("heap-%d.pprof", q)))
				if err != nil {
					t.Fatal(err)
				}
				pprof.Lookup("heap").WriteTo(f, 0)
				f.Close()
			}
		}
		if complete == int(size/piece) {
			break
		}
		time.Sleep(time.Second)
	}
	t.Logf("SUMMARY: %v for %d MiB (%.1f MB/s), peak heap objects %.1f MiB", time.Since(start).Round(time.Second), mib,
		float64(size)/time.Since(start).Seconds()/1e6, float64(peakHeap)/(1<<20))
}

func heapObjects() uint64 {
	s := []metrics.Sample{{Name: "/memory/classes/heap/objects:bytes"}}
	metrics.Read(s)
	return s[0].Value.Uint64()
}

// memLine is the heap of Go and the memory of the process, in MiB.
func memLine() string {
	s := []metrics.Sample{
		{Name: "/memory/classes/heap/objects:bytes"},
		{Name: "/gc/heap/live:bytes"},
		{Name: "/memory/classes/total:bytes"},
		{Name: "/memory/classes/heap/released:bytes"},
	}
	metrics.Read(s)
	mb := func(v uint64) float64 { return float64(v) / (1 << 20) }
	status, _ := os.ReadFile("/proc/self/status")
	var anon string
	for _, line := range strings.Split(string(status), "\n") {
		if strings.HasPrefix(line, "RssAnon:") {
			anon = strings.Join(strings.Fields(line)[1:], " ")
		}
	}
	return fmt.Sprintf("heap objects %.1f, live %.1f, go total-released %.1f MiB, RssAnon %s",
		mb(s[0].Value.Uint64()), mb(s[1].Value.Uint64()), mb(s[2].Value.Uint64()-s[3].Value.Uint64()), anon)
}
