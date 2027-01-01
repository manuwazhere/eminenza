package requests

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/tmdb"
)

// EventItemLost is the event of an item found sent without a download.
const EventItemLost = "item_lost"

// lostNote is the note of an item reopenLost makes to search again.
const lostNote = "da cercare di nuovo: risultava inviata senza un download"

// lostItem is an item seen lost, as it was: one written meanwhile is
// another.
type lostItem struct {
	request, season, episode, updated int64
	lost                              string // the episodes, for a season
}

// reopenLost is the safety net of the monitor: an item sent that no grab
// covers and of which nothing was imported cannot be, and nobody would ever
// look at it again. Found so in two rounds one after the other, with nothing
// written on it between them, it is told in the log and searched again. The
// first round only remembers it: a send can be halfway. A request that is
// busy, or with a replacement under way, is left alone. A season whose episodes
// are known is looked at episode by episode, in a completed request too: a
// service killed between a download replaced and its alternative leaves them sent,
// and the request may be completed (message 628).
func (s *Service) reopenLost(ctx context.Context) error {
	items, err := s.Store.SentWithoutGrab(ctx)
	if err != nil {
		return err
	}
	seen := s.lost
	s.lost = nil
	for _, it := range items {
		lost, err := itemLost(ctx, s.Store, it, s.now())
		if err != nil {
			return err
		}
		if len(lost) == 0 {
			continue
		}
		k := lostItem{it.RequestID, int64(it.Season), int64(it.Episode), it.UpdatedAt.Unix(), fmt.Sprint(lost)}
		if s.lost == nil {
			s.lost = map[lostItem]bool{}
		}
		s.lost[k] = true
		if !seen[k] {
			continue
		}
		unlock, ok := s.Store.RequestLocks().TryLock(it.RequestID)
		if !ok {
			continue // busy: the next round
		}
		done, err := s.reopenLostItem(ctx, it, lost)
		unlock()
		if err != nil {
			return err
		}
		if done {
			delete(s.lost, k)
			for _, e := range lost {
				s.log().Warn("item sent without a download: searched again", "request", it.RequestID, "season", it.Season, "episode", e)
			}
		}
	}
	return nil
}

// reopenLostItem makes it to search again, under the lock of its request,
// if it is still as it was read; a season sent goes back to partial with
// one of its episodes. Of a season as one item, the episodes lost.
func (s *Service) reopenLostItem(ctx context.Context, it store.Item, lost []int) (done bool, err error) {
	err = s.Store.Tx(ctx, func(tx *store.Store) error {
		done = false
		items, err := tx.Items(ctx, it.RequestID)
		if err != nil {
			return err
		}
		if there, err := tx.SentWithoutGrab(ctx); err != nil || !slices.Contains(there, it) {
			return err
		}
		if still, err := itemLost(ctx, tx, it, s.now()); err != nil || !slices.Equal(still, lost) {
			return err
		}
		if it.State == "" {
			if err := settleSeasonIn(ctx, tx, s.log(), it.RequestID, it.Season, lostNote, s.now()); err != nil {
				return err
			}
			done = true
			return tx.AddEvent(ctx, store.Event{RequestID: it.RequestID, Kind: EventItemLost, Message: fmt.Sprintf("stagione %d: nessun download ha più %s, di nuovo da cercare", it.Season, episodesLabel(lost))})
		}
		if err := tx.SetItem(ctx, it.RequestID, it.Season, it.Episode, store.StateRequested, lostNote); err != nil {
			return err
		}
		what := "voce"
		if it.Episode > 0 {
			what = fmt.Sprintf("S%02dE%02d", it.Season, it.Episode)
			if slices.ContainsFunc(items, func(o store.Item) bool {
				return o.Season == it.Season && o.Episode == 0 && o.State == store.StateSent
			}) {
				if err := tx.SetItem(ctx, it.RequestID, it.Season, 0, store.StatePartial, lostNote); err != nil {
					return err
				}
			}
		} else if it.Season > 0 {
			what = fmt.Sprintf("stagione %d", it.Season)
		}
		done = true
		return tx.AddEvent(ctx, store.Event{RequestID: it.RequestID, Kind: EventItemLost, Message: what + " inviata senza un download: torna da cercare"})
	})
	return done, err
}

// itemLost returns the episode of an item sent (0: the movie, the season) that
// has neither a grab that covers it nor a file imported. Of a season as one item,
// the episodes sent that are out and that nobody holds, which settleSeasonIn
// searches again: none when a file of the library does not say its episodes,
// since what is lacking is not known.
func itemLost(ctx context.Context, st *store.Store, it store.Item, now time.Time) (lost []int, err error) {
	req, err := st.Request(ctx, it.RequestID)
	if err != nil {
		return nil, err
	}
	grabs, err := st.Grabs(ctx, it.RequestID)
	if err != nil {
		return nil, err
	}
	imports, err := st.Imports(ctx, it.RequestID)
	if err != nil {
		return nil, err
	}
	there := func(is func(eps []int) bool) bool {
		return slices.ContainsFunc(imports, func(im store.Import) bool { return im.Season == it.Season && is(ImportedEpisodes(im)) })
	}
	if it.State == "" {
		items, err := st.Items(ctx, it.RequestID)
		if err != nil || there(func(eps []int) bool { return len(eps) == 0 }) {
			return nil, err
		}
		states := map[int]store.State{}
		for _, o := range items {
			if o.Season == it.Season {
				states[o.Episode] = o.State
			}
		}
		known, err := st.Episodes(ctx, it.RequestID)
		for _, e := range known {
			if e.Season == it.Season && e.Episode > 0 && cmp.Or(states[e.Episode], states[0]) == store.StateSent &&
				EpisodeAired(e, AiredCutoff(req, now)) && !heldNow(grabs, imports, e.Season, e.Episode) {
				lost = append(lost, e.Episode)
			}
		}
		return lost, err
	}
	var eps []int
	if it.Episode > 0 {
		eps = []int{it.Episode}
	}
	if len(coveringGrabs(grabs, imports, targetOf(req.Kind == string(tmdb.KindShow), it.Season, eps), "")) > 0 ||
		there(func(eps []int) bool { return it.Episode == 0 || slices.Contains(eps, it.Episode) }) {
		return nil, nil
	}
	return []int{it.Episode}, nil
}
