package app

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/config"
	"github.com/manuwazhere/eminenza/internal/embedded"
	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/store/storetest"
)

// embeddedConfig is a configuration with the embedded engine that stays on
// loopback: the bind on 127.0.0.1 and a DNS where nothing answers, so the
// DHT finds no starting node and nothing leaves the machine. The state
// folder does not exist: the engine makes it when it starts.
func embeddedConfig(t *testing.T) config.Config {
	t.Helper()
	return config.Config{
		Downloader: config.DownloaderEmbedded, DownloadDir: t.TempDir(), TorrentStateDir: filepath.Join(t.TempDir(), "state"),
		TorrentBind: "127.0.0.1", TorrentDNS: "127.0.0.1:1", TorrentEncryption: config.EncryptionPrefer, TorrentMaxConnsPerOne: 50,
		QBTURL: "http://192.0.2.20:8080", QBTCategory: "eminenza", QBTSavePath: "/downloads",
		ProwlarrURL: "http://192.0.2.21:9696", ProwlarrAPIKey: "key", MinScore: 1,
	}
}

func openStore(t *testing.T) *store.Store {
	t.Helper()
	st := storetest.Open(t)
	t.Cleanup(func() { st.Close() })
	return st
}

// With the embedded engine the commands (everything but the server) open no
// engine: what touches the downloads answers ErrServeOnly, and the state
// folder of the engine is never made. A database-only delete needs no
// downloader and works.
func TestCommandsDoNotOpenTheEngine(t *testing.T) {
	t.Parallel()
	cfg := embeddedConfig(t)
	st := openStore(t)
	quiet := slog.New(slog.DiscardHandler)
	if _, err := NewDownloader(cfg); !errors.Is(err, ErrServeOnly) {
		t.Errorf("NewDownloader err = %v, want ErrServeOnly", err)
	}
	if _, _, err := NewService(cfg, st, nil, quiet); !errors.Is(err, ErrServeOnly) {
		t.Errorf("NewService err = %v, want ErrServeOnly", err)
	}
	if _, _, err := NewBareService(cfg, st, nil, quiet); !errors.Is(err, ErrServeOnly) {
		t.Errorf("NewBareService err = %v, want ErrServeOnly", err)
	}
	for _, mode := range []requests.DeleteMode{requests.DeleteAll, requests.KeepFiles} {
		if _, err := NewDeleter(cfg, st, mode, quiet); !errors.Is(err, ErrServeOnly) {
			t.Errorf("NewDeleter(%d) err = %v, want ErrServeOnly", mode, err)
		}
	}
	if d, err := NewDeleter(cfg, st, requests.DBOnly, quiet); err != nil || d.Torrents != nil {
		t.Errorf("database-only NewDeleter = %+v, %v; want no downloader and no error", d, err)
	}
	if !strings.Contains(ErrServeOnly.Error(), "interfaccia web") {
		t.Errorf("ErrServeOnly = %q, want it to point to the web interface", ErrServeOnly)
	}
	if _, err := os.Stat(cfg.TorrentStateDir); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("state folder of the engine: %v, want it never made", err)
	}
}

// The server opens the engine with OpenDownloader, and its services are
// made with it (one engine in the process), with DOWNLOAD_DIR as the folder
// whose files may be deleted. close stops it.
func TestServerOpensTheEngine(t *testing.T) {
	t.Parallel()
	cfg := embeddedConfig(t)
	st := openStore(t)
	quiet := slog.New(slog.DiscardHandler)
	d, closeDL, err := OpenDownloader(cfg, st)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { closeDL() })
	e, ok := d.(*embedded.Engine)
	if !ok {
		t.Fatalf("OpenDownloader = %T, want the embedded engine", d)
	}
	if _, err := os.Stat(cfg.TorrentStateDir); err != nil {
		t.Errorf("state folder: %v, want it made by the engine", err)
	}
	if e.SaveRoot() != cfg.DownloadDir {
		t.Errorf("SaveRoot = %q, want DOWNLOAD_DIR %q", e.SaveRoot(), cfg.DownloadDir)
	}

	svc, sd, err := NewServiceWith(cfg, st, nil, d, quiet)
	if err != nil || sd != d || svc.Torrents != d || svc.SavePath != cfg.DownloadDir {
		t.Errorf("NewServiceWith: same engine %t, SavePath %q, %v; want the engine and DOWNLOAD_DIR", sd == d && svc != nil && svc.Torrents == d, svc.SavePath, err)
	}
	bare, _, err := NewBareServiceWith(cfg, st, nil, d, quiet)
	if err != nil || bare.Torrents != d || bare.SavePath != cfg.DownloadDir {
		t.Errorf("NewBareServiceWith: %v; want the engine and DOWNLOAD_DIR", err)
	}
	del := NewDeleterWith(cfg, st, requests.DeleteAll, d, quiet)
	if del.Torrents != d || del.SavePath != cfg.DownloadDir {
		t.Errorf("NewDeleterWith: same engine %t, SavePath %q; want the engine and DOWNLOAD_DIR", del.Torrents == d, del.SavePath)
	}

	var buf bytes.Buffer
	CheckDownloader(context.Background(), slog.New(slog.NewTextHandler(&buf, nil)), d, false)
	if !strings.Contains(buf.String(), "embedded engine ready") {
		t.Errorf("start-up log = %q", buf.String())
	}
	if s, err := ReadDownloaderStatus(context.Background(), d); err != nil || s.Torrents != 0 {
		t.Errorf("status = %+v, %v; want no torrent", s, err)
	}
	if err := closeDL(); err != nil {
		t.Errorf("close: %v", err)
	}
	if _, err := d.List(context.Background()); err == nil {
		t.Error("List after close: no error")
	}
}

// With qBittorrent OpenDownloader is NewDownloader, with a close that does
// nothing, and the folder of the downloads stays QBT_SAVE_PATH.
func TestServerWithQBittorrent(t *testing.T) {
	t.Parallel()
	cfg := embeddedConfig(t)
	cfg.Downloader = config.DownloaderQBittorrent
	d, closeDL, err := OpenDownloader(cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := client(d); err != nil {
		t.Errorf("OpenDownloader with qbittorrent: %v", err)
	}
	if err := closeDL(); err != nil {
		t.Errorf("close: %v", err)
	}
	if del := NewDeleterWith(cfg, openStore(t), requests.DeleteAll, d, nil); del.SavePath != "/downloads" {
		t.Errorf("SavePath = %q, want QBT_SAVE_PATH", del.SavePath)
	}
}
