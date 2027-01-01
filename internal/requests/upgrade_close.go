package requests

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/store"
)

// EventUpgradeClosed: a grab of the automatic replacement (D48) left open
// (blocked, held, or its torrent gone) was closed so that the item can be
// searched again: replaced, its release discarded for good.
const EventUpgradeClosed = "upgrade_closed"

// sharedSuffix ends the note of a grab given up whose torrent another
// request uses: it stays.
const sharedSuffix = ": il torrent resta, serve anche a un'altra richiesta"

// The notes of a grab of the automatic replacement that CloseUpgrade closes.
const (
	upgradeClosedNote     = "sostituzione automatica chiusa"
	upgradeClosedGoneNote = upgradeClosedNote + ": il torrent non c'è più"
	upgradeClosedSharedNo = upgradeClosedNote + sharedSuffix
	upgradeClosedElseNote = upgradeClosedNote + ": il torrent non è più nella nostra categoria, lasciato com'è"
)

// CloseUpgrade closes a grab of the automatic replacement (MethodUpgrade,
// D48) that stayed open as blocked (stalled), held or missing, so that the
// item is searched again at its interval. Any other method, and any other
// state (a partial one too: it has given its files already), is left alone
// and closed is false.
//
// The torrent, if there is one, goes by the one decision of every removal:
// seedDecision (a complete one below the minimum ratio of the engine seeds
// on to it) and filesVerdict (its files only when they are inside the folder
// of the downloads and no other torrent uses them: the files of the library
// are never among them); one that serves another request stays. Then the
// grab becomes replaced and its release is discarded for good, in one
// transaction, and the old grab of the item, which waited for this one to be
// imported, is imported again (oldImportedState) at once, so that the search
// of the same round sees the item covered.
//
// It tries the lock of the request, as finishReplacements does, and does
// nothing (false, nil) if it is busy: the request is skipped until the next
// round. The lock is kept while the torrent is removed, as there. A torrent being checked is not touched:
// ErrTorrentChecking, and the grab stays as it is for the next round.
func (s *Service) CloseUpgrade(ctx context.Context, requestID, grabID int64) (closed bool, err error) {
	unlock, ok := s.Store.RequestLocks().TryLock(requestID)
	if !ok {
		return false, nil // busy: skipped until the next round
	}
	defer unlock()

	grabs, err := s.Store.Grabs(ctx, requestID)
	if err != nil {
		return false, err
	}
	i := slices.IndexFunc(grabs, func(g store.Grab) bool { return g.ID == grabID })
	if i < 0 {
		return false, nil
	}
	g := grabs[i]
	if g.Method != MethodUpgrade || (g.State != store.GrabStalled && g.State != store.GrabHeld && g.State != store.GrabMissing) {
		return false, nil
	}
	if busy, err := s.Store.HasSwapForGrab(ctx, g.ID); err != nil || busy {
		return false, err // an import of it is under way
	}
	log := s.log().With("request", g.RequestID, "grab", g.ID, "hash", g.InfoHash, "title", g.Title)
	if old, ok, err := s.groupOld(ctx, g, grabs); err != nil {
		return false, err
	} else if ok {
		// One of a group: without it the others are no use.
		members, err := s.groupOf(ctx, old, grabs)
		if err != nil {
			return false, err
		}
		return true, s.dropGroup(ctx, old, members, groupDroppedNote, "una è ferma o non è più fra i download", log)
	}

	// The old grabs of the item that wait for this one, before it changes.
	pending, err := s.Store.RemovePendingGrabs(ctx)
	if err != nil {
		return false, err
	}
	var olds []store.Grab
	for _, o := range pending {
		if o.RequestID != g.RequestID || o.State != store.GrabReplaced {
			continue
		}
		target, err := s.replacementTarget(ctx, o, g)
		if err != nil {
			return false, err
		}
		if target {
			olds = append(olds, o)
		}
	}

	note := upgradeClosedGoneNote
	if g.State != store.GrabMissing {
		t, err := getTorrent(ctx, s.Torrents, g.IDs()...)
		switch {
		case errors.Is(err, download.ErrNoTorrent):
			// Gone: nothing to remove.
		case errors.Is(err, download.ErrNotOurs):
			note = upgradeClosedElseNote
		case err != nil:
			return false, fmt.Errorf("read the torrent of the grab %d: %w", g.ID, err)
		default:
			if note, err = s.removeChosenTorrent(ctx, g, t, upgradeClosedNote, "the automatic replacement", log); err != nil {
				return false, err
			}
		}
	}

	g.State, g.Note = store.GrabReplaced, note
	err = s.Store.Tx(ctx, func(tx *store.Store) error {
		return closeGrabIn(ctx, tx, g, EventUpgradeClosed, "sostituzione automatica chiusa")
	})
	if err != nil {
		return false, fmt.Errorf("close the grab %d of the automatic replacement: %w", g.ID, err)
	}
	log.Info("grab of the automatic replacement closed: its release is discarded", "note", note)

	for _, o := range olds {
		s.oldImportedState(ctx, o, log)
	}
	return true, nil
}

