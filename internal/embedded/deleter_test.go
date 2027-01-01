package embedded

import (
	"context"
	"io"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/store"
)

// The engine is a requests.Retirer, so the deletion of a request decides
// with it about the minimum ratio.
var _ requests.Retirer = (*Engine)(nil)

// And it says when the disk of the downloads is away, as the monitor asks
// before it removes a replaced torrent (requests.finishReplacement).
var _ interface{ DiskGone() bool } = (*Engine)(nil)

// Deleting a request with the engine, «delete everything»: its complete
// torrent below the minimum (ratio 0, nobody downloaded it) is left to
// seed, retiring, with its files; its magnet without metadata (not
// complete) goes at once.
func TestDeleteRequestRetiresItsTorrent(t *testing.T) {
	t.Parallel()
	cfg := testConfig(t)
	st := cfg.DB.(*store.Store)
	ctx := context.Background()
	data := makeTorrent(t, cfg.DownloadDir, "Film", 64<<10, map[string]int{"": 256 << 10})
	h := mustHashes(t, data).V1
	magnet := strings.Repeat("d", 40)
	e := open(t, cfg)
	if err := e.Add(ctx, download.AddOptions{Files: []download.TorrentFile{{Data: data}}, URLs: []string{"magnet:?xt=urn:btih:" + magnet}}); err != nil {
		t.Fatal(err)
	}
	settled(t, e, h, 1)

	r, _, err := st.AddRequest(ctx, store.Request{Kind: "movie", TMDBID: 1, Title: "Film"}, []store.Item{{}})
	if err != nil {
		t.Fatal(err)
	}
	for _, hash := range []string{h, magnet} {
		if _, err := st.AddGrab(ctx, store.Grab{RequestID: r.ID, ReleaseID: hash, InfoHash: hash, Title: "Release " + hash[:4], Method: "torrent"}); err != nil {
			t.Fatal(err)
		}
	}
	d := &requests.Deleter{Store: st, Torrents: e, SavePath: e.SaveRoot(), Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	plan, err := d.Plan(ctx, r.ID, requests.DeleteAll)
	if err != nil {
		t.Fatal(err)
	}
	if tp := plan.Torrents[0]; !tp.Retire || tp.Remove || !tp.Complete || tp.Ratio != 0 || tp.MinRatio != 1 || !tp.DeleteFiles {
		t.Errorf("plan of the complete torrent = %+v, want it retiring at the minimum 1", tp)
	}
	if tp := plan.Torrents[1]; tp.Retire || !tp.Remove || tp.Complete {
		t.Errorf("plan of the magnet = %+v, want it removed at once", tp)
	}
	if _, err := d.Execute(ctx, plan); err != nil {
		t.Fatalf("Execute: %v", err)
	}
	all, err := e.ListAll(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 1 || all[0].Hash != h || all[0].Role != download.RoleRetiring {
		t.Errorf("torrents left = %+v, want only the complete one, retiring", all)
	}
	if !exists(filepath.Join(cfg.DownloadDir, "Film")) {
		t.Error("the files of the retiring torrent are gone")
	}
	if _, err := st.Request(ctx, r.ID); err == nil {
		t.Error("request still in the database")
	}
}
