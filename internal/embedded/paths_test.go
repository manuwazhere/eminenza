package embedded

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	g "github.com/anacrolix/generics"
	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/bencode"
	"github.com/anacrolix/torrent/metainfo"
	"github.com/anacrolix/torrent/storage"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/store"
)

func v1Files(name string, paths ...[]string) metainfo.Info {
	info := metainfo.Info{Name: name, PieceLength: 16 << 10, Pieces: make([]byte, 20)}
	for _, p := range paths {
		info.Files = append(info.Files, metainfo.FileInfo{Length: 1000, Path: p})
	}
	return info
}

func TestValidPaths(t *testing.T) {
	t.Parallel()
	single := metainfo.Info{Name: "film.mkv", PieceLength: 16 << 10, Pieces: make([]byte, 20), Length: 1000}
	utf8 := v1Files("Film", []string{"a"})
	utf8.Files[0].PathUtf8 = []string{"..", "a"}
	nameUtf8 := v1Files("Film", []string{"a"})
	nameUtf8.NameUtf8 = ".."
	v2 := func(tree map[string]metainfo.FileTree) metainfo.Info {
		return metainfo.Info{Name: "Film", PieceLength: 16 << 10, MetaVersion: 2, FileTree: metainfo.FileTree{Dir: tree}}
	}
	file := metainfo.FileTree{File: metainfo.FileTreeFile{Length: 1000}}
	padding := func(length int64, path ...string) metainfo.FileInfo {
		return metainfo.FileInfo{Length: length, Path: path, Attr: "p"}
	}
	paddings := func(a, b metainfo.FileInfo) metainfo.Info {
		info := v1Files("Film", []string{"film.mkv"})
		info.Files = append(info.Files, a, b)
		return info
	}
	for _, c := range []struct {
		name string
		info metainfo.Info
		ok   bool
	}{
		{"one file", single, true},
		{"subfolders", v1Files("Film", []string{"film.mkv"}, []string{"extra", "sub", "info.nfo"}, []string{".pad", "123"}), true},
		{"v2 tree", v2(map[string]metainfo.FileTree{"extra": {Dir: map[string]metainfo.FileTree{"info.nfo": file}}}), true},
		{"dot dot in a path", v1Files("Film", []string{"X", "..", "Y", "f"}), false},
		{"separator in a component", v1Files("Film", []string{"a/b"}), false},
		{"backslash in a component", v1Files("Film", []string{`Extras\Making of.mkv`}), true},
		{"backslash in the name", v1Files(`a\b`, []string{"f"}), true},
		{"NUL in a component", v1Files("Film", []string{"a\x00b"}), false},
		{"empty component", v1Files("Film", []string{"", "a"}), false},
		{"dot component", v1Files("Film", []string{".", "a"}), false},
		{"empty path", v1Files("Film", []string{}), false},
		{"no name", v1Files(metainfo.NoName, []string{"a"}), false},
		{"empty name", v1Files("", []string{"a"}), false},
		{"name dot dot", v1Files("..", []string{"a"}), false},
		{"name with a separator", v1Files("a/b", []string{"a"}), false},
		{"bad PathUtf8", utf8, false},
		{"bad NameUtf8", nameUtf8, false},
		{"v2 tree with dot dot", v2(map[string]metainfo.FileTree{"..": {Dir: map[string]metainfo.FileTree{"f": file}}}), false},
		{"v2 tree with a separator", v2(map[string]metainfo.FileTree{"a/b": file}), false},
		{"two files at the same path", v1Files("Film", []string{"a"}, []string{"a"}), false},
		{"a file at the folder of another", v1Files("Film", []string{"a"}, []string{"a", "b"}), false},
		{"a file at the folder of another, after it", v1Files("Film", []string{"a", "b"}, []string{"a"}), false},
		{"padding files of the same length at one path", paddings(padding(1000, ".pad", "p"), padding(1000, ".pad", "p")), true},
		{"padding files of two lengths at one path", paddings(padding(1000, ".pad", "p"), padding(500, ".pad", "p")), false},
	} {
		err := validPaths(&c.info)
		if (err == nil) != c.ok || (err != nil && !errors.Is(err, download.ErrUnsafePaths)) {
			t.Errorf("%s: validPaths = %v, want ok %t", c.name, err, c.ok)
		}
	}
}

