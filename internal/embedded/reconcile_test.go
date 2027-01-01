package embedded

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/store"
)

// keepRow writes a row in the database of cfg, the engine closed.
func keepRow(t *testing.T, cfg Config, r store.EngineTorrent) {
	t.Helper()
	if r.AddedAt.IsZero() {
		r.AddedAt = time.Now()
	}
	if err := cfg.DB.AddEngineTorrent(context.Background(), r); err != nil {
		t.Fatal(err)
	}
}

// setRole changes the role and the bytes sent of a torrent kept in the
// database, the engine closed.
func setRole(t *testing.T, cfg Config, hash string, role Role, uploaded int64) {
	t.Helper()
	rows := savedRows(t, cfg)
	for i := range rows {
		if rows[i].Hash == hash {
			rows[i].Role, rows[i].Uploaded = string(role), uploaded
		}
	}
	if err := cfg.DB.SaveEngineTorrents(context.Background(), rows, store.EngineMoved{}); err != nil {
		t.Fatal(err)
	}
}

func exists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

// A row whose metainfo cannot be read goes from the database, with a WARN.
// Of a torrent of the requests or added by hand the files stay; of a
// retiring one they go, from its content path, unless another torrent has
// the same content path.
func TestUnreadableRowsRemoved(t *testing.T) {
	rec := recordLog(t)
	cfg := testConfig(t)
	for _, d := range []string{"Gestito", "Ritirato", "Condiviso"} {
		makeTorrent(t, cfg.DownloadDir, d, 64<<10, map[string]int{"a.mkv": 64 << 10})
	}
	bad := []byte("not a torrent")
	h := func(c string) string { return strings.Repeat(c, 40) }
	keepRow(t, cfg, store.EngineTorrent{Hash: h("1"), V1: h("1"), Role: "managed", Metainfo: bad, ContentPath: filepath.Join(cfg.DownloadDir, "Gestito")})
	keepRow(t, cfg, store.EngineTorrent{Hash: h("2"), V1: h("2"), Role: "retiring", Metainfo: bad, ContentPath: filepath.Join(cfg.DownloadDir, "Ritirato")})
	keepRow(t, cfg, store.EngineTorrent{Hash: h("3"), V1: h("3"), Role: "retiring", Metainfo: bad, ContentPath: filepath.Join(cfg.DownloadDir, "Condiviso")})
	keepRow(t, cfg, store.EngineTorrent{Hash: h("4"), V1: h("4"), Role: "manual", Magnet: "magnet:?xt=urn:btih:" + h("4"),
		ContentPath: filepath.Join(cfg.DownloadDir, "Condiviso")})
	keepRow(t, cfg, store.EngineTorrent{Hash: h("5"), V1: h("5"), Role: "retiring", Metainfo: bad, ContentPath: "/etc"})

	open(t, cfg)
	waitWarn(t, rec, "embedded: torrent of the database unreadable: removed from the database")
	if rows := savedRows(t, cfg); len(rows) != 1 || rows[0].Hash != h("4") {
		t.Errorf("rows = %+v, want only the readable magnet", rows)
	}
	if !exists(filepath.Join(cfg.DownloadDir, "Gestito", "a.mkv")) {
		t.Error("the files of an unreadable torrent of the requests were removed")
	}
	if exists(filepath.Join(cfg.DownloadDir, "Ritirato")) {
		t.Error("the files of an unreadable retiring torrent are still there")
	}
	if !exists(filepath.Join(cfg.DownloadDir, "Condiviso", "a.mkv")) {
		t.Error("files another torrent has were removed")
	}
	waitWarn(t, rec, "embedded: files of a retiring torrent left: another torrent has them")
	waitWarn(t, rec, "embedded: files of a retiring torrent left: outside the folder of the downloads")
	if !exists("/etc") {
		t.Fatal("/etc is gone")
	}
}

