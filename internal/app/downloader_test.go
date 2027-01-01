package app

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/config"
	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/download/downloadtest"
)

// fakeQBT answers the start-up check and the Status page: the version, the
// categories (none at first) and two torrents, one of our category.
func fakeQBT(t *testing.T, version int) *httptest.Server {
	t.Helper()
	cats := map[string]any{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v2/app/version":
			if version != http.StatusOK {
				http.Error(w, "boom", version)
				return
			}
			w.Write([]byte("v5.0.4"))
		case "/api/v2/torrents/categories":
			json.NewEncoder(w).Encode(cats)
		case "/api/v2/torrents/createCategory":
			r.ParseForm()
			cats[r.PostForm.Get("category")] = map[string]string{"name": r.PostForm.Get("category"), "savePath": r.PostForm.Get("savePath")}
		case "/api/v2/torrents/info":
			json.NewEncoder(w).Encode([]map[string]any{
				{"hash": strings.Repeat("a", 40), "name": "Ours", "category": "eminenza"},
				{"hash": strings.Repeat("b", 40), "name": "Other", "category": "movies"},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestCheckDownloaderAndStatus(t *testing.T) {
	t.Parallel()
	srv := fakeQBT(t, http.StatusOK)
	cfg := config.Config{QBTURL: srv.URL, QBTCategory: "eminenza", QBTSavePath: "/downloads"}
	d, err := NewDownloader(cfg)
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	CheckDownloader(context.Background(), slog.New(slog.NewTextHandler(&buf, nil)), d, false)
	for _, want := range []string{`msg="qbittorrent ready"`, "version=v5.0.4", "auth=false", "category=eminenza", "category_status=created"} {
		if !strings.Contains(buf.String(), want) {
			t.Errorf("start-up log %q lacks %q", buf.String(), want)
		}
	}
	st, err := ReadDownloaderStatus(context.Background(), d)
	if err != nil || st != (DownloaderStatus{Version: "v5.0.4", Torrents: 1, Category: "eminenza"}) {
		t.Errorf("status = %+v, %v", st, err)
	}
}

func TestDownloaderNotReachable(t *testing.T) {
	t.Parallel()
	srv := fakeQBT(t, http.StatusInternalServerError)
	d, err := NewDownloader(config.Config{QBTURL: srv.URL, QBTCategory: "eminenza"})
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	CheckDownloader(context.Background(), slog.New(slog.NewTextHandler(&buf, nil)), d, false)
	if !strings.Contains(buf.String(), `msg="qbittorrent not reachable"`) {
		t.Errorf("start-up log = %q", buf.String())
	}
	if _, err := ReadDownloaderStatus(context.Background(), d); err == nil || !strings.Contains(err.Error(), "500") {
		t.Errorf("status err = %v, want status 500", err)
	}
	if _, err := NewDownloader(config.Config{QBTURL: "not a url", QBTCategory: "eminenza"}); err == nil || !strings.Contains(err.Error(), "create qbittorrent client") {
		t.Errorf("NewDownloader err = %v", err)
	}
}

// Only qBittorrent exists for now: an empty DOWNLOADER (a Config built by
// hand) is qBittorrent, any other is refused.
func TestNewDownloaderKinds(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{"", config.DownloaderQBittorrent} {
		if _, err := NewDownloader(config.Config{Downloader: kind, QBTURL: "http://192.0.2.20:8080", QBTCategory: "eminenza"}); err != nil {
			t.Errorf("DOWNLOADER=%q: %v", kind, err)
		}
	}
	if _, err := NewDownloader(config.Config{Downloader: config.DownloaderEmbedded, QBTURL: "http://192.0.2.20:8080", QBTCategory: "eminenza"}); err == nil {
		t.Error("embedded accepted")
	}
}

// A downloader that is not qBittorrent's (the fake, a wrapper, the future
// embedded engine) has no version nor category to read: the start-up check
// logs it and the Status page gets an error, with no panic.
func TestDownloaderNotQBittorrent(t *testing.T) {
	t.Parallel()
	d := &downloadtest.Fake{}
	var buf bytes.Buffer
	CheckDownloader(context.Background(), slog.New(slog.NewTextHandler(&buf, nil)), d, false)
	if !strings.Contains(buf.String(), "not the qBittorrent one") {
		t.Errorf("start-up log = %q", buf.String())
	}
	if _, err := ReadDownloaderStatus(context.Background(), d); err == nil || !strings.Contains(err.Error(), "not the qBittorrent one") {
		t.Errorf("status err = %v", err)
	}
}

// What NewDownloader returns must keep the optional parts of qBittorrent:
// Prepare (the category before «Cerca ora» and request search) and the
// client (the start-up check, the Status page). A wrapper around the
// adapter would drop them silently, with nothing else failing.
func TestNewDownloaderKeepsQBittorrentParts(t *testing.T) {
	t.Parallel()
	d, err := NewDownloader(config.Config{QBTURL: "http://192.0.2.20:8080", QBTCategory: "eminenza"})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := d.(download.Preparer); !ok {
		t.Errorf("%T is not a download.Preparer: the category would not be made sure of before a search", d)
	}
	if qc, err := client(d); err != nil || qc.Category() != "eminenza" {
		t.Errorf("client = %v, %v", qc, err)
	}
}
