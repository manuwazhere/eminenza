package embedded

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/bencode"
	"github.com/anacrolix/torrent/metainfo"
	"github.com/anacrolix/torrent/storage"

	"github.com/manuwazhere/eminenza/internal/download"
)

// metaStore is a storage that only gives the metadata: no piece is ever
// complete, no data is kept, and it takes any paths, as the file storage
// of the library does not.
type metaStore struct{}

func (metaStore) OpenTorrent(context.Context, *metainfo.Info, metainfo.Hash) (storage.TorrentImpl, error) {
	return storage.TorrentImpl{
		Piece: func(metainfo.Piece) storage.PieceImpl { return metaPiece{} },
		Close: func() error { return nil },
	}, nil
}

func (metaStore) Close() error { return nil }

type metaPiece struct{}

func (metaPiece) ReadAt([]byte, int64) (int, error)      { return 0, errors.New("no data") }
func (metaPiece) WriteAt(p []byte, _ int64) (int, error) { return len(p), nil }
func (metaPiece) MarkComplete() error                    { return nil }
func (metaPiece) MarkNotComplete() error                 { return nil }
func (metaPiece) Completion() storage.Completion         { return storage.Completion{Ok: true} }

// metadataSeeder is a client of the library alone, on loopback, that gives
// the metadata of info to whoever asks, whatever its paths.
func metadataSeeder(t *testing.T, info metainfo.Info) (addr string, hash string) {
	t.Helper()
	cfg := torrent.NewDefaultClientConfig()
	cfg.DataDir = t.TempDir()
	cfg.DefaultStorage = metaStore{}
	cfg.ListenHost = torrent.LoopbackListenHost
	cfg.ListenPort = 0
	cfg.Seed = true
	cfg.NoDHT, cfg.DisableTrackers, cfg.DisablePEX, cfg.DisableWebseeds = true, true, true, true
	cfg.NoDefaultPortForwarding, cfg.DisableWebtorrent, cfg.DisableIPv6, cfg.DisableUTP = true, true, true, true
	cl, err := torrent.NewClient(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cl.Close() })
	ib, err := bencode.Marshal(info)
	if err != nil {
		t.Fatal(err)
	}
	mi := &metainfo.MetaInfo{InfoBytes: ib}
	tt, err := cl.AddTorrent(mi)
	if err != nil {
		t.Fatal(err)
	}
	tt.DownloadAll() // with nothing wanted it takes no connection
	for _, a := range cl.ListenAddrs() {
		if a.Network() == "tcp" {
			addr = a.String()
		}
	}
	return addr, mi.HashInfoBytes().HexString()
}

// A magnet whose metadata have two files at one place (a file and the
// folder of another): in error as an invalid torrent, its release
// discarded by the monitor, nothing written; not a torrent that waits for
// its metadata for ever while the library's storage refuses them.
func TestMagnetWithFilesAtOnePlaceInError(t *testing.T) {
	info := v1Files("Film", []string{"a"}, []string{"a", "b"})
	addr, hash := metadataSeeder(t, info)
	cfg := testConfig(t)
	rec := recordLog(t)
	e := newEngine(t, cfg)
	if err := e.Add(context.Background(), download.AddOptions{URLs: []string{magnetTo(hash, "Film", addr)}}); err != nil {
		t.Fatal(err)
	}
	got := waitFor(t, e, hash, 20*time.Second, func(tor download.Torrent) bool { return tor.State == download.StateError })
	if got.Detail != "invalid torrent" || !got.Invalid {
		t.Errorf("state = %s %q, want error, invalid torrent (Invalid)", got.State, got.Detail)
	}
	waitWarn(t, rec, "embedded: torrent refused: two of its files would be at the same place")
	if files := filesUnder(t, cfg.DownloadDir); len(files) != 0 {
		t.Errorf("files written: %v", files)
	}
}

// linkOut puts, where the file Film/a of a torrent goes, a symbolic link to
// a file out of DOWNLOAD_DIR, and returns that file.
func linkOut(t *testing.T, cfg Config) string {
	t.Helper()
	outside := filepath.Join(t.TempDir(), "elsewhere.mkv")
	if err := os.WriteFile(outside, []byte("not the torrent's"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(cfg.DownloadDir, "Film"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(cfg.DownloadDir, "Film", "a")); err != nil {
		t.Fatal(err)
	}
	return outside
}

func outsideUntouched(t *testing.T, outside string) {
	t.Helper()
	if b, err := os.ReadFile(outside); err != nil || string(b) != "not the torrent's" {
		t.Errorf("the file out of the downloads = %q, %v; want untouched", b, err)
	}
}

// A .torrent with a file where a symbolic link out of DOWNLOAD_DIR is
// (refused by the library's storage, v1.63.0): not added, as a conflict (a
// send that failed, not a refusal of the torrent); no row, the file out of
// the downloads untouched.
func TestDotTorrentWithALinkOutIsAConflict(t *testing.T) {
	t.Parallel()
	cfg := testConfig(t)
	outside := linkOut(t, cfg)
	e := newEngine(t, cfg)
	ctx := context.Background()
	data := dotTorrent(t, v1Files("Film", []string{"a"}))
	err := e.Add(ctx, download.AddOptions{Files: []download.TorrentFile{{Name: "x.torrent", Data: data}}})
	if !errors.Is(err, download.ErrFilesTaken) || errors.Is(err, download.ErrRejected) {
		t.Errorf("add = %v, want a conflict (ErrFilesTaken, not ErrRejected)", err)
	}
	if rows, err := cfg.DB.EngineTorrents(ctx); err != nil || len(rows) != 0 {
		t.Errorf("rows = %+v, %v; want none", rows, err)
	}
	outsideUntouched(t, outside)
}

// A magnet whose file goes where a symbolic link out of DOWNLOAD_DIR is: in
// conflict (refused by the library's storage, the refusal kept), not
// waiting for its metadata for ever; the file out of the downloads
// untouched.
func TestMagnetWithALinkOutIsAConflict(t *testing.T) {
	t.Parallel()
	info := v1Files("Film", []string{"a"})
	addr, hash := metadataSeeder(t, info)
	cfg := testConfig(t)
	outside := linkOut(t, cfg)
	e := newEngine(t, cfg)
	if err := e.Add(context.Background(), download.AddOptions{URLs: []string{magnetTo(hash, "Film", addr)}}); err != nil {
		t.Fatal(err)
	}
	inConflict(t, e, hash)
	outsideUntouched(t, outside)
}