// A retiring torrent with no file on the disk goes from the database, with
// its empty folders; one with its files stays and seeds; a retiring magnet
// without metadata has nothing on the disk and goes.
func TestRetiringWithoutFilesRemoved(t *testing.T) {
	t.Parallel()
	cfg := testConfig(t)
	ctx := context.Background()
	gone := makeTorrent(t, cfg.DownloadDir, "Sparito", 64<<10, map[string]int{"s1/a.mkv": 128 << 10})
	kept := makeTorrent(t, cfg.DownloadDir, "Resta", 64<<10, map[string]int{"": 128 << 10})
	e := open(t, cfg)
	for _, d := range [][]byte{gone, kept} {
		if err := e.Add(ctx, download.AddOptions{Files: []download.TorrentFile{{Data: d}}}); err != nil {
			t.Fatal(err)
		}
		settled(t, e, mustHashes(t, d).V1, 1)
	}
	magnet := strings.Repeat("9", 40)
	if err := e.Add(ctx, download.AddOptions{URLs: []string{"magnet:?xt=urn:btih:" + magnet}}); err != nil {
		t.Fatal(err)
	}
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	for _, h := range []string{mustHashes(t, gone).V1, mustHashes(t, kept).V1, magnet} {
		setRole(t, cfg, h, Retiring, 0)
	}
	if err := os.Remove(filepath.Join(cfg.DownloadDir, "Sparito", "s1", "a.mkv")); err != nil {
		t.Fatal(err)
	}

	e = open(t, cfg)
	if rows := savedRows(t, cfg); len(rows) != 1 || rows[0].Hash != mustHashes(t, kept).V1 {
		t.Errorf("rows = %+v, want only the retiring torrent with its files", rows)
	}
	if exists(filepath.Join(cfg.DownloadDir, "Sparito")) {
		t.Error("the empty folders of the retiring torrent without files are still there")
	}
	en, err := e.findAny(mustHashes(t, kept).V1)
	if err != nil || en.role != Retiring {
		t.Fatalf("retiring torrent with its files = %+v, %v", en, err)
	}
	if _, err := e.Get(ctx, mustHashes(t, kept).V1); !errors.Is(err, download.ErrNotOurs) {
		t.Errorf("Get of a retiring torrent: %v, want ErrNotOurs", err)
	}
}

// The database of the pieces broken: a retiring torrent complete is checked
// again from the disk, complete again and still retiring, with the bytes
// sent of the database.
func TestRetiringCompleteAfterBrokenCompletion(t *testing.T) {
	t.Parallel()
	cfg := testConfig(t)
	data := makeTorrent(t, cfg.DownloadDir, "Film", 256<<10, map[string]int{"": 2 << 20})
	hs := mustHashes(t, data)
	e := open(t, cfg)
	if err := e.Add(context.Background(), download.AddOptions{Files: []download.TorrentFile{{Data: data}}}); err != nil {
		t.Fatal(err)
	}
	settled(t, e, hs.V1, 1)
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	setRole(t, cfg, hs.V1, Retiring, 777)
	if err := os.WriteFile(filepath.Join(cfg.StateDir, completionFile), make([]byte, 64<<10), 0o600); err != nil {
		t.Fatal(err)
	}

	e = open(t, cfg)
	en, err := e.findAny(hs.V1)
	if err != nil {
		t.Fatal(err)
	}
	waitComplete(t, e, en)
	stats := en.t.Stats()
	if stats.BytesHashed.Int64() == 0 {
		t.Error("nothing checked again with the database of the pieces made again")
	}
	e.mu.Lock()
	role, up := en.role, en.uploadedBase
	e.mu.Unlock()
	if role != Retiring || up != 777 {
		t.Errorf("after the start: role %s, sent %d; want retiring, 777", role, up)
	}
}

