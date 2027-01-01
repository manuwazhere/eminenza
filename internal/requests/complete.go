package requests

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/tmdb"
)

// EventDone is written when the search of a show request is over (Done).
const EventDone = "request_completed"

// Done reports whether a show request is complete: its search is over.
//
// A show that is not followed is done when the backlog of every season asked
// for is sent: a season is done when its pack was sent or every episode that
// had aired when the request was made was; the request must have something to
// send, not only seasons that had not aired. A followed show is done only when
// it is over (Ended or Canceled on TMDB) and every episode of every season
// asked for is sent, or the season's pack; of a show followed from a season,
// only the seasons from it on count (D43). It reads only the database: what
// TMDB said is what the scheduler saved, and a show whose metadata was never
// read is not done.
func Done(ctx context.Context, st *store.Store, req store.Request) (bool, error) {
	if req.MetaCheckedAt.IsZero() || req.Followed && !ended(req.TMDBStatus) {
		return false, nil
	}
	items, err := st.Items(ctx, req.ID)
	if err != nil {
		return false, err
	}
	eps, err := st.Episodes(ctx, req.ID)
	if err != nil {
		return false, err
	}
	known, err := st.Seasons(ctx, req.ID)
	if err != nil {
		return false, err
	}
	grabs, err := st.Grabs(ctx, req.ID)
	if err != nil {
		return false, err
	}
	sent := map[[2]int]bool{}
	seasons := map[int]bool{}
	for _, it := range items {
		switch {
		case it.Episode == 0 && it.Season > 0:
			seasons[it.Season] = true
		case it.State == store.StateSent:
			sent[[2]int{it.Season, it.Episode}] = true
		}
	}
	if len(seasons) == 0 {
		return false, nil
	}
	pack := map[int]bool{}
	gave := map[int]bool{}      // the seasons of packs that count for some episodes
	partial := map[int64]bool{} // the grabs that are only the episodes of their imports
	for _, g := range grabs {
		switch {
		case g.State == store.GrabPartial:
			partial[g.ID] = true
		case g.Episode == 0 && knownInside(g):
			// On its way, and its files say what it has.
			gave[g.Season] = true
			for _, e := range g.Gives {
				sent[[2]int{g.Season, e}] = true
			}
		case g.Episode == 0 && g.State != store.GrabReplaced && g.State != store.GrabHeld && !g.SetAside:
			// A held pack (D42) is not a pack that settles the season: its
			// episodes are searched one by one.
			pack[g.Season] = true
		}
	}
	if len(partial) > 0 {
		imports, err := st.Imports(ctx, req.ID)
		if err != nil {
			return false, err
		}
		for _, im := range imports {
			if !partial[im.GrabID] {
				continue
			}
			gave[im.Season] = true
			for _, e := range ImportedEpisodes(im) {
				sent[[2]int{im.Season, e}] = true
			}
		}
	}
	read := map[int]bool{}
	for _, sn := range known {
		read[sn.Season] = true
	}
	anyWork := false
	for n := range seasons {
		if pack[n] {
			anyWork = true
			continue
		}
		if !read[n] {
			return false, nil // never read: nothing proves it is whole
		}
		count := 0
		for _, e := range eps {
			if e.Season != n {
				continue
			}
			// A show not followed owes only what had aired when it was asked for.
			if !req.Followed && (e.AirDate.IsZero() || e.AirDate.After(req.CreatedAt)) {
				continue
			}
			count++
			if !sent[[2]int{n, e.Episode}] {
				return false, nil
			}
		}
		if count > 0 || gave[n] && !req.Followed {
			// Or nothing is owed, and a pack chosen by hand gave what had aired
			// since the request.
			anyWork = true
		} else if req.Followed {
			return false, nil
		}
	}
	return anyWork, nil
}

// SettleCompleted marks a show request completed when it is Done and was
// not, and opens it again when it was completed and is not Done any more,
// each with its event and its line of the log. It is the one rule of the
// scheduler (Scheduler.Complete) and of following or not following a show
// by hand, which settle it at once instead of at the next round (R20h, D53).
// st may be a transaction. It reports whether the request is done; a movie
// is left alone.
func SettleCompleted(ctx context.Context, st *store.Store, log *slog.Logger, req store.Request, now time.Time) (bool, error) {
	return settle(ctx, st, log, req, req.CompletedAt, now)
}

// settle is SettleCompleted for a request whose completion was changed by
// the step that settles it (Store.SetFollowing opens
// it when it is followed): req is as it is now, was its completion before
// that step. A request done that was completed stays so, at the time it was
// (no event: nothing changed for whom reads it); one done that was not is
// completed now; one not done that was completed is opened again, with its
// event.
func settle(ctx context.Context, st *store.Store, log *slog.Logger, req store.Request, was, now time.Time) (bool, error) {
	if req.Kind != string(tmdb.KindShow) {
		return false, nil
	}
	if log == nil {
		log = slog.Default()
	}
	done, err := Done(ctx, st, req)
	if err != nil {
		return false, err
	}
	switch {
	case done && !was.IsZero():
		if !req.CompletedAt.Equal(was) {
			if err := st.SetCompleted(ctx, req.ID, was); err != nil {
				return false, err
			}
		}
	case done:
		if err := st.SetCompleted(ctx, req.ID, now); err != nil {
			return false, err
		}
		if err := st.AddEvent(ctx, store.Event{RequestID: req.ID, Kind: EventDone, Message: "ricerca conclusa: " + completedWhy(req)}); err != nil {
			return false, fmt.Errorf("save event of request %d: %w", req.ID, err)
		}
		log.Info("request completed", "request", req.ID, "title", req.Title, "status", req.TMDBStatus, "followed", req.Followed)
	case !was.IsZero():
		if !req.CompletedAt.IsZero() {
			if err := st.SetCompleted(ctx, req.ID, time.Time{}); err != nil {
				return false, err
			}
		}
		if err := st.AddEvent(ctx, store.Event{RequestID: req.ID, Kind: EventReopened, Message: "ricerca riaperta: ci sono di nuovo voci da inviare"}); err != nil {
			return false, fmt.Errorf("save event of request %d: %w", req.ID, err)
		}
		log.Info("completed request reopened", "request", req.ID, "title", req.Title)
	}
	return done, nil
}

func completedWhy(req store.Request) string {
	if req.Followed {
		return "serie conclusa e tutte le stagioni inviate"
	}
	return "tutto l'arretrato delle stagioni chieste è stato inviato"
}
