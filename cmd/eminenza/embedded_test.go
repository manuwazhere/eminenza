package main

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/manuwazhere/eminenza/internal/app"
)

// With DOWNLOADER=embedded the subcommands open no engine: those that
// touch the downloads stop at ErrServeOnly, the read-only ones work, and
// the state folder of the engine is never made. The engine would stay on
// loopback anyway (bind 127.0.0.1, a DNS where nothing answers).
func TestSubcommandsDoNotOpenTheEngine(t *testing.T) {
	dir := migratedDir(t)
	state := filepath.Join(dir, "torrent-state")
	t.Setenv("DATA_DIR", dir)
	t.Setenv("DOWNLOADER", "embedded")
	t.Setenv("DOWNLOAD_DIR", filepath.Join(dir, "downloads"))
	t.Setenv("TORRENT_STATE_DIR", state)
	t.Setenv("TORRENT_BIND", "127.0.0.1")
	t.Setenv("TORRENT_DNS", "127.0.0.1:1")
	t.Setenv("PROWLARR_URL", "http://127.0.0.1:1")
	t.Setenv("PROWLARR_API_KEY", "key")
	t.Setenv("TMDB_READ_TOKEN", "")

	for name, run := range map[string]func() error{
		"orphans":  func() error { var out bytes.Buffer; return runOrphans(nil, &out, &out) },
		"monitor":  func() error { var out bytes.Buffer; return runMonitor(nil, &out, &out) },
		"schedule": func() error { var out bytes.Buffer; return runSchedule(nil, &out, &out) },
	} {
		if err := run(); !errors.Is(err, app.ErrServeOnly) {
			t.Errorf("%s: err = %v, want ErrServeOnly", name, err)
		}
	}
	var out bytes.Buffer
	if err := runRequest([]string{"list"}, &out, &out); err != nil {
		t.Errorf("request list: %v\n%s", err, out.String())
	}
	if _, err := os.Stat(state); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("state folder of the engine: %v, want it never made", err)
	}
}
