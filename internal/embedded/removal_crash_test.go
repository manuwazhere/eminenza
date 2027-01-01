package embedded

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/store"
)

// A removal with the files stopped halfway (a crash after the mark of the
// row, after the drop, after the files): at the next start the torrent is
// not added again, its files and its row go, and the totals of all time do
// not change. A removal without the files stopped after the mark: the
// torrent goes at the start and its files stay.
func TestRemovalCutHalfwayIsCompletedAtTheStart(t *testing.T) {
	for _, c := range []struct {
		stage string
		files bool
	}{{"marked", true}, {"dropped", true}, {"files", true}, {"marked", false}} {
		t.Run(c.stage, func(t *testing.T) {
			cfg := testConfig(t)
			data := makeTorrent(t, cfg.DownloadDir, "Film", 64<<10, map[string]int{"film.mkv": 1 << 20, "extra/info.nfo": 100})
			ctx := context.Background()
			e := open(t, cfg)
			if err := e.Add(ctx, download.AddOptions{Files: []download.TorrentFile{{Data: data}}}); err != nil {
				t.Fatal(err)
			}
			hash := mustHashes(t, data).V1
			settled(t, e, hash, 1)
			if err := e.save(); err != nil {
				t.Fatal(err)
			}
			totals, err := cfg.DB.EngineTotals(ctx)
			if err != nil {
				t.Fatal(err)
			}
			old := testCrashInRemove
			testCrashInRemove = func(stage string) bool { return stage == c.stage }
			err = e.Delete(ctx, hash, c.files)
			testCrashInRemove = old
			if !errors.Is(err, errTestCrash) {
				t.Fatalf("Delete = %v, want the stop", err)
			}
			if rows, _ := cfg.DB.EngineTorrents(ctx); len(rows) != 1 || rows[0].Removing != map[bool]int{true: 2, false: 1}[c.files] {
				t.Fatalf("rows after the stop = %+v, want the row marked", rows)
			}
			if err := e.Close(); err != nil {
				t.Fatal(err)
			}

			e = open(t, cfg)
			if ts, _ := e.ListAll(ctx); len(ts) != 0 {
				t.Errorf("torrents after the start = %+v, want none", ts)
			}
			if rows, _ := cfg.DB.EngineTorrents(ctx); len(rows) != 0 {
				t.Errorf("rows after the start = %+v, want none", rows)
			}
			_, statErr := os.Stat(filepath.Join(cfg.DownloadDir, "Film", "film.mkv"))
			if c.files && !os.IsNotExist(statErr) {
				t.Errorf("the file after the start: %v, want it gone", statErr)
			}
			if !c.files && statErr != nil {
				t.Errorf("the file after the start: %v, want it kept", statErr)
			}
			if c.files {
				if _, err := os.Stat(filepath.Join(cfg.DownloadDir, "Film")); !os.IsNotExist(err) {
					t.Errorf("the folder after the start: %v, want it gone", err)
				}
			}
			if after, _ := cfg.DB.EngineTotals(ctx); after != totals {
				t.Errorf("totals = %+v, want %+v", after, totals)
			}
		})
	}
}

// A mark that cannot be saved: nothing is done, the torrent stays and
// answers.
func TestRemovalNotMarkedDoesNothing(t *testing.T) {
	t.Parallel()
	cfg := testConfig(t)
	data := makeTorrent(t, cfg.DownloadDir, "Film", 64<<10, map[string]int{"": 1 << 20})
	e := newEngine(t, cfg)
	ctx := context.Background()
	if err := e.Add(ctx, download.AddOptions{Files: []download.TorrentFile{{Data: data}}}); err != nil {
		t.Fatal(err)
	}
	hash := mustHashes(t, data).V1
	settled(t, e, hash, 1)
	if err := cfg.DB.DeleteEngineTorrent(ctx, hash, store.EngineMoved{}); err != nil { // the row gone: the mark finds none
		t.Fatal(err)
	}
	if err := e.Delete(ctx, hash, true); err == nil {
		t.Fatal("Delete with no row to mark: nil, want an error")
	}
	if _, err := e.Get(ctx, hash); err != nil {
		t.Errorf("after = %v, want the torrent still there", err)
	}
	if _, err := os.Stat(filepath.Join(cfg.DownloadDir, "Film")); err != nil {
		t.Errorf("the file went: %v", err)
	}
}
