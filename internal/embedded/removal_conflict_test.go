package embedded

import (
	"context"
	"errors"
	"testing"

	"github.com/manuwazhere/eminenza/internal/download"
)

// A torrent in conflict removed «with its files», stopped just after the
// mark of its row (a crash): the files in its place are not its own, and the
// next start, which completes the removal from the mark alone, leaves them
// (outcome 509, finding 2).
func TestRemovalOfAConflictCutHalfwayLeavesTheFiles(t *testing.T) {
	cfg := testConfig(t)
	data := makeTorrent(t, t.TempDir(), "Y", 64<<10, map[string]int{"film.mkv": 1 << 20})
	lib, before, fi := otherContents(t, cfg, "Y", 1<<20)
	hash, ctx := mustHashes(t, data).V1, context.Background()
	e := open(t, cfg)
	if err := e.Add(ctx, download.AddOptions{Files: []download.TorrentFile{{Data: data}}}); err != nil {
		t.Fatal(err)
	}
	inConflict(t, e, hash)
	old := testCrashInRemove
	testCrashInRemove = func(stage string) bool { return stage == "marked" }
	err := e.Delete(ctx, hash, true)
	testCrashInRemove = old
	if !errors.Is(err, errTestCrash) {
		t.Fatalf("Delete = %v, want the stop", err)
	}
	if rows, _ := cfg.DB.EngineTorrents(ctx); len(rows) != 1 || rows[0].Removing != 1 {
		t.Errorf("rows after the stop = %+v, want the row marked without the files (1)", rows)
	}
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	e = open(t, cfg)
	if ts, _ := e.ListAll(ctx); len(ts) != 0 {
		t.Errorf("torrents after the start = %+v, want none", ts)
	}
	untouched(t, cfg.DownloadDir+"/Y/film.mkv", before, fi)
	untouched(t, lib, before, fi)
}
