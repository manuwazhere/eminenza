package requests

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/manuwazhere/eminenza/internal/library"
	"github.com/manuwazhere/eminenza/internal/store"
)

// An automatic download never puts in the library an episode that has not come
// out (message 572, 2): whatever its number says, the file is of another one,
// and the real one would not be searched when it airs. Its file stays in the
// torrent, as those TMDB does not list, and the episode is searched when it
// airs. A choice by hand is the word of a person, and is imported as it is.

// errOnlyComing: every file of the torrent has an episode still to come.
var errOnlyComing = fmt.Errorf("%w: nothing in it has come out", errSeasonNotOver)

// comingNote is the note of an episode left out of an import.
const comingNote = "si cerca quando esce"

// stillToCome reports whether e, of the episodes eps, is sure not to have come
// out: its date is after now, or it has none and comes after one of its season
// that is. No date alone is not enough: TMDB lacks some of seasons long over,
// and a whole pack would lose them.
func stillToCome(eps []store.Episode, e store.Episode, now time.Time) bool {
	if !e.AirDate.IsZero() {
		return e.AirDate.After(now)
	}
	return slices.ContainsFunc(eps, func(o store.Episode) bool {
		return o.Season == e.Season && o.Episode > 0 && o.Episode < e.Episode && o.AirDate.After(now)
	})
}

// withoutComing are the items of an automatic download of a season without the
// files that have an episode still to come. One with an episode that is out too
// is left out whole: that episode is searched again, while the other, once in
// the library, would never be. One that the library has already from another
// download (chosen by hand) is no news, and does not count.
func (s *Service) withoutComing(ctx context.Context, requestID int64, season int, items []library.Item) ([]library.Item, error) {
	if season <= 0 {
		return items, nil
	}
	eps, err := s.Store.Episodes(ctx, requestID)
	if err != nil {
		return nil, err
	}
	var coming []int
	for _, e := range eps {
		if e.Season == season && e.Episode > 0 && stillToCome(eps, e, s.now()) {
			coming = append(coming, e.Episode)
		}
	}
	if len(coming) == 0 {
		return items, nil
	}
	imports, err := s.Store.Imports(ctx, requestID)
	if err != nil {
		return nil, err
	}
	for _, im := range imports {
		if im.Season == season {
			coming = slices.DeleteFunc(coming, func(e int) bool { return slices.Contains(ImportedEpisodes(im), e) })
		}
	}
	return slices.DeleteFunc(slices.Clone(items), func(it library.Item) bool {
		return it.Season == season && slices.ContainsFunc(it.Episodes, func(e int) bool { return slices.Contains(coming, e) })
	}), nil
}

// leavesComing reports whether the import of g leaves out the episodes still to
// come: not one by hand, nor a pack of several seasons, taken by hand only,
// whose seasons are held whole.
func leavesComing(g store.Grab) bool { return !byHand(g) && onlyItsFiles(g) }

// reopenComing puts to search the episodes still to come that were sent, held
// by the files of a download that does not give them: a sent one is not
// searched when it airs.
func reopenComing(ctx context.Context, tx *store.Store, g store.Grab, coming []int) error {
	if len(coming) == 0 {
		return nil
	}
	items, err := tx.Items(ctx, g.RequestID)
	if err != nil {
		return err
	}
	for _, e := range coming {
		if !sentAlone(items, g.Season, e) {
			continue
		}
		if err := tx.SetItem(ctx, g.RequestID, g.Season, e, store.StateRequested, comingNote); err != nil {
			return err
		}
	}
	return nil
}

// sentAlone reports whether an episode has an item of its own that is sent.
func sentAlone(items []store.Item, season, episode int) bool {
	return slices.ContainsFunc(items, func(it store.Item) bool {
		return it.Season == season && it.Episode == episode && it.State == store.StateSent
	})
}

// onlyComing reports whether an import found nothing but episodes still to come.
func onlyComing(err error) bool { return errors.Is(err, errOnlyComing) }
