package scheduler

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/store"
)

// packFetchRetries are the waits before each new try of a season pack that
// was found and whose file its indexer did not give:
// 10, 20, 30 minutes and an hour, about two hours in all (message 105). A
// try fetches again the files of the saved packs, no search
// (requests.ResultNotFetched, resend). After the last one the episodes are
// searched, as before.
var packFetchRetries = []time.Duration{10 * time.Minute, 20 * time.Minute, 30 * time.Minute, time.Hour}

// ActionWaitsForPack is the action of an episode row not searched because
// the pack of its season is being tried again.
const ActionWaitsForPack = "aspetta il pacchetto della stagione"

// PackNotFetched records that the accepted packs of a season were found by
// a search of the request (requests.Service.PackNotFetched: a search by
// hand, or a request just made) and none could be fetched: the row of the
// pack, made as a round would make it when missing, takes one more try.
// retrying: the next try is at retryAt and the episodes of the season wait;
// false: the tries are over, or the pack is not wanted (the episodes are
// searched). Like SendFailed it takes no lock of the scheduler; errors are
// told in the log only.
func (s *Scheduler) PackNotFetched(ctx context.Context, requestID int64, season int, note string) (retryAt time.Time, retrying bool) {
	log := s.log().With("request", requestID, "season", season)
	now := s.now()
	req, err := s.Store.Request(ctx, requestID)
	if err != nil {
		log.Warn("pack not fetched not recorded in the schedule", "err", err)
		return time.Time{}, false
	}
	row, err := s.Store.Schedule(ctx, requestID, season, 0)
	switch {
	case err == nil && row.Kind == store.ScheduleLibrary:
		return time.Time{}, false // the row of a library item (D48), not the row of a pack
	case errors.Is(err, store.ErrNotFound):
		wanted, err := s.wants(ctx, req, now)
		if err != nil {
			log.Warn("pack not fetched not recorded in the schedule", "err", err)
			return time.Time{}, false
		}
		found := false
		for _, w := range wanted {
			if w.season == season && w.episode == 0 {
				row = store.Schedule{RequestID: requestID, Season: season, AirAt: w.air, AnchorAt: now, State: store.ScheduleActive}
				found = true
			}
		}
		if !found {
			return time.Time{}, false // not a pack the schedule wants (metadata not read yet)
		}
	case err != nil:
		log.Warn("pack not fetched not recorded in the schedule", "err", err)
		return time.Time{}, false
	}
	retryAt, retrying = s.packNotFetched(&row, req, now, note)
	if err := s.save(ctx, row); err != nil {
		log.Warn("pack not fetched not recorded in the schedule", "err", err)
		return time.Time{}, false
	}
	return retryAt, retrying
}

// packNotFetched counts one more try of a pack not fetched on its row:
// Failures counts the tries in a row (while LastResult is
// requests.ResultNotFetched), and the next one is after packFetchRetries.
// After the last, the row goes back to its band as after an ordinary
// attempt, with requests.ResultNotFetchedEnd: the episodes are searched.
func (s *Scheduler) packNotFetched(row *store.Schedule, req store.Request, now time.Time, note string) (time.Time, bool) {
	if row.LastResult != requests.ResultNotFetched {
		row.Failures = 0
	}
	row.Failures++
	row.LastAt = now
	log := s.log().With("request", row.RequestID, "season", row.Season, "try", row.Failures)
	if row.Failures <= len(packFetchRetries) {
		row.State = store.ScheduleActive
		row.LastResult, row.LastNote = requests.ResultNotFetched, note
		row.NextAt = now.Add(packFetchRetries[row.Failures-1])
		log.Info("pack found and not fetched: tried again, the episodes wait", "retry_at", row.NextAt)
		return row.NextAt, true
	}
	tries := row.Failures
	row.Failures = 0
	row.Attempts++
	row.LastResult = requests.ResultNotFetchedEnd
	row.LastNote = fmt.Sprintf("%s; non scaricabile dopo %d tentativi: cerco le puntate", note, tries)
	next, ok := s.policy(req).Next(row.AirAt, row.AnchorAt, now)
	row.NextAt = next
	if !ok {
		row.State, row.LastNote = store.ScheduleSuspended, NoteSuspended
	}
	log.Warn("pack not fetched after every try: the episodes are searched", "tries", tries, "next", next)
	return time.Time{}, false
}

// waitingPacks are the seasons whose pack is being tried again
// (requests.ResultNotFetched), or is for the person to choose, among rows: their
// episodes wait. The missing ones of a season that has some sent do not wait for
// a choice: a pack may not be wanted for them (as run.season).
func (s *Scheduler) waitingPacks(ctx context.Context, rows []store.Schedule) (map[key]bool, error) {
	out := map[key]bool{}
	for _, r := range rows {
		if r.Episode != 0 || r.Season <= 0 {
			continue
		}
		wait := r.State == store.ScheduleActive && r.LastResult == requests.ResultNotFetched
		if r.LastResult == requests.ResultToChoose {
			items, err := s.Store.Items(ctx, r.RequestID)
			if err != nil {
				return nil, err
			}
			wait = !slices.ContainsFunc(items, func(it store.Item) bool {
				return it.Season == r.Season && it.Episode > 0 && it.State == store.StateSent
			})
		}
		if wait {
			out[key{r.RequestID, r.Season, 0}] = true
		}
	}
	return out, nil
}

// waitsForPack reports whether the row of an episode waits for the pack of
// its season, read now.
func (s *Scheduler) waitsForPack(ctx context.Context, row store.Schedule) (bool, error) {
	if row.Episode == 0 {
		return false, nil
	}
	p, err := s.Store.Schedule(ctx, row.RequestID, row.Season, 0)
	if errors.Is(err, store.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if p.Kind == store.ScheduleLibrary {
		return false, nil // not the row of a pack (D48)
	}
	waits, err := s.waitingPacks(ctx, []store.Schedule{p})
	return len(waits) > 0, err
}
