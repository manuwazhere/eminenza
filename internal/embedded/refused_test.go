package embedded

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/download"
)

// A magnet refused when its metadata came stays refused after a restart
// (c, D3; first review of 17 November, opus-4, notes 1 and 2): its row is
// marked, and at the start it is invalid at once, without asking for its
// metadata again (its seeder gone, it would wait for them for ever), and
// out of the queue, so another download takes the only place at once.
// Before c the refusal was in memory only: after a restart the magnet
// waited for its metadata, held the place, and showed no refusal.
func TestRefusedMagnetStaysRefusedAfterARestart(t *testing.T) {
	t.Parallel()
	info := v1Files("Film", []string{"X", "..", "Y", "f"}, []string{"ok.nfo"})
	addr, hash, stop := stoppableLibrarySeeder(t, info)
	cfg := testConfig(t)
	cfg.MaxActive = 1
	ctx := context.Background()
	e := open(t, cfg)
	if err := e.Add(ctx, download.AddOptions{URLs: []string{magnetTo(hash, "Film", addr)}}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, e, hash, 20*time.Second, func(tor download.Torrent) bool { return tor.Invalid })
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	if rows, err := cfg.DB.EngineTorrents(ctx); err != nil || len(rows) != 1 || !rows[0].Invalid || rows[0].Metainfo != nil {
		t.Fatalf("rows = %+v (%v), want the magnet marked invalid, no metadata kept", rows, err)
	}
	stop()

	e = open(t, cfg)
	got, err := e.Get(ctx, hash)
	if err != nil {
		t.Fatal(err)
	}
	if !got.Invalid || got.State != download.StateError || got.Detail != "invalid torrent" {
		t.Errorf("after the restart: %s %q, Invalid %v; want error, invalid torrent, at once", got.State, got.Detail, got.Invalid)
	}
	data := makeTorrent(t, t.TempDir(), "Altro", 64<<10, map[string]int{"": 1 << 20})
	other := mustHashes(t, data).Primary()
	if err := e.Add(ctx, download.AddOptions{Files: []download.TorrentFile{{Data: data}}}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, e, other, 5*time.Second, func(tor download.Torrent) bool { return tor.Detail == "downloading" })
	if got, _ := e.Get(ctx, hash); !got.Invalid {
		t.Errorf("later: %s %q, want still invalid", got.State, got.Detail)
	}
}

// A magnet refused for a file of length 0 that another torrent has
// (errEmptyFileInUse) is not marked in its row (D8; review of c, message
// 044, finding 4a): the refusal depends on the disk. Once the other
// torrent's file is gone (removed with its files, here by hand), a restart
// judges the metadata again, and the torrent goes on: never «invalid
// torrent» from the row.
func TestEmptyFileRefusalIsJudgedAgainAfterARestart(t *testing.T) {
	t.Parallel()
	info := emptyAndOne("Y", []string{"f.mkv"})
	addr, hash := librarySeeder(t, info)
	cfg := testConfig(t)
	other := anotherTorrentsFile(t, cfg.DownloadDir, "Y", "f.mkv")
	ctx := context.Background()
	e := open(t, cfg)
	if err := e.Add(ctx, download.AddOptions{URLs: []string{magnetTo(hash, "Y", addr)}}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, e, hash, 20*time.Second, func(tor download.Torrent) bool { return tor.Invalid })
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	if rows, err := cfg.DB.EngineTorrents(ctx); err != nil || len(rows) != 1 || rows[0].Invalid {
		t.Fatalf("rows = %+v (%v), want the magnet not marked invalid", rows, err)
	}
	intact(t, other)
	if err := os.Remove(other); err != nil {
		t.Fatal(err)
	}

	e = open(t, cfg)
	if got, err := e.Get(ctx, hash); err != nil || got.Invalid || got.Detail == "invalid torrent" {
		t.Fatalf("after the restart: %+v, %v; want not invalid", got, err)
	}
	got := waitFor(t, e, hash, 20*time.Second, func(tor download.Torrent) bool { return tor.Detail == "downloading" })
	if got.Invalid {
		t.Errorf("later: %s %q, Invalid; want it judged again and going on", got.State, got.Detail)
	}
}