// closeGrabIn closes, in the transaction tx, a grab whose replacement is
// given up (g carries its new state and note): it is saved, the library
// replacement saved for it is forgotten, its release is discarded for good
// (reason) and the event kind is written with its note.
func closeGrabIn(ctx context.Context, tx *store.Store, g store.Grab, kind, reason string) error {
	if err := tx.UpdateGrab(ctx, g); err != nil {
		return err
	}
	if err := tx.DeleteReplacements(ctx, g.ID); err != nil {
		return err
	}
	if err := discardGrab(ctx, tx, g, reason); err != nil {
		return err
	}
	return tx.AddEvent(ctx, store.Event{RequestID: g.RequestID, GrabID: g.ID, Kind: kind, Message: g.Note + ": " + g.Title})
}

// chosenDecision is what happens to the torrent of a grab whose replacement
// is given up (CloseUpgrade, CancelReplacement): the one decision of every
// removal.
type chosenDecision struct {
	shared bool // it serves another request too: it stays
	seed   SeedState
	files  bool
	why    string // why the files stay
}

// decideChosenTorrent is that decision for the torrent t of the grab g: kept
// when another request uses it, else seedDecision (ErrTorrentChecking while
// the engine checks its pieces) and filesVerdict, never the files of a
// torrent whose paths are unsafe or that are another torrent's.
func (s *Service) decideChosenTorrent(ctx context.Context, g store.Grab, t download.Torrent, log *slog.Logger) (chosenDecision, error) {
	var d chosenDecision
	if ids, err := s.Store.RequestsWithHashes(ctx, g.IDs()...); err != nil {
		return d, fmt.Errorf("read the requests of the torrent of the grab %d: %w", g.ID, err)
	} else if len(ids) > 1 {
		d.shared = true
		return d, nil
	}
	d.seed = seedDecision(s.Torrents, t, true, RetireInBackground)
	if d.seed.Checking {
		return d, ErrTorrentChecking
	}
	d.files, d.why = filesVerdict(ctx, s.Torrents, s.SavePath, t, nil, log)
	return d, nil
}

// removeChosenTorrent takes away the torrent t of the grab g with the one
// decision of every removal, and says in Italian what was done, after the
// prefix of the note (upgradeClosedNote, replaceCancelledNote); what names
// the grab in the log ("the automatic replacement"). An error
// leaves everything as it was (ErrTorrentChecking when the engine is
// checking the pieces).
func (s *Service) removeChosenTorrent(ctx context.Context, g store.Grab, t download.Torrent, prefix, what string, log *slog.Logger) (string, error) {
	d, err := s.decideChosenTorrent(ctx, g, t, log)
	if err != nil {
		return "", err
	}
	if d.shared {
		log.Info("torrent of " + what + " serves another request too, kept")
		return prefix + sharedSuffix, nil
	}
	r, err := disposeAt(ctx, s.Torrents, t.Hash, d.seed, d.files, log, slog.LevelInfo, "torrent of "+what+" closed",
		"content_path", t.ContentPath, "save_path", s.SavePath)
	if err != nil {
		return "", err
	}
	files, why := d.files, d.why
	if r.kept {
		files, why = false, keptMeanwhile
	}
	switch {
	case r.retired:
		return prefix + ": il torrent resta a seminare fino al minimo di rapporto, poi si toglie da solo", nil
	case files:
		return prefix + ": torrent tolto con i file", nil
	}
	return prefix + ": torrent tolto, file tenuti (" + why + ")", nil
}
