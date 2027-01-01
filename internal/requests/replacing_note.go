package requests

import (
	"context"

	"github.com/manuwazhere/eminenza/internal/store"
)

// clearReplacingNotes takes the note «sostituzione avviata…» (D48) off the
// library rows of the season of an automatic replacement that has just been
// imported: the replacement is no longer on its way, and the row would say so
// until the next search rewrites it. Only the note and the last result are
// cleared (the times are the row's own); a row of another season, one of
// another kind and one with another result are left alone, and so are all of
// them while another automatic replacement of the season is still on its way.
func (s *Service) clearReplacingNotes(ctx context.Context, g store.Grab) error {
	return s.Store.Tx(ctx, func(tx *store.Store) error { return clearReplacingNotesIn(ctx, tx, g) })
}

// clearReplacingNotesIn is clearReplacingNotes in the transaction tx.
func clearReplacingNotesIn(ctx context.Context, tx *store.Store, g store.Grab) error {
	grabs, err := tx.Grabs(ctx, g.RequestID)
	if err != nil {
		return err
	}
	for _, o := range grabs {
		if o.ID != g.ID && o.Method == MethodUpgrade && o.Season == g.Season && replacementOnItsWay(o.State) {
			return nil
		}
	}
	rows, err := tx.Schedules(ctx, g.RequestID)
	if err != nil {
		return err
	}
	for _, row := range rows {
		if row.Season != g.Season || row.Kind != store.ScheduleLibrary || row.LastResult != ResultLibraryReplacing {
			continue
		}
		row.LastResult, row.LastNote = "", ""
		if err := tx.SaveSchedule(ctx, row); err != nil {
			return err
		}
	}
	return nil
}

// replacementOnItsWay says whether a grab in this state is a torrent that
// still has to arrive (not imported, not given up).
func replacementOnItsWay(st store.GrabState) bool {
	switch st {
	case store.GrabReserved, store.GrabDownloading, store.GrabCompleted, store.GrabStalled, store.GrabHeld, store.GrabMissing:
		return true
	}
	return false
}
