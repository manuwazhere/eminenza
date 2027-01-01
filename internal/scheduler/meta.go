package scheduler

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/tmdb"
)

// Kinds of the events the scheduler writes.
const (
	EventNewSeason = "new_season"           // a season appeared on TMDB and was taken on
	EventDone      = requests.EventDone     // an ended show with every season sent
	EventReopened  = requests.EventReopened // a show whose search was over is wanted again
)

// refreshRetry is how long to wait before reading TMDB again for a request
// whose last read failed, when the policy has no retry time of its own.
const refreshRetry = 30 * time.Minute

func (s *Scheduler) refreshWait() time.Duration {
	if s.Episode.Retry > 0 {
		return s.Episode.Retry
	}
	return refreshRetry
}

// Refresh reads TMDB again for the requests whose metadata is older than
// MetadataTTL (or was never read) and saves it: the release date of a movie
// not sent yet; for a show its status, the new seasons when it is followed
// from a season (the new ones from it on), and each season it has with all its
// episodes, rewritten in one transaction per season. A completed show is only
// asked for its status and seasons, and reopened if it is not over any more
// or has a new season. A failure is logged; the data already saved stays and
// the request is tried again after a while.
func (s *Scheduler) Refresh(ctx context.Context, now time.Time) error {
	reqs, err := s.Store.Requests(ctx)
	if err != nil {
		return err
	}
	for _, req := range reqs {
		if err := ctx.Err(); err != nil {
			return err
		}
		due := req.MetaCheckedAt.IsZero() || now.Sub(req.MetaCheckedAt) >= s.MetadataTTL
		if !due {
			continue
		}
		if at, ok := s.failedAt[req.ID]; ok && now.Sub(at) < s.refreshWait() {
			continue
		}
		var rerr error
		switch tmdb.Kind(req.Kind) {
		case tmdb.KindMovie:
			rerr = s.refreshMovie(ctx, req, now)
		case tmdb.KindShow:
			rerr = s.refreshShow(ctx, req, now)
		}
		if rerr != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if s.failedAt == nil {
				s.failedAt = map[int64]time.Time{}
			}
			s.failedAt[req.ID] = now
			s.log().Warn("cannot read TMDB, the saved data stays", "request", req.ID, "title", req.Title, "err", rerr)
			continue
		}
		delete(s.failedAt, req.ID)
	}
	return nil
}

func (s *Scheduler) refreshMovie(ctx context.Context, req store.Request, now time.Time) error {
	items, err := s.Store.Items(ctx, req.ID)
	if err != nil {
		return err
	}
	for _, it := range items {
		if it.Season == 0 && it.Episode == 0 && it.State == store.StateSent {
			return nil // done: nothing to schedule, nothing to read
		}
	}
	m, err := s.TMDB.Movie(ctx, req.TMDBID)
	if err != nil {
		return err
	}
	return s.Store.SetMeta(ctx, req.ID, "", m.ReleaseDate, now)
}

func ended(status string) bool { return status == "Ended" || status == "Canceled" }

