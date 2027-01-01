package app

import (
	"context"
	"log/slog"
	"testing"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/embedded"
)

// sharedDetail is an engine whose reading of the panel is the same value
// for every reader, as it is for those who join the same reading.
type sharedDetail struct {
	DownloadEngine
	td embedded.TorrentDetail
}

func (s sharedDetail) Detail(context.Context, string) (embedded.TorrentDetail, error) {
	return s.td, nil
}

// Every reader of the panel has its own copy of the files and the trackers:
// what one changes, the reading the others share does not see.
func TestDetailCopiesWhatTheReadersShare(t *testing.T) {
	td := embedded.TorrentDetail{Torrent: download.Torrent{Hash: "aa"}, Files: []download.File{{Name: "a.mkv"}}, Trackers: []download.Tracker{{URL: "udp://a:1"}}}
	d := &Downloads{DownloadEngine: sharedDetail{td: td}, Store: openStore(t), Log: slog.New(slog.DiscardHandler)}
	in, err := d.Detail(context.Background(), "aa")
	if err != nil {
		t.Fatal(err)
	}
	in.Files[0].Name, in.Trackers[0].URL = "b.mkv", "udp://b:1"
	if td.Files[0].Name != "a.mkv" || td.Trackers[0].URL != "udp://a:1" {
		t.Errorf("a reader changed the shared reading: files %+v, trackers %v", td.Files, td.Trackers)
	}
}