// dotTorrent is the .torrent of the metadata.
func dotTorrent(t *testing.T, info metainfo.Info) []byte {
	t.Helper()
	ib, err := bencode.Marshal(info)
	if err != nil {
		t.Fatal(err)
	}
	var b bytes.Buffer
	if err := (&metainfo.MetaInfo{InfoBytes: ib}).Write(&b); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// filesUnder lists every file and folder under dir, with slashes.
func filesUnder(t *testing.T, dir string) []string {
	t.Helper()
	var out []string
	filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err == nil && p != dir {
			rel, _ := filepath.Rel(dir, p)
			out = append(out, filepath.ToSlash(rel))
		}
		return nil
	})
	return out
}

// A .torrent whose files would go outside its folder is refused at the add,
// whatever the role: an error that says so, nothing in the database, no
// file written. A torrent with subfolders goes in.
func TestAddRefusesUnsafePaths(t *testing.T) {
	t.Parallel()
	cfg := testConfig(t)
	e := newEngine(t, cfg)
	ctx := context.Background()
	for _, info := range []metainfo.Info{
		v1Files("Film", []string{"X", "..", "Y", "f"}),
		v1Files("Film", []string{"a/b"}),
		v1Files(metainfo.NoName, []string{"f"}),
		v1Files("..", []string{"f"}),
		v1Files("Film", []string{"a"}, []string{"a", "b"}),
	} {
		data := dotTorrent(t, info)
		for _, add := range []func(context.Context, download.AddOptions) error{e.Add, e.AddManual} {
			err := add(ctx, download.AddOptions{Files: []download.TorrentFile{{Name: "x.torrent", Data: data}}})
			if !errors.Is(err, download.ErrRejected) || !errors.Is(err, download.ErrUnsafePaths) {
				t.Errorf("add of %q %v = %v, want refused for its paths", info.Name, info.Files[0].Path, err)
			}
		}
	}
	if rows, err := cfg.DB.EngineTorrents(ctx); err != nil || len(rows) != 0 {
		t.Errorf("rows = %+v, %v; want none", rows, err)
	}
	if got := filesUnder(t, cfg.DownloadDir); len(got) != 0 {
		t.Errorf("files written: %v", got)
	}

	data := makeTorrent(t, cfg.DownloadDir, "Folder", 64<<10, map[string]int{"a/b/c.mkv": 100 << 10, "d.nfo": 100})
	if err := e.Add(ctx, download.AddOptions{Files: []download.TorrentFile{{Data: data}}}); err != nil {
		t.Fatalf("a torrent with subfolders: %v", err)
	}
	settled(t, e, mustHashes(t, data).V1, 1)
}

// A "\" in any form the metadata give a name (Name and NameUtf8, Path and
// PathUtf8 of a v1 file, the v2 file tree): on Windows it is a separator,
// and "..\Y\film.mkv" would go outside the folder of the torrent: refused;
// on Linux and macOS it is a character of the name: taken (opus-8).
func TestBackslashRefusedOnWindows(t *testing.T) {
	t.Parallel()
	name := v1Files("Film", []string{"a"})
	name.Name = `Film\..\Y`
	nameUtf8 := v1Files("Film", []string{"a"})
	nameUtf8.NameUtf8 = `Film\..\Y`
	pathUtf8 := v1Files("Film", []string{"a"})
	pathUtf8.Files[0].PathUtf8 = []string{`..\Y\film.mkv`}
	file := metainfo.FileTree{File: metainfo.FileTreeFile{Length: 1000}}
	v2 := metainfo.Info{Name: "Film", PieceLength: 16 << 10, MetaVersion: 2,
		FileTree: metainfo.FileTree{Dir: map[string]metainfo.FileTree{`..\Y`: {Dir: map[string]metainfo.FileTree{"film.mkv": file}}}}}
	for _, c := range []struct {
		name string
		info metainfo.Info
	}{
		{"name", name},
		{"name in UTF-8", nameUtf8},
		{"path", v1Files("Film", []string{`..\Y\film.mkv`})},
		{"path in UTF-8", pathUtf8},
		{"v2 tree", v2},
		{"one file named with it", metainfo.Info{Name: `..\film.mkv`, PieceLength: 16 << 10, Pieces: make([]byte, 20), Length: 1000}},
	} {
		if err := validPathsFor(&c.info, "windows"); !errors.Is(err, download.ErrUnsafePaths) {
			t.Errorf("%s on windows: %v, want ErrUnsafePaths", c.name, err)
		}
		for _, goos := range []string{"linux", "darwin"} {
			if err := validPathsFor(&c.info, goos); err != nil {
				t.Errorf("%s on %s: %v, want taken", c.name, goos, err)
			}
		}
	}
}