func (s *Scheduler) refreshShow(ctx context.Context, req store.Request, now time.Time) error {
	sh, err := s.TMDB.Show(ctx, req.TMDBID)
	if err != nil {
		return err
	}
	items, err := s.Store.Items(ctx, req.ID)
	if err != nil {
		return err
	}
	have := map[int]bool{}
	for _, it := range items {
		have[it.Season] = true
	}
	// A followed show takes on the seasons TMDB lists past the last one it
	// has seen (SeenSeason): a season deleted by hand is behind it and does
	// not come back. Every season listed is seen from then on.
	added := false
	var taken []int
	err = s.Store.Tx(ctx, func(tx *store.Store) error {
		// As it is now: it may have been unfollowed while TMDB answered.
		cur, err := tx.Request(ctx, req.ID)
		if err != nil {
			return err
		}
		req.Followed, req.SeenSeason = cur.Followed, cur.SeenSeason
		if !req.Followed {
			return nil
		}
		seen := req.SeenSeason
		for _, ss := range sh.Seasons {
			seen = max(seen, ss.Number) // every season listed is seen, taken on or asked for already
			if ss.Number <= 0 || ss.Number <= req.SeenSeason || have[ss.Number] || slices.Contains(taken, ss.Number) {
				continue
			}
			if err := tx.SetItem(ctx, req.ID, ss.Number, 0, store.StateRequested, "nuova stagione"); err != nil {
				return err
			}
			if err := tx.AddEvent(ctx, store.Event{RequestID: req.ID, Kind: EventNewSeason, Message: fmt.Sprintf("nuova stagione %d presa in carico", ss.Number)}); err != nil {
				return err
			}
			taken = append(taken, ss.Number)
		}
		if seen > req.SeenSeason {
			return tx.RaiseSeen(ctx, req.ID, seen)
		}
		return nil
	})
	if err != nil {
		return err
	}
	for _, n := range taken {
		s.log().Info("new season taken on", "request", req.ID, "title", req.Title, "season", n)
		have[n], added = true, true
	}
	if !req.CompletedAt.IsZero() {
		// A request that is not followed is complete whatever TMDB says of
		// the show; Complete reopens it if there is something to send again.
		if !req.Followed || ended(sh.Status) && !added {
			// Its seasons are not read again, but a season with nothing
			// saved (added to it since, its reading failed) is.
			if err := s.readUnsaved(ctx, req, have, now); err != nil {
				return err
			}
			s.readSpecials(ctx, req, sh, now, true)
			return s.Store.SetMeta(ctx, req.ID, sh.Status, sh.ReleaseDate, now)
		}
		why := "tornata in produzione (" + sh.Status + ")"
		if added {
			why = "nuova stagione"
		}
		if err := s.Store.SetCompleted(ctx, req.ID, time.Time{}); err != nil {
			return err
		}
		s.event(ctx, req.ID, EventReopened, "ricerca riaperta: "+why)
		s.log().Info("completed request reopened", "request", req.ID, "title", req.Title, "status", sh.Status, "new_season", added)
	}

	// Every season of the request, one transaction each. A season TMDB does
	// not answer for keeps what it had.
	before, err := s.Store.Episodes(ctx, req.ID)
	if err != nil {
		return err
	}
	var first error
	for n := range have {
		if n <= 0 {
			continue
		}
		sd, err := s.TMDB.Season(ctx, req.TMDBID, n)
		if err != nil {
			if first == nil {
				first = fmt.Errorf("season %d: %w", n, err)
			}
			continue
		}
		eps := make([]store.Episode, 0, len(sd.Episodes))
		for _, e := range sd.Episodes {
			eps = append(eps, store.Episode{RequestID: req.ID, Season: n, Episode: e.Number, AirDate: e.AirDate, Runtime: e.Runtime, Title: e.Name})
		}
		// Together: with the season saved and the rest not done, the episodes
		// added would not be new at the next reading, and never searched.
		err = s.Store.Tx(ctx, func(tx *store.Store) error {
			if err := tx.ReplaceSeason(ctx, req.ID, n, sd.AirDate, eps, now); err != nil {
				return err
			}
			if added := newEpisodes(before, eps, n); req.Followed && len(added) > 0 {
				return requests.SeasonGrownIn(ctx, tx, s.log(), req.ID, n, added, now)
			}
			return nil
		})
		if err != nil {
			return err
		}
	}
	s.readSpecials(ctx, req, sh, now, false)
	checked := now
	if first != nil {
		checked = time.Time{} // not read in full: try again soon
	}
	if err := s.Store.SetMeta(ctx, req.ID, sh.Status, sh.ReleaseDate, checked); err != nil {
		return err
	}
	return first
}

// readSpecials saves season 0 of a show (its «Speciali») with its episodes,
// when TMDB lists it, so that the page of the request can count and list
// them. It only saves metadata: season 0 has no item (specials are always
// episodes, never a season asked for), is never searched and never enters
// the completion of the request. Specials are optional: a failure is only
// logged and does not make the reading of the show fail. onlyUnsaved leaves
// alone a season 0 that is already saved (a completed request).
func (s *Scheduler) readSpecials(ctx context.Context, req store.Request, sh tmdb.Show, now time.Time, onlyUnsaved bool) {
	_ = readSpecials(ctx, s.Store, s.TMDB, s.log(), req, sh, now, onlyUnsaved, false)
}

// readSpecials is the body of Scheduler.readSpecials, with the error. A show
// that lists no season 0 gets, with mark (the reading of ReadSpecials only,
// not the refresh of the metadata), an empty one saved: the mark «read, no
// specials», so that they are not asked for again at every start. A season 0
// already saved is never emptied that way.
func readSpecials(ctx context.Context, st *store.Store, md requests.Metadata, log *slog.Logger, req store.Request, sh tmdb.Show, now time.Time, onlyUnsaved, mark bool) error {
	listed := slices.ContainsFunc(sh.Seasons, func(ss tmdb.SeasonSummary) bool { return ss.Number == 0 })
	if !listed && !mark {
		return nil
	}
	if onlyUnsaved || !listed {
		saved, err := st.Seasons(ctx, req.ID)
		if err != nil {
			log.Warn("saved seasons not read: specials not read", "request", req.ID, "err", err)
			return err
		}
		if slices.ContainsFunc(saved, func(sn store.Season) bool { return sn.Season == 0 }) {
			// The empty mark does not stop the specials that TMDB lists now.
			if !listed {
				return nil
			}
			eps, err := st.Episodes(ctx, req.ID)
			if err != nil {
				log.Warn("saved episodes not read: specials not read", "request", req.ID, "err", err)
				return err
			}
			if slices.ContainsFunc(eps, func(e store.Episode) bool { return e.Season == 0 }) {
				return nil
			}
		}
	}
	if !listed {
		if err := st.ReplaceSeason(ctx, req.ID, 0, time.Time{}, nil, now); err != nil {
			log.Warn("specials mark not saved", "request", req.ID, "err", err)
			return err
		}
		return nil
	}
	sd, err := md.Season(ctx, req.TMDBID, 0)
	if err != nil {
		log.Warn("specials not read from TMDB: tried again at the next reading", "request", req.ID, "title", req.Title, "err", err)
		return err
	}
	eps := make([]store.Episode, 0, len(sd.Episodes))
	for _, e := range sd.Episodes {
		if e.Number <= 0 {
			continue
		}
		eps = append(eps, store.Episode{RequestID: req.ID, Season: 0, Episode: e.Number, AirDate: e.AirDate, Runtime: e.Runtime, Title: e.Name})
	}
	if err := st.ReplaceSeason(ctx, req.ID, 0, sd.AirDate, eps, now); err != nil {
		log.Warn("specials not saved", "request", req.ID, "err", err)
		return err
	}
	return nil
}

