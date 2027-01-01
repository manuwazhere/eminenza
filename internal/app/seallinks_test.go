package app

import (
	"bytes"
	"context"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/config"
	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/store"
)

// The links of the integrated indexers saved in clear before message 488
// are sealed at the start of serve, the ones to Prowlarr stay, every magnet
// is sealed; a second
// start changes nothing, and the sealed link opens to the one of before.
func TestSealSavedLinks(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "eminenza.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	req, _, err := st.AddRequest(ctx, store.Request{Kind: "movie", TMDBID: 603, Title: "Matrix", Year: 1999}, []store.Item{{}})
	if err != nil {
		t.Fatal(err)
	}
	const site = "https://sito.example/torrent/download/7.chiave0123456789"
	rows := []store.FoundRelease{
		{ReleaseID: "a", Status: store.FoundAccepted, Title: "A", Indexer: "Sito · integrato", DownloadURL: site, MagnetURL: "magnet:?xt=urn:btih:aa"},
		{ReleaseID: "b", Status: store.FoundAccepted, Title: "B", Indexer: "Sito", DownloadURL: "http://prowlarr.lan/1/download?link=x", MagnetURL: "magnet:?xt=urn:btih:bb&tr=p4sskey"},
	}
	if err := st.ReplaceFound(ctx, req.ID, 0, 0, rows); err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{IndexerMode: "both", DataDir: dir, ProwlarrURL: "http://prowlarr.lan/"}
	var logs bytes.Buffer
	log := slog.New(slog.NewTextHandler(&logs, nil))
	SealSavedLinks(ctx, cfg, st, log)
	got, err := st.Found(ctx, req.ID, 0, 0)
	if err != nil || len(got) != 2 {
		t.Fatal(got, err)
	}
	if !indexer.Sealed(got[0].DownloadURL) || !indexer.Sealed(got[0].MagnetURL) || got[1].DownloadURL != rows[1].DownloadURL || !indexer.Sealed(got[1].MagnetURL) {
		t.Fatalf("rows %+v: want the integrated links and every magnet sealed, the links to Prowlarr as they were", got)
	}
	s, err := indexer.LoadSealer(LinkKeyFile(dir))
	if err != nil {
		t.Fatal(err)
	}
	if l, err := s.Open(got[0].DownloadURL); err != nil || l != site {
		t.Errorf("open = %q, %v", l, err)
	}
	if !strings.Contains(logs.String(), "rows=2") || strings.Contains(logs.String(), "chiave") {
		t.Errorf("log %q", logs.String())
	}
	logs.Reset()
	SealSavedLinks(ctx, cfg, st, log)
	if again, _ := st.Found(ctx, req.ID, 0, 0); again[0].DownloadURL != got[0].DownloadURL || logs.Len() != 0 {
		t.Errorf("second start changed %q or logged %q", again[0].DownloadURL, logs.String())
	}
}
