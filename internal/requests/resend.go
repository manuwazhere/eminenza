package requests

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/release"
	"github.com/manuwazhere/eminenza/internal/scoring"
	"github.com/manuwazhere/eminenza/internal/search"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/tmdb"
)

// The last result of the row of a season pack whose accepted packs were
// found and could not be fetched (the scheduler writes it,
// Scheduler.PackNotFetched): while it is ResultNotFetched the pack is tried
// again from the saved list only (resend), and the episodes wait;
// ResultNotFetchedEnd: the tries are over, the episodes are searched.
const (
	ResultNotFetched    = "not_fetched"
	ResultNotFetchedEnd = "not_fetched_end"
)

// rejectionsInARow is how many different releases qBittorrent may refuse
// (download.ErrRejected) one after the other before the problem is taken to be
// qBittorrent's (path, disk, settings) and not the releases'.
const rejectionsInARow = 2

// resend is the retry of a send that qBittorrent did not take. The release
// was found by the last search, which is saved; while that search is younger
// than SendMaxAge the retry sends from the saved list and does not search
// again: no call to Prowlarr, and none to TMDB either (the size verdict is
// in the saved list, and the season of an episode or a pack is read from the
// database).
//
// It applies to the scheduler only (auto), to an item whose last automatic
// attempt was a refused send, and when the saved list has an accepted
// release not discarded and not sent. handled is false when the normal
// search must go on: no saved list, an old one, nothing left to send, or
// every release failed for a reason of its own (file not fetchable). The
// releases are tried in order, at most maxDownloadTries, those whose file is
// a torrent already discarded not counted (maxFilesTried); the grab is
// reserved in the usual transaction (see add), so an adoption by hand that
// comes meanwhile wins (ErrItemCovered).
//
// A reason that is not the release's stops the retry with the error, without
// trying the next release and without a search: qBittorrent not answering or
// refusing the access, and two refusals of the torrent in a row.
func (r *run) resend(ctx context.Context, res ItemResult) (_ ItemResult, handled bool, _ error) {
	if r.SendMaxAge <= 0 || r.dry || !r.auto || r.req.ByHand {
		return res, false, nil
	}
	season, episode := res.Season, res.Episode
	if season == 0 && episode > 0 {
		return res, false, nil // a special is never searched automatically, so never sent again by a round
	}
	log := r.log().With("request", r.req.ID, "season", season, "episode", episode)

	row, err := r.Store.Schedule(ctx, r.req.ID, season, episode)
	if err == nil && row.Kind == store.ScheduleLibrary {
		return res, false, nil // the row of a library item (D48): nothing was refused
	}
	// fetchOnly: a pack whose file was not had (ResultNotFetched): only the
	// files of the saved packs are fetched again, no search, unless none
	// is left to try (gone from the list, discarded, sent).
	fetchOnly := err == nil && row.LastResult == ResultNotFetched && episode == 0 && season > 0
	if err != nil || row.LastResult != "refused" && !fetchOnly {
		return res, false, nil
	}
	if episode == 0 && !r.itemChosen(season) {
		return res, false, nil
	}
	found, err := r.Found(ctx, r.req.ID, season, episode)
	if err != nil || len(found) == 0 {
		return res, false, nil
	}
	age := r.now().Sub(found[0].FoundAt)
	if age >= r.SendMaxAge || age < 0 {
		return res, false, nil
	}

	var sd tmdb.Season
	if season > 0 {
		var ok bool
		if sd, ok = r.seasonFromDB(ctx, season); !ok {
			return res, false, nil // the episodes are not in the database: the normal path reads TMDB
		}
		switch {
		case episode > 0 && !hasEpisode(sd, episode):
			return res, false, nil
		case episode == 0 && (!sd.Complete(r.now()) || !r.lacksEpisodes(sd)):
			return res, false, nil
		}
	}

	grabs, err := r.Store.Grabs(ctx, r.req.ID)
	if err != nil {
		return res, false, nil
	}
	grabbed := map[string]bool{}
	for _, g := range grabs {
		grabbed[g.ReleaseID] = true
		for _, id := range g.IDs() {
			grabbed[id] = true
		}
	}
	last := lastFound(found, r.req.Quality, func(f store.FoundRelease) bool { return knownRelease(r.excluded, f) || knownRelease(grabbed, f) })
	var cands []store.FoundRelease
	for _, f := range found {
		switch {
		case f.Status != store.FoundAccepted, knownRelease(r.excluded, f), knownRelease(grabbed, f):
		case episode == 0 && season > 0 && last[f.ReleaseID]:
			// The last choice: when no episode is found (splitPacks).
		default:
			cands = append(cands, f)
		}
	}
	if len(cands) == 0 {
		return res, false, nil
	}
	if episode > 0 {
		// Only episodes below 1080p, and a pack that comes before: the search
		// chooses (packsBefore).
		d := pickOfFound(season, episode, cands[0]).Decision
		d.Info, d.Prefer = release.Parse(cands[0].Title), scoring.PreferOf(r.req.Quality)
		if rep, err := r.packsBefore(ctx, search.Report{Decisions: []scoring.Decision{d}}, season, episode); err != nil || len(rep.Decisions) > 1 {
			return res, false, nil
		}
	}
	if season > 0 {
		v, err := r.viewOf(ctx, season, 0)
		if err != nil {
			return res, false, nil
		}
		sorted := make([]store.FoundRelease, 0, len(cands))
		for _, i := range v.ordered(len(cands), episode, func(i int) *Pick { return pickFor(season, episode, cands[i]) }) {
			sorted = append(sorted, cands[i])
		}
		cands = sorted
	}
	log.Info("retrying the send from the saved search", "search_age", age.Round(time.Minute).String(), "releases", len(cands))

	var l lookup
	// With qBittorrent not answering, nothing is fetched from Prowlarr either.
	if _, err := r.Torrents.List(ctx); err != nil {
		l.pick, l.sendErr = pickOfFound(season, episode, cands[0]), fmt.Errorf("check the downloader: %w", err)
		log.Warn("the downloader does not answer, not retrying the send yet", "err", err)
		return r.settleResend(ctx, res, sd, l)
	}
	rejected, tries, files := 0, 0, 0
	var notFetched sendTries
	waits := false    // the item is there without touching what the season has
	timeOver := false // the files took all the time of the item (errFilesTime)
	for _, f := range cands {
		if tries >= maxDownloadTries || files >= maxFilesTried {
			break
		}
		pick := pickOfFound(season, episode, f)
		pick.asPack()
		if err := r.sendable(ctx, pick); err != nil {
			log.Info("saved release left for this time, trying the next one", "release", pick.Release, "reason", err.Error())
			continue // with none to send, the search goes on, and says so
		}
		if episode == 0 && pick.fit.group == fitWorse {
			continue // the last choice, once the episodes are searched (SendOverLimitPack)
		}
		if pick.fit.group >= fitLarger && (notFetched.notFetched > 0 || l.sendErr != nil) {
			waits = true // for the episode alone, as sendBest does
			break
		}
		if w, err := r.waits(ctx, pick, episode); err != nil {
			return res, false, err
		} else if w != nil {
			break // searched again: who was silent may answer
		}
		tries++
		files++
		pick.Decision.Info, pick.Decision.OverLimit = release.Parse(f.Title), f.OverLimit
		grab, err := r.send(ctx, pick)
		var fetch *fetchError
		switch {
		case err == nil:
			pick.Grab = &grab
			l.pick, l.sendErr = pick, nil
			return r.settleResend(ctx, res, sd, l)
		case leavesItem(err):
			return r.settleResend(ctx, res, sd, lookup{searchErr: err})
		case leftForNow(err):
			tries-- // taken while its file was fetched
		case errors.Is(err, errDiscardedTorrent):
			tries-- // told by add; not a try (maxFilesTried)
		case errors.Is(err, errFilesTime):
			// Not asked for; and a search would find no time left either.
			timeOver, files = true, maxFilesTried
			if notFetched.notFetched == 0 {
				notFetched.notFetchedFrom("")
			}
		case errors.As(err, &fetch):
			log.Warn("cannot fetch the saved release, trying the next one", "release", pick.Release, "err", err)
			notFetched.notFetchedFrom(pick.Release.Indexer)
		case refusedForGood(err):
			// Discarded by add: the release's fault, not qBittorrent's, so
			// not a refusal in a row.
			log.Warn("saved release refused for good (unsafe paths or not supported), trying the next one", "release", pick.Release, "err", err)
		case errors.Is(err, download.ErrFilesTaken):
			// A send that failed, not a refusal in a row: the next one is
			// tried; if none goes, the retry ends as a send that failed.
			if l.sendErr == nil {
				l.pick, l.sendErr = pick, err
			}
			log.Warn("the files of the saved release would land on another torrent's, trying the next one", "release", pick.Release, "err", err)
		case errors.Is(err, download.ErrRejected):
			l.pick, l.sendErr = pick, err
			if rejected++; rejected >= rejectionsInARow {
				log.Warn("the downloader refused two releases in a row: the problem is its own, not the releases'", "err", err)
				return r.settleResend(ctx, res, sd, l)
			}
			log.Warn("the downloader refused the saved release, trying the next one", "release", pick.Release, "err", err)
		default:
			l.pick, l.sendErr = pick, err
			return r.settleResend(ctx, res, sd, l)
		}
	}
	if l.sendErr != nil {
		// One refusal and nothing else to try: not enough to blame the
		// release, and no reason to search. The age limit ends the retries.
		return r.settleResend(ctx, res, sd, l)
	}
	if (fetchOnly || timeOver || waits) && notFetched.notFetched > 0 {
		// The releases are still there and their files still not had: one
		// more try that did not work, for the scheduler to count; no search.
		res.Status, res.Err = ItemChosen, ErrNotFetched
		res.Note = noPickNote(lookup{tries: notFetched})
		if episode == 0 && season > 0 {
			res.Note = packNotFetchedNote(notFetched.notFetched, notFetched.from)
		}
		log.Info("saved releases still not fetched", "releases", notFetched.notFetched, "from", notFetched.from)
		return res, true, nil
	}
	return res, false, nil // every release failed for its own reason: search again
}

