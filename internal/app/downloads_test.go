package app

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/config"
	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/embedded"
	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/upnp"
	"github.com/manuwazhere/eminenza/internal/view"
)

// fakeEngine is the engine for the Download section, with torrents given
// by the test.
type fakeEngine struct {
	download.Controller // nil: the methods not used here
	torrents            []download.Torrent
	detail              embedded.TorrentDetail
	net                 download.NetStats
	brakeAt             time.Time
	brakeReason         embedded.BrakeReason
	port                portSearch
}

func (f *fakeEngine) ListAll(context.Context) ([]download.Torrent, error) { return f.torrents, nil }
func (f *fakeEngine) SaveRoot() string                                    { return "/dl" }
func (f *fakeEngine) Detail(context.Context, string) (embedded.TorrentDetail, error) {
	return f.detail, nil
}
func (f *fakeEngine) Brake() (time.Time, int)               { return f.brakeAt, 4 }
func (f *fakeEngine) LastBrakeReason() embedded.BrakeReason { return f.brakeReason }
func (f *fakeEngine) NetStats(context.Context) (download.NetStats, error) {
	return f.net, nil
}

func (f *fakeEngine) AnotherPort(_ context.Context, written int, router bool) (upnp.SearchResult, error) {
	f.port.written, f.port.router = written, router
	return f.port.res, f.port.err
}

// The torrents come with the request of their grab, found by any of their
// hashes (a v2 hash of 64 digits by its first 40 too); one added by hand
// has none.
func TestDownloadsItemsWithTheirRequests(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := openStore(t)
	v1, v2 := strings.Repeat("a", 40), strings.Repeat("b", 64)
	for i, h := range []string{v1, v2[:40]} {
		r, _, err := st.AddRequest(ctx, store.Request{Kind: "movie", TMDBID: 100 + i, Title: []string{"Il nome della rosa", "Lo chiamavano Jeeg Robot"}[i], Year: []int{1986, 2015}[i]}, []store.Item{{}})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := st.AddGrab(ctx, store.Grab{RequestID: r.ID, ReleaseID: "rel" + h, InfoHash: h, Title: "t", Method: "magnet"}); err != nil {
			t.Fatal(err)
		}
	}
	f := &fakeEngine{torrents: []download.Torrent{
		{Hash: v1, InfoHashV1: v1, Name: "Rosa", Role: download.RoleManaged},
		{Hash: v2[:40], InfoHashV2: v2, Name: "Jeeg", Role: download.RoleManaged},
		{Hash: strings.Repeat("c", 40), Name: "Debian", Role: download.RoleManual},
	}}
	d := &Downloads{DownloadEngine: f, Store: st, Log: slog.New(slog.DiscardHandler)}
	items, err := d.Items(ctx)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, it := range items {
		got[it.T.Name] = it.RequestTitle
		if (it.RequestID != 0) != (it.RequestTitle != "") {
			t.Errorf("%s: id %d, title %q", it.T.Name, it.RequestID, it.RequestTitle)
		}
	}
	if got["Rosa"] != "Il nome della rosa (1986)" || got["Jeeg"] != "Lo chiamavano Jeeg Robot (2015)" || got["Debian"] != "" {
		t.Errorf("requests of the torrents = %v", got)
	}
}

