package scheduler

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/store"
)

// blocked lists the downloads the monitor marked blocked (stalled for long
// and no alternative in the last search), one per item, and tells which are
// due for a new search: the item was last searched REFRESH_STALLED_HOURS ago
// or more, or never. A search that could not be done does not count as a
// search; the item is tried again after the retry time. For a title by hand every
// search counts, one that found nothing or could not be done too: it only keeps
// the list fresh, once a day at most (message 684). RefreshStalled of 0
// turns this off. One whose alternative is being fetched is not due.
func (s *Scheduler) blocked(ctx context.Context, now time.Time, reqs map[int64]store.Request) ([]BlockedEntry, error) {
	if s.RefreshStalled <= 0 {
		return nil, nil
	}
	grabs, err := s.Store.ActiveGrabs(ctx)
	if err != nil {
		return nil, err
	}
	type item struct {
		request         int64
		season, episode int
	}
	seen := map[item]bool{}
	var out []BlockedEntry
	for _, g := range grabs {
		if !requests.BlockedSearchable(g) { // a blocked one or a pack gone, never a held pack nor an adopted torrent (never replaced: no search for it)
			continue
		}
		episode, err := requests.SearchedEpisode(ctx, s.Store, g)
		if err != nil {
			return nil, err
		}
		// By what is searched: two releases with the same first episode may each
		// miss another one. The packs of a season share its search, which counts
		// for all of them (RefreshBlocked).
		it := item{g.RequestID, g.Season, episode}
		if seen[it] {
			continue
		}
		seen[it] = true
		found, err := s.Store.Found(ctx, g.RequestID, g.Season, episode)
		if err != nil {
			return nil, err
		}
		b := BlockedEntry{Request: reqs[g.RequestID], Grab: g}
		if len(found) > 0 {
			b.LastSearch = found[0].FoundAt
		}
		every := s.RefreshStalled
		if b.Request.ByHand {
			every = max(every, requests.ToChooseEvery)
			last, err := s.Store.ItemSearch(ctx, g.RequestID, g.Season, episode)
			if err != nil {
				return nil, err
			}
			if last.SearchedAt.After(b.LastSearch) {
				b.LastSearch = last.SearchedAt
			}
		}
		b.Due = b.LastSearch.IsZero() || now.Sub(b.LastSearch) >= every
		if at, ok := s.blockedFailedAt[g.ID]; ok && now.Sub(at) < s.refreshWait() {
			b.Due = false
		}
		if s.seeking(g.ID) {
			b.Due, b.Action = false, actionSeeking
		}
		out = append(out, b)
	}
	return out, nil
}

// actionSeeking is the action of a blocked download not searched because the
// file of its alternative is being fetched.
const actionSeeking = "alternativa in arrivo: nessuna ricerca"

func (s *Scheduler) seeking(grabID int64) bool { return s.Seeking != nil && s.Seeking(grabID) }

// stillBlocked reloads the grab of b: it may have moved or been replaced
// since the round began.
func (s *Scheduler) stillBlocked(ctx context.Context, b *BlockedEntry) (bool, error) {
	grabs, err := s.Store.Grabs(ctx, b.Grab.RequestID)
	if err != nil {
		return false, err
	}
	for _, g := range grabs {
		if g.ID == b.Grab.ID {
			b.Grab = g
			if !requests.BlockedSearchable(g) {
				b.Action = "non più bloccato"
				return false, nil
			}
			if s.seeking(g.ID) {
				b.Action = actionSeeking
				return false, nil
			}
			return true, nil
		}
	}
	b.Action = "non più in programma"
	return false, nil
}

