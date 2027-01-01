package requests

import (
	"context"
	"fmt"
	"log/slog"
	"slices"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/store"
)

// NoAltSearchesLimit is how many searches of a season pack that is blocked
// without an alternative (or whose torrent is gone) are made before the pack
// is held, or discarded (D42).
const NoAltSearchesLimit = 3

// Event kinds of D42.
const (
	// EventHeld: a blocked pack found no alternative in three searches; its
	// torrent stays and the episodes of the season are searched.
	EventHeld = "held"
	// EventHeldGone: a held pack is no longer in the downloader; discarded.
	EventHeldGone = "held_gone"
	// EventMissingDiscarded: a pack whose torrent is gone was searched three
	// times; discarded, the season is searched again as usual.
	EventMissingDiscarded = "missing_discarded"
)

const (
	heldNote       = "pacchetto bloccato senza alternative dopo 3 ricerche: cerco le puntate, il pacchetto resta"
	heldItemNote   = "pacchetto bloccato in sospeso: cerco le puntate"
	heldGoneNote   = "pacchetto in sospeso non più fra i download: scartato, le puntate continuano; gli eventuali file parziali restano nei download"
	missingGoneMsg = "pacchetto non più fra i download dopo 3 ricerche: scartato, la stagione si cerca di nuovo; gli eventuali file parziali restano nei download"
)

func isPack(g store.Grab) bool { return g.Season > 0 && g.Episode == 0 }

// BlockedSearchable reports whether the search of the blocked downloads takes
// up a grab: a blocked one, or a season pack whose torrent is gone (movies
// and episodes gone are not searched). Never a held pack nor one adopted by
// hand, nor one of the automatic replacement (D48).
func BlockedSearchable(g store.Grab) bool {
	if g.Method == MethodAdopted || g.Method == MethodUpgrade {
		return false
	}
	return g.State == store.GrabStalled || g.State == store.GrabMissing && isPack(g)
}

// packWaitedByReplacement reports whether an old grab of the request, replaced
// and with remove_pending, still with imports rows in the library, waits for
// the pack g to be imported (replacementTarget): a pack chosen by hand over
// episodes already in the library (D36). Such a pack is never held nor
// discarded for its torrent being gone: the old episodes are in the library
// only until it is imported, and holding it would restore them
// (oldImportedState) and throw the choice away.
func (s *Service) packWaitedByReplacement(ctx context.Context, g store.Grab) (bool, error) {
	grabs, err := s.Store.Grabs(ctx, g.RequestID)
	if err != nil {
		return false, err
	}
	imports, err := s.Store.Imports(ctx, g.RequestID)
	if err != nil {
		return false, err
	}
	for _, o := range grabs {
		if o.State != store.GrabReplaced || !o.RemovePending ||
			!slices.ContainsFunc(imports, func(im store.Import) bool { return im.GrabID == o.ID }) {
			continue
		}
		if target, err := s.replacementTarget(ctx, o, g); err != nil || target {
			return target, err
		}
	}
	return false, nil
}

// countNoAlternative counts a search of a blocked pack that found no
// alternative; the third one holds the pack: in one transaction it becomes
// held with its note and event, and the season goes from sent to chosen, so
// that its episodes are searched (the way of a pack that cannot be fetched).
// Any other grab is not counted. n is the count after this search. A pack
// that episodes in the library wait for (packWaitedByReplacement) is not
// counted: it stays blocked, the count where it was, and the old episodes go
// on waiting.
func (s *Service) countNoAlternative(ctx context.Context, g store.Grab, log *slog.Logger) (held bool, n int, err error) {
	if g.State != store.GrabStalled || !isPack(g) {
		return false, 0, nil
	}
	if waited, err := s.packWaitedByReplacement(ctx, g); err != nil || waited {
		return false, g.NoAltSearches, err
	}
	n = g.NoAltSearches + 1
	if n < NoAltSearchesLimit {
		return false, n, s.Store.SetNoAltSearches(ctx, g.ID, n)
	}
	g.State, g.Note = store.GrabHeld, heldNote
	err = s.Store.Tx(ctx, func(tx *store.Store) error {
		if err := tx.UpdateGrab(ctx, g); err != nil {
			return err
		}
		if err := tx.SetNoAltSearches(ctx, g.ID, 0); err != nil {
			return err
		}
		if err := tx.AddEvent(ctx, store.Event{RequestID: g.RequestID, GrabID: g.ID, Kind: EventHeld, Message: heldNote + ": " + g.Title}); err != nil {
			return err
		}
		if err := settleSeasonIn(ctx, tx, log, g.RequestID, g.Season, heldItemNote, s.now()); err != nil {
			return err
		}
		return tx.SetItem(ctx, g.RequestID, g.Season, 0, store.StateChosen, heldItemNote)
	})
	if err != nil {
		return false, n, fmt.Errorf("hold the blocked pack %d: %w", g.ID, err)
	}
	log.Warn("blocked pack held after searches without an alternative: its episodes are searched", "searches", n)
	return true, 0, nil
}

