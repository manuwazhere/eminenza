package app

import (
	"context"
	"slices"
	"strings"

	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/integrated"
	"github.com/manuwazhere/eminenza/internal/store"
)

// Origins says which indexer a torrent added by hand comes from (message
// 485, A), read when the page asks, with no column: the hosts of its
// trackers, of its comment and of its source, as the embedded engine keeps
// it (engine_torrents: the .torrent whole, or the magnet and the trackers),
// against the domains of the integrated indexers. With qBittorrent the
// table of the engine is empty and nothing is said.
type Origins struct {
	Store *store.Store
}

// GrabOrigins are the names of the indexers the torrent of g comes from;
// none when it is not in the engine or no indexer matches. Only names come
// out: never a tracker address, which may carry a passkey.
func (o *Origins) GrabOrigins(ctx context.Context, g store.Grab) ([]string, error) {
	ts, err := o.Store.EngineTorrents(ctx)
	if err != nil {
		return nil, err
	}
	ids := g.IDs()
	i := slices.IndexFunc(ts, func(t store.EngineTorrent) bool {
		for _, h := range []string{t.Hash, t.V1, t.V2} {
			if h != "" && slices.Contains(ids, strings.ToLower(h)) {
				return true
			}
		}
		return false
	})
	if i < 0 {
		return nil, nil
	}
	hosts := TorrentRowHosts(ts[i])
	if len(hosts) == 0 {
		return nil, nil
	}
	ixs, err := o.Store.Indexers(ctx)
	if err != nil {
		return nil, err
	}
	return integrated.Origins(ixs, hosts), nil
}

// TorrentRowHosts are the hosts a torrent of the engine names: of its
// .torrent (trackers, comment, source), of its magnet, and of the trackers
// kept with it.
func TorrentRowHosts(t store.EngineTorrent) []string {
	var hosts []string
	add := func(hs ...string) {
		for _, h := range hs {
			if h != "" && !slices.Contains(hosts, h) {
				hosts = append(hosts, h)
			}
		}
	}
	if len(t.Metainfo) > 0 {
		if hs, err := indexer.TorrentHosts(t.Metainfo); err == nil {
			add(hs...)
		}
	}
	add(indexer.MagnetHosts(t.Magnet)...)
	for _, tier := range t.Trackers {
		for _, tr := range tier {
			add(indexer.Host(tr))
		}
	}
	return hosts
}