// settleResend turns what the retry did into the result and the states of the
// item, as a search would.
func (r *run) settleResend(ctx context.Context, res ItemResult, sd tmdb.Season, l lookup) (ItemResult, bool, error) {
	res, err := r.result(ctx, res, l, l.searchErr)
	if l.searchErr != nil {
		return res, true, err
	}
	switch {
	case res.Season == 0 && res.Episode == 0: // the movie (a special is never resent: see resend)
		var o Outcome
		if l.sendErr != nil {
			r.finish(ctx, o, 0, store.StateChosen, sendNote(l.sendErr), l.pick)
		} else {
			r.finish(ctx, o, 0, store.StateSent, "", l.pick)
		}
	case res.Episode > 0:
		r.settleEpisode(ctx, res, sd, l)
	default:
		r.settlePack(ctx, res, l)
	}
	return res, true, err
}

// itemChosen reports whether the item (a movie or a season) is in the state
// of a release found and refused by qBittorrent.
func (r *run) itemChosen(season int) bool {
	for _, it := range r.items {
		if it.Season == season && it.Episode == 0 {
			return it.State == store.StateChosen
		}
	}
	return false
}

// seasonFromDB builds a season from the episodes saved with the request; ok
// is false when there are none.
func (r *run) seasonFromDB(ctx context.Context, number int) (tmdb.Season, bool) {
	eps, err := r.Store.Episodes(ctx, r.req.ID)
	if err != nil {
		return tmdb.Season{}, false
	}
	sd := tmdb.Season{Number: number}
	for _, e := range eps {
		if e.Season == number {
			sd.Episodes = append(sd.Episodes, tmdb.Episode{Number: e.Episode, AirDate: e.AirDate, Runtime: e.Runtime})
		}
	}
	return sd, len(sd.Episodes) > 0
}
