package scheduler

import (
	"context"
	"errors"
	"slices"

	"github.com/manuwazhere/eminenza/internal/store"
)

// SendFailed makes a send that failed after its grab (requests.Service:
// a torrent whose files would land on another torrent's, found by the
// monitor) a search that could not be done, for the items it was for: the
// episodes of a season, or, with episode 0, every item of that season
// (the season pack, or a film with season 0). Their rows, made again as a
// new round would make them when missing, take a failure: the next search
// after SEARCH_RETRY_MINUTES, not at once, and the band does not move.
// Nothing is done for an item no longer due (sent meanwhile, request
// completed). It takes no lock of the scheduler: the monitor calls it
// during a round. Errors are told in the log only.
func (s *Scheduler) SendFailed(ctx context.Context, requestID int64, season int, episodes []int, note string) {
	log := s.log().With("request", requestID, "season", season, "episodes", episodes)
	now := s.now()
	req, err := s.Store.Request(ctx, requestID)
	if err != nil {
		log.Warn("send that failed not recorded in the schedule", "err", err)
		return
	}
	wanted, err := s.wants(ctx, req, now)
	if err != nil {
		log.Warn("send that failed not recorded in the schedule", "err", err)
		return
	}
	pol := s.policy(req)
	whole := slices.Equal(episodes, []int{0})
	for _, w := range wanted {
		if w.season != season || (!whole && !slices.Contains(episodes, w.episode)) {
			continue
		}
		row, err := s.Store.Schedule(ctx, requestID, w.season, w.episode)
		switch {
		case err == nil && row.Kind == store.ScheduleLibrary:
			continue // the row of a library item (D48), not of the item that failed
		case errors.Is(err, store.ErrNotFound):
			row = store.Schedule{RequestID: requestID, Season: w.season, Episode: w.episode, AirAt: w.air, AnchorAt: now, State: store.ScheduleActive}
		case err != nil:
			log.Warn("send that failed not recorded in the schedule", "episode", w.episode, "err", err)
			continue
		}
		s.failure(ctx, &row, pol, now, "conflict", note)
		if err := s.save(ctx, row); err != nil {
			log.Warn("send that failed not recorded in the schedule", "episode", w.episode, "err", err)
		}
	}
}
