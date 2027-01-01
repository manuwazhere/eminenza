package app

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/embedded"
	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/svcerr"
	"github.com/manuwazhere/eminenza/internal/upnp"
	"github.com/manuwazhere/eminenza/internal/view"
)

// DownloadEngine is what the Download section asks of the embedded engine.
type DownloadEngine interface {
	download.Controller
	SaveRoot() string
	Detail(ctx context.Context, hash string) (embedded.TorrentDetail, error)
	Brake() (last time.Time, lastMinute int)
	LastBrakeReason() embedded.BrakeReason
	// AnotherPort looks for another port of the peers (embedded/peerport.go).
	AnotherPort(ctx context.Context, written int, router bool) (upnp.SearchResult, error)
}

var _ DownloadEngine = (*embedded.Engine)(nil)

// Downloads is the Download section of the web interface over the embedded
// engine: every torrent, with the request it belongs to from the database,
// the panel of one, the actions, the totals and the signals. Every reading
// of the engine respects its context (embedded, reads.go); the web shares
// them among its pages.
type Downloads struct {
	DownloadEngine
	Store *store.Store
	Log   *slog.Logger

	// The free space of the disk of the downloads, read at most once every
	// FreeEvery: the bar is read every second.
	freeMu   sync.Mutex
	freeAt   time.Time
	free     int64
	freeOK   bool
	freeRead func(dir string) (int64, error) // download.FreeSpace; tests replace it
}

// FreeEvery is how long the free space of the disk of the downloads is
// kept before it is read again.
const FreeEvery = 10 * time.Second

// freeSpace is the free space of the disk of the downloads, read again when
// older than FreeEvery; false when it cannot be read.
func (d *Downloads) freeSpace(now time.Time) (int64, bool) {
	d.freeMu.Lock()
	defer d.freeMu.Unlock()
	if !d.freeAt.IsZero() && now.Sub(d.freeAt) < FreeEvery {
		return d.free, d.freeOK
	}
	read := d.freeRead
	if read == nil {
		read = download.FreeSpace
	}
	free, err := read(d.SaveRoot())
	if err != nil && !errors.Is(err, download.ErrFreeSpaceUnknown) {
		d.Log.Warn("downloads: free space of the disk not read", "dir", d.SaveRoot(), "err", err)
	}
	d.free, d.freeOK, d.freeAt = free, err == nil, now
	return d.free, d.freeOK
}

// NewDownloads is the Download section of a downloader that is the
// embedded engine; false for any other (qBittorrent: its own WebUI).
func NewDownloads(d download.Downloader, st *store.Store, log *slog.Logger) (*Downloads, bool) {
	e, ok := d.(DownloadEngine)
	if !ok {
		return nil, false
	}
	if log == nil {
		log = slog.Default()
	}
	return &Downloads{DownloadEngine: e, Store: st, Log: log}, true
}

// Redownload is «Scarica di nuovo»: not over a file changed in the library
// (requests.Redownload).
func (d *Downloads) Redownload(ctx context.Context, hash string) error {
	return requests.Redownload(ctx, d.DownloadEngine, hash)
}

// Items lists every torrent of the engine with the request it belongs to.
// The requests are read with two queries for the whole list; if the
// database does not answer, the torrents come without them.
func (d *Downloads) Items(ctx context.Context) ([]view.DownloadItem, error) {
	ts, err := d.ListAll(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]view.DownloadItem, len(ts))
	for i, t := range ts {
		out[i] = view.DownloadItem{T: t}
	}
	if err := d.addRequests(ctx, out); err != nil {
		d.Log.Warn("downloads: the requests of the torrents", "err", err)
	}
	return out, nil
}

// addRequests names the request of each torrent that has one.
func (d *Downloads) addRequests(ctx context.Context, items []view.DownloadItem) error {
	hashes, err := d.Store.GrabHashes(ctx)
	if err != nil {
		return err
	}
	var reqs map[int64]store.Request
	for i := range items {
		id := requestOf(hashes, items[i].T)
		if id == 0 {
			continue
		}
		if reqs == nil {
			all, err := d.Store.Requests(ctx)
			if err != nil {
				return err
			}
			reqs = make(map[int64]store.Request, len(all))
			for _, r := range all {
				reqs[r.ID] = r
			}
		}
		if r, ok := reqs[id]; ok {
			items[i].RequestID, items[i].RequestTitle = r.ID, view.NameYear(r)
		}
	}
	return nil
}

