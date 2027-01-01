package requests

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/tmdb"
)

// ResearchResult is what ResearchItem did for one entry of a request.
type ResearchResult struct {
	// Result holds the outcomes of an entry never sent (what was sent or
	// chosen, as «Cerca ora» tells it); Searched is true when the indexers
	// really answered.
	Result
	// ListOnly: a release was already taken for the entry, so the search only
	// updated the list «Release trovate» (nothing sent, nothing replaced);
	// Found and Accepted count the releases of the new list.
	ListOnly        bool
	Found, Accepted int
	// Covered: the entry was never sent when the search began and a download
	// covered it before the search ended; nothing was sent.
	Covered bool
}

// EntryTaken reports whether a release was already taken for an entry of a
// request: a movie (season 0, episode 0), a season (episode 0, the pack tab)
// or an episode. It is the one rule that tells D51 «Rifai la ricerca» what to
// do: an entry taken only has its list updated, an entry never sent is
// searched and its best release is sent, like «Cerca ora» does.
//
// Taken: the item is sent or partial (some episodes of the season sent), or
// a grab covers the entry in whatever state, replaced ones too (downloading,
// stalled, completed, imported, import_failed, missing, reserved, held,
// partial, replaced), a pack covering its episodes and an episode its season.
// Never sent: the item is requested, chosen or not_found and nothing covers
// it.
func EntryTaken(items []store.Item, grabs []store.Grab, imports []store.Import, season, episode int) bool {
	for _, it := range items {
		if it.Season == season && it.Episode == episode && (it.State == store.StateSent || it.State == store.StatePartial) {
			return true
		}
	}
	// An entry with a season or an episode is of a show; only (0, 0) may be a movie.
	tg := targetOf(season > 0 || episode > 0, season, nil)
	if episode > 0 {
		tg = targetOf(true, season, []int{episode})
	}
	for _, g := range grabs {
		switch {
		case coversGrab(g, imports, tg):
			return true
		case g.Season == season && season > 0 && episode == 0 && g.State == store.GrabPartial:
			return true // a partial pack: the season has episodes taken
		}
	}
	return false
}

// ResearchItem searches again for one entry of a request, the open tab of the
// page «Release trovate» (D51), and does what the entry needs:
//
//   - an entry with a release already taken (EntryTaken): the search saves
//     the new list and nothing else; nothing is sent or replaced;
//   - an entry never sent: the best release is sent as «Cerca ora» does for
//     that entry alone (a movie, a season with its pack and its episodes, an
//     episode), one action by hand (Burst) with the same rules.
//
// A search that could not be done (TMDB or Prowlarr down, every indexer
// failed) is an error and keeps the saved list. The schedule of the automatic
// searches is neither read nor written: not even a pack not fetched is told
// to it (the episodes are searched instead).
func (s *Service) ResearchItem(ctx context.Context, requestID int64, season, episode int) (ResearchResult, error) {
	return s.Research(ctx, requestID, season, episode, false)
}

