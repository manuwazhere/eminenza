package requests

import (
	"context"
	"log/slog"
	"slices"
	"time"

	"github.com/manuwazhere/eminenza/internal/store"
)

const grownNote = "puntata aggiunta da TMDB dopo che la stagione era stata inviata"

// SeasonGrownIn puts to search the episodes added, that TMDB lists now and did
// not when the season was sent (a show whose episodes are listed as they come
// out): sent, the season would never be looked at again. A pack imported holds
// from now on the episodes of its files only, chosen by hand too (message
// 550); one still on its way holds the season as before, and so does a pack of
// several seasons chosen by hand, or one imported as it is, whose files do not
// say their episodes. The episodes are saved already, in the transaction tx.
func SeasonGrownIn(ctx context.Context, tx *store.Store, log *slog.Logger, requestID int64, season int, added []int, now time.Time) error {
	items, err := tx.Items(ctx, requestID)
	if err != nil {
		return err
	}
	if !slices.ContainsFunc(items, func(it store.Item) bool {
		return it.Season == season && it.Episode == 0 && it.State == store.StateSent
	}) {
		return nil // searched already
	}
	grabs, err := tx.Grabs(ctx, requestID)
	if err != nil {
		return err
	}
	imports, err := tx.Imports(ctx, requestID)
	if err != nil {
		return err
	}
	for i, g := range grabs {
		if g.Season != season || g.Episode != 0 || g.State != store.GrabImported || byHand(g) && !onlyItsFiles(g) || libraryState(g, imports, added) != store.GrabPartial {
			continue
		}
		if err := tx.SetGrabState(ctx, g.ID, store.GrabPartial); err != nil {
			return err
		}
		grabs[i].State = store.GrabPartial
	}
	var lacked []int
	for _, e := range added {
		if len(coveringGrabs(grabs, imports, targetOf(true, season, []int{e}), "")) == 0 {
			lacked = append(lacked, e)
		}
	}
	if len(lacked) == 0 {
		return nil
	}
	log.Info("episodes added to a season already sent: searched", "request", requestID, "season", season, "episodes", lacked)
	return searchAgainIn(ctx, tx, log, store.Grab{RequestID: requestID, Season: season}, lacked, grownNote, now)
}
