package requests

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/manuwazhere/eminenza/internal/download"
)

// A torrent has several identifiers: a hybrid one (BitTorrent v1 and v2) has
// two hashes, and qBittorrent may list it under its v2 hash cut to 40 digits
// while the grab holds the v1 hash. Torrents and grabs are therefore always
// compared by set: they are the same when any identifier is the same.

// findTorrent returns the torrent of the list that has any of the ids, or nil.
func findTorrent(torrents []download.Torrent, ids ...string) *download.Torrent {
	for i := range torrents {
		if torrents[i].Has(ids...) {
			return &torrents[i]
		}
	}
	return nil
}

// torrentGetter is the part of the qBittorrent client getTorrent uses.
type torrentGetter interface {
	Get(ctx context.Context, hash string) (download.Torrent, error)
}

// getTorrent reads the torrent that has any of the ids from qBittorrent. It
// gives download.ErrNoTorrent only when none of them is found, and download.ErrNotOurs
// as soon as one is in another category.
func getTorrent(ctx context.Context, tr torrentGetter, ids ...string) (download.Torrent, error) {
	var last error = download.ErrNoTorrent
	for _, id := range ids {
		t, err := tr.Get(ctx, id)
		switch {
		case err == nil:
			return t, nil
		case errors.Is(err, download.ErrNoTorrent):
			last = err
		default:
			return download.Torrent{}, err
		}
	}
	if len(ids) == 0 {
		return download.Torrent{}, fmt.Errorf("no hash to look for: %w", download.ErrNoTorrent)
	}
	return download.Torrent{}, fmt.Errorf("torrent %s: %w", strings.Join(ids, " / "), last)
}
