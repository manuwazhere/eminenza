package scheduler

import (
	"context"
	"sort"
	"time"

	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/tmdb"
)

// want is an item the scheduler should search for.
type want struct {
	season, episode int
	air             time.Time // release date; zero when unknown
}

// ResultBeforeFrom was the LastResult of a row of a season before the one its
// show was followed from (D43, a rule that is gone: every season asked for is
// searched). A row of a database from before is still suspended with it, and
// the next reconcile searches it again.
const ResultBeforeFrom = "before_from"

type key struct {
	request         int64
	season, episode int
}

// What goes in the schedule, from the metadata saved in the database (a
// request whose metadata was never read, or that is completed, has nothing):
//   - a movie not sent yet (requested, not_found, chosen: a release was
//     found but qBittorrent refused it): the first search comes by itself at
//     the reference time;
//   - of each season of a show not sent, the episodes aired and not sent, and
//     the pack when the season is over and one of them is missing. A request
//     retries the backlog: what had aired when it was made. A followed show
//     adds what airs after.
func (s *Scheduler) wants(ctx context.Context, req store.Request, now time.Time) ([]want, error) {
	if !req.CompletedAt.IsZero() || req.MetaCheckedAt.IsZero() {
		return nil, nil
	}
	items, err := s.Store.Items(ctx, req.ID)
	if err != nil {
		return nil, err
	}
	switch tmdb.Kind(req.Kind) {
	case tmdb.KindMovie:
		for _, it := range items {
			if it.Season == 0 && it.Episode == 0 && (it.State == store.StateRequested || it.State == store.StateNotFound || it.State == store.StateChosen) {
				return []want{{air: req.ReleaseDate}}, nil
			}
		}
		return nil, nil

	case tmdb.KindShow:
		eps, err := s.Store.Episodes(ctx, req.ID)
		if err != nil {
			return nil, err
		}
		bySeason := map[int][]store.Episode{}
		for _, e := range eps {
			bySeason[e.Season] = append(bySeason[e.Season], e)
		}
		sentEpisodes := map[int]map[int]bool{}
		for _, it := range items {
			if it.Episode > 0 && it.State == store.StateSent {
				if sentEpisodes[it.Season] == nil {
					sentEpisodes[it.Season] = map[int]bool{}
				}
				sentEpisodes[it.Season][it.Episode] = true
			}
		}
		cutoff := requests.AiredCutoff(req, now)
		// A season with a held pack (D42), or with one on its way that turned
		// out not to have them all (message 550), has its torrent in the downloader
		// and its episodes searched one by one: no row for the pack, or its
		// search would end in ErrAlreadySent and the row vanish at every round.
		grabs, err := s.Store.Grabs(ctx, req.ID)
		if err != nil {
			return nil, err
		}
		heldPack := map[int]bool{}
		for _, g := range grabs {
			if !heldPack[g.Season] && requests.OnlyEpisodes(grabs, g.Season) {
				heldPack[g.Season] = true
			}
		}
		var out []want
		for _, it := range items {
			if it.Episode != 0 || it.Season <= 0 || it.State == store.StateSent {
				continue
			}
			sent := sentEpisodes[it.Season]
			var last time.Time
			aired, total, missing := 0, len(bySeason[it.Season]), false
			for _, e := range bySeason[it.Season] {
				if !requests.EpisodeAired(e, cutoff) {
					continue
				}
				aired++
				if e.AirDate.After(last) {
					last = e.AirDate
				}
				if !sent[e.Episode] {
					missing = true
					out = append(out, want{season: it.Season, episode: e.Episode, air: e.AirDate})
				}
			}
			if total > 0 && aired == total && missing && !heldPack[it.Season] {
				out = append(out, want{season: it.Season, air: last})
			}
		}
		return out, nil
	}
	return nil, nil
}

