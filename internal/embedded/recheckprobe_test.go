//go:build spikeprobe

package embedded

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/download"
)

// TestProbeRecheckAfterACopy reproduces what was seen on 20 November (HEAD
// 2fcadcc): a torrent added with nothing on the disk, its file then copied
// by hand where it goes, with the right contents, and «Ricontrolla» (twice
// in a row) does not see it: 0-19% complete, another value at every run.
// checkForeign at the add, with the same file there before, finds it whole.
// A probe, not a test: it logs what it sees and fails when the file is not
// recognised, to be run by hand with -tags spikeprobe.
//
// Explained on 21 November (NOTES): the probe wrote the file while the
// first check of the library was still on, and the tests then ran with the
// mmap storage of the library, which keeps the mapping of a file with the
// length it had when first read. Now it waits for the first check, and the
// engine runs with classic (DisableMmap, engine.go); with
// TORRENT_STORAGE_DEFAULT_FILE_IO=mmap explicit it shows mmap still right
// once the copy is done first. The cases of a file changed after a read
// are tests: recheckfiles_test.go.
func TestProbeRecheckAfterACopy(t *testing.T) {
	cfg := testConfig(t)
	made := t.TempDir()
	data := makeTorrent(t, made, "Film", 64<<10, map[string]int{"": 1 << 20})
	e := newEngine(t, cfg)
	ctx := context.Background()
	if err := e.Add(ctx, download.AddOptions{Files: []download.TorrentFile{{Data: data}}}); err != nil {
		t.Fatal(err)
	}
	hash := mustHashes(t, data).V1
	// The first check over before the copy: settled(…, 0) returned at
	// once (the progress is 0 before it too), and a piece hashed during
	// the copy read the file half written; with mmap the library kept that
	// mapping, and every check after read it short.
	en, err := e.findAny(hash)
	if err != nil {
		t.Fatal(err)
	}
	firstCheckOver(t, e, hash, en.t)
	src, err := os.ReadFile(filepath.Join(made, "Film"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cfg.DownloadDir, "Film"), src, 0o644); err != nil {
		t.Fatal(err)
	}
	var got download.Torrent
	for i := 1; i <= 2; i++ {
		if err := e.Recheck(ctx, hash); err != nil {
			t.Fatal(err)
		}
		time.Sleep(50 * time.Millisecond)
		waitFor(t, e, hash, 20*time.Second, func(tor download.Torrent) bool { return !tor.Checking })
		time.Sleep(2 * time.Second) // the marks of the pieces, after the check
		got, _ = e.Get(ctx, hash)
		t.Logf("after «Ricontrolla» %d: progress %.4f, %v %s", i, got.Progress, got.State, got.Detail)
	}
	if got.Progress != 1 {
		t.Errorf("the file copied by hand is not recognised: progress %.4f, want 1", got.Progress)
	}
}