// countMissingPack counts a search of a season pack whose torrent is gone;
// every search counts, with or without releases found, and none replaces
// anything. The third discards the grab (replaced, its release discarded for
// good) and the season goes back to chosen: it is searched as usual. No file
// is removed: without a torrent there is no filesVerdict, and what was
// downloaded stays where it is (the note says it). A pack that episodes in
// the library wait for (packWaitedByReplacement) is neither counted nor
// discarded: the old episodes go on waiting, told that the new download is
// gone (waitingMissing), as before D42.
func (s *Service) countMissingPack(ctx context.Context, g store.Grab, log *slog.Logger) (discarded bool, n int, err error) {
	if waited, err := s.packWaitedByReplacement(ctx, g); err != nil || waited {
		return false, g.NoAltSearches, err
	}
	n = g.NoAltSearches + 1
	if n < NoAltSearchesLimit {
		return false, n, s.Store.SetNoAltSearches(ctx, g.ID, n)
	}
	g.State, g.Note = store.GrabReplaced, missingGoneMsg
	err = s.Store.Tx(ctx, func(tx *store.Store) error {
		if err := tx.UpdateGrab(ctx, g); err != nil {
			return err
		}
		if err := tx.SetNoAltSearches(ctx, g.ID, 0); err != nil {
			return err
		}
		if err := discardGrab(ctx, tx, g, "pacchetto non più fra i download"); err != nil {
			return err
		}
		if err := tx.AddEvent(ctx, store.Event{RequestID: g.RequestID, GrabID: g.ID, Kind: EventMissingDiscarded, Message: missingGoneMsg + ": " + g.Title}); err != nil {
			return err
		}
		if err := settleSeasonIn(ctx, tx, log, g.RequestID, g.Season, missingGoneMsg, s.now()); err != nil {
			return err
		}
		return tx.SetItem(ctx, g.RequestID, g.Season, 0, store.StateChosen, missingGoneMsg)
	})
	if err != nil {
		return false, n, fmt.Errorf("discard the missing pack %d: %w", g.ID, err)
	}
	log.Warn("pack gone from the downloader discarded after searches: the season is searched again", "searches", n)
	return true, 0, nil
}

// checkHeld looks at a held pack (D42). Gone from the client it is
// discarded at once (replaced, or partial if some of its files are in the
// library; release discarded for good, no file removed: there is no torrent
// left to decide on) and its episodes go on being searched. Present, it is
// never rewritten blocked, nor replaced by the search of blocked downloads:
// it follows the progress, and then
//   - a torrent in conflict, or with paths outside its folder, goes without
//     files; one in error waits with the reason (held_complete.go);
//   - complete, it is compared with the episodes of its season and imported
//     as D42 says (completeHeld);
//   - not complete, with every episode of the season imported, it goes with
//     its partial files (dropHeldIfAllImported).
//
// With dry nothing is saved, removed, swapped or sent.
func (s *Service) checkHeld(ctx context.Context, g store.Grab, t *download.Torrent, log *slog.Logger, dry bool) (Check, error) {
	c := Check{Torrent: t}
	if t == nil {
		imports, err := s.Store.Imports(ctx, g.RequestID)
		if err != nil {
			return c, err
		}
		hasImports := slices.ContainsFunc(imports, func(im store.Import) bool { return im.GrabID == g.ID })
		if dry {
			c.Grab, c.Action = g, "pacchetto in sospeso non più fra i download: verrebbe scartato"
			return c, nil
		}
		// Gone with some of its files already in the library (it gave the
		// missing episodes and its removal was cut before it was saved):
		// partial, as it would have been, so that its imports stay counted.
		g.State, g.Note = store.GrabReplaced, heldGoneNote
		if hasImports {
			g.State = store.GrabPartial
		}
		err = s.Store.Tx(ctx, func(tx *store.Store) error {
			if err := tx.UpdateGrab(ctx, g); err != nil {
				return err
			}
			if err := discardGrab(ctx, tx, g, "pacchetto in sospeso non più fra i download"); err != nil {
				return err
			}
			return tx.AddEvent(ctx, store.Event{RequestID: g.RequestID, GrabID: g.ID, Kind: EventHeldGone, Message: heldGoneNote + ": " + g.Title})
		})
		if err != nil {
			return c, fmt.Errorf("discard the held pack %d: %w", g.ID, err)
		}
		log.Warn("held pack gone from the downloader: discarded, its episodes go on being searched")
		c.Grab, c.Action = g, heldGoneNote
		return c, nil
	}
	if g.AddHashes(t.IDs()...) {
		log.Info("learned more hashes of the torrent", "hashes", g.IDs())
	}
	if t.Progress > g.Progress {
		g.ProgressAt = s.now()
	}
	g.Progress = t.Progress
	switch {
	case t.Conflict:
		// A send that failed (its files would land on another torrent's):
		// it goes without files, the release is not at fault.
		return s.heldBroken(ctx, g, c, false, log, dry)
	case t.Invalid:
		// Paths outside its folder: it can never go on (discardGrab, as any
		// torrent with such paths).
		return s.heldBroken(ctx, g, c, true, log, dry)
	case t.State == download.StateError:
		note := "file mancanti o errore del client"
		if t.Detail != "" {
			note += " (" + t.Detail + ")"
		}
		return s.heldStay(ctx, g, c, note, log, dry)
	}
	// The note of a wait is cleared only where the pack just follows its
	// download: a wait that goes on keeps the note it has, so that it is
	// told once.
	follow := func(action string) (Check, error) {
		if heldNoteIsWait(g.Note) {
			g.Note = heldNote
		}
		c.Grab, c.Action = g, action
		return c, s.saveGrab(ctx, g, dry)
	}
	if t.Progress >= 1 && (settling(t.State) || t.Checking) {
		// Complete, but the client is still moving or checking the files:
		// decided at a round after.
		return follow("pacchetto in sospeso, in completamento (" + t.Detail + ")")
	}
	if t.Progress >= 1 {
		if s.Library != nil {
			return s.completeHeld(ctx, g, t, log, dry)
		}
	} else if cc, done, err := s.dropHeldIfAllImported(ctx, g, c, log, dry); err != nil || done {
		return cc, err
	}
	return follow("pacchetto in sospeso")
}
