package embedded

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/anacrolix/torrent/metainfo"
	"github.com/anacrolix/torrent/storage"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/indexer"
)

// emptyAndOne is the metadata of a torrent with a file of length 0 at
// empty and one of 1 byte (so that its single piece is not empty).
func emptyAndOne(name string, empty []string) metainfo.Info {
	return metainfo.Info{Name: name, PieceLength: 16 << 10, Pieces: make([]byte, 20), Files: []metainfo.FileInfo{
		{Length: 0, Path: empty}, {Length: 1, Path: []string{"ok.nfo"}}}}
}

// anotherTorrentsFile writes a file with data under dir, as another torrent
// (and the library, by its hard link) has it.
func anotherTorrentsFile(t *testing.T, dir string, rel ...string) string {
	t.Helper()
	p := filepath.Join(append([]string{dir}, rel...)...)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("another torrent's film"), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func intact(t *testing.T, p string) {
	t.Helper()
	if b, err := os.ReadFile(p); err != nil || string(b) != "another torrent's film" {
		t.Errorf("%s = %q, %v: want the other torrent's data intact", p, b, err)
	}
}

// A magnet whose metadata, from the peers, have a file of length 0 that
// would empty another torrent's file (opus-5 of 17 November): the storage
// refuses them before the library creates that file, so the file is
// intact; the torrent is in error (invalid) with no peer, its metadata not
// kept, and removed with its files it deletes nothing. The refusal goes
// with it. Three shapes: a path out of its folder ("X/../Y/f"), no name
// (the storage writes in DOWNLOAD_DIR itself), and a valid path where a
// torrent of the same name has a file with data.
func TestMagnetWithAnEmptyFileKeepsAnotherTorrentsFile(t *testing.T) {
	for _, c := range []struct {
		name  string
		info  metainfo.Info
		other []string // under DOWNLOAD_DIR
		warn  string
	}{
		{"out of its folder", emptyAndOne("Film", []string{"X", "..", "Y", "f.mkv"}), []string{"Film", "Y", "f.mkv"},
			"embedded: torrent refused: its files would go outside its folder"},
		{"no name", emptyAndOne("", []string{"Y", "f.mkv"}), []string{"Y", "f.mkv"},
			"embedded: torrent refused: its files would go outside its folder"},
		{"same name as another", emptyAndOne("Y", []string{"f.mkv"}), []string{"Y", "f.mkv"},
			"embedded: torrent refused: a file of length 0 of it has another torrent's data"},
	} {
		t.Run(c.name, func(t *testing.T) {
			addr, hash := librarySeeder(t, c.info)
			cfg := testConfig(t)
			other := anotherTorrentsFile(t, cfg.DownloadDir, c.other...)
			rec := recordLog(t)
			e := newEngine(t, cfg)
			ctx := context.Background()
			if err := e.Add(ctx, download.AddOptions{URLs: []string{magnetTo(hash, c.info.Name, addr)}}); err != nil {
				t.Fatal(err)
			}
			got := waitFor(t, e, hash, 20*time.Second, func(tor download.Torrent) bool { return tor.State == download.StateError })
			if got.Detail != "invalid torrent" || !got.Invalid {
				t.Errorf("state = %s %q, want error, invalid torrent (Invalid)", got.State, got.Detail)
			}
			waitWarn(t, rec, c.warn)
			intact(t, other)
			for name, act := range map[string]func(context.Context, string) error{"resume": e.Resume, "recheck": e.Recheck} {
				if err := act(ctx, hash); !errors.Is(err, download.ErrUnsafePaths) {
					t.Errorf("%s = %v, want refused", name, err)
				}
			}
			en, _ := e.findAny(hash)
			if n := en.t.Stats().ActivePeers; n != 0 {
				t.Errorf("%d peers, want none", n)
			}
			e.save()
			if rows, _ := cfg.DB.EngineTorrents(ctx); len(rows) != 1 || rows[0].Metainfo != nil {
				t.Errorf("rows = %+v, want its magnet only, no metadata kept", rows)
			}
			if n := e.guard.refusedCount(); n != 1 {
				t.Errorf("%d refusals kept, want 1", n)
			}
			if err := e.Delete(ctx, hash, true); err != nil {
				t.Fatal(err)
			}
			intact(t, other)
			if n := e.guard.refusedCount(); n != 0 {
				t.Errorf("%d refusals kept after the removal, want none", n)
			}
		})
	}
}

// The same as a .torrent: refused at the add with ErrUnsafePaths (so the
// release is discarded), never in the engine, the other file intact.
func TestDotTorrentWithAnEmptyFileOfAnotherTorrentIsRefused(t *testing.T) {
	t.Parallel()
	cfg := testConfig(t)
	other := anotherTorrentsFile(t, cfg.DownloadDir, "Folder", `Extras\Making of.mkv`)
	e := newEngine(t, cfg)
	data := makeTorrent(t, t.TempDir(), "Folder", 64<<10, map[string]int{"film.mkv": 100 << 10, `Extras\Making of.mkv`: 0})
	err := e.Add(context.Background(), download.AddOptions{Files: []download.TorrentFile{{Data: data}}})
	if !errors.Is(err, download.ErrUnsafePaths) || !errors.Is(err, download.ErrRejected) {
		t.Fatalf("add = %v, want refused for unsafe paths", err)
	}
	intact(t, other)
	if ts, _ := e.ListAll(context.Background()); len(ts) != 0 {
		t.Errorf("torrents = %+v, want none", ts)
	}
	if rows, _ := cfg.DB.EngineTorrents(context.Background()); len(rows) != 0 {
		t.Errorf("rows = %+v, want none", rows)
	}
	if n := e.guard.refusedCount(); n != 0 {
		t.Errorf("%d refusals kept, want none", n)
	}
}

// A .torrent with a file of length 0 added on an empty folder: that file,
// which the storage creates when it opens the torrent, is not data that
// were there (dataBefore), so its first check is not a settling.
func TestEmptyFileIsNotDataBefore(t *testing.T) {
	t.Parallel()
	cfg := testConfig(t)
	e := newEngine(t, cfg)
	data := makeTorrent(t, t.TempDir(), "Folder", 64<<10, map[string]int{"film.mkv": 100 << 10, "empty.txt": 0})
	if err := e.Add(context.Background(), download.AddOptions{Files: []download.TorrentFile{{Data: data}}}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(cfg.DownloadDir, "Folder", "empty.txt")); err != nil {
		t.Fatalf("the empty file not created by the storage: %v", err)
	}
	en, err := e.findAny(mustHashes(t, data).V1)
	if err != nil {
		t.Fatal(err)
	}
	e.mu.Lock()
	before := en.dataBefore
	e.mu.Unlock()
	if before {
		t.Error("dataBefore with only the empty file on the disk")
	}
}

// countingStore is a storage that counts its openings.
type countingStore struct{ opened int }

func (c *countingStore) OpenTorrent(context.Context, *metainfo.Info, metainfo.Hash) (storage.TorrentImpl, error) {
	c.opened++
	return storage.TorrentImpl{}, nil
}
func (c *countingStore) Close() error { return nil }

// The check of guardedStore: a refusal never reaches the storage and is
// kept by hash until forgotten; an empty file already there, or a file of
// length 0 not there, goes through; a link to a file with data does not.
func TestGuardedStore(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "Y", "dir"), 0o755); err != nil {
		t.Fatal(err)
	}
	full := anotherTorrentsFile(t, root, "full.mkv")
	if err := os.WriteFile(filepath.Join(root, "Y", "empty"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(full, filepath.Join(root, "Y", "link")); err != nil {
		t.Fatal(err)
	}
	inner := &countingStore{}
	gs := newGuardedStore(inner, root, storagePath)
	ih := metainfo.NewHashFromHex("0123456789abcdef0123456789abcdef01234567")
	hs := indexer.Hashes{V1: ih.HexString()}
	for _, c := range []struct {
		name string
		info metainfo.Info
		ok   bool
	}{
		{"valid, nothing there", emptyAndOne("Y", []string{"new"}), true},
		{"empty file there", emptyAndOne("Y", []string{"empty"}), true},
		{"out of its folder", emptyAndOne("Y", []string{"..", "full.mkv"}), false},
		{"file with data there", emptyAndOne("", []string{"full.mkv"}), false},
		{"link to a file with data", emptyAndOne("Y", []string{"link"}), false},
		{"a folder there", emptyAndOne("Y", []string{"dir"}), false},
	} {
		t.Run(c.name, func(t *testing.T) {
			gs.forget(hs)
			was := inner.opened
			info := c.info
			_, err := gs.OpenTorrent(context.Background(), &info, ih)
			refused, _ := gs.refusal(hs)
			switch {
			case c.ok && (err != nil || inner.opened != was+1 || refused != nil):
				t.Errorf("err %v, opened %d, refusal %v: want opened", err, inner.opened-was, refused)
			case !c.ok && (!errors.Is(err, download.ErrUnsafePaths) || inner.opened != was || refused == nil):
				t.Errorf("err %v, opened %d, refusal %v: want refused, not opened", err, inner.opened-was, refused)
			}
		})
	}
	gs.forget(hs)
	if n := gs.refusedCount(); n != 0 {
		t.Errorf("%d refusals after forget, want none", n)
	}
	if b, _ := os.ReadFile(full); string(b) != "another torrent's film" {
		t.Errorf("the file with data = %q", b)
	}
}

// The places of guardedStore: a second torrent in the place of another is
// refused with ErrFilesTaken and not opened; a place being removed lets a
// new one through; a forgotten or let go place too.
func TestGuardedStorePlaces(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	inner := &countingStore{}
	gs := newGuardedStore(inner, root, storagePath)
	a := metainfo.NewHashFromHex("0123456789abcdef0123456789abcdef01234567")
	b := metainfo.NewHashFromHex("89abcdef0123456789abcdef0123456789abcdef")
	ha, hb := indexer.Hashes{V1: a.HexString()}, indexer.Hashes{V1: b.HexString()}
	open := func(ih metainfo.Hash, name string) error {
		info := emptyAndOne(name, []string{"f"})
		_, err := gs.OpenTorrent(context.Background(), &info, ih)
		return err
	}
	if err := open(a, "Y"); err != nil {
		t.Fatal(err)
	}
	was := inner.opened
	if err := open(b, "Y"); !errors.Is(err, download.ErrFilesTaken) || errors.Is(err, download.ErrUnsafePaths) || inner.opened != was {
		t.Fatalf("second in the same place = %v, opened %d; want ErrFilesTaken, not opened", err, inner.opened-was)
	}
	if refused, _ := gs.refusal(hb); !errors.Is(refused, download.ErrFilesTaken) {
		t.Errorf("refusal kept = %v", refused)
	}
	if err := open(b, "Z"); err != nil {
		t.Errorf("another place = %v", err)
	}
	gs.forget(hb)
	gs.removing(ha)
	if err := open(b, "Y"); err != nil {
		t.Errorf("in a place being removed = %v, want through", err)
	}
	gs.forget(ha)
	gs.forget(hb)
	if n := gs.claimCount(); n != 0 {
		t.Errorf("%d places after forget, want none", n)
	}
}
