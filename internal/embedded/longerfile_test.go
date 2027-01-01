package embedded

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/download"
)

// v1.66 (#1330): a file longer than the torrent's does not make its last
// piece complete, and a write of that piece cuts the file to the torrent's
// length. Recheck of a torrent judged whose file was made longer from outside
// only reads: the last piece is not complete any more and the file keeps its
// length (nothing writes without a peer that sends the piece). A file not
// judged never gets here: checkForeign puts one of another size in conflict
// before any piece is asked for (TestNothingAskedNorWrittenBeforeTheJudgement).
func TestRecheckOfALongerFileOnlyReads(t *testing.T) {
	cfg := testConfig(t)
	ctx := context.Background()
	e := open(t, cfg)
	const size = 1<<20 + 1000
	_, hs := completeIn(t, e, cfg, "Y", map[string]int{"film.mkv": size})
	p := filepath.Join(cfg.DownloadDir, "Y", "film.mkv")
	f, err := os.OpenFile(p, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Write(make([]byte, 5000)); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	if err := e.Recheck(ctx, hs.V1); err != nil {
		t.Fatal(err)
	}
	// The check ends with the last piece not complete: the progress is
	// below 1 and no check is on. The file is looked at after that.
	waitFor(t, e, hs.V1, 20*time.Second, func(tor download.Torrent) bool {
		return !tor.Checking && tor.State != download.StateSettling && tor.Progress < 1
	})
	if fi, err := os.Stat(p); err != nil || fi.Size() != size+5000 {
		t.Errorf("file after the check: %v, %v; want its length %d, unchanged", fi, err, size+5000)
	}
}
