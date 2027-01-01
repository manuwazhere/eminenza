package embedded

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/store"
)

// libraryLink makes a hard link of a file outside DOWNLOAD_DIR, as the
// library has it, and returns it with its contents and its state now.
func libraryLink(t *testing.T, cfg Config, p string) (string, []byte, os.FileInfo) {
	t.Helper()
	lib := filepath.Join(filepath.Dir(cfg.DownloadDir), "library-"+filepath.Base(p))
	if err := os.Link(p, lib); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(lib)
	if err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(lib)
	if err != nil {
		t.Fatal(err)
	}
	return lib, b, fi
}

// untouched checks that a file has its contents, size and time of change.
func untouched(t *testing.T, p string, want []byte, was os.FileInfo) {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil || !bytes.Equal(b, want) {
		t.Errorf("%s changed: %d bytes, %v; want the %d of before", p, len(b), err, len(want))
	}
	if fi, err := os.Stat(p); err != nil || !fi.ModTime().Equal(was.ModTime()) || fi.Size() != was.Size() {
		t.Errorf("%s written: %v, %v; was %v", p, fi, err, was)
	}
}

// inConflict waits for a torrent in conflict and checks it never wrote.
func inConflict(t *testing.T, e *Engine, hash string) {
	t.Helper()
	got := waitFor(t, e, hash, 20*time.Second, func(tor download.Torrent) bool { return tor.State == download.StateError })
	if !got.Conflict || got.Detail != "files of another torrent" || got.Downloaded != 0 {
		t.Errorf("torrent = %+v, want in conflict, nothing downloaded", got)
	}
	for name, act := range map[string]func(context.Context, string) error{"resume": e.Resume, "recheck": e.Recheck} {
		if err := act(context.Background(), hash); !errors.Is(err, download.ErrFilesTaken) {
			t.Errorf("%s = %v, want refused", name, err)
		}
	}
}

// completeIn adds a .torrent of a folder made in DOWNLOAD_DIR and waits for
// it complete.
func completeIn(t *testing.T, e *Engine, cfg Config, name string, files map[string]int) ([]byte, indexer.Hashes) {
	t.Helper()
	data := makeTorrent(t, cfg.DownloadDir, name, 64<<10, files)
	if err := e.Add(context.Background(), download.AddOptions{Files: []download.TorrentFile{{Data: data}}}); err != nil {
		t.Fatal(err)
	}
	hs := mustHashes(t, data)
	settled(t, e, hs.V1, 1)
	return data, hs
}

// A torrent with the name of a torrent of the engine and other contents
// (found on 17 November: it wrote its pieces in the other's file, and so
// in the library): a .torrent is refused at the add with ErrFilesTaken (not
// a refusal of the torrent: no ErrRejected); a magnet, whose metadata come
// later, is in conflict, nothing downloaded; the file of the other, and of
// the library, never changes, whatever the size of the new one.
func TestSameNameAsATorrentOfTheEngine(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name string
		size int
	}{{"same size", 1 << 20}, {"larger", 2 << 20}, {"smaller", 512 << 10}} {
		t.Run(c.name, func(t *testing.T) {
			s, sData, sHs := seeder(t, "Y", map[string]int{"film.mkv": c.size})
			cfg := testConfig(t)
			e := newEngine(t, cfg)
			ctx := context.Background()
			_, a := completeIn(t, e, cfg, "Y", map[string]int{"film.mkv": 1 << 20})
			film := filepath.Join(cfg.DownloadDir, "Y", "film.mkv")
			lib, before, fi := libraryLink(t, cfg, film)

			err := e.Add(ctx, download.AddOptions{Files: []download.TorrentFile{{Data: sData}}})
			if !errors.Is(err, download.ErrFilesTaken) || errors.Is(err, download.ErrRejected) {
				t.Fatalf(".torrent = %v, want ErrFilesTaken only", err)
			}
			if _, err := e.findAny(sHs.V1); err == nil {
				t.Error("the .torrent refused is in the engine")
			}
			if err := e.Add(ctx, download.AddOptions{URLs: []string{magnetTo(sHs.V1, "Y", peerAddr(t, s))}}); err != nil {
				t.Fatal(err)
			}
			inConflict(t, e, sHs.V1)
			time.Sleep(time.Second) // a write would come now
			untouched(t, lib, before, fi)
			if got, err := e.Get(ctx, a.V1); err != nil || got.Progress != 1 || got.Conflict {
				t.Errorf("the first torrent = %+v, %v", got, err)
			}
			if err := e.Delete(ctx, sHs.V1, true); err != nil {
				t.Fatal(err)
			}
			untouched(t, lib, before, fi)
		})
	}
}

