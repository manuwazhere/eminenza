package scheduler

import (
	"context"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/store"
)

// waitSilent puts the first new search of a row whose release waits for an
// indexer after SEARCH_RETRY_MINUTES: not an attempt, the band is as it was.
func (s *Scheduler) waitSilent(row *store.Schedule, now time.Time, w requests.Silence) {
	row.Failures = 0
	row.NextAt = now.Add(s.Episode.Retry) // the same for the films (Policies)
	row.LastResult, row.LastNote = requests.ResultSilent, w.Note(row.NextAt, now)
}

// noteSilent tells on the item of the row who it waits for and until when. A
// pack is told on its season, whose state stays.
func (s *Scheduler) noteSilent(ctx context.Context, row store.Schedule, w requests.Silence, now time.Time) {
	items, err := s.Store.Items(ctx, row.RequestID)
	if err != nil {
		s.log().Error("read the items", "request", row.RequestID, "err", err)
		return
	}
	state := store.StateNotFound
	for _, it := range items {
		if it.Season == row.Season && it.Episode == row.Episode {
			state = it.State
		}
	}
	if state == store.StateSent {
		return
	}
	if err := s.Store.SetItem(ctx, row.RequestID, row.Season, row.Episode, state, w.Note(row.NextAt, now)); err != nil {
		s.log().Error("save item note", "request", row.RequestID, "err", err)
	}
}

// seasonWaits records that the last choice of a season waits for the indexers
// silent in the searches of some of its items (res.Waiting): each of them is
// searched again soon the first time, then in its band.
func (s *Scheduler) seasonWaits(ctx context.Context, requestID int64, season int, res requests.ItemResult, log *slog.Logger) {
	rows, err := s.Store.Schedules(ctx, requestID)
	if err != nil {
		log.Error("read the rows of the season", "err", err)
		return
	}
	now := s.now()
	var first time.Time
	for _, row := range rows {
		if row.Season != season || row.Kind == store.ScheduleLibrary || row.State != store.ScheduleActive || !slices.Contains(res.Waiting, row.Episode) {
			continue
		}
		if row.LastResult != requests.ResultSilent && row.LastResult != requests.ResultNotFetched {
			s.waitSilent(&row, now, *res.Silence)
			if err := s.save(ctx, row); err != nil {
				log.Error("save the row of a season that waits", "err", err)
				return
			}
		}
		if first.IsZero() || row.NextAt.Before(first) {
			first = row.NextAt
		}
	}
	log.Info("the last choice of the season waits for the indexers that did not answer", "silent", res.Silence.Names, "retry_at", first)
	s.noteSilent(ctx, store.Schedule{RequestID: requestID, Season: season, NextAt: first}, *res.Silence, now)
}

// silentByHand is who the item of a row waits for after a search by hand that
// left it, or its season, waiting: the run wrote it in the note. Nil when nobody.
func (s *Scheduler) silentByHand(ctx context.Context, row store.Schedule) (*requests.Silence, error) {
	last, err := s.Store.ItemSearch(ctx, row.RequestID, row.Season, row.Episode)
	if err != nil || len(last.Silent) == 0 {
		return nil, err
	}
	items, err := s.Store.Items(ctx, row.RequestID)
	if err != nil {
		return nil, err
	}
	if !slices.ContainsFunc(items, func(it store.Item) bool {
		return it.Season == row.Season && (it.Episode == row.Episode || it.Episode == 0) && strings.HasPrefix(it.Note, requests.SilentText)
	}) {
		return nil, nil
	}
	return &requests.Silence{Names: last.Silent, Since: last.WaitsSince}, nil
}