// waitComplete waits until a torrent of any role is checked and complete.
func waitComplete(t *testing.T, e *Engine, en *entry) {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for {
		if tor := e.torrentOf(en); tor.Progress == 1 && tor.State != download.StateSettling {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("not complete: %+v", e.torrentOf(en))
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// The state folder lost (no database of the pieces, no mark): the torrents
// of the database come back from their metainfo, are checked from the disk
// and are complete again, with their role.
func TestStateFolderLost(t *testing.T) {
	t.Parallel()
	cfg := testConfig(t)
	data := makeTorrent(t, cfg.DownloadDir, "Film", 256<<10, map[string]int{"": 2 << 20})
	hs := mustHashes(t, data)
	e := open(t, cfg)
	if err := e.Add(context.Background(), download.AddOptions{Files: []download.TorrentFile{{Data: data}}}); err != nil {
		t.Fatal(err)
	}
	settled(t, e, hs.V1, 1)
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	cfg.StateDir = t.TempDir()

	e = open(t, cfg)
	settled(t, e, hs.V1, 1)
	en, _ := e.find("test", hs.V1)
	stats := en.t.Stats()
	if stats.BytesHashed.Int64() == 0 {
		t.Error("nothing checked from the disk")
	}
	if stats.BytesReadUsefulData.Int64() != 0 {
		t.Error("data downloaded again")
	}
}

// A .torrent in torrents/ with no row comes in as a torrent added by hand,
// never one of the requests, with a WARN, and keeps its row from then on. A
// .torrent of a torrent with a row is left alone, and one unreadable is
// left as it is.
func TestLeftoverTorrentFileAddedByHand(t *testing.T) {
	rec := recordLog(t)
	cfg := testConfig(t)
	ctx := context.Background()
	known := makeTorrent(t, cfg.DownloadDir, "Noto", 64<<10, map[string]int{"": 64 << 10})
	leftover := makeTorrent(t, cfg.DownloadDir, "Rimasto", 64<<10, map[string]int{"": 64 << 10})
	e := open(t, cfg)
	if err := e.Add(ctx, download.AddOptions{Files: []download.TorrentFile{{Data: known}}}); err != nil {
		t.Fatal(err)
	}
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(cfg.StateDir, "torrents")
	os.MkdirAll(dir, 0o700)
	for name, d := range map[string][]byte{
		mustHashes(t, known).V1 + ".torrent": known,
		"copiato.torrent":                    leftover,
		"rotto.torrent":                      []byte("not a torrent"),
	} {
		if err := os.WriteFile(filepath.Join(dir, name), d, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	e = open(t, cfg)
	w := waitWarn(t, rec, "embedded: .torrent of the state folder with no row in the database: added as a torrent added by hand")
	if recAttr(w, "hash") != mustHashes(t, leftover).V1 {
		t.Errorf("added = %s", recAttr(w, "hash"))
	}
	waitWarn(t, rec, "embedded: .torrent of the state folder unreadable: left as it is")
	if en, err := e.findAny(mustHashes(t, leftover).V1); err != nil || en.role != Manual {
		t.Errorf("leftover = %+v, %v; want manual", en, err)
	}
	if _, err := e.Get(ctx, mustHashes(t, leftover).V1); !errors.Is(err, download.ErrNotOurs) {
		t.Errorf("Get of the leftover: %v, want ErrNotOurs", err)
	}
	if r := savedRow(t, cfg, mustHashes(t, leftover).V1); r.Role != string(Manual) || r.Metainfo == nil {
		t.Errorf("row of the leftover = %+v", r)
	}
	if r := savedRow(t, cfg, mustHashes(t, known).V1); r.Role != string(Managed) {
		t.Errorf("row of the known torrent = %+v, want still managed", r)
	}
	if n := len(savedRows(t, cfg)); n != 2 {
		t.Errorf("rows = %d, want 2", n)
	}
}

// Delete removes the .torrent a binary from before the database kept for
// the torrent: removed, it does not come back as one added by hand.
func TestDeleteRemovesTheLegacyTorrentFile(t *testing.T) {
	t.Parallel()
	cfg := testConfig(t)
	ctx := context.Background()
	data := makeTorrent(t, cfg.DownloadDir, "Film", 64<<10, map[string]int{"": 64 << 10})
	hs := mustHashes(t, data)
	e := open(t, cfg)
	if err := e.Add(ctx, download.AddOptions{Files: []download.TorrentFile{{Data: data}}}); err != nil {
		t.Fatal(err)
	}
	// As an import from a binary before the database leaves it.
	legacy := filepath.Join(cfg.StateDir, "torrents", hs.V1+".torrent")
	os.MkdirAll(filepath.Dir(legacy), 0o700)
	if err := os.WriteFile(legacy, data, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := e.Delete(ctx, hs.V1, false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(legacy); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("legacy .torrent after Delete: %v, want gone", err)
	}
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	e = open(t, cfg)
	if _, err := e.findAny(hs.V1); !errors.Is(err, download.ErrNoTorrent) {
		t.Errorf("after the restart: %v, want no torrent", err)
	}
}
