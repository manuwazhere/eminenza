package requests

import (
	"context"
	"log/slog"
	"time"

	"github.com/manuwazhere/eminenza/internal/store"
)

// cancelEpisodeNote is the note of an episode whose item a cancelled pack had
// dropped (markAdopted, DropUnsentEpisodes): it is searched again.
const cancelEpisodeNote = "da cercare di nuovo: la scelta del pacchetto è annullata"

// cancelChoiceNote is the note of an episode that only a release of episodes had,
// whose choice is cancelled.
const cancelChoiceNote = "da cercare di nuovo: la scelta è annullata"

// reopenSeasonIn is the reverse of markAdopted for a download whose choice
// is cancelled (D55, 2b), in the transaction of the cancel, with the old ones of
// the plan already back in their place. The adoption put the season to sent and
// dropped the items of its episodes not sent; now that the pack goes, the season
// is what the library and its other downloads hold (settleSeasonIn): another
// pack that gave a part holds the episodes of its files only. Another pack on
// its way whose files are not known yet holds the season again (packHoldsIn).
// A release of episodes (E01-E02 chosen over E01) had put to sent its episodes
// only: those that nobody else holds are searched again, and that is all.
//
// An old pack still to be put back that never said its episodes (one from
// before they were read) holds those of its files in the library. When their
// names do not say them either, what it lacks is not known: nothing changes.
func reopenSeasonIn(ctx context.Context, tx *store.Store, log *slog.Logger, plan CancelPlan, now time.Time) error {
	cur := plan.Grab
	if cur.Season <= 0 {
		return nil
	}
	imports, err := tx.Imports(ctx, plan.Request.ID)
	if err != nil {
		return err
	}
	for _, o := range plan.Olds {
		if o.Grab.Season != cur.Season || o.Grab.Episode != 0 || o.Grab.State != store.GrabReplaced || len(o.Grab.Gives) > 0 {
			continue
		}
		if _, ok := oldHolding(o.Grab, imports); !ok {
			return nil
		}
	}
	if cur.Episode != 0 {
		return settleSeasonIn(ctx, tx, log, plan.Request.ID, cur.Season, cancelChoiceNote, now)
	}
	if err := settleSeasonIn(ctx, tx, log, plan.Request.ID, cur.Season, cancelEpisodeNote, now); err != nil {
		return err
	}
	grabs, err := tx.Grabs(ctx, plan.Request.ID)
	if err != nil {
		return err
	}
	pack := false
	for _, g := range grabs {
		if g.Season != cur.Season || g.ID == cur.ID {
			continue
		}
		pack = pack || g.Episode == 0 && g.State != store.GrabReplaced && g.State != store.GrabHeld && g.State != store.GrabPartial
		if len(cur.Gives) > 0 {
			if err := packHoldsIn(ctx, tx, g); err != nil {
				return err
			}
		}
	}
	items, err := tx.Items(ctx, plan.Request.ID)
	if err != nil || pack || !seasonIsSent(items, cur.Season) {
		return err
	}
	// Held by its episodes, no more by the pack its note is about.
	return tx.SetItem(ctx, plan.Request.ID, cur.Season, 0, store.StateSent, "tutti gli episodi inviati")
}
