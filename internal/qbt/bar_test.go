package qbt

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/view"
)

// The whole chain of a time left that qBittorrent cannot tell: it says
// 8640000, the adapter makes it unknown and the bar shows no time.
func TestBarWithoutETAFromQBittorrent(t *testing.T) {
	t.Parallel()
	h := "1111111111111111111111111111111111111111"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v2/torrents/info" {
			http.NotFound(w, r)
			return
		}
		json.NewEncoder(w).Encode([]Torrent{{Hash: h, Category: "eminenza", State: "downloading", Progress: .4, DLSpeed: 54_000, ETA: 8640000}})
	}))
	defer srv.Close()
	qc, err := New(Options{URL: srv.URL, Category: "eminenza"})
	if err != nil {
		t.Fatal(err)
	}
	lv := view.Read(context.Background(), NewDownloader(qc), time.Now)
	if !lv.OK {
		t.Fatal("no live reading")
	}
	b := view.BarOf([]store.Grab{{InfoHash: h, State: store.GrabDownloading, Progress: .4}}, lv)
	if !b.Show || b.ETA != "" || b.Text != "40%, 52 KiB/s" {
		t.Errorf("bar = %+v, want no time left", b)
	}
}