// A "\" is a character of a name, as in torrents made on Windows: the
// torrent goes in, and the storage writes the file of that name in the
// folder of the torrent, not in a folder "Extras".
func TestBackslashIsPartOfTheName(t *testing.T) {
	t.Parallel()
	cfg := testConfig(t)
	e := newEngine(t, cfg)
	// Made elsewhere: the engine writes in DOWNLOAD_DIR itself; the empty
	// file is created by the storage as soon as the torrent is added.
	data := makeTorrent(t, t.TempDir(), "Folder", 64<<10, map[string]int{"film.mkv": 100 << 10, `Extras\Making of.mkv`: 0})
	if err := e.Add(context.Background(), download.AddOptions{Files: []download.TorrentFile{{Data: data}}}); err != nil {
		t.Fatalf("add: %v", err)
	}
	want := filepath.Join(cfg.DownloadDir, "Folder", `Extras\Making of.mkv`)
	deadline := time.Now().Add(10 * time.Second)
	for {
		if _, err := os.Stat(want); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s not written; under DOWNLOAD_DIR: %v", want, filesUnder(t, cfg.DownloadDir))
		}
		time.Sleep(20 * time.Millisecond)
	}
	for _, f := range filesUnder(t, cfg.DownloadDir) {
		if f != "Folder" && !strings.HasPrefix(f, "Folder/") || strings.Contains(f, "Extras/") || f == "Folder/Extras" {
			t.Errorf("written outside the file of that name: %s", f)
		}
	}
}

// librarySeeder is the library alone (no engine, so no check of the paths)
// with the metadata of a torrent and no data: it gives the metadata to a
// magnet, and wants the data.
func librarySeeder(t *testing.T, info metainfo.Info) (addr string, hash string) {
	t.Helper()
	addr, hash, _ = stoppableLibrarySeeder(t, info)
	return addr, hash
}

// stoppableLibrarySeeder is librarySeeder with a function that stops it
// before the end of the test.
func stoppableLibrarySeeder(t *testing.T, info metainfo.Info) (addr string, hash string, stop func()) {
	t.Helper()
	dir := t.TempDir()
	st := storage.NewFileOpts(storage.NewFileClientOpts{ClientBaseDir: dir, PieceCompletion: storage.NewMapPieceCompletion(), UsePartFiles: g.Some(false), DisableMmap: true})
	cfg := torrent.NewDefaultClientConfig()
	cfg.DataDir = dir
	cfg.DefaultStorage = st
	cfg.ListenHost = torrent.LoopbackListenHost
	cfg.ListenPort = 0
	cfg.Seed = true
	cfg.NoDHT, cfg.DisableTrackers, cfg.DisablePEX, cfg.DisableWebseeds = true, true, true, true
	cfg.NoDefaultPortForwarding, cfg.DisableWebtorrent, cfg.DisableIPv6, cfg.DisableUTP = true, true, true, true
	cl, err := torrent.NewClient(cfg)
	if err != nil {
		t.Fatal(err)
	}
	var once sync.Once
	stop = func() { once.Do(func() { cl.Close(); st.Close() }) }
	t.Cleanup(stop)
	ib, err := bencode.Marshal(info)
	if err != nil {
		t.Fatal(err)
	}
	mi := &metainfo.MetaInfo{InfoBytes: ib}
	tt, err := cl.AddTorrent(mi)
	if err != nil {
		t.Fatal(err)
	}
	tt.DownloadAll() // with no data and nothing wanted it takes no connection
	for _, a := range cl.ListenAddrs() {
		if a.Network() == "tcp" {
			addr = a.String()
		}
	}
	return addr, mi.HashInfoBytes().HexString(), stop
}

