package requests

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/tmdb"
)

// EventSendInterrupted is the event of a send that a process did not finish.
const EventSendInterrupted = "send_interrupted"

// reservedGrace is how long a reserved grab is left alone: a send takes a
// few seconds, a download of the .torrent up to the indexer timeout.
const reservedGrace = 10 * time.Minute

// settleReserved settles the grabs a process recorded and then died without
// finishing (killed between the reservation and the send, or between the send
// and the end of the bookkeeping). Left alone such a grab would cover its item
// for ever, and every later search would be discarded.
//
//   - the torrent is in qBittorrent: the send did happen. The grab becomes
//     downloading and the items it holds are marked sent, as the interrupted
//     run would have done.
//   - the torrent is not there: the send did not happen. The grab is deleted
//     and the item is free for the next search; nothing else about it changed.
//     One that was replaced and was chosen again is replaced once more.
//
// Only grabs older than reservedGrace are looked at.
func (s *Service) settleReserved(ctx context.Context, torrents []download.Torrent) error {
	grabs, err := s.Store.ReservedGrabs(ctx)
	if err != nil {
		return err
	}
	now := s.now()
	for _, g := range grabs {
		if now.Sub(g.SentAt) < reservedGrace {
			continue
		}
		unlock, ok := s.Store.RequestLocks().TryLock(g.RequestID)
		if !ok {
			continue // busy: the next round
		}
		err := s.settleOne(ctx, g, torrents)
		unlock()
		if err != nil {
			return err
		}
	}
	return nil
}

// sendCutNote is the note of a replaced download whose new send was cut before
// its torrent reached the downloader.
const sendCutNote = "sostituito; scelto di nuovo, ma l'invio si è interrotto prima di arrivare ai download"

// sendCutItemNote is the note of an item whose download never reached the
// downloader.
const sendCutItemNote = "da cercare di nuovo: l'invio si è interrotto prima di arrivare ai download"

// settleOne settles one reserved grab, under the lock of its request.
func (s *Service) settleOne(ctx context.Context, g store.Grab, torrents []download.Torrent) error {
	log := s.log().With("request", g.RequestID, "grab", g.ID, "hash", g.InfoHash, "release", g.Title)
	if findTorrent(torrents, g.IDs()...) == nil {
		// One replaced and chosen again (addOrRevive) goes back to what it was,
		// as when the downloader refuses it (takeBackReserved): with the row would
		// go that it was left, or undone, and it would be taken again. A new one
		// has no events yet.
		events, err := s.Store.Events(ctx, g.RequestID)
		if err != nil {
			return err
		}
		err = s.Store.Tx(ctx, func(tx *store.Store) error {
			var err error
			if slices.ContainsFunc(events, func(e store.Event) bool { return e.GrabID == g.ID }) {
				g.State, g.Note = store.GrabReplaced, sendCutNote
				err = tx.UpdateGrab(ctx, g)
			} else {
				err = tx.DeleteGrab(ctx, g.ID)
			}
			if err != nil {
				return err
			}
			// The alternative of a blocked download: its items are sent since
			// then, and nobody has them (message 626).
			if g.Season > 0 {
				return settleSeasonIn(ctx, tx, log, g.RequestID, g.Season, sendCutItemNote, s.now())
			}
			grabs, err := tx.Grabs(ctx, g.RequestID)
			if err != nil {
				return err
			}
			return reopenItemsIn(ctx, tx, log, g, grabs, store.StateRequested, sendCutItemNote, s.now())
		})
		if err != nil {
			return err
		}
		log.Warn("send interrupted before the torrent reached the downloader: reservation cancelled, the item is free")
		s.event(ctx, store.Grab{RequestID: g.RequestID}, EventSendInterrupted,
			fmt.Sprintf("invio interrotto prima che il torrent fosse aggiunto: prenotazione annullata, la voce torna libera (%s)", g.Title), false)
		return nil
	}
	req, err := s.Store.Request(ctx, g.RequestID)
	if err != nil {
		return err
	}
	tg := targetOf(req.Kind == string(tmdb.KindShow), g.Season, GrabEpisodes(g))
	total := 0
	if len(tg.Episodes) > 0 {
		total, _ = s.seasonEpisodes(ctx, req, g.Season)
	}
	err = s.Store.Tx(ctx, func(tx *store.Store) error {
		if err := tx.SetGrabState(ctx, g.ID, store.GrabDownloading); err != nil {
			return err
		}
		return markAdopted(ctx, tx, req, tg, total, "invio ripreso dopo un'interruzione")
	})
	if err != nil {
		return err
	}
	log.Warn("send interrupted after the torrent reached the downloader: grab and items completed")
	s.event(ctx, g, EventSendInterrupted, fmt.Sprintf("invio interrotto dopo l'aggiunta del torrent: completato (%s)", g.Title), false)
	return nil
}
