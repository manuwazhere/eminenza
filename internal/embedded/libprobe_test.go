//go:build spikeprobe

package embedded

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	g "github.com/anacrolix/generics"
	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/metainfo"
	"github.com/anacrolix/torrent/storage"
)

// libraryClient is a client of the library alone, on loopback, with
// nothing that reaches the network, its files in dir with the library's
// bolt completion: none of our adapter.
func libraryClient(t *testing.T, dir string) *torrent.Client {
	t.Helper()
	pc, err := storage.NewBoltPieceCompletion(filepath.Join(dir, "state"))
	if err != nil {
		t.Fatal(err)
	}
	st := storage.NewFileOpts(storage.NewFileClientOpts{ClientBaseDir: dir, PieceCompletion: pc, UsePartFiles: g.Some(false), DisableMmap: !probeMmap()})
	cfg := torrent.NewDefaultClientConfig()
	cfg.DataDir = dir
	cfg.DefaultStorage = st
	cfg.ListenHost = torrent.LoopbackListenHost
	cfg.ListenPort = 0
	cfg.Seed = true
	cfg.NoDHT, cfg.DisableTrackers, cfg.DisablePEX, cfg.DisableWebseeds = true, true, true, true
	cfg.NoDefaultPortForwarding, cfg.DisableWebtorrent, cfg.DisableIPv6 = true, true, true
	// For a diagnosis only: the writer of a connection waits for its
	// keep-alive timer when it misses a wake-up (NOTES).
	if d, err := time.ParseDuration(os.Getenv("SPIKE_KEEPALIVE")); err == nil {
		cfg.KeepAliveTimeout = d
	}
	cl, err := torrent.NewClient(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cl.Close(); st.Close() })
	return cl
}

// TestLibraryOnlySwarm: the download of TestSwarmMagnetoDue with the
// library alone, SPIKE_RUNS times (50 by default): a seeder with the data,
// a leecher with a magnet carrying the seeder's address. A download that
// does not end in 30 s prints both clients' status and the goroutines of
// the library.
func TestLibraryOnlySwarm(t *testing.T) {
	runs := 50
	if v, err := strconv.Atoi(os.Getenv("SPIKE_RUNS")); err == nil {
		runs = v
	}
	for run := 1; run <= runs; run++ {
		sdir, ldir := t.TempDir(), t.TempDir()
		data := makeTorrent(t, sdir, "Film", 256<<10, map[string]int{"film.mkv": 3<<20 + 123, "extra/info.nfo": 1000})
		mi, err := metainfo.Load(strings.NewReader(string(data)))
		if err != nil {
			t.Fatal(err)
		}
		s := libraryClient(t, sdir)
		st, err := s.AddTorrent(mi)
		if err != nil {
			t.Fatal(err)
		}
		<-st.GotInfo()
		for deadline := time.Now().Add(20 * time.Second); st.BytesMissing() > 0; {
			if time.Now().After(deadline) {
				t.Fatalf("run %d: the seeder did not check its data", run)
			}
			time.Sleep(20 * time.Millisecond)
		}
		l := libraryClient(t, ldir)
		addr := ""
		for _, a := range s.ListenAddrs() {
			if a.Network() == "tcp" {
				addr = a.String()
			}
		}
		lt, err := l.AddMagnet("magnet:?xt=urn:btih:" + mi.HashInfoBytes().HexString() + "&dn=Film&x.pe=" + addr)
		if err != nil {
			t.Fatal(err)
		}
		go func() {
			<-lt.GotInfo()
			lt.DownloadAll()
		}()
		start := time.Now()
		// SPIKE_PAUSES: do not fail at 30 s; wait up to 120 s and say how
		// long the download made no progress.
		pauses := os.Getenv("SPIKE_PAUSES") != ""
		lastMissing, lastMove := int64(-1), time.Now()
		for lt.Info() == nil || lt.BytesMissing() > 0 {
			if lt.Info() != nil {
				if m := lt.BytesMissing(); m != lastMissing {
					if idle := time.Since(lastMove); lastMissing >= 0 && idle > 2*time.Second {
						t.Logf("run %d: PAUSE of %s with %d bytes missing, then it went on", run, idle.Round(100*time.Millisecond), lastMissing)
					}
					lastMissing, lastMove = m, time.Now()
				}
			}
			if pauses && time.Since(start) > 120*time.Second {
				t.Fatalf("run %d: not complete in 120 s", run)
			}
			if !pauses && time.Since(start) > 30*time.Second {
				var b strings.Builder
				b.WriteString("=== leecher\n")
				l.WriteStatus(&b)
				b.WriteString("=== seeder\n")
				s.WriteStatus(&b)
				t.Fatalf("run %d: not complete in 30 s with the library alone\n%s\n%s", run, b.String(), libraryGoroutines())
			}
			time.Sleep(20 * time.Millisecond)
		}
		l.Close()
		s.Close()
	}
	t.Logf("%d downloads with the library alone, all complete", runs)
}