// ReadSpecials reads season 0 of a show request from TMDB now, when it was
// never read (no season 0 saved, not even the empty one that says «none»),
// without waiting for the metadata to expire. It takes no lock and holds no
// transaction while it waits for TMDB; a failure is logged and returned, the
// caller tries again later (at the next start, the next time the page opens).
func ReadSpecials(ctx context.Context, st *store.Store, md requests.Metadata, log *slog.Logger, req store.Request, now time.Time) error {
	if req.Kind != string(tmdb.KindShow) {
		return nil
	}
	saved, err := st.Seasons(ctx, req.ID)
	if err != nil {
		return err
	}
	if slices.ContainsFunc(saved, func(sn store.Season) bool { return sn.Season == 0 }) {
		return nil
	}
	sh, err := md.Show(ctx, req.TMDBID)
	if err != nil {
		log.Warn("specials not read from TMDB: tried again at the next start", "request", req.ID, "title", req.Title, "err", err)
		return fmt.Errorf("show %d: %w", req.TMDBID, err)
	}
	return readSpecials(ctx, st, md, log, req, sh, now, true, true)
}

// ReadMissingSpecials is ReadSpecials for every show request, one at a time
// (the pass at the start of serve). A failure is logged and the pass goes on.
func (s *Scheduler) ReadMissingSpecials(ctx context.Context) error {
	reqs, err := s.Store.Requests(ctx)
	if err != nil {
		return err
	}
	for _, req := range reqs {
		if err := ctx.Err(); err != nil {
			return err
		}
		_ = ReadSpecials(ctx, s.Store, s.TMDB, s.log(), req, s.now())
	}
	return nil
}

// readUnsaved reads the seasons of a completed request that have nothing
// saved: a season added to it after it was completed whose
// reading at the request failed. The others are not read again.
func (s *Scheduler) readUnsaved(ctx context.Context, req store.Request, have map[int]bool, now time.Time) error {
	saved, err := s.Store.Seasons(ctx, req.ID)
	if err != nil {
		return err
	}
	for n := range have {
		if n <= 0 || slices.ContainsFunc(saved, func(sn store.Season) bool { return sn.Season == n }) {
			continue
		}
		sd, err := s.TMDB.Season(ctx, req.TMDBID, n)
		if err != nil {
			return fmt.Errorf("season %d: %w", n, err)
		}
		eps := make([]store.Episode, 0, len(sd.Episodes))
		for _, e := range sd.Episodes {
			eps = append(eps, store.Episode{RequestID: req.ID, Season: n, Episode: e.Number, AirDate: e.AirDate, Runtime: e.Runtime, Title: e.Name})
		}
		if err := s.Store.ReplaceSeason(ctx, req.ID, n, sd.AirDate, eps, now); err != nil {
			return err
		}
	}
	return nil
}

// Complete marks as completed the shows that are done (requests.Done), and
// reopens the ones that are not any more (requests.SettleCompleted).
func (s *Scheduler) Complete(ctx context.Context, now time.Time) error {
	reqs, err := s.Store.Requests(ctx)
	if err != nil {
		return err
	}
	for _, req := range reqs {
		if req.Kind != string(tmdb.KindShow) {
			continue
		}
		done, err := requests.SettleCompleted(ctx, s.Store, s.log(), req, now)
		if err != nil {
			return err
		}
		// A search over and every download imported: "completata". The
		// monitor says it when the last import happens; this covers the
		// imports that came before the search was over.
		if done {
			if _, err := requests.MarkFinished(ctx, s.Store, s.log(), req.ID); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *Scheduler) event(ctx context.Context, requestID int64, kind, msg string) {
	if err := s.Store.AddEvent(ctx, store.Event{RequestID: requestID, Kind: kind, Message: msg}); err != nil {
		s.log().Error("save event", "request", requestID, "kind", kind, "err", err)
	}
}

// newEpisodes are the episodes of a season that TMDB lists now (eps) and were
// not among those saved before; none when nothing of it was saved.
func newEpisodes(before, eps []store.Episode, season int) []int {
	known := map[int]bool{}
	for _, e := range before {
		if e.Season == season {
			known[e.Episode] = true
		}
	}
	var out []int
	for _, e := range eps {
		if len(known) > 0 && e.Episode > 0 && !known[e.Episode] {
			out = append(out, e.Episode)
		}
	}
	return out
}
