//go:build spikeprobe

package embedded

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/download"
)

// TestMmapAfterDelete: after Delete with the files of a complete torrent,
// is its file still mapped by the process, and is its space freed? Seen
// with lsof (macOS has no /proc/self/maps) and statfs.
func TestMmapAfterDelete(t *testing.T) {
	const size = 256 << 20
	cfg := testConfig(t)
	data := makeTorrent(t, cfg.DownloadDir, "Grande", 1<<20, map[string]int{"": size})
	hs := mustHashes(t, data)
	e := newEngine(t, cfg)
	e.Add(context.Background(), download.AddOptions{Files: []download.TorrentFile{{Data: data}}})
	waitFor(t, e, hs.V1, 60*time.Second, func(tor download.Torrent) bool { return tor.Progress == 1 && tor.State != download.StateSettling })
	// A leecher reads it all, so the seeder maps it.
	l := newEngine(t, testConfig(t))
	l.Add(context.Background(), download.AddOptions{URLs: []string{magnetTo(hs.V1, "Grande", peerAddr(t, e))}})
	waitFor(t, l, hs.V1, 120*time.Second, func(tor download.Torrent) bool { return tor.Progress == 1 })
	path := filepath.Join(cfg.DownloadDir, "Grande")
	t.Logf("file I/O: %q", os.Getenv("TORRENT_STORAGE_DEFAULT_FILE_IO"))
	t.Logf("before Delete: mapped %v", mapped(t, path))
	free0 := free(t, cfg.DownloadDir)
	if err := e.Delete(context.Background(), hs.V1, true); err != nil {
		t.Fatal(err)
	}
	time.Sleep(500 * time.Millisecond)
	_, statErr := os.Stat(path)
	t.Logf("after Delete: file on disk: %v; still mapped: %v; free space +%d MiB (file %d MiB)",
		statErr == nil, mapped(t, path), (free(t, cfg.DownloadDir)-free0)>>20, size>>20)
}

func mapped(t *testing.T, path string) bool {
	out, err := exec.Command("lsof", "-n", "-p", strconv.Itoa(os.Getpid())).Output()
	if err != nil {
		t.Logf("lsof: %v", err)
	}
	real, _ := filepath.EvalSymlinks(filepath.Dir(path))
	return strings.Contains(string(out), filepath.Base(path)) && (strings.Contains(string(out), path) || strings.Contains(string(out), real))
}

func free(t *testing.T, dir string) int64 {
	var st syscall.Statfs_t
	if err := syscall.Statfs(dir, &st); err != nil {
		t.Fatal(err)
	}
	return int64(st.Bavail) * int64(st.Bsize)
}
