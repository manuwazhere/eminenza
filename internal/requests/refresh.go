package requests

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/manuwazhere/eminenza/internal/search"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/tmdb"
)

// ErrNotBlocked is returned by RefreshBlocked for a download that is not
// stalled (any more).
var ErrNotBlocked = errors.New("download is not blocked")

// RefreshResult is what RefreshBlocked did.
type RefreshResult struct {
	// Failed is set when the search could not be done (Err says why): the
	// releases saved by the last search are untouched.
	Failed bool
	Err    error

	Found        int    // releases found by the new search
	Alternatives int    // accepted, not discarded and never grabbed
	Note         string // in Italian: why there is no alternative, when there is none

	// Check is set when there was an alternative to try: what the monitor
	// did with the blocked download (replaced, or kept and why).
	Check *Check

	// NoAltSearches is the count of searches without an alternative of a
	// blocked season pack, or of searches of a pack whose torrent is gone,
	// after this one (D42); 0 for any other download, or when it was just
	// reset.
	NoAltSearches int
	// Held is set when this search was the last of the pack: it is now held
	// and the episodes of its season are searched. Discarded, for a pack
	// whose torrent is gone: it is replaced, its release discarded, and the
	// season is searched as usual. Gone says the grab of this search was a
	// pack whose torrent is gone (no alternative is looked for, none
	// replaces it).
	Held, Discarded, Gone bool
	// Waiting is set when the pack gone from the downloader was not counted
	// nor discarded because episodes in the library wait for it (D36).
	Waiting bool
	// ByHand is set for a title whose releases the person chooses (message 684):
	// the search only keeps the list fresh. It counts for nothing, nothing goes,
	// and ToChoose are the releases of it that fit.
	ByHand   bool
	ToChoose int
	// Seeking is set when nothing was searched: the file of an alternative
	// for this download is being fetched already, from the last search
	// (seek.go). A new list could leave that alternative out, and its file
	// would be thrown away.
	Seeking bool
}

// RefreshBlocked searches again for the item of a blocked download and saves
// the releases found, then applies the rule of the monitor: if the new
// search has an accepted alternative that was not discarded, the blocked
// torrent is removed with its partial files (only if it is in our category),
// its release discarded for good, and the alternative sent. With none, the
// torrent stays, marked blocked. Nothing is sent but a replacement, and a
// search that could not be done never replaces the releases saved before.
//
// A season pack is counted (D42): the third search without an alternative
// holds it (the torrent stays, the episodes are searched), one with an
// alternative starts the count again. The same for a pack whose torrent is
// gone (missing): every search counts, none replaces it, and the third
// discards it.
//
// A download whose alternative is being fetched is not searched (Seeking).
//
// Of a title by hand nothing is counted, held, replaced or discarded: ByHand.
//
// The search of a season counts for every blocked pack of that season, not only
// for the one it was made for (countSameSearch).
func (s *Service) RefreshBlocked(ctx context.Context, requestID, grabID int64) (RefreshResult, error) {
	res, season, err := s.refreshBlocked(ctx, requestID, grabID)
	if season > 0 && err == nil {
		err = s.countSameSearch(ctx, requestID, grabID, season)
	}
	return res, err
}

