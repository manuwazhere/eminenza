//go:build unix

package main

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/manuwazhere/eminenza/internal/app"
	"github.com/manuwazhere/eminenza/internal/store"
)

// With serve holding DATA_DIR, the commands that change requests, downloads
// or files refuse before any effect: the request stays, qBittorrent is not
// asked. Those that read, or whose change serve picks up, still run.
func TestCommandsRefusedWhileServeRuns(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("DATA_DIR", dir)
	var calls atomic.Int64
	qb := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		http.NotFound(w, r)
	}))
	t.Cleanup(qb.Close)
	t.Setenv("QBT_URL", qb.URL)
	st, err := store.Open(filepath.Join(dir, "eminenza.db"))
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.AddRequest(context.Background(), store.Request{Kind: "movie", TMDBID: 192, Title: "Il nome della rosa", Year: 1986}, []store.Item{{}}); err != nil {
		t.Fatal(err)
	}
	st.Close()

	release, err := app.LockServe(dir)
	if err != nil {
		t.Fatal(err)
	}
	const magnet = "magnet:?xt=urn:btih:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	refused := []func() error{
		func() error { return runRequest([]string{"search", "1"}, &bytes.Buffer{}, &bytes.Buffer{}) },
		func() error { return runRequest([]string{"delete", "-yes", "1"}, &bytes.Buffer{}, &bytes.Buffer{}) },
		func() error {
			return runRequest([]string{"delete", "-yes", "-db-only", "1"}, &bytes.Buffer{}, &bytes.Buffer{})
		},
		func() error { return runRequest([]string{"import", "1"}, &bytes.Buffer{}, &bytes.Buffer{}) },
		func() error {
			return runRequest([]string{"adopt", "-yes", "1", "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}, &bytes.Buffer{}, &bytes.Buffer{})
		},
		func() error {
			return runRequest([]string{"add-torrent", "-yes", "1", magnet}, &bytes.Buffer{}, &bytes.Buffer{})
		},
		func() error { return runMonitor(nil, &bytes.Buffer{}, &bytes.Buffer{}) },
		func() error { return runSchedule(nil, &bytes.Buffer{}, &bytes.Buffer{}) },
		func() error { return runIndexer([]string{"catalog", "fetch"}, &bytes.Buffer{}, &bytes.Buffer{}) },
	}
	for i, run := range refused {
		if err := run(); !errors.Is(err, app.ErrServeRunning) {
			t.Errorf("command %d: %v, want refused while serve runs", i, err)
		}
	}
	if n := calls.Load(); n != 0 {
		t.Errorf("%d calls to qBittorrent", n)
	}
	var out bytes.Buffer
	if err := runRequest([]string{"list"}, &out, &out); err != nil {
		t.Errorf("request list while serve runs: %v", err)
	}
	if err := runRequest([]string{"show", "1"}, &out, &out); errors.Is(err, app.ErrServeRunning) {
		t.Errorf("request show refused: %v", err)
	}
	if err := runSchedule([]string{"-dry-run"}, &out, &out); errors.Is(err, app.ErrServeRunning) {
		t.Errorf("schedule -dry-run refused: %v", err)
	}
	if err := runIndexer([]string{"catalog", "list"}, &out, &out); errors.Is(err, app.ErrServeRunning) {
		t.Errorf("indexer catalog list refused: %v", err)
	}
	// Free as settings set: serve reads the table at every search.
	if err := runIndexer([]string{"list"}, &out, &out); err != nil {
		t.Errorf("indexer list while serve runs: %v", err)
	}
	if err := runIndexer([]string{"set", "-disable", "1"}, &out, &out); !errors.Is(err, store.ErrNoIndexer) {
		t.Errorf("indexer set while serve runs: %v, want only no such indexer", err)
	}
	if err := runSettings(nil, &out, &out); err != nil {
		t.Errorf("settings while serve runs: %v", err)
	}
	// Free: the page of the settings writes the same table, the last write
	// wins.
	if err := runSettings([]string{"set", "SEED_RATIO_MIN", "1.5"}, &out, &out); err != nil {
		t.Errorf("settings set while serve runs: %v", err)
	}

	release()
	if err := runRequest([]string{"delete", "-yes", "-db-only", "1"}, &out, &out); err != nil {
		t.Errorf("delete with serve stopped: %v", err)
	}
}

// One holder of DATA_DIR at a time, serve or a command that changes it:
// the others are refused, never kept waiting.
func TestServeLock(t *testing.T) {
	dir := t.TempDir()
	r1, err := app.LockServe(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := app.LockServe(dir); !errors.Is(err, app.ErrDataDirBusy) {
		t.Errorf("second serve: %v, want ErrDataDirBusy", err)
	}
	r1()
	c1, err := app.LockCommand(dir)
	if err != nil {
		t.Fatal(err)
	}
	if c2, err := app.LockCommand(dir); !errors.Is(err, app.ErrServeRunning) {
		t.Errorf("two commands at once: %v, want ErrServeRunning", err)
		if err == nil {
			c2()
		}
	}
	if _, err := app.LockServe(dir); !errors.Is(err, app.ErrDataDirBusy) {
		t.Errorf("serve while a command runs: %v, want ErrDataDirBusy", err)
	}
	c1()
	c3, err := app.LockCommand(dir)
	if err != nil {
		t.Errorf("command once the other ended: %v", err)
	} else {
		c3()
	}
	r2, err := app.LockServe(dir)
	if err != nil {
		t.Errorf("serve once the command ended: %v", err)
	} else {
		r2()
	}
}
