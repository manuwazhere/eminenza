package requests

import (
	"context"
	"fmt"

	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/tmdb"
)

// StopFollowing is the second touch of «Segui le future stagioni»: it stops
// following the request. When the request is only the following (no season
// asked, no grab, so no torrent and nothing on the disk) there is nothing to
// decide and nothing to keep, so it is removed whole, in one transaction
// that looks at what is there at that moment; removed says so. With a season
// or a grab it is SetFollowed(false), as before.
func (s *Service) StopFollowing(ctx context.Context, id int64) (req store.Request, removed bool, err error) {
	err = s.Store.Tx(ctx, func(tx *store.Store) error {
		r, err := tx.Request(ctx, id)
		if err != nil {
			return err
		}
		if r.Kind != string(tmdb.KindShow) {
			return ErrNotShow
		}
		items, err := tx.Items(ctx, id)
		if err != nil {
			return err
		}
		grabs, err := tx.Grabs(ctx, id)
		if err != nil {
			return err
		}
		if len(items) > 0 || len(grabs) > 0 {
			return nil
		}
		if err := tx.DeleteRequest(ctx, id); err != nil {
			return err
		}
		req, removed = r, true
		return nil
	})
	if err != nil {
		return store.Request{}, false, fmt.Errorf("stop following request %d: %w", id, err)
	}
	if removed {
		s.log().Info("request removed: only the following, nothing asked", "request", req.ID, "title", req.Title)
		return req, true, nil
	}
	req, err = s.SetFollowed(ctx, id, false)
	return req, false, err
}
