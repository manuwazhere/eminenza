package embedded

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/store"
)

// otherContents writes DOWNLOAD_DIR/name/film.mkv of size bytes, random
// (contents other than any torrent's), and links it in the library.
func otherContents(t *testing.T, cfg Config, name string, size int) (string, []byte, os.FileInfo) {
	t.Helper()
	makeTorrent(t, cfg.DownloadDir, name, 64<<10, map[string]int{"film.mkv": size})
	return libraryLink(t, cfg, filepath.Join(cfg.DownloadDir, name, "film.mkv"))
}

// A torrent in conflict with files of other contents (kept after a
// removal, in hard links with the library) is in conflict again after a
// restart, and never writes on them (found by the third review of 20
// November: every row was trusted at the start, so it asked for its pieces
// and wrote them in the file of the library). A .torrent added by hand,
// and a magnet whose metadata come from a seeder that would send every
// piece. The role does not matter (one added by hand, or adopted, is never
// removed by the monitor): the tests use one of the requests, that Get
// shows.
func TestConflictStaysAfterARestart(t *testing.T) {
	t.Parallel()
	t.Run(".torrent", func(t *testing.T) {
		cfg := testConfig(t)
		data := makeTorrent(t, t.TempDir(), "Y", 64<<10, map[string]int{"film.mkv": 1 << 20})
		lib, before, fi := otherContents(t, cfg, "Y", 1<<20)
		hash := mustHashes(t, data).V1
		e := open(t, cfg)
		if err := e.Add(context.Background(), download.AddOptions{Files: []download.TorrentFile{{Data: data}}}); err != nil {
			t.Fatal(err)
		}
		inConflict(t, e, hash)
		if err := e.Close(); err != nil {
			t.Fatal(err)
		}
		e = open(t, cfg)
		inConflict(t, e, hash)
		untouched(t, lib, before, fi)
	})
	t.Run("magnet with a seeder", func(t *testing.T) {
		s, _, hs := seeder(t, "Y", map[string]int{"film.mkv": 1 << 20})
		cfg := testConfig(t)
		lib, before, fi := otherContents(t, cfg, "Y", 1<<20)
		e := open(t, cfg)
		if err := e.Add(context.Background(), download.AddOptions{URLs: []string{magnetTo(hs.V1, "Y", peerAddr(t, s))}}); err != nil {
			t.Fatal(err)
		}
		inConflict(t, e, hs.V1)
		if err := e.Close(); err != nil {
			t.Fatal(err)
		}
		e = open(t, cfg)
		inConflict(t, e, hs.V1)
		untouched(t, lib, before, fi)
	})
}

// A torrent whose files on the disk were being checked when the engine
// closed was not judged: at the start it is checked again, and its pieces
// on files of other contents put it in conflict; nothing written.
func TestClosedWhileJudgedIsJudgedAgain(t *testing.T) {
	cfg := testConfig(t)
	data := makeTorrent(t, t.TempDir(), "Y", 64<<10, map[string]int{"film.mkv": 1 << 20})
	lib, before, fi := otherContents(t, cfg, "Y", 1<<20)
	hash := mustHashes(t, data).V1
	reached, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	testHookForeignCheck = func() {
		once.Do(func() { close(reached) })
		<-release
	}
	t.Cleanup(func() { testHookForeignCheck = func() {} })
	e := open(t, cfg)
	if err := e.Add(context.Background(), download.AddOptions{Files: []download.TorrentFile{{Data: data}}}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-reached:
	case <-time.After(20 * time.Second):
		t.Fatal("the files were not checked")
	}
	closed := make(chan error, 1)
	go func() { closed <- e.Close() }()
	<-e.stop // the check sees the engine closing
	close(release)
	if err := <-closed; err != nil {
		t.Fatal(err)
	}
	if rows := savedRows(t, cfg); len(rows) != 1 || !rows[0].OwnedAt.IsZero() {
		t.Fatalf("rows = %+v, want one not judged", rows)
	}
	testHookForeignCheck = func() {}
	e = open(t, cfg)
	inConflict(t, e, hash)
	untouched(t, lib, before, fi)
}