// refreshBlocked searches again for the item of a blocked download. stop is
// true when the round should end; a non-nil error is the cancellation of ctx.
func (s *Scheduler) refreshBlocked(ctx context.Context, b *BlockedEntry) (stop bool, err error) {
	g := b.Grab
	log := s.log().With("request", g.RequestID, "title", b.Request.Title, "grab", g.ID, "release", g.Title, "season", g.Season, "episode", g.Episode)
	log.Info("new search for a blocked download", "last_search", b.LastSearch)
	b.Searched = true
	res, rerr := s.Items.RefreshBlocked(ctx, g.RequestID, g.ID)
	if ctx.Err() != nil {
		log.Info("new search for a blocked download canceled")
		return true, ctx.Err()
	}
	b.Result, b.Err = &res, rerr
	switch {
	case rerr == nil && res.Seeking:
		// Neither a search nor an error: the row is as it was.
		log.Info("no new search for a blocked download: its alternative is being fetched")
		b.Searched, b.Action = false, actionSeeking
		return false, nil
	case errors.Is(rerr, requests.ErrNotBlocked), errors.Is(rerr, requests.ErrNoSuchItem):
		b.Action = "non più bloccato"
		return false, nil
	case errors.Is(rerr, requests.ErrSearchStopped):
		log.Info("new search for a blocked download stopped by a delete of the request")
		b.Action = ActionStopped
		return false, nil
	case rerr != nil:
		log.Error("new search for a blocked download failed", "err", rerr)
		s.failedBlocked(ctx, b)
		b.Action = "errore: " + explain(rerr)
		return true, nil
	case res.Failed:
		s.failedBlocked(ctx, b)
		b.Action = "ricerca non riuscita, riprovo più tardi"
		return true, nil
	case res.ByHand:
		fit := "release adatte"
		if res.ToChoose == 1 {
			fit = "release adatta"
		}
		b.Action = fmt.Sprintf("scelta a mano: il download resta, %d %s da scegliere", res.ToChoose, fit)
	case res.Check != nil && res.Check.Replacement != nil:
		b.Action = "sostituito da " + res.Check.Replacement.Title
	case res.Held:
		b.Action = "pacchetto in sospeso dopo 3 ricerche senza alternative: si cercano le puntate"
	case res.Discarded:
		b.Action = "pacchetto non più fra i download scartato dopo 3 ricerche: la stagione si cerca di nuovo"
	case res.Waiting:
		b.Action = "pacchetto non più fra i download: la sostituzione delle puntate lo aspetta, non si scarta"
	case res.Gone:
		b.Action = fmt.Sprintf("pacchetto non più fra i download: ricerca %d di %d", res.NoAltSearches, requests.NoAltSearchesLimit)
	case res.Check != nil && res.Alternatives == 0:
		b.Action = res.Note // given up for releases of its episodes alone
	case res.Alternatives > 0 && res.Check == nil:
		b.Action = "alternativa trovata ma non applicata: " + res.Note // the torrent is gone
	case res.Alternatives > 0:
		b.Action = "alternativa trovata ma non applicata: " + res.Check.Action
	case res.NoAltSearches > 0:
		b.Action = fmt.Sprintf("nessuna alternativa (ricerca %d di %d), il torrent resta bloccato", res.NoAltSearches, requests.NoAltSearchesLimit)
	default:
		b.Action = "nessuna alternativa, il torrent resta bloccato"
	}
	s.markSearched(ctx, b)
	delete(s.blockedFailedAt, g.ID)
	log.Info("new search for a blocked download done", "found", res.Found, "alternatives", res.Alternatives, "action", b.Action)
	return false, nil
}

// markSearched records the search of a blocked download of a title by hand, made
// or not, found something or not: in the database, for the next one to be a day
// later after a restart too.
func (s *Scheduler) markSearched(ctx context.Context, b *BlockedEntry) {
	if !b.Request.ByHand {
		return
	}
	g := b.Grab
	episode, err := requests.SearchedEpisode(ctx, s.Store, g)
	if err == nil {
		err = s.Store.MarkItemSearch(ctx, g.RequestID, g.Season, episode, s.now())
	}
	if err != nil {
		s.log().Error("search of a blocked download not recorded", "request", g.RequestID, "grab", g.ID, "err", err)
	}
}

func (s *Scheduler) failedBlocked(ctx context.Context, b *BlockedEntry) {
	s.markSearched(ctx, b)
	if s.blockedFailedAt == nil {
		s.blockedFailedAt = map[int64]time.Time{}
	}
	s.blockedFailedAt[b.Grab.ID] = s.now()
}