// requestOf is the request of a grab with any of the hashes of the torrent;
// 0 for none. A v2 hash of 64 digits also matches a grab known by its
// first 40.
func requestOf(hashes map[string]int64, t download.Torrent) int64 {
	for _, h := range t.IDs() {
		if id, ok := hashes[h]; ok {
			return id
		}
		if len(h) == 64 {
			if id, ok := hashes[h[:40]]; ok {
				return id
			}
		}
	}
	return 0
}

// Detail is the panel of a torrent of any role.
func (d *Downloads) Detail(ctx context.Context, hash string) (view.DownloadDetailInput, error) {
	td, err := d.DownloadEngine.Detail(ctx, hash)
	if err != nil {
		return view.DownloadDetailInput{}, err
	}
	items := []view.DownloadItem{{T: td.Torrent}}
	if err := d.addRequests(ctx, items); err != nil {
		d.Log.Warn("downloads: the request of the torrent", "hash", hash, "err", err)
	}
	// Every reader its own copy: td is shared by those who joined the same reading.
	in := view.DownloadDetailInput{Item: items[0], Files: slices.Clone(td.Files), Trackers: slices.Clone(td.Trackers),
		BadPieces: td.BadPieces, Banned: td.Banned, FromPeers: td.FromPeers, FromWebSrc: td.FromWebSeeds}
	for _, p := range td.Peers {
		in.Peers = append(in.Peers, view.PeerInput{Addr: p.Addr, Source: p.Source, Client: p.Client, PeerID: p.PeerID, Network: p.Network,
			Progress: p.Progress, Received: p.Received, Sent: p.Sent, Down: p.Down, Up: p.Up})
	}
	for _, r := range td.Pieces {
		state := view.PieceMissing
		switch {
		case r.Done:
			state = view.PieceDone
		case r.Partial:
			state = view.PiecePartial
		}
		in.Pieces = append(in.Pieces, view.PieceRun{State: state, Length: r.Length})
	}
	return in, nil
}

// Stats are the totals of all time and the signals of the network.
func (d *Downloads) Stats(ctx context.Context) (*view.EngineStats, error) {
	ns, err := d.NetStats(ctx)
	if err != nil {
		return nil, err
	}
	st := &view.EngineStats{AllTimeDown: ns.AllTimeDown, AllTimeUp: ns.AllTimeUp, DHT: ns.DHT, DHTNodes: ns.DHTNodes, LastIncoming: ns.LastIncoming,
		LastIncomingV6: ns.LastIncomingV6, LastIncomingOther: ns.LastIncomingOther, Port: ns.Port, UTP: ns.UTP, Router: ns.Router}
	st.Free, st.FreeKnown = d.freeSpace(time.Now())
	return st, nil
}

// Brake tells when the downloads were last slowed, how many times in the
// last minute, and why.
func (d *Downloads) Brake() view.Brake {
	last, n := d.DownloadEngine.Brake()
	return view.Brake{LastOn: last, LastMinute: n, Reason: string(d.DownloadEngine.LastBrakeReason())}
}

// ChangePort is «Cambia porta» of the Settings page: another port of the peers
// for the values written in the page, saved or not. It lasts some seconds, and
// less when ctx ends (the page was closed): what the search opened on the
// router is closed in any case.
func (d *Downloads) ChangePort(ctx context.Context, w view.PortWritten) view.PortAnswer {
	port, err := strconv.Atoi(strings.TrimSpace(w.Port))
	if err != nil {
		port = -1 // not a port: the one found takes its place
	}
	var down *svcerr.Error
	res, err := d.AnotherPort(ctx, port, w.UPnP == "true" && w.Bind == "")
	switch {
	case errors.Is(err, embedded.ErrPortSearch):
		return view.PortSearchBusy()
	case err != nil && res.Outcome == upnp.Found:
		d.Log.Warn("downloads: the port found is not kept", "port", res.Port, "err", err)
		return view.PortNotKept(res.Port)
	case errors.As(err, &down) && down.Kind == svcerr.Unreachable:
		return view.PortEngineDown()
	case err != nil:
		d.Log.Warn("downloads: another port", "err", err)
		return view.PortSearchFailed()
	}
	return view.PortFound(res, w, port == 0)
}
