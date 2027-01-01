package scheduler

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/tmdb"
)

// titlesPerRound is how many seasons a round reads the titles of.
const titlesPerRound = 3

// titlesGoneWait is after how long the titles of a season that TMDB does not
// have any more are asked again.
const titlesGoneWait = 24 * time.Hour

// readTitles reads the titles of the episodes of the saved seasons that have
// not theirs yet, a few at each round: Italian, and in the original language of
// the show (message 556, 3). It is a step of its own, for the new seasons and
// those saved before there were titles, of completed requests too, so that the
// reading of a season does not wait for them nor fail with them. A season that
// cannot be read is tried again after a while.
func (s *Scheduler) readTitles(ctx context.Context, now time.Time) error {
	_, ok := s.TMDB.(requests.EpisodeOrders)
	if !ok {
		return nil
	}
	seasons, err := s.Store.SeasonsToTitle(ctx)
	if err != nil {
		return err
	}
	read := 0
	for _, sn := range seasons {
		k := [2]int64{sn.RequestID, int64(sn.Season)}
		if at, ok := s.titlesAt[k]; ok && now.Before(at) {
			continue
		}
		if read++; read > titlesPerRound {
			break
		}
		if err := s.readTitlesOf(ctx, sn); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if s.titlesAt == nil {
				s.titlesAt = map[[2]int64]time.Time{}
			}
			if errors.Is(err, tmdb.ErrNotFound) {
				s.titlesAt[k] = now.Add(titlesGoneWait)
				s.log().Info("titles of the episodes not read: TMDB does not have the season any more, asked again in a day", "request", sn.RequestID, "season", sn.Season, "err", err)
				continue
			}
			s.titlesAt[k] = now.Add(s.refreshWait())
			s.log().Warn("titles of the episodes not read: tried again later", "request", sn.RequestID, "season", sn.Season, "err", err)
			continue
		}
		delete(s.titlesAt, k)
	}
	return nil
}

func (s *Scheduler) readTitlesOf(ctx context.Context, sn store.Season) error {
	req, err := s.Store.Request(ctx, sn.RequestID)
	if err != nil {
		return err
	}
	sh, err := s.TMDB.Show(ctx, req.TMDBID)
	if err != nil {
		return fmt.Errorf("show %d: %w", req.TMDBID, err)
	}
	return requests.ReadTitles(ctx, s.Store, s.TMDB, req, sn.Season, sh.OriginalLanguage)
}
