package embedded

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/anacrolix/torrent/bencode"
	"github.com/anacrolix/torrent/metainfo"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/store"
)

// v2Only is a .torrent of BitTorrent v2 only: a file tree, no v1 pieces.
// Its info is written as a plain map: metainfo.Info would marshal the tree
// by value, without its own encoding.
func v2Only(t *testing.T, name string) []byte {
	t.Helper()
	ib, err := bencode.Marshal(map[string]any{
		"name": name, "piece length": 16 << 10, "meta version": 2,
		"file tree": map[string]any{"film.mkv": map[string]any{"": map[string]any{"length": 1000, "pieces root": string(make([]byte, 32))}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	var b bytes.Buffer
	if err := (&metainfo.MetaInfo{InfoBytes: ib}).Write(&b); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// A torrent of BitTorrent v2 only (a magnet with btmh and no btih, a
// .torrent with no v1 pieces) is refused at the add, whatever the role,
// with ErrUnsupported and ErrRejected: before, the library panicked on it
// (no v1 hash) after its row was kept, and every start fell again. No row,
// no file, and the engine goes on.
func TestAddRefusesV2Only(t *testing.T) {
	t.Parallel()
	cfg := testConfig(t)
	e := newEngine(t, cfg)
	ctx := context.Background()
	magnet := "magnet:?xt=urn:btmh:1220" + "caf1e1c30e81cb361b9ee167c4aa64228a7fa4fa9f6105232b28ad099f3a302e" + "&dn=Film"
	data := v2Only(t, "Film")
	for _, opts := range []download.AddOptions{
		{URLs: []string{magnet}},
		{Files: []download.TorrentFile{{Name: "film.torrent", Data: data}}},
	} {
		for _, add := range []func(context.Context, download.AddOptions) error{e.Add, e.AddManual} {
			if err := add(ctx, opts); !errors.Is(err, download.ErrUnsupported) || !errors.Is(err, download.ErrRejected) {
				t.Errorf("add of %+v = %v, want refused as not supported", opts.URLs, err)
			}
		}
	}
	if rows, err := cfg.DB.EngineTorrents(ctx); err != nil || len(rows) != 0 {
		t.Errorf("rows = %+v, %v; want none", rows, err)
	}
	if ts, err := e.ListAll(ctx); err != nil || len(ts) != 0 {
		t.Errorf("torrents = %+v, %v; want none", ts, err)
	}
	if got := filesUnder(t, cfg.DownloadDir); len(got) != 0 {
		t.Errorf("files written: %v", got)
	}
	// A hybrid torrent (v1 and v2) still goes in.
	if err := e.Add(ctx, download.AddOptions{URLs: []string{"magnet:?xt=urn:btih:" + "0123456789abcdef0123456789abcdef01234567" +
		"&xt=urn:btmh:1220" + "caf1e1c30e81cb361b9ee167c4aa64228a7fa4fa9f6105232b28ad099f3a302e"}}); err != nil {
		t.Errorf("hybrid magnet: %v", err)
	}
}

// A row of v2 only in the database (kept by a binary from before the
// refusal, which then fell) is not added again at the start: it goes, with
// a WARN, the engine starts, and no file is touched, not even of a retiring
// one.
func TestRestoreDropsV2Only(t *testing.T) {
	cfg := testConfig(t)
	ctx := context.Background()
	data := v2Only(t, "Film")
	hs, err := indexer.TorrentHashes(data)
	if err != nil || hs.V1 != "" || hs.V2 == "" {
		t.Fatalf("hashes = %+v, %v; want v2 only", hs, err)
	}
	magnet := "magnet:?xt=urn:btmh:1220" + "caf1e1c30e81cb361b9ee167c4aa64228a7fa4fa9f6105232b28ad099f3a302e"
	mh, err := indexer.MagnetHashes(magnet)
	if err != nil {
		t.Fatal(err)
	}
	keep := filepath.Join(cfg.DownloadDir, "Film", "film.mkv")
	if err := os.MkdirAll(filepath.Dir(keep), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keep, make([]byte, 1000), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, r := range []store.EngineTorrent{
		{Hash: hs.Primary(), V2: hs.V2, Role: string(Retiring), Metainfo: data, ContentPath: filepath.Join(cfg.DownloadDir, "Film"), AddedAt: time.Now()},
		{Hash: mh.Primary(), V2: mh.V2, Role: string(Managed), Magnet: magnet, AddedAt: time.Now()},
	} {
		if err := cfg.DB.AddEngineTorrent(ctx, r); err != nil {
			t.Fatal(err)
		}
	}
	rec := recordLog(t)
	e := newEngine(t, cfg)
	if ts, _ := e.ListAll(ctx); len(ts) != 0 {
		t.Errorf("torrents = %+v, want none", ts)
	}
	if rows, _ := cfg.DB.EngineTorrents(ctx); len(rows) != 0 {
		t.Errorf("rows = %+v, want none", rows)
	}
	waitWarn(t, rec, "embedded: torrent of the database not supported (BitTorrent v2 only): removed from the database, files left")
	if _, err := os.Stat(keep); err != nil {
		t.Errorf("the file of the retiring torrent went: %v", err)
	}
}