// A magnet whose metadata come with a file outside its folder: in error
// («torrent non valido»), no piece asked for, its metadata not kept; resume
// and check again refused; removed with its files, it deletes none (the
// file of another folder its path points to stays).
func TestMagnetWithUnsafePathsInError(t *testing.T) {
	info := v1Files("Film", []string{"X", "..", "Y", "f"}, []string{"ok.nfo"})
	addr, hash := librarySeeder(t, info)
	cfg := testConfig(t)
	other := filepath.Join(cfg.DownloadDir, "Film", "Y", "f")
	if err := os.MkdirAll(filepath.Dir(other), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(other, []byte("another torrent's file"), 0o644); err != nil {
		t.Fatal(err)
	}
	rec := recordLog(t)
	e := newEngine(t, cfg)
	ctx := context.Background()
	if err := e.Add(ctx, download.AddOptions{URLs: []string{magnetTo(hash, "Film", addr)}}); err != nil {
		t.Fatal(err)
	}
	got := waitFor(t, e, hash, 20*time.Second, func(tor download.Torrent) bool { return tor.State == download.StateError })
	if got.Detail != "invalid torrent" || !got.Invalid {
		t.Errorf("state = %s %q, want error, invalid torrent (Invalid)", got.State, got.Detail)
	}
	waitWarn(t, rec, "embedded: torrent refused: its files would go outside its folder")
	for name, act := range map[string]func(context.Context, string) error{"resume": e.Resume, "recheck": e.Recheck} {
		if err := act(ctx, hash); !errors.Is(err, download.ErrUnsafePaths) {
			t.Errorf("%s = %v, want refused", name, err)
		}
	}
	e.save()
	if rows, _ := cfg.DB.EngineTorrents(ctx); len(rows) != 1 || rows[0].Metainfo != nil {
		t.Errorf("rows = %+v, want its magnet only, no metadata kept", rows)
	}
	en, _ := e.findAny(hash)
	if n := en.t.BytesCompleted(); n != 0 {
		t.Errorf("%d bytes of it complete, want none", n)
	}
	if err := e.Delete(ctx, hash, true); err != nil {
		t.Fatal(err)
	}
	if want := []string{"Film", "Film/Y", "Film/Y/f"}; !slices.Equal(filesUnder(t, cfg.DownloadDir), want) {
		t.Errorf("files = %v, want %v", filesUnder(t, cfg.DownloadDir), want)
	}
	if b, _ := os.ReadFile(other); string(b) != "another torrent's file" {
		t.Errorf("the other file = %q", b)
	}
}

// A row of the database with metadata whose files would go outside the
// folder (kept by a binary from before the check) is not added again at the
// start: it goes, with a WARN, and no file is touched, not even of a
// retiring one.
func TestRestoreDropsUnsafePaths(t *testing.T) {
	cfg := testConfig(t)
	data := dotTorrent(t, v1Files("..", []string{"f"}))
	hs, err := indexer.TorrentHashes(data)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	keep := filepath.Join(cfg.DownloadDir, "keep.mkv")
	if err := os.WriteFile(keep, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := cfg.DB.AddEngineTorrent(ctx, store.EngineTorrent{Hash: hs.Primary(), V1: hs.V1, Role: string(Retiring), Metainfo: data,
		ContentPath: cfg.DownloadDir, AddedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	rec := recordLog(t)
	e := newEngine(t, cfg)
	if ts, _ := e.ListAll(ctx); len(ts) != 0 {
		t.Errorf("torrents = %+v, want none", ts)
	}
	if rows, _ := cfg.DB.EngineTorrents(ctx); len(rows) != 0 {
		t.Errorf("rows = %+v, want none", rows)
	}
	w := waitWarn(t, rec, "embedded: torrent of the database refused, its files would go outside its folder: removed from the database, files left")
	if recAttr(w, "name") != ".." || recAttr(w, "hash") != hs.Primary() {
		t.Errorf("WARN name %q, hash %q; want .. and %s", recAttr(w, "name"), recAttr(w, "hash"), hs.Primary())
	}
	if _, err := os.Stat(keep); err != nil {
		t.Errorf("a file of the folder went: %v", err)
	}
}
