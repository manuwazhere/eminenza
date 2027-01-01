package requests

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"github.com/manuwazhere/eminenza/internal/store"
)

// settleSeasonIn makes the items of a season agree with the library and the
// downloads as they are in tx (message 579). A season is sent only while each
// of its episodes is held by someone: a file in the library, or a download that
// covers it. The episodes decide, never the item of the season nor the title of
// a pack:
//
//   - an episode marked as sent, by its own item or by the one of its season,
//     that nobody holds is searched again, with the note why; one still to
//     come is searched when it airs;
//   - with the season not sent, an episode that is held is sent, or the
//     scheduler would search it; with the season sent, an item of its own that
//     is not goes, as under a pack just sent (DropUnsentEpisodes);
//   - an episode searched already stays as it is, with its note and its row in
//     the schedule;
//   - what the request does not ask for (no item of its own, nor of its season)
//     is not touched.
//
// It is called by whoever takes a download away, holds it or finds it partial,
// after the download is written. A request completed is open again when an
// episode is left with nobody.
func settleSeasonIn(ctx context.Context, tx *store.Store, log *slog.Logger, requestID int64, season int, why string, now time.Time) error {
	if season <= 0 {
		return nil
	}
	items, err := tx.Items(ctx, requestID)
	if err != nil {
		return err
	}
	states := map[int]store.State{}
	for _, it := range items {
		if it.Season == season {
			states[it.Episode] = it.State
		}
	}
	req, err := tx.Request(ctx, requestID)
	if err != nil {
		return err
	}
	grabs, err := tx.Grabs(ctx, requestID)
	if err != nil {
		return err
	}
	imports, err := tx.Imports(ctx, requestID)
	if err != nil {
		return err
	}
	eps, err := tx.Episodes(ctx, requestID)
	if err != nil {
		return err
	}
	whole, asked := states[0] == store.StateSent, states[0] != ""
	var lacked, coming, held []int
	searched, under := false, false
	for _, e := range eps {
		if e.Season != season || e.Episode <= 0 {
			continue
		}
		st, own := states[e.Episode]
		switch {
		case heldNow(grabs, imports, season, e.Episode):
			if asked && !whole && st != store.StateSent {
				held = append(held, e.Episode)
			}
			under = under || whole && own && st != store.StateSent
		case own && st != store.StateSent:
			searched = true
		case !own && !whole:
			// Searched with its season, or not asked for.
		case EpisodeAired(e, AiredCutoff(req, now)):
			lacked = append(lacked, e.Episode)
		default:
			coming = append(coming, e.Episode)
		}
	}
	if len(lacked)+len(coming)+len(held) == 0 && !(whole && searched) {
		if under {
			return tx.DropUnsentEpisodes(ctx, requestID, season)
		}
		return nil
	}
	if len(lacked)+len(coming) > 0 {
		log.Info("episodes that nobody holds any more are searched again", "request", requestID, "season", season, "episodes", lacked, "when_they_air", coming)
	}
	g := store.Grab{RequestID: requestID, Season: season}
	if err := reopenComing(ctx, tx, g, coming); err != nil {
		return err
	}
	for _, e := range held {
		if err := tx.SetItem(ctx, requestID, season, e, store.StateSent, ""); err != nil {
			return err
		}
	}
	if err := searchAgainIn(ctx, tx, log, g, lacked, why, now); err != nil {
		return fmt.Errorf("search again the episodes nobody holds: %w", err)
	}
	return nil
}

// heldNow reports whether somebody holds an episode: a file of the library, or
// a download that covers it.
func heldNow(grabs []store.Grab, imports []store.Import, season, episode int) bool {
	return slices.ContainsFunc(imports, func(im store.Import) bool {
		return im.Season == season && slices.Contains(ImportedEpisodes(im), episode)
	}) || len(coveringGrabs(grabs, imports, targetOf(true, season, []int{episode}), "")) > 0
}