// countSameSearch counts the search of a season just made for the pack grabID
// for the other blocked packs of that season, by the rules each would have on
// its own: the search is one, and so is its date, so that one never looked at
// here would never be due (finding 2.6 of review 571). One with an alternative
// starts its count again: the monitor replaces it at its round.
func (s *Service) countSameSearch(ctx context.Context, requestID, grabID int64, season int) error {
	held, err := s.lockRequest(ctx, requestID)
	if err != nil {
		return err
	}
	defer held.close()
	if err := s.mayChoose(ctx, requestID, ByProgram); errors.Is(err, ErrChoiceByHand) {
		return nil // meanwhile: nothing is counted
	} else if err != nil {
		return err
	}
	grabs, err := s.Store.Grabs(ctx, requestID)
	if err != nil {
		return err
	}
	for _, g := range grabs {
		if g.ID == grabID || g.Season != season || !isPack(g) || !BlockedSearchable(g) || s.Seeking(g.ID) {
			continue
		}
		log := s.log().With("request", requestID, "grab", g.ID, "hash", g.InfoHash, "release", g.Title, "season", season)
		if g.State == store.GrabMissing {
			if _, _, err := s.countMissingPack(ctx, g, log); err != nil {
				return err
			}
			continue
		}
		alts, why, err := s.alternatives(ctx, g, log)
		switch {
		case err != nil:
			return err
		case altWaits(why): // neither with nor without one
		case len(alts) == 0:
			_, _, err = s.countNoAlternative(ctx, g, log)
		case g.NoAltSearches > 0:
			err = s.Store.SetNoAltSearches(ctx, g.ID, 0)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// refreshBlocked is RefreshBlocked for the download itself. season is the one
// whose search was made and saved, 0 when there was none or it was not for a
// pack.
func (s *Service) refreshBlocked(ctx context.Context, requestID, grabID int64) (res RefreshResult, season int, err error) {
	held, err := s.lockRequest(ctx, requestID)
	if err != nil {
		return RefreshResult{}, 0, err
	}
	defer held.close()

	req, err := s.firstRead(ctx, requestID)
	if err != nil {
		return RefreshResult{}, 0, err
	}
	grabs, err := s.Store.Grabs(ctx, requestID)
	if err != nil {
		return RefreshResult{}, 0, err
	}
	var g store.Grab
	for _, c := range grabs {
		if c.ID == grabID {
			g = c
		}
	}
	switch {
	case g.ID == 0:
		return RefreshResult{}, 0, fmt.Errorf("request %d has no grab %d: %w", requestID, grabID, ErrNoSuchItem)
	case !BlockedSearchable(g):
		return RefreshResult{}, 0, ErrNotBlocked
	case s.Seeking(g.ID):
		return RefreshResult{Seeking: true, Note: seekingNote}, 0, nil
	}
	was := g.State
	items, err := s.Store.Items(ctx, requestID)
	if err != nil {
		return RefreshResult{}, 0, err
	}
	excluded, err := s.Store.Discarded(ctx, requestID)
	if err != nil {
		return RefreshResult{}, 0, err
	}
	r := &run{Service: s, req: req, excluded: excluded, auto: true, items: items, held: held}
	log := s.log().With("request", requestID, "grab", g.ID, "hash", g.InfoHash, "release", g.Title, "season", g.Season, "episode", g.Episode)

	sought := g // the same download, looked for by the episode it still has to give
	if sought.Episode, err = SearchedEpisode(ctx, s.Store, g); err != nil {
		return RefreshResult{}, 0, err
	}
	rep, err := r.searchAgain(ctx, sought)
	if err != nil {
		var u *unavailable
		if ctx.Err() != nil || !errors.As(err, &u) {
			return res, 0, err
		}
		res.Failed, res.Err = true, err
		log.Warn("new search for a blocked download could not be done", "err", err)
		return res, 0, nil
	}
	if allFailed(rep.Indexers) {
		res.Failed, res.Err = true, fmt.Errorf("every indexer failed: %s", indexerProblems(rep.Indexers))
		log.Warn("new search for a blocked download could not be done", "err", res.Err)
		return res, 0, nil
	}
	res.Found = rep.Found
	if isPack(g) {
		season = g.Season
	}

	// The request was let go during the search: the monitor may have
	// replaced the grab, or it may have moved again.
	if grabs, err = s.Store.Grabs(ctx, requestID); err != nil {
		return res, season, err
	}
	i := slices.IndexFunc(grabs, func(c store.Grab) bool { return c.ID == grabID })
	if i < 0 || grabs[i].State != was {
		res.Note = "il download non è più bloccato: cambiato durante la ricerca"
		log.Info("blocked download changed during the search, left alone")
		return res, season, nil
	}
	g = grabs[i]
	if r.req.ByHand { // as it is now: read again after the search
		c, err := s.choiceOf(ctx, requestID, g.Season, sought.Episode)
		if err == nil && g.NoAltSearches > 0 {
			err = s.Store.SetNoAltSearches(ctx, g.ID, 0) // from the start, if it goes back to the program
		}
		res.ByHand, res.ToChoose, res.Note = true, c.Fit, byHandAltWhy
		if g.State == store.GrabMissing {
			res.Note = missingByHandNote
		}
		return res, 0, err
	}
	if g.State == store.GrabMissing {
		res.Gone = true
		discarded, n, err := s.countMissingPack(ctx, g, log)
		if err != nil {
			return res, season, err
		}
		res.Discarded, res.NoAltSearches = discarded, n
		res.Note = fmt.Sprintf("il pacchetto non è più fra i download: ricerca %d di %d", n, NoAltSearchesLimit)
		switch {
		case discarded:
			res.Note = missingGoneMsg
		case n == g.NoAltSearches:
			// Not counted: episodes in the library wait for this pack.
			res.Waiting = true
			res.Note = "il pacchetto non è più fra i download: la sostituzione delle puntate lo aspetta"
		}
		return res, season, nil
	}

	alts, why, err := s.alternatives(ctx, g, log)
	if err != nil {
		return res, season, err
	}
	res.Alternatives, res.Note = len(alts), why
	if altWaits(why) {
		return res, season, nil // not a search without an alternative
	}
	if len(alts) == 0 {
		if dropped, n, err := s.countBlockedRange(ctx, g, log); err != nil || dropped || n > 0 {
			if res.NoAltSearches = n; dropped {
				res.Note = blockedRangeNote
				res.Check = &Check{Grab: s.grabNow(ctx, g), Action: blockedRangeNote}
			}
			return res, season, err
		}
		res.Held, res.NoAltSearches, err = s.countNoAlternative(ctx, g, log)
		if res.Held {
			res.Note = heldNote
		}
		return res, season, err
	}
	if g.NoAltSearches > 0 {
		// An alternative starts the count again, whether the monitor
		// replaces the grab (the new one starts from 0) or keeps it.
		if err := s.Store.SetNoAltSearches(ctx, g.ID, 0); err != nil {
			return res, season, err
		}
	}
	if s.Seeking(g.ID) {
		// A round of the monitor is at it: it reads the search just saved.
		res.Check = &Check{Grab: g, Action: seekingNote}
		return res, season, nil
	}
	torrents, err := s.Torrents.List(ctx)
	if err != nil {
		return res, season, fmt.Errorf("list torrents: %w", err)
	}
	for i := range torrents {
		if torrents[i].Has(g.IDs()...) {
			w := &seek{}
			c, err := s.checkGrab(ctx, g, &torrents[i], false, w)
			if err == nil && s.startSeek(w, c) {
				held.release() // checkMu always comes before it
				var last Check
				var left bool
				last, left, err = s.runSeek(ctx, w)
				switch {
				case held.stopped():
					return res, season, ErrSearchStopped
				case left:
					res.Note = "il download non è più bloccato: cambiato durante la ricerca"
					c.Action = res.Note
				case err == nil:
					c = last
				}
			}
			res.Check = &c
			return res, season, err
		}
	}
	res.Note = "il torrent non è più fra i download"
	return res, season, nil
}

// SearchedEpisode is the episode a blocked download is searched again for, and
// whose saved releases are read for it: its first or, when that one came another
// way, the first of its others that no other download holds. For its first, a
// release of the missing one alone would be refused, and never be an alternative
// (finding 1.16 of review 571). Its first too when none is missing; 0 for a pack
// or a movie.
func SearchedEpisode(ctx context.Context, st *store.Store, g store.Grab) (int, error) {
	eps := GrabEpisodes(g)
	if g.Season <= 0 || g.Episode == 0 || len(eps) < 2 {
		return g.Episode, nil
	}
	v := &seasonView{season: g.Season}
	var err error
	if v.imports, err = st.Imports(ctx, g.RequestID); err != nil {
		return 0, err
	}
	if v.grabs, err = st.Grabs(ctx, g.RequestID); err != nil {
		return 0, err
	}
	v.grabs = slices.DeleteFunc(v.grabs, func(o store.Grab) bool { return o.ID == g.ID })
	return cmp.Or(firstFree(v, append([]int{g.Episode}, eps...)), g.Episode), nil
}

// searchAgain runs the search for the item of a grab and saves what it finds.
func (r *run) searchAgain(ctx context.Context, g store.Grab) (search.Report, error) {
	if r.req.Kind == string(tmdb.KindMovie) {
		m, err := r.readMovie(ctx)
		if err != nil {
			return search.Report{}, tmdbError(err)
		}
		runtime := r.runtime(m.Runtime, r.req.Runtime, false)
		q, names := search.Query(m.Details, false, r.req.TMDBID, 0, 0, 0)
		return r.search(ctx, 0, 0, names, m.OriginalLanguage, q, search.Options{NoYear: r.NoYear, Runtime: runtime, Animation: m.Animation(), Excluded: r.excluded})
	}
	if err := r.readShow(ctx); err != nil {
		return search.Report{}, tmdbError(err)
	}
	sd, err := r.readSeason(ctx, g.Season)
	if err != nil {
		return search.Report{}, tmdbError(err)
	}
	d, opts := r.seasonSearch(sd)
	// The season of a grab is taken, so a pack of several seasons is left
	// out anyway; with the scope it says why (the season has something),
	// not «non supportato» (K2).
	if opts.Series, err = r.seriesScope(ctx); err != nil {
		return search.Report{}, err
	}
	q, names := search.Query(d, true, r.req.TMDBID, r.show.TVDBID, g.Season, g.Episode)
	return r.search(ctx, g.Season, g.Episode, names, d.OriginalLanguage, q, opts)
}