// The same torrent added again over the files kept from its removal: its
// pieces on them are checked, all good, so it seeds: nothing downloaded,
// nothing written. As a .torrent and as a magnet (the metadata from a
// seeder).
func TestKeptFilesOfTheSameTorrentSeedAgain(t *testing.T) {
	t.Parallel()
	t.Run(".torrent", func(t *testing.T) {
		cfg := testConfig(t)
		e := newEngine(t, cfg)
		ctx := context.Background()
		data, hs := completeIn(t, e, cfg, "Y", map[string]int{"film.mkv": 1 << 20, "info.nfo": 100})
		if err := e.Delete(ctx, hs.V1, false); err != nil {
			t.Fatal(err)
		}
		lib, before, fi := libraryLink(t, cfg, filepath.Join(cfg.DownloadDir, "Y", "film.mkv"))
		if err := e.Add(ctx, download.AddOptions{Files: []download.TorrentFile{{Data: data}}}); err != nil {
			t.Fatal(err)
		}
		settled(t, e, hs.V1, 1)
		if got, _ := e.Get(ctx, hs.V1); got.Conflict || got.State != download.StateActive || got.Downloaded != 0 {
			t.Errorf("torrent = %+v, want seeding, nothing downloaded", got)
		}
		untouched(t, lib, before, fi)
	})
	t.Run("magnet", func(t *testing.T) {
		s, sData, hs := seeder(t, "Y", map[string]int{"film.mkv": 1 << 20})
		cfg := testConfig(t)
		// Its files kept in DOWNLOAD_DIR from a removal: no torrent claims them.
		src, err := os.ReadFile(filepath.Join(s.cfg.DownloadDir, "Y", "film.mkv"))
		if err != nil {
			t.Fatal(err)
		}
		film := filepath.Join(cfg.DownloadDir, "Y", "film.mkv")
		if err := os.MkdirAll(filepath.Dir(film), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(film, src, 0o644); err != nil {
			t.Fatal(err)
		}
		lib, before, fi := libraryLink(t, cfg, film)
		e := newEngine(t, cfg)
		_ = sData
		if err := e.Add(context.Background(), download.AddOptions{URLs: []string{magnetTo(hs.V1, "Y", peerAddr(t, s))}}); err != nil {
			t.Fatal(err)
		}
		settled(t, e, hs.V1, 1)
		if got, _ := e.Get(context.Background(), hs.V1); got.Conflict || got.Downloaded != 0 {
			t.Errorf("torrent = %+v, want complete from the disk, nothing downloaded", got)
		}
		untouched(t, lib, before, fi)
	})
}

// Files on the disk that no torrent claims, with other contents: in
// conflict, never written. The same size: found by the check of the pieces;
// another size: at once, with no check; a piece across a file there and a
// file not there cannot match: in conflict too.
func TestFilesOnTheDiskWithOtherContents(t *testing.T) {
	for _, c := range []struct {
		name    string
		files   map[string]int // of the torrent
		there   map[string]int // on the disk, other contents
		checked bool           // the pieces are checked
	}{
		{"same size", map[string]int{"film.mkv": 1 << 20}, map[string]int{"film.mkv": 1 << 20}, true},
		{"other size", map[string]int{"film.mkv": 1 << 20}, map[string]int{"film.mkv": 1<<20 + 1}, false},
		{"piece across a missing file", map[string]int{"a.mkv": 100 << 10, "b.mkv": 100 << 10}, nil, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			rec := recordLog(t)
			cfg := testConfig(t)
			made := t.TempDir()
			data := makeTorrent(t, made, "Y", 64<<10, c.files)
			var p string
			if c.there != nil {
				makeTorrent(t, cfg.DownloadDir, "Y", 64<<10, c.there)
				p = filepath.Join(cfg.DownloadDir, "Y", "film.mkv")
			} else {
				// a.mkv the same as the torrent's, b.mkv not there: piece 1
				// is across the two.
				p = filepath.Join(cfg.DownloadDir, "Y", "a.mkv")
				if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
					t.Fatal(err)
				}
				src, err := os.ReadFile(filepath.Join(made, "Y", "a.mkv"))
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(p, src, 0o644); err != nil {
					t.Fatal(err)
				}
			}
			lib, before, fi := libraryLink(t, cfg, p)
			e := newEngine(t, cfg)
			if err := e.Add(context.Background(), download.AddOptions{Files: []download.TorrentFile{{Data: data}}}); err != nil {
				t.Fatal(err)
			}
			inConflict(t, e, mustHashes(t, data).V1)
			untouched(t, lib, before, fi)
			w := waitWarn(t, rec, "embedded: torrent stopped: its files would land on another torrent's")
			if got := recAttr(w, "err"); c.checked == strings.Contains(got, "bytes on the disk") {
				t.Errorf("err = %q, checked %v", got, c.checked)
			}
			if err := e.Delete(context.Background(), mustHashes(t, data).V1, true); err != nil {
				t.Fatal(err)
			}
			untouched(t, lib, before, fi)
		})
	}
}