// A magnet of the database without its metadata, as the migration to
// owned_at leaves it (never judged), whose metadata come at the start over
// files of other contents: in conflict, nothing written.
func TestMagnetNotJudgedIsJudgedAtItsMetadata(t *testing.T) {
	t.Parallel()
	s, _, hs := seeder(t, "Y", map[string]int{"film.mkv": 1 << 20})
	cfg := testConfig(t)
	lib, before, fi := otherContents(t, cfg, "Y", 1<<20)
	keepRow(t, cfg, store.EngineTorrent{Hash: hs.V1, V1: hs.V1, Role: "managed", Magnet: magnetTo(hs.V1, "Y", peerAddr(t, s))})
	e := open(t, cfg)
	inConflict(t, e, hs.V1)
	untouched(t, lib, before, fi)
}

// A torrent judged is marked in the database before it asks for a piece,
// a magnet with its metadata: a .torrent with nothing on the disk, a
// magnet downloaded from a seeder. One in conflict is not marked.
func TestJudgedTorrentIsMarked(t *testing.T) {
	t.Parallel()
	s, _, hs := seeder(t, "Film", map[string]int{"film.mkv": 1 << 20})
	cfg := testConfig(t)
	e := open(t, cfg)
	data := makeTorrent(t, t.TempDir(), "Other", 64<<10, map[string]int{"o.mkv": 100 << 10})
	if err := e.AddManual(context.Background(), download.AddOptions{Files: []download.TorrentFile{{Data: data}}}); err != nil {
		t.Fatal(err)
	}
	if err := e.Add(context.Background(), download.AddOptions{URLs: []string{magnetTo(hs.V1, "Film", peerAddr(t, s))}}); err != nil {
		t.Fatal(err)
	}
	settled(t, e, hs.V1, 1)
	conflictData := makeTorrent(t, t.TempDir(), "Y", 64<<10, map[string]int{"film.mkv": 1 << 20})
	otherContents(t, cfg, "Y", 1<<20)
	if err := e.Add(context.Background(), download.AddOptions{Files: []download.TorrentFile{{Data: conflictData}}}); err != nil {
		t.Fatal(err)
	}
	inConflict(t, e, mustHashes(t, conflictData).V1)
	want := map[string]bool{mustHashes(t, data).V1: true, hs.V1: true, mustHashes(t, conflictData).V1: false}
	for _, r := range savedRows(t, cfg) {
		if r.OwnedAt.IsZero() == want[r.Hash] {
			t.Errorf("%s owned at %v, want judged %t", r.Hash, r.OwnedAt, want[r.Hash])
		}
		if r.Hash == hs.V1 && r.Metainfo == nil {
			t.Errorf("the magnet judged has no metadata in its row")
		}
	}
}

// The place of a magnet is in its row before it asks for a piece, also when
// the save after fails: a row without it has no file, and the folder of the
// downloads may be changed (firstrun.Stranded).
func TestThePlaceOfAMagnetIsKeptWithItsMark(t *testing.T) {
	t.Parallel()
	s, _, hs := seeder(t, "Film", map[string]int{"film.mkv": 1 << 20})
	cfg := testConfig(t)
	db := &testDBFault{Store: cfg.DB.(*store.Store), failSave: true}
	cfg.DB = db
	e := open(t, cfg)
	if err := e.Add(context.Background(), download.AddOptions{URLs: []string{magnetTo(hs.V1, "Film", peerAddr(t, s))}}); err != nil {
		t.Fatal(err)
	}
	settled(t, e, hs.V1, 1)
	if rows, err := db.EngineTorrents(t.Context()); err != nil || len(rows) != 1 || rows[0].ContentPath != filepath.Join(cfg.DownloadDir, "Film") {
		t.Errorf("rows = %+v, %v", rows, err)
	}
	db.mu.Lock()
	db.failSave = false
	db.mu.Unlock()
}