// reconcile makes the table match the requests and returns its rows, in
// order of request, season and episode. A request whose TMDB data cannot be
// read keeps its rows as they are. With persist false nothing is written.
func (s *Scheduler) reconcile(ctx context.Context, now time.Time, persist bool) ([]store.Schedule, map[int64]store.Request, error) {
	reqs, err := s.Store.Requests(ctx)
	if err != nil {
		return nil, nil, err
	}
	byID := map[int64]store.Request{}
	for _, r := range reqs {
		byID[r.ID] = r
	}
	all, err := s.Store.Schedules(ctx, 0)
	if err != nil {
		return nil, nil, err
	}
	existing := map[key]store.Schedule{}
	for _, row := range all {
		existing[key{row.RequestID, row.Season, row.Episode}] = row
	}

	var out []store.Schedule
	for _, req := range reqs {
		wanted, err := s.wants(ctx, req, now)
		if err != nil {
			return nil, nil, err
		}
		pol := s.policy(req)
		keep := map[key]bool{}
		for _, w := range wanted {
			k := key{req.ID, w.season, w.episode}
			keep[k] = true
			row, have := existing[k]
			switch {
			case have && row.Kind == store.ScheduleLibrary:
				// A library row (D48) is not ours to change: neither its
				// kind nor its time. It is not an item to search either, so
				// it is not in the rows of the round.
				continue
			case row.LastResult == ResultBeforeFrom:
				// A row suspended by the rule of D43, which is gone: searched
				// again, from now, as after a search by hand.
				row.AirAt, row.AnchorAt = w.air, now
				row.State, row.LastResult, row.LastNote = store.ScheduleActive, "", ""
				next, ok := pol.Next(w.air, now, row.LastAt)
				row.NextAt = next
				if !ok {
					row.State, row.LastNote = store.ScheduleSuspended, NoteSuspended
				}
			case !have:
				next, ok := pol.Next(w.air, now, time.Time{})
				row = store.Schedule{RequestID: req.ID, Season: w.season, Episode: w.episode, AirAt: w.air, AnchorAt: now, NextAt: next, State: store.ScheduleActive}
				if !ok {
					row.State, row.LastNote = store.ScheduleSuspended, NoteSuspended
				}
			case !row.AirAt.Equal(w.air) && !(row.AirAt.IsZero() && w.air.IsZero()):
				row.AirAt = w.air
				if row.State == store.ScheduleActive {
					row.NextAt, _ = pol.Next(w.air, row.AnchorAt, row.LastAt)
				}
			default:
				out = append(out, row)
				continue
			}
			if persist {
				if err := s.Store.SaveSchedule(ctx, row); err != nil {
					return nil, nil, err
				}
			}
			out = append(out, row)
		}
		for k, row := range existing {
			if k.request == req.ID && !keep[k] && persist && row.Kind != store.ScheduleLibrary {
				if err := s.Store.DeleteSchedule(ctx, row.RequestID, row.Season, row.Episode); err != nil {
					return nil, nil, err
				}
			}
		}
	}
	sort.Slice(out, func(a, b int) bool { return rowLess(out[a], out[b]) })
	return out, byID, nil
}

// unread lists the requests that have something to search for but whose
// TMDB data was never read, so nothing can be planned for them yet: the first
// real round reads it. A request that is completed, or has nothing left to
// send, is not listed.
func (s *Scheduler) unread(ctx context.Context, reqs map[int64]store.Request) ([]store.Request, error) {
	var out []store.Request
	for _, req := range reqs {
		if !req.MetaCheckedAt.IsZero() || !req.CompletedAt.IsZero() {
			continue
		}
		items, err := s.Store.Items(ctx, req.ID)
		if err != nil {
			return nil, err
		}
		for _, it := range items {
			todo := false
			switch tmdb.Kind(req.Kind) {
			case tmdb.KindMovie:
				todo = it.Season == 0 && it.Episode == 0 && it.State != store.StateSent
			case tmdb.KindShow:
				todo = it.Season > 0 && it.Episode == 0 && it.State != store.StateSent
			}
			if todo {
				out = append(out, req)
				break
			}
		}
	}
	sort.Slice(out, func(a, b int) bool { return out[a].ID < out[b].ID })
	return out, nil
}