// A torrent of the database started again owns the files at its paths:
// never in conflict, after a clean stop and after one that was not clean
// (its pieces forgotten and checked again from the disk). A magnet of the
// database whose metadata were not saved, with its data on the disk, too.
func TestRestartOwnsItsFiles(t *testing.T) {
	t.Parallel()
	t.Run("clean and not clean", func(t *testing.T) {
		cfg := testConfig(t)
		e := open(t, cfg)
		_, hs := completeIn(t, e, cfg, "Y", map[string]int{"film.mkv": 1 << 20})
		if err := e.Close(); err != nil {
			t.Fatal(err)
		}
		e = open(t, cfg)
		stays(t, e, hs.V1, 1)
		if err := e.Close(); err != nil {
			t.Fatal(err)
		}
		now := time.Now()
		setComplete(t, cfg, hs.V1, now.Add(-time.Hour))
		writeMark(t, cfg, shutdownMark{Clean: false, Closed: now.Add(-24 * time.Hour)})
		e = open(t, cfg)
		stays(t, e, hs.V1, 1)
		if got, _ := e.Get(context.Background(), hs.V1); got.Conflict {
			t.Errorf("torrent = %+v, want its own files", got)
		}
	})
	t.Run("magnet without its metadata saved", func(t *testing.T) {
		s, _, hs := seeder(t, "Y", map[string]int{"film.mkv": 1 << 20})
		cfg := testConfig(t)
		src, err := os.ReadFile(filepath.Join(s.cfg.DownloadDir, "Y", "film.mkv"))
		if err != nil {
			t.Fatal(err)
		}
		film := filepath.Join(cfg.DownloadDir, "Y", "film.mkv")
		if err := os.MkdirAll(filepath.Dir(film), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(film, src, 0o644); err != nil {
			t.Fatal(err)
		}
		keepRow(t, cfg, store.EngineTorrent{Hash: hs.V1, V1: hs.V1, Role: "managed", Magnet: magnetTo(hs.V1, "Y", peerAddr(t, s))})
		e := open(t, cfg)
		settled(t, e, hs.V1, 1)
		if got, _ := e.Get(context.Background(), hs.V1); got.Conflict || got.Downloaded != 0 {
			t.Errorf("torrent = %+v, want its own files, nothing downloaded", got)
		}
	})
}

// Two rows of the database in the same place (from before the check of the
// places): the older stays, the newer goes from the database with a WARN,
// its files left.
func TestRestartKeepsTheOlderOfTwoInTheSamePlace(t *testing.T) {
	rec := recordLog(t)
	cfg := testConfig(t)
	data := makeTorrent(t, cfg.DownloadDir, "Film", 64<<10, map[string]int{"film.mkv": 1 << 20})
	newer := sameFolder(t, cfg.DownloadDir, "Film", 128<<10)
	old, nw := mustHashes(t, data), mustHashes(t, newer)
	content := filepath.Join(cfg.DownloadDir, "Film")
	keepRow(t, cfg, store.EngineTorrent{Hash: nw.V1, V1: nw.V1, Role: "managed", Metainfo: newer, ContentPath: content, AddedAt: time.Now()})
	keepRow(t, cfg, store.EngineTorrent{Hash: old.V1, V1: old.V1, Role: "managed", Metainfo: data, ContentPath: content, AddedAt: time.Now().Add(-time.Hour)})
	e := open(t, cfg)
	w := waitWarn(t, rec, "embedded: torrent of the database in the place of an older one: removed from the database, files left")
	if recAttr(w, "hash") != nw.V1 || recAttr(w, "older") != old.V1 {
		t.Errorf("WARN = %v", w)
	}
	settled(t, e, old.V1, 1)
	if _, err := e.findAny(nw.V1); err == nil {
		t.Error("the newer one is in the engine")
	}
	if rows := savedRows(t, cfg); len(rows) != 1 || rows[0].Hash != old.V1 {
		t.Errorf("rows = %+v, want the older only", rows)
	}
	if !exists(filepath.Join(content, "film.mkv")) {
		t.Error("the files went")
	}
}

// The place of a torrent removed with its files is free after: a torrent
// of the same name and other contents goes in, with nothing there.
func TestPlaceFreeAfterARemoval(t *testing.T) {
	t.Parallel()
	cfg := testConfig(t)
	e := newEngine(t, cfg)
	ctx := context.Background()
	_, a := completeIn(t, e, cfg, "Y", map[string]int{"film.mkv": 1 << 20})
	if err := e.Delete(ctx, a.V1, true); err != nil {
		t.Fatal(err)
	}
	data := makeTorrent(t, t.TempDir(), "Y", 64<<10, map[string]int{"film.mkv": 1 << 20})
	if err := e.Add(ctx, download.AddOptions{Files: []download.TorrentFile{{Data: data}}}); err != nil {
		t.Fatalf("add after the removal = %v", err)
	}
	time.Sleep(time.Second)
	if got, _ := e.Get(ctx, mustHashes(t, data).V1); got.Conflict || got.State == download.StateError {
		t.Errorf("torrent = %+v, want in", got)
	}
	if n := e.guard.claimCount(); n != 1 {
		t.Errorf("%d places claimed, want the new one", n)
	}
}