// Research is ResearchItem for a page that says what the search will do:
// listOnly, it said that nothing is sent, and nothing is, also when the choice
// of the title went back to the program after the page was loaded or while the
// search runs.
func (s *Service) Research(ctx context.Context, requestID int64, season, episode int, listOnly bool) (res ResearchResult, _ error) {
	held, err := s.lockRequest(ctx, requestID)
	if err != nil {
		return res, err
	}
	defer held.close()

	req, err := s.firstRead(ctx, requestID)
	if err != nil {
		return res, err
	}
	res.Request = req
	items, err := s.Store.Items(ctx, requestID)
	if err != nil {
		return res, err
	}
	excluded, err := s.Store.Discarded(ctx, requestID)
	if err != nil {
		return res, err
	}
	grabs, err := s.Store.Grabs(ctx, requestID)
	if err != nil {
		return res, err
	}
	imports, err := importsIfPartial(ctx, s.Store, grabs)
	if err != nil {
		return res, err
	}
	isShow := req.Kind == string(tmdb.KindShow)
	valid := slices.ContainsFunc(items, func(it store.Item) bool { return it.Season == season && it.Episode == episode })
	if !valid || (!isShow && (season != 0 || episode != 0)) || (isShow && season <= 0) {
		return res, fmt.Errorf("request %d (%s) has no item %d/%d: %w", requestID, req.Kind, season, episode, ErrNoSuchItem)
	}

	r := &run{Service: s, req: req, excluded: excluded, items: items, held: held, burst: &Burst{}, noSchedule: true, stayByHand: listOnly && req.ByHand}
	defer func() { res.Searched = r.searched }()

	if listOnly && !req.ByHand || EntryTaken(items, grabs, imports, season, episode) {
		res.ListOnly = true
		rep, err := r.searchAgain(ctx, store.Grab{Season: season, Episode: episode})
		if err != nil {
			return res, err
		}
		if allFailed(rep.Indexers) {
			return res, r.allFailedError(rep.Indexers) // nothing was searched: the saved list stays
		}
		res.Found = rep.Found
		for _, d := range rep.Decisions {
			if d.Accepted() {
				res.Accepted++
			}
		}
		return res, nil
	}

	var o Outcome
	switch {
	case !isShow:
		o, err = r.movie(ctx)
	case episode == 0:
		if err := r.readShow(ctx); err != nil {
			return res, err
		}
		if err = r.stillFree(ctx, season, 0); err == nil {
			o, err = r.season(ctx, season)
		}
	default:
		o, err = r.episodeEntry(ctx, season, episode)
	}
	if o.State != "" {
		res.Outcomes = append(res.Outcomes, o)
	}
	if errors.Is(err, ErrChoiceByHand) {
		return res, nil // meanwhile: the list is there to choose from
	}
	if errors.Is(err, ErrItemCovered) {
		res.Covered = true
		return res, nil
	}
	if err != nil {
		return res, err
	}
	return res, nil
}

// stillFree is ErrItemCovered when a release was taken for the entry while
// TMDB was read (EntryTaken).
func (r *run) stillFree(ctx context.Context, season, episode int) error {
	grabs, err := r.Store.Grabs(ctx, r.req.ID)
	if err != nil {
		return err
	}
	imports, err := importsIfPartial(ctx, r.Store, grabs)
	if err != nil {
		return err
	}
	if EntryTaken(r.items, grabs, imports, season, episode) {
		return ErrItemCovered
	}
	return nil
}

// episodeEntry searches for an episode never sent and sends its best release,
// as the episode loop of a season does; it returns what happened to it.
func (r *run) episodeEntry(ctx context.Context, season, episode int) (Outcome, error) {
	o := Outcome{Season: season}
	if err := r.readShow(ctx); err != nil {
		return o, tmdbError(err)
	}
	sd, err := r.readSeason(ctx, season)
	if err != nil {
		return o, tmdbError(err)
	}
	if err := r.stillFree(ctx, season, episode); err != nil {
		return o, err
	}
	if !hasEpisode(sd, episode) {
		return o, fmt.Errorf("%q has no episode S%02dE%02d on TMDB: %w", r.req.Title, season, episode, ErrNoSuchItem)
	}
	d, opts := r.seasonSearch(sd)
	l := r.episodeLookup(ctx, d, opts, season, episode)
	switch {
	case l.searchErr != nil:
		return o, l.searchErr
	case l.failed():
		return o, r.allFailedError(l.rep.Indexers)
	}
	r.settleEpisode(ctx, ItemResult{Season: season, Episode: episode}, sd, l)
	o.Season = season
	switch {
	case l.sendErr != nil:
		o.State, o.Note = store.StateChosen, sendNote(l.sendErr)
		if l.pick != nil {
			o.Picks = append(o.Picks, *l.pick)
		}
		return o, l.sendErr
	case l.pick == nil:
		o.State, o.Note, o.ToChoose = store.StateNotFound, noPickNote(l), l.choice.Fit
	default:
		o.State = store.StateSent
		o.Picks = append(o.Picks, *l.pick)
	}
	return o, nil
}

// SpecialText is the name a special is searched by first: the title of the
// show and the name TMDB gives the episode; empty when the episode has no
// name (there is nothing to search by name).
func SpecialText(title, episodeName string) string {
	title, episodeName = strings.TrimSpace(title), strings.TrimSpace(episodeName)
	if episodeName == "" {
		return ""
	}
	return title + " " + episodeName
}

// IsSpecial reports whether an item is a special of a show: an episode of
// season 0. Specials are searched by hand only, so they are never counted
// among the items left to search, nor do they wait for a search to come.
func IsSpecial(it store.Item) bool { return it.Season == 0 && it.Episode > 0 }