// The panel, the totals and the brake in the words of the view.
func TestDownloadsDetailStatsAndBrake(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	at := time.Date(2026, 11, 15, 18, 0, 0, 0, time.UTC)
	f := &fakeEngine{
		detail: embedded.TorrentDetail{Torrent: download.Torrent{Hash: strings.Repeat("c", 40), Name: "Debian", Role: download.RoleManual},
			Peers:  []embedded.Peer{{Addr: "192.0.2.1:6881", Source: "Tr"}},
			Pieces: []embedded.PieceRun{{Done: true, Length: 3}, {Partial: true, Length: 1}, {Length: 2}}, BadPieces: 2, Banned: 1, FromPeers: 10, FromWebSeeds: 5},
		net:     download.NetStats{AllTimeDown: 7, AllTimeUp: 3, DHT: true, DHTNodes: 9, LastIncoming: at, LastIncomingV6: at.Add(1), LastIncomingOther: at.Add(2)},
		brakeAt: at,
	}
	d := &Downloads{DownloadEngine: f, Store: openStore(t), Log: slog.New(slog.DiscardHandler)}
	in, err := d.Detail(ctx, strings.Repeat("c", 40))
	if err != nil {
		t.Fatal(err)
	}
	want := []view.PieceRun{{State: view.PieceDone, Length: 3}, {State: view.PiecePartial, Length: 1}, {State: view.PieceMissing, Length: 2}}
	if len(in.Pieces) != 3 || in.Pieces[0] != want[0] || in.Pieces[1] != want[1] || in.Pieces[2] != want[2] {
		t.Errorf("pieces = %+v, want %+v", in.Pieces, want)
	}
	if in.Item.T.Name != "Debian" || len(in.Peers) != 1 || in.Peers[0].Source != "Tr" || in.BadPieces != 2 || in.Banned != 1 || in.FromWebSrc != 5 {
		t.Errorf("detail = %+v", in)
	}
	st, err := d.Stats(ctx)
	if err != nil || *st != (view.EngineStats{AllTimeDown: 7, AllTimeUp: 3, DHT: true, DHTNodes: 9, LastIncoming: at, LastIncomingV6: at.Add(1), LastIncomingOther: at.Add(2)}) {
		t.Errorf("stats = %+v, %v", st, err)
	}
	if b := d.Brake(); !b.LastOn.Equal(at) || b.LastMinute != 4 {
		t.Errorf("brake = %+v", b)
	}
	f.brakeReason = embedded.BrakeChecks
	if b := d.Brake(); b.Reason != "checks" {
		t.Errorf("brake for the checks = %+v", b)
	}
}

// qBittorrent is not a client of the Download section: its page points to
// its WebUI.
func TestNoDownloadsWithQBittorrent(t *testing.T) {
	t.Parallel()
	cfg := embeddedConfig(t)
	cfg.Downloader = config.DownloaderQBittorrent
	d, err := NewDownloader(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := NewDownloads(d, openStore(t), nil); ok {
		t.Error("qBittorrent taken as the client of the Download section")
	}
}

// changedFile is an engine whose torrent has a file changed in the library.
type changedFile struct {
	DownloadEngine
	dir, hash string
	asked     int
}

func (c *changedFile) ListAll(context.Context) ([]download.Torrent, error) {
	return []download.Torrent{{Hash: c.hash, SavePath: c.dir}}, nil
}
func (c *changedFile) FilesOf(context.Context, string) ([]download.File, error) {
	return []download.File{{Name: "a.mkv", Size: 3}}, nil
}
func (c *changedFile) Redownload(context.Context, string) error { c.asked++; return nil }

// «Scarica di nuovo» of the page passes from the judgement of requests, not
// straight to the engine (message 695).
func TestThePageDoesNotRedownloadOverAChangedFile(t *testing.T) {
	for text, asked := range map[string]int{"abc": 1, "abcd": 0} {
		dir := t.TempDir()
		if err := errors.Join(os.WriteFile(filepath.Join(dir, "a.mkv"), []byte(text), 0o644), os.Link(filepath.Join(dir, "a.mkv"), filepath.Join(dir, "library.mkv"))); err != nil {
			t.Fatal(err)
		}
		e := &changedFile{dir: dir, hash: strings.Repeat("a", 40)}
		d := &Downloads{DownloadEngine: e, Log: slog.New(slog.DiscardHandler)}
		if err := d.Redownload(context.Background(), e.hash); errors.Is(err, requests.ErrLibraryChanged) != (asked == 0) || e.asked != asked {
			t.Errorf("%q: %v, asked %d", text, err, e.asked)
		}
	}
}
