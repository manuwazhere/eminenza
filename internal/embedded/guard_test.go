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
)

// sameFolder is a .torrent of the folder dir/name already on the disk,
// with another length of the pieces: another hash, the same files.
func sameFolder(t *testing.T, dir, name string, pieceLength int64) []byte {
	t.Helper()
	info := metainfo.Info{PieceLength: pieceLength}
	if err := info.BuildFromFilePath(filepath.Join(dir, name)); err != nil {
		t.Fatal(err)
	}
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

func hookBeforeRemove(t *testing.T, f func()) {
	old := testHookBeforeRemove
	testHookBeforeRemove = f
	t.Cleanup(func() { testHookBeforeRemove = old })
}

// A torrent added with its files in the same place between the decision of
// a removal with the files and the removal: the torrent goes, the files
// stay (ErrFilesKept), and the new one keeps them. The check of the places
// (guardedStore) refuses such an add now (ErrFilesTaken); the guard of
// remove stays as the last one, reached here with the place of the first
// torrent let go by hand.
func TestRemoveKeepsFilesOfATorrentAddedMeanwhile(t *testing.T) {
	cfg := testConfig(t)
	data := makeTorrent(t, cfg.DownloadDir, "Film", 64<<10, map[string]int{"film.mkv": 1 << 20, "info.nfo": 100})
	e := newEngine(t, cfg)
	ctx := context.Background()
	if err := e.Add(ctx, download.AddOptions{Files: []download.TorrentFile{{Data: data}}}); err != nil {
		t.Fatal(err)
	}
	hash := mustHashes(t, data).V1
	settled(t, e, hash, 1)
	other := sameFolder(t, cfg.DownloadDir, "Film", 128<<10)
	hookBeforeRemove(t, func() {
		e.guard.unclaim(mustHashes(t, data))
		if err := e.AddManual(ctx, download.AddOptions{Files: []download.TorrentFile{{Data: other}}}); err != nil {
			t.Errorf("the add meanwhile: %v", err)
		}
	})
	err := e.Delete(ctx, hash, true)
	if !errors.Is(err, download.ErrFilesKept) {
		t.Fatalf("Delete = %v, want ErrFilesKept", err)
	}
	if _, err := os.Stat(filepath.Join(cfg.DownloadDir, "Film", "film.mkv")); err != nil {
		t.Errorf("the files went: %v", err)
	}
	ts, _ := e.ListAll(ctx)
	if len(ts) != 1 || !ts[0].Has(mustHashes(t, other).V1) {
		t.Errorf("torrents = %+v, want the new one only", ts)
	}
}

// A torrent added by hand linked to a request between the plan of the
// Download section and the removal: nothing removed, ErrRoleChanged.
func TestRemoveAsRefusesARoleChanged(t *testing.T) {
	cfg := testConfig(t)
	data := makeTorrent(t, cfg.DownloadDir, "Film", 64<<10, map[string]int{"": 1 << 20})
	e := newEngine(t, cfg)
	ctx := context.Background()
	if err := e.AddManual(ctx, download.AddOptions{Files: []download.TorrentFile{{Data: data}}}); err != nil {
		t.Fatal(err)
	}
	hash := mustHashes(t, data).V1
	hookBeforeRemove(t, func() {
		if err := e.Adopt(ctx, hash); err != nil {
			t.Errorf("Adopt meanwhile: %v", err)
		}
	})
	if err := e.RemoveAs(ctx, hash, Manual, true, false); !errors.Is(err, download.ErrRoleChanged) {
		t.Fatalf("RemoveAs = %v, want ErrRoleChanged", err)
	}
	if got, err := e.Get(ctx, hash); err != nil || got.Role != Managed {
		t.Errorf("after = %+v, %v; want still there, of a request", got, err)
	}
	if _, err := os.Stat(filepath.Join(cfg.DownloadDir, "Film")); err != nil {
		t.Errorf("the file went: %v", err)
	}
}

// While a removal deletes its files, an add whose files go in the same
// place is refused with ErrBusy (not ErrRejected), and goes in after.
func TestAddWhileTheFilesAreDeletedIsBusy(t *testing.T) {
	cfg := testConfig(t)
	data := makeTorrent(t, cfg.DownloadDir, "Film", 64<<10, map[string]int{"film.mkv": 1 << 20})
	e := newEngine(t, cfg)
	ctx := context.Background()
	if err := e.Add(ctx, download.AddOptions{Files: []download.TorrentFile{{Data: data}}}); err != nil {
		t.Fatal(err)
	}
	hash := mustHashes(t, data).V1
	settled(t, e, hash, 1)
	other := sameFolder(t, cfg.DownloadDir, "Film", 128<<10)
	var during error
	old := testHookDeletingFiles
	testHookDeletingFiles = func() {
		during = e.AddManual(ctx, download.AddOptions{Files: []download.TorrentFile{{Data: other}}})
	}
	t.Cleanup(func() { testHookDeletingFiles = old })
	if err := e.Delete(ctx, hash, true); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(during, download.ErrBusy) || errors.Is(during, download.ErrRejected) {
		t.Errorf("add during the deletion = %v, want ErrBusy only", during)
	}
	testHookDeletingFiles = old
	if err := e.AddManual(ctx, download.AddOptions{Files: []download.TorrentFile{{Data: other}}}); err != nil {
		t.Errorf("add after = %v, want it in", err)
	}
}

// DeleteIncomplete removes a torrent planned as not complete only while it
// is not: complete by now, nothing is done (ErrBecameComplete).
func TestDeleteIncompleteRefusesOneComplete(t *testing.T) {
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
	if err := e.DeleteIncomplete(ctx, hash, true); !errors.Is(err, download.ErrBecameComplete) {
		t.Fatalf("DeleteIncomplete = %v, want ErrBecameComplete", err)
	}
	if _, err := e.Get(ctx, hash); err != nil {
		t.Errorf("after = %v, want the torrent still there", err)
	}
	if _, err := os.Stat(filepath.Join(cfg.DownloadDir, "Film")); err != nil {
		t.Errorf("the file went: %v", err)
	}

	other := dotTorrent(t, v1Files("Altro", []string{"a.mkv"}))
	if err := e.Add(ctx, download.AddOptions{Files: []download.TorrentFile{{Data: other}}}); err != nil {
		t.Fatal(err)
	}
	oh := mustHashes(t, other).V1
	if err := e.DeleteIncomplete(ctx, oh, true); err != nil {
		t.Fatalf("DeleteIncomplete of one not complete = %v", err)
	}
	if _, err := e.Get(ctx, oh); !errors.Is(err, download.ErrNoTorrent) {
		t.Errorf("after = %v, want it gone", err)
	}
}

// A torrent that goes with its files beside a magnet that has not said its own,
// and has the very same ones (message 587, 2): the magnet fetches them again,
// whether its metadata come after the removal or while the files are deleted,
// with no error and no file of its own lost.
func TestMagnetWithTheFilesOfATorrentRemovedFetchesThemAgain(t *testing.T) {
	for _, during := range []bool{false, true} {
		name := "metadata after"
		if during {
			name = "metadata while the files are deleted"
		}
		t.Run(name, func(t *testing.T) {
			s, _, hs := seeder(t, "Film", map[string]int{"film.mkv": 2<<20 + 5, "info.nfo": 100})
			cfg := testConfig(t)
			if err := os.CopyFS(filepath.Join(cfg.DownloadDir, "Film"), os.DirFS(filepath.Join(s.SaveRoot(), "Film"))); err != nil {
				t.Fatal(err)
			}
			old := sameFolder(t, cfg.DownloadDir, "Film", 128<<10)
			e := newEngine(t, cfg)
			ctx := context.Background()
			if err := e.Add(ctx, download.AddOptions{Files: []download.TorrentFile{{Data: old}}}); err != nil {
				t.Fatal(err)
			}
			oh := mustHashes(t, old).V1
			settled(t, e, oh, 1)
			if err := e.Add(ctx, download.AddOptions{URLs: []string{"magnet:?xt=urn:btih:" + hs.V1 + "&dn=Film"}}); err != nil {
				t.Fatal(err)
			}
			addr := peerAddr(t, s)
			hook := testHookDeletingFiles
			t.Cleanup(func() { testHookDeletingFiles = hook })
			if during {
				testHookDeletingFiles = func() {
					waitWithPeer(t, e, hs.V1, addr, 20*time.Second, func(tor download.Torrent) bool { return tor.ContentPath != "" })
				}
			}
			if err := e.Delete(ctx, oh, true); err != nil {
				t.Fatalf("Delete = %v, want no error", err)
			}
			got := waitWithPeer(t, e, hs.V1, addr, 30*time.Second, func(tor download.Torrent) bool { return tor.Progress == 1 })
			if got.Conflict || got.Invalid || got.State != download.StateActive {
				t.Errorf("the magnet = %+v, want complete and seeding", got)
			}
			for _, f := range []string{"film.mkv", "info.nfo"} {
				sameFile(t, filepath.Join(s.SaveRoot(), "Film", f), filepath.Join(e.SaveRoot(), "Film", f))
			}
		})
	}
}
