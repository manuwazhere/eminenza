package embedded

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/download"
)

// writeState writes TORRENT_STATE_DIR as a binary from before the database
// left it: state.json, and the .torrent of each torrent given in files.
func writeState(t *testing.T, cfg Config, st stateFile, files map[string][]byte) []byte {
	t.Helper()
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cfg.StateDir, "state.json"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	if len(files) > 0 {
		if err := os.MkdirAll(filepath.Join(cfg.StateDir, "torrents"), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for h, d := range files {
		if err := os.WriteFile(filepath.Join(cfg.StateDir, "torrents", h+".torrent"), d, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return data
}

// The state of a binary from before the database is imported once, as it
// was: role, pause, magnet, time added, trackers, bytes sent, time complete;
// the completed pieces stay in bolt, nothing is checked again. state.json
// becomes state.json.imported, and the next start imports nothing.
func TestImportStateFile(t *testing.T) {
	rec := recordLog(t)
	cfg := testConfig(t)
	data := makeTorrent(t, cfg.DownloadDir, "Film", 256<<10, map[string]int{"": 4 << 20})
	hs := mustHashes(t, data)
	e := open(t, cfg)
	if err := e.Add(context.Background(), download.AddOptions{Files: []download.TorrentFile{{Data: data}}}); err != nil {
		t.Fatal(err)
	}
	settled(t, e, hs.V1, 1)
	time.Sleep(1500 * time.Millisecond) // the sampler notes the first complete
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	complete := savedRow(t, cfg, hs.V1).CompleteAt
	if complete.IsZero() {
		t.Fatal("no time complete")
	}

	// The same folders as a binary from before the database left them, and
	// a database with no torrent of the engine.
	magnet := strings.Repeat("e", 40)
	added := time.Date(2026, 11, 8, 20, 0, 0, 0, time.UTC)
	tr := [][]string{{"udp://tracker.example.org:6969/announce"}}
	writeState(t, cfg, stateFile{Version: 1, Torrents: []savedTorrent{
		{V1: hs.V1, Role: Managed, Added: added, Uploaded: 12345, Complete: complete, Trackers: tr},
		{V1: magnet, Role: Manual, Paused: true, Magnet: "magnet:?xt=urn:btih:" + magnet + "&dn=Mai", Added: added.Add(time.Minute)},
		{V1: strings.Repeat("f", 40), Role: Managed, Added: added}, // neither .torrent nor magnet
	}}, map[string][]byte{hs.V1: data})
	cfg.DB = testDB(t)

	e = open(t, cfg)
	w := waitWarn(t, rec, "embedded: torrent of the state file left out of the import")
	if recAttr(w, "hash") != strings.Repeat("f", 40) {
		t.Errorf("left out = %s", recAttr(w, "hash"))
	}
	rows := savedRows(t, cfg)
	if len(rows) != 2 {
		t.Fatalf("imported = %+v, want 2 torrents", rows)
	}
	r := rows[0]
	if r.Hash != hs.V1 || r.Role != string(Managed) || !bytes.Equal(r.Metainfo, data) || r.Uploaded != 12345 || !r.AddedAt.Equal(added) ||
		!r.CompleteAt.Equal(complete) || r.ContentPath != filepath.Join(cfg.DownloadDir, "Film") || len(r.Trackers) != 1 {
		t.Errorf("imported torrent = %+v", r)
	}
	if m := rows[1]; m.Hash != magnet || m.Role != string(Manual) || !m.Paused || m.Metainfo != nil || !strings.HasPrefix(m.Magnet, "magnet:") {
		t.Errorf("imported magnet = %+v", m)
	}
	if _, err := os.Stat(filepath.Join(cfg.StateDir, "state.json")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("state.json after the import: %v, want renamed", err)
	}
	if _, err := os.Stat(filepath.Join(cfg.StateDir, "state.json.imported")); err != nil {
		t.Errorf("state.json.imported: %v", err)
	}
	stays(t, e, hs.V1, 1)
	en, _ := e.find("test", hs.V1)
	stats := en.t.Stats()
	if n := stats.BytesHashed.Int64(); n != 0 {
		t.Errorf("%d bytes checked again after the import, want 0", n)
	}
	if sd, err := e.Seeding(context.Background(), hs.V1); err != nil || sd.Uploaded != 12345 {
		t.Errorf("seeding after the import = %+v, %v; want 12345 sent", sd, err)
	}
	if m, err := e.findAny(magnet); err != nil || m.role != Manual || !m.paused {
		t.Errorf("magnet after the import = %+v, %v", m, err)
	}

	// The next start: nothing to import, nothing told.
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	rec.mu.Lock()
	rec.recs = nil
	rec.mu.Unlock()
	e = open(t, cfg)
	if got := len(savedRows(t, cfg)); got != 2 {
		t.Errorf("rows after the next start = %d, want 2", got)
	}
	for _, m := range rec.messages() {
		if strings.Contains(m, "state file") {
			t.Errorf("next start told %q", m)
		}
	}
}

// With torrents in the database already, state.json is left as it is: no
// import, no rename, a WARN with both paths and the rows; the database wins.
func TestImportStateFileDatabaseWins(t *testing.T) {
	rec := recordLog(t)
	cfg := testConfig(t)
	kept := strings.Repeat("a", 40)
	e := open(t, cfg)
	if err := e.Add(context.Background(), download.AddOptions{URLs: []string{"magnet:?xt=urn:btih:" + kept}}); err != nil {
		t.Fatal(err)
	}
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	other := strings.Repeat("b", 40)
	raw := writeState(t, cfg, stateFile{Version: 1, Torrents: []savedTorrent{
		{V1: other, Role: Managed, Magnet: "magnet:?xt=urn:btih:" + other, Added: time.Now()},
	}}, nil)

	e = open(t, cfg)
	w := waitWarn(t, rec, "embedded: the state file is not imported: the database has torrents of the engine already, and the database wins; "+
		"to use the state file instead, remove by hand the torrents of the engine from the database, or to keep the database, remove the state file (see NOTES)")
	if recAttr(w, "state_file") != filepath.Join(cfg.StateDir, "state.json") || recAttr(w, "database") != cfg.DB.Path() ||
		recAttr(w, "torrents_in_database") != "1" {
		t.Errorf("warning = state_file %s, database %s, torrents %s", recAttr(w, "state_file"), recAttr(w, "database"), recAttr(w, "torrents_in_database"))
	}
	if got, err := os.ReadFile(filepath.Join(cfg.StateDir, "state.json")); err != nil || !bytes.Equal(got, raw) {
		t.Errorf("state.json after the start: %v, want untouched", err)
	}
	if _, err := os.Stat(filepath.Join(cfg.StateDir, "state.json.imported")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("state.json.imported: %v, want none", err)
	}
	if rows := savedRows(t, cfg); len(rows) != 1 || rows[0].Hash != kept {
		t.Errorf("rows = %+v, want only %s", rows, kept)
	}
	if _, err := e.Get(context.Background(), other); !errors.Is(err, download.ErrNoTorrent) {
		t.Errorf("the torrent of state.json: %v, want not there", err)
	}
}

// A rename that fails after the import: a WARN, the engine starts with the
// torrents imported, and the next start does not import again (the
// database wins).
func TestImportRenameFails(t *testing.T) {
	rec := recordLog(t)
	cfg := testConfig(t)
	h := strings.Repeat("c", 40)
	writeState(t, cfg, stateFile{Version: 1, Torrents: []savedTorrent{
		{V1: h, Role: Managed, Magnet: "magnet:?xt=urn:btih:" + h, Added: time.Now()},
	}}, nil)
	// A folder not empty where state.json.imported goes: the rename fails.
	if err := os.MkdirAll(filepath.Join(cfg.StateDir, "state.json.imported", "x"), 0o700); err != nil {
		t.Fatal(err)
	}
	e := open(t, cfg)
	w := waitWarn(t, rec, "embedded: the state file is imported but could not be renamed; it is not imported again while the database has torrents of the engine")
	if recAttr(w, "err") == "" {
		t.Error("no error in the warning")
	}
	if _, err := e.Get(context.Background(), h); err != nil {
		t.Errorf("the imported torrent: %v", err)
	}
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	e = open(t, cfg)
	waitWarn(t, rec, "embedded: the state file is not imported: the database has torrents of the engine already, and the database wins; "+
		"to use the state file instead, remove by hand the torrents of the engine from the database, or to keep the database, remove the state file (see NOTES)")
	if rows := savedRows(t, cfg); len(rows) != 1 {
		t.Errorf("rows after the next start = %+v, want the one imported", rows)
	}
}

// An import that cannot be written: the engine does not start, and
// state.json is not renamed (the rename comes only after the whole import),
// so the next start imports it.
func TestImportNotWrittenNotRenamed(t *testing.T) {
	t.Parallel()
	cfg, f := faultConfig(t)
	h := strings.Repeat("d", 40)
	writeState(t, cfg, stateFile{Version: 1, Torrents: []savedTorrent{
		{V1: h, Role: Managed, Magnet: "magnet:?xt=urn:btih:" + h, Added: time.Now()},
	}}, nil)
	f.set(func(f *testDBFault) { f.failImport = true })
	if e, err := newTest(cfg); !errors.Is(err, errDBFault) {
		if e != nil {
			e.Close()
		}
		t.Fatalf("New with the import failing: %v, want its error", err)
	}
	if _, err := os.Stat(filepath.Join(cfg.StateDir, "state.json")); err != nil {
		t.Errorf("state.json: %v, want it there", err)
	}
	f.set(func(f *testDBFault) { f.failImport = false })
	e := open(t, cfg)
	if _, err := e.Get(context.Background(), h); err != nil {
		t.Errorf("after the next start: %v, want the torrent imported", err)
	}
}

// A state.json of another version is not imported: the engine does not
// start, the file and the database stay as they are.
func TestImportStateOtherVersion(t *testing.T) {
	t.Parallel()
	cfg := testConfig(t)
	writeState(t, cfg, stateFile{Version: 2}, nil)
	if e, err := newTest(cfg); err == nil || !strings.Contains(err.Error(), "version 2") {
		if e != nil {
			e.Close()
		}
		t.Errorf("New with a state of version 2: %v", err)
	}
	if rows := savedRows(t, cfg); len(rows) != 0 {
		t.Errorf("rows = %+v, want none", rows)
	}
	if _, err := os.Stat(filepath.Join(cfg.StateDir, "state.json")); err != nil {
		t.Errorf("state.json: %v, want it there", err)
	}
}
