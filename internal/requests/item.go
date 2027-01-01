package requests

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/search"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/svcerr"
	"github.com/manuwazhere/eminenza/internal/tmdb"
)

// ItemStatus is how the search for one item ended.
type ItemStatus string

const (
	// ItemSent: a release was found and sent to qBittorrent.
	ItemSent ItemStatus = "sent"
	// ItemChosen: a release was found but not sent: a dry run, qBittorrent
	// refused it (Err), or none of the accepted releases could be fetched
	// (Err is ErrNotFetched).
	ItemChosen ItemStatus = "chosen"
	// ItemNotFound: the search worked and no release was accepted. An
	// ordinary attempt for the scheduler.
	ItemNotFound ItemStatus = "not_found"
	// ItemFailed: the search could not be done: Prowlarr or TMDB
	// unreachable, or every indexer failed to answer. A temporary error:
	// nothing was learnt about the item, so it is not an attempt.
	ItemFailed ItemStatus = "failed"
)

// Errors of ProcessItem.
var (
	// ErrNotFetched is the Err of an ItemChosen result when the accepted
	// releases were found but their .torrent and magnet link could not be
	// fetched.
	ErrNotFetched = errors.New("no accepted release could be fetched")
	// ErrAlreadySent is returned for an item that is already sent.
	ErrAlreadySent = errors.New("item already sent")
	// ErrNoSuchItem is returned for an item the request does not have: an
	// episode that TMDB does not list, a season pack, a movie asked as an episode.
	ErrNoSuchItem = errors.New("no such item")
	// ErrNotPackable is returned when a season pack is asked for a season
	// that is not over or that has episodes sent already.
	ErrNotPackable = errors.New("season cannot be downloaded as a pack")
)

// Kinds of IndexerProblem.
const (
	problemDisabled = "disabled" // Prowlarr refused to query it after recent failures
	problemTimeout  = "timeout"
	problemError    = "error"
)

// IndexerProblem is an indexer that did not answer properly.
type IndexerProblem struct {
	Indexer string
	Kind    string // "disabled", "timeout" or "error"
	Detail  string // Prowlarr's reason for a disabled indexer, the limit hit, the first error
}

// SearchInfo summarises how the indexers answered.
type SearchInfo struct {
	Indexers int // indexers queried
	Disabled int // of which disabled by Prowlarr
	Problems []IndexerProblem
}

// ItemResult is what ProcessItem did for one item.
type ItemResult struct {
	Request store.Request
	Season  int // 0 for a movie
	Episode int
	Status  ItemStatus
	Pick    *Pick  // the release sent, or chosen (ItemSent, ItemChosen)
	Note    string // in Italian, as saved with the item
	Err     error  // ItemFailed: the cause; ItemChosen: why it was not sent
	Search  SearchInfo
	// Silence: ItemNotFound for now, a release over the size limit waits for
	// these indexers (silent.go); Waiting are the episodes searched without them.
	Silence *Silence
	Waiting []int
	// ToChoose: ItemNotFound with releases that fit, for the person to choose.
	ToChoose int
}

// ProcessItem searches for one movie, one episode or one season pack and sends the best
// release, like Process does for the items of a request; states are saved
// the same way. It is for the scheduler, which needs to tell the outcomes
// apart:
//
//   - ItemSent and ItemNotFound are ordinary attempts;
//   - ItemFailed is a temporary error and nothing is changed: not the state of
//     the item, and not the releases saved by the last search;
//   - an error is for what will not fix itself (the request or the item does
//     not exist, TMDB refuses the token, the database), or for a canceled ctx.
//
// A season pack (episode 0) is searched only for a season that is over and
// has no episode sent (ErrNotPackable otherwise), and sent only if within the
// size limit: a pack over it is ItemNotFound, to be sent by SendOverLimitPack
// when no episode turns up. A partial pack is never accepted.
//
// A search where only some of the indexers failed is an ordinary one; their
// problems are in Search.
func (s *Service) ProcessItem(ctx context.Context, requestID int64, season, episode int, dryRun bool) (ItemResult, error) {
	res, err := s.processItem(ctx, requestID, season, episode, dryRun)
	return s.refusedByHand(ctx, res, err)
}

func (s *Service) processItem(ctx context.Context, requestID int64, season, episode int, dryRun bool) (ItemResult, error) {
	held, err := s.lockRequest(ctx, requestID)
	if err != nil {
		return ItemResult{}, err
	}
	defer held.close()

	req, err := s.firstRead(ctx, requestID)
	if err != nil {
		return ItemResult{}, err
	}
	items, err := s.Store.Items(ctx, requestID)
	if err != nil {
		return ItemResult{}, err
	}
	excluded, err := s.Store.Discarded(ctx, requestID)
	if err != nil {
		return ItemResult{}, err
	}
	res := ItemResult{Request: req, Season: season, Episode: episode}
	run := &run{Service: s, req: req, excluded: excluded, dry: dryRun, auto: true, items: items, held: held}
	itemState := func() (store.State, bool) {
		for _, it := range items {
			if it.Season == season && it.Episode == episode {
				return it.State, true
			}
		}
		return "", false
	}

	switch {
	case req.Kind == string(tmdb.KindMovie) && season == 0 && episode == 0:
		if state, _ := itemState(); state == store.StateSent {
			return res, ErrAlreadySent
		}
		if out, ok, err := run.resend(ctx, res); ok {
			return out, err
		}
		_, l, err := run.movieItem(ctx)
		return run.result(ctx, res, l, err)

	case req.Kind == string(tmdb.KindShow) && season > 0 && episode > 0:
		if state, _ := itemState(); state == store.StateSent || state == "" && run.seasonSent(season) {
			return res, ErrAlreadySent // or its season was: a pack
		}
		if out, linked, err := run.linkItem(ctx, res); err != nil || linked {
			return out, err
		}
		if out, ok, err := run.resend(ctx, res); ok {
			return out, err
		}
		return run.episode(ctx, res)

	case req.Kind == string(tmdb.KindShow) && season > 0 && episode == 0:
		state, ok := itemState()
		switch {
		case !ok:
		case state == store.StateSent:
			return res, ErrAlreadySent
		default:
			if out, linked, err := run.linkItem(ctx, res); err != nil || linked {
				return out, err
			}
			if out, ok, err := run.resend(ctx, res); ok {
				return out, err
			}
			return run.pack(ctx, res)
		}
	}
	return res, fmt.Errorf("request %d (%s) has no item %d/%d: %w", requestID, req.Kind, season, episode, ErrNoSuchItem)
}

// episode searches for the episode of res.
func (r *run) episode(ctx context.Context, res ItemResult) (ItemResult, error) {
	before := r.items
	if err := r.readShow(ctx); err != nil {
		return r.result(ctx, res, lookup{searchErr: tmdbError(err)}, err)
	}
	sd, err := r.readSeason(ctx, res.Season)
	if err != nil {
		return r.result(ctx, res, lookup{searchErr: tmdbError(err)}, err)
	}
	if r.sentSince(before, res.Season, res.Episode) {
		return res, ErrItemCovered
	}
	if !hasEpisode(sd, res.Episode) {
		return res, fmt.Errorf("%q has no episode S%02dE%02d on TMDB: %w", r.req.Title, res.Season, res.Episode, ErrNoSuchItem)
	}
	d, opts := r.seasonSearch(sd)
	l := r.episodeLookup(ctx, d, opts, res.Season, res.Episode)
	res, err = r.result(ctx, res, l, l.searchErr)
	if res.Status == ItemFailed || l.searchErr != nil {
		return res, err
	}

	r.settleEpisode(ctx, res, sd, l)
	return res, err
}

// settleEpisode writes the states after the search or the retry of an
// episode: the same as the episode loop of a season.
func (r *run) settleEpisode(ctx context.Context, res ItemResult, sd tmdb.Season, l lookup) {
	if l.sendErr == nil && l.pick != nil && l.pick.Episode == 0 {
		r.settlePack(ctx, res, l) // the pack of its season
		return
	}
	sent := r.sentEpisodes(res.Season)
	var picks []*Pick
	switch {
	case l.sendErr != nil:
		picks = append(picks, l.pick)
	case l.pick == nil:
		if !r.dry {
			r.setEpisode(ctx, res.Season, res.Episode, store.StateNotFound, noPickNote(l))
		}
	default:
		picks = append(picks, l.pick)
		for _, e := range onSeason(sd, res.Episode, l.pick.Decision.Info.Episodes) {
			if l.pick.overGap && sent[e] {
				continue // it was there
			}
			sent[e] = true
			if !r.dry {
				note := ""
				if l.pick.overGap {
					note = OverGapNote
				}
				r.setEpisode(ctx, res.Season, e, store.StateSent, note)
			}
		}
	}
	r.seasonState(ctx, Outcome{Season: res.Season}, res.Season, sd, r.now(), sent, picks)
}

// pack searches for the season pack of res.
func (r *run) pack(ctx context.Context, res ItemResult) (ItemResult, error) {
	before := r.items
	if err := r.readShow(ctx); err != nil {
		return r.result(ctx, res, lookup{searchErr: tmdbError(err)}, err)
	}
	sd, err := r.readSeason(ctx, res.Season)
	if err != nil {
		return r.result(ctx, res, lookup{searchErr: tmdbError(err)}, err)
	}
	if r.sentSince(before, res.Season, res.Episode) {
		return res, ErrItemCovered
	}
	switch {
	case !sd.Complete(r.now()):
		return res, fmt.Errorf("season %d of %q is not over: %w", res.Season, r.req.Title, ErrNotPackable)
	case !r.lacksEpisodes(sd):
		return res, fmt.Errorf("season %d of %q has every episode sent: %w", res.Season, r.req.Title, ErrNotPackable)
	}
	d, opts := r.seasonSearch(sd)
	// The seasons a pack of several seasons may take, as for «Cerca ora»
	// (run.season): without them every such pack is left out (K2).
	if opts.Series, err = r.seriesScope(ctx); err != nil {
		return res, err
	}
	q, names := search.Query(d, true, r.req.TMDBID, r.show.TVDBID, res.Season, 0)
	rep, err := r.search(ctx, res.Season, 0, names, d.OriginalLanguage, q, opts)
	l := lookup{rep: rep, searchErr: err}
	over := false
	if err == nil && r.req.ByHand && !allFailed(rep.Indexers) {
		l = r.leftToChoose(ctx, l, res.Season, 0)
		if l.searchErr == nil && l.choice.Fit > 0 {
			r.seasonToChoose(ctx, Outcome{}, res.Season, l.choice)
		}
	} else if err == nil && !allFailed(rep.Indexers) {
		packsOfSeasonFirst(rep, opts.Series)
		packs, last, err := r.packsFor(ctx, rep, res.Season)
		if err != nil {
			return res, err
		}
		switch b := best(last); {
		case best(packs) == nil && b != nil && b.OverLimit:
			over = true
			res.Note = fmt.Sprintf("pacchetto sopra il limite (%.1f GiB contro %.1f GiB%s)", b.PerUnitGiB, b.Limit, b.LimitWhy())
		case best(packs) == nil && b != nil && b.Low() && !slices.ContainsFunc(r.items, func(it store.Item) bool {
			return it.Season == res.Season && it.State == store.StateSent
		}):
			over = true
			res.Note = "pacchetto sotto il " + below(b.Info) + ": solo se non si trova di meglio"
		case best(packs) == nil && b != nil:
			over = true
			res.Note = "pacchetto peggiore di quello che c'è: solo se le puntate mancanti non si trovano"
		default:
			l.pick, l.tries, l.sendErr = r.sendBest(ctx, packs, res.Season, 0) // the last ones: SendOverLimitPack
			if leavesItem(l.sendErr) {
				return res, l.sendErr
			}
		}
	}
	if over {
		note := res.Note
		res.Search = summarise(rep.Indexers)
		res.Status, res.Note = ItemNotFound, note
		// Searched again soon: the pack over the limit waits for them.
		if b := best(rep); b != nil && overWaits(b.OverLimit, b.Name, r.req.Quality) {
			if res.Silence, err = r.silence(ctx, res.Season, 0); err != nil {
				return res, err
			}
		}
		return res, nil
	}
	res, err = r.result(ctx, res, l, l.searchErr)
	if res.Status == ItemFailed || l.searchErr != nil {
		return res, err
	}
	if res.Status == ItemChosen && errors.Is(res.Err, ErrNotFetched) && l.tries.notFetched > 0 {
		// The scheduler counts it and says when it tries again.
		res.Note = packNotFetchedNote(l.tries.notFetched, l.tries.from)
	}
	r.settlePack(ctx, res, l)
	return res, err
}

// lacksEpisodes reports whether an episode of the season, aired, is not sent.
func (r *run) lacksEpisodes(sd tmdb.Season) bool {
	sent := r.sentEpisodes(sd.Number)
	return slices.ContainsFunc(sd.Aired(r.now()), func(e tmdb.Episode) bool { return !sent[e.Number] })
}

// settlePack writes the state of a season after its pack was sent or refused.
func (r *run) settlePack(ctx context.Context, res ItemResult, l lookup) {
	switch {
	case l.sendErr != nil:
		r.finish(ctx, Outcome{}, res.Season, store.StateChosen, sendNote(l.sendErr), l.pick)
	case l.pick != nil && !r.dry:
		r.finish(ctx, Outcome{}, res.Season, store.StateSent, r.packNote(l.pick), l.pick)
	}
}

// SendOverLimitPack sends the season pack that is the last choice, from the
// last search of the season, for when no episode can be found: one over the
// size limit for a season with nothing, one worse than what is there for a
// season that lacks some episodes. It refuses a season with nothing missing
// (ErrNotPackable), and ErrNoSuchItem when the last search saved no such pack.
func (s *Service) SendOverLimitPack(ctx context.Context, requestID int64, season int) (ItemResult, error) {
	res, err := s.sendOverLimitPack(ctx, requestID, season)
	return s.refusedByHand(ctx, res, err)
}

func (s *Service) sendOverLimitPack(ctx context.Context, requestID int64, season int) (ItemResult, error) {
	held, err := s.lockRequest(ctx, requestID)
	if err != nil {
		return ItemResult{}, err
	}
	defer held.close()

	req, err := s.firstRead(ctx, requestID)
	if err != nil {
		return ItemResult{}, err
	}
	items, err := s.Store.Items(ctx, requestID)
	if err != nil {
		return ItemResult{}, err
	}
	res := ItemResult{Request: req, Season: season}
	if req.Kind != string(tmdb.KindShow) || season <= 0 {
		return res, fmt.Errorf("request %d (%s) has no season %d: %w", requestID, req.Kind, season, ErrNoSuchItem)
	}
	if req.ByHand {
		return res, ErrChoiceByHand
	}
	run := &run{Service: s, req: req, auto: true, items: items, held: held}
	some := len(run.sentEpisodes(season)) > 0
	sd, ok := run.seasonFromDB(ctx, season)
	if (some || ok && !sd.Complete(s.now())) && (!ok || !run.lacksEpisodes(sd)) {
		return res, fmt.Errorf("season %d of %q has every episode sent: %w", season, req.Title, ErrNotPackable)
	}
	found, err := s.Found(ctx, requestID, season, 0)
	if err != nil {
		return res, err
	}
	discarded, err := s.Store.Discarded(ctx, requestID)
	if err != nil {
		return res, err
	}
	grabs, err := s.Store.Grabs(ctx, requestID)
	if err != nil {
		return res, err
	}
	left, err := s.leftMagnets(ctx, requestID)
	if err != nil {
		return res, err
	}
	last := lastFound(found, req.Quality, func(f store.FoundRelease) bool { return knownRelease(discarded, f) })
	noPack, err := run.heldPack(ctx, season)
	if err != nil {
		return res, err
	}
	noPack = noPack || ok && !sd.Complete(s.now())
	for _, f := range found {
		if noPack {
			break // a season not over, or with a pack held: only overGap
		}
		pick := pickOfFound(season, 0, f)
		if err := run.sendable(ctx, pick); !some && errors.Is(err, errNamesUnread) {
			pick.last = true
			_, pick.apart = isTitles(err)
		}
		if f.Status != store.FoundAccepted || (some && f.OverLimit || !some && !last[f.ReleaseID]) && !pick.last || knownRelease(discarded, f) || slices.ContainsFunc(grabs, func(g store.Grab) bool {
			return (g.State != store.GrabReplaced || len(left[g.ID]) == 0) && (g.ReleaseID == f.ReleaseID || f.InfoHash != "" && slices.Contains(g.IDs(), strings.ToLower(f.InfoHash)))
		}) {
			continue
		}
		if err := run.sendable(ctx, pick); leftForNow(err) || err == nil && some && pick.fit.group != fitWorse {
			continue // the ones that are not the last choice are sent by the search
		} else if err != nil {
			return res, err
		}
		if overWaits(f.OverLimit, f.Title, req.Quality) {
			if w, waiting, err := run.lastWaits(ctx, season); err != nil {
				return res, err
			} else if w != nil {
				res.Status, res.Silence, res.Waiting, res.Note = ItemNotFound, w, waiting, w.Note(time.Time{}, s.now())
				return res, nil
			}
		}
		grab, err := run.send(ctx, pick)
		var fetch *fetchError
		switch {
		case leavesItem(err):
			return res, err
		case errors.As(err, &fetch):
			res.Status, res.Err = ItemChosen, ErrNotFetched
			continue
		case errors.Is(err, errDiscardedTorrent):
			continue
		case err != nil:
			res.Status, res.Pick, res.Err = ItemChosen, pick, err
			return res, nil
		}
		pick.Grab = &grab
		res.Status, res.Pick, res.Err = ItemSent, pick, nil
		run.finish(ctx, Outcome{}, season, store.StateSent, lastPackNote(pick), pick)
		return res, nil
	}
	if res.Status == ItemChosen {
		return res, nil
	}
	pick, w, waiting, err := run.sendOverGap(ctx, season)
	switch {
	case err != nil && pick == nil:
		return res, err
	case err != nil:
		res.Status, res.Pick, res.Err = ItemChosen, pick, err
		return res, nil
	case w != nil:
		res.Status, res.Silence, res.Waiting, res.Note = ItemNotFound, w, waiting, w.Note(time.Time{}, s.now())
		return res, nil
	case pick != nil:
		res.Status, res.Pick, res.Err, res.Episode = ItemSent, pick, nil, pick.Episode
		run.settleEpisode(ctx, res, sd, lookup{pick: pick})
		return res, nil
	}
	return res, fmt.Errorf("no pack over the limit saved for season %d of %q: %w", season, req.Title, ErrNoSuchItem)
}

// onSeason lists episode and the episodes of a release that hold it, but
// only those the season has on TMDB (message 389, G1-2): an episode TMDB
// does not have is never marked (E19-E20 of a season of 18).
// A season with no episodes known keeps them all.
func onSeason(sd tmdb.Season, episode int, more []int) []int {
	all := append([]int{episode}, more...)
	if len(sd.Episodes) == 0 {
		return all
	}
	return slices.DeleteFunc(all, func(e int) bool { return !hasEpisode(sd, e) })
}

func hasEpisode(sd tmdb.Season, number int) bool {
	for _, e := range sd.Episodes {
		if e.Number == number {
			return true
		}
	}
	return false
}

// result classifies what a lookup found. err is the error of the lookup
// as the caller got it, returned when it is not a temporary one.
func (r *run) result(ctx context.Context, res ItemResult, l lookup, err error) (ItemResult, error) {
	res.Search = summarise(l.rep.Indexers)
	switch {
	case l.searchErr != nil:
		var u *unavailable
		if ctx.Err() != nil || !errors.As(l.searchErr, &u) {
			return res, l.searchErr
		}
		res.Status, res.Err = ItemFailed, l.searchErr
		res.Note = "ricerca non riuscita: " + u.says() // the cause is in Err and in the log
	case l.failed():
		res.Status = ItemFailed
		res.Err = fmt.Errorf("every indexer failed: %s", indexerProblems(l.rep.Indexers))
		res.Note = "ricerca non riuscita: tutti gli indexer in errore (" + indexerProblems(l.rep.Indexers) + ")"
	case l.byHand:
		res.Status, res.Note, res.ToChoose = ItemNotFound, noPickNote(l), l.choice.Fit
	case l.sendErr != nil:
		res.Status, res.Pick, res.Err = ItemChosen, l.pick, l.sendErr
		res.Note = sendNote(l.sendErr)
	case l.pick != nil && r.dry:
		res.Status, res.Pick = ItemChosen, l.pick
	case l.pick != nil:
		res.Status, res.Pick = ItemSent, l.pick
	case l.tries.waits != nil:
		res.Status, res.Silence = ItemNotFound, l.tries.waits
		res.Note = noPickNote(l)
	case best(l.rep) != nil && !l.tries.onlyDiscarded() && !l.tries.onlyOtherEpisode():
		res.Status, res.Err = ItemChosen, ErrNotFetched
		res.Note = noPickNote(l)
	default:
		res.Status = ItemNotFound
		res.Note = noPickNote(l)
	}
	if res.Status == ItemFailed {
		r.log().Warn("search failed, will be retried", "request", r.req.ID, "title", r.req.Title,
			"season", res.Season, "episode", res.Episode, "err", res.Err, "indexers", res.Search.Indexers, "disabled", res.Search.Disabled)
	}
	return res, nil
}

// unavailable marks a service that could not be reached or did not answer:
// Prowlarr, TMDB. What is wrong is temporary as far as we can tell.
type unavailable struct {
	err     error
	service string // "Prowlarr" or "TMDB", for the Italian note
	note    string // instead of "<service> non risponde"
}

// says is what the note of a search that failed says of it.
func (e *unavailable) says() string { return cmp.Or(e.note, e.service+" non risponde") }

// searchError is err, of a search, as the error of who searches: Prowlarr, or
// the integrated indexers when they search alone.
func (s *Service) searchError(err error) error {
	if _, ok := svcerr.Message(err); ok {
		return err
	}
	switch {
	case !s.Embedded:
		return svcerr.New("Prowlarr", svcerr.Unreachable, err)
	case errors.Is(err, indexer.ErrNoneActive):
		return svcerr.WithText("Indexer", svcerr.Rejected, "Nessun indexer attivo: aggiungine uno in Indexers.", err)
	}
	return svcerr.WithText("Indexer", svcerr.Unreachable, "Nessun indexer risponde: riprova più tardi.", err)
}

// searchNote is searchError in the note of an item, "" for the one of Prowlarr.
func (s *Service) searchNote(err error) string {
	switch {
	case !s.Embedded:
		return ""
	case errors.Is(err, indexer.ErrNoneActive):
		return "nessun indexer attivo, aggiungine uno in Indexers"
	}
	return "nessun indexer risponde"
}

func (e *unavailable) Error() string { return e.err.Error() }
func (e *unavailable) Unwrap() error { return e.err }

// tmdbError marks an error of TMDB as temporary, unless it says that the
// title does not exist or that the token is refused, or that it is not of
// TMDB but of the pause of the lock around it (leavesItem).
func tmdbError(err error) error {
	if err == nil || leavesItem(err) || errors.Is(err, tmdb.ErrNotFound) || errors.Is(err, tmdb.ErrUnauthorized) || errors.Is(err, tmdb.ErrNoToken) {
		return err
	}
	if _, ok := svcerr.Message(err); !ok {
		err = svcerr.New("TMDB", svcerr.Unreachable, err)
	}
	return &unavailable{err: err, service: "TMDB"}
}

// sendNote is the note saved, and shown, when a release could not be sent to
// qBittorrent: a sentence in Italian with a short reason and nothing technical
// (no URL, no error text); the detail is in the log.
func sendNote(err error) string {
	var fe *fetchError
	switch {
	case errors.As(err, &fe):
		return "invio non riuscito: il file della release non è scaricabile"
	case leftForNow(err):
		return leftNote(err)
	case errors.Is(err, errDiscardedTorrent):
		return discardedTorrentNote
	case errors.Is(err, download.ErrBusy):
		return "invio non riuscito: i file di un torrent nello stesso posto si stanno togliendo; si riprova fra poco"
	case refusedForGood(err):
		return refusedNote(err)
	case errors.Is(err, download.ErrFilesTaken):
		return takenNote
	case errors.Is(err, download.ErrRejected):
		return "invio rifiutato: il torrent non è stato accettato"
	}
	if msg, ok := svcerr.Message(err); ok {
		return msg
	}
	return "invio non riuscito: errore imprevisto (vedi il log)"
}

// removeReason says in Italian why a torrent could not be removed.
func removeReason(err error) string {
	if errors.Is(err, download.ErrNotOurs) {
		return "il torrent non è nella categoria della app"
	}
	if msg, ok := svcerr.Message(err); ok {
		return strings.TrimSuffix(msg, ".")
	}
	return "errore imprevisto (vedi il log)"
}

// allFailedError is the error of a search where no indexer answered: the
// search was not done, so the callers that search by hand change nothing.
func (s *Service) allFailedError(statuses []indexer.Status) error {
	return s.searchError(fmt.Errorf("every indexer failed: %s", indexerProblems(statuses)))
}

// usable reports whether an indexer answered at least one of its searches
// or had nothing wrong.
func usable(st indexer.Status) bool { return st.OK() || st.Done > 0 }

// allFailed reports whether there are indexers and none of them answered.
// A single indexer disabled or timing out among others that answered is not
// a failure.
func allFailed(statuses []indexer.Status) bool {
	if len(statuses) == 0 {
		return false
	}
	for _, st := range statuses {
		if usable(st) {
			return false
		}
	}
	return true
}

// summarise counts the indexers and lists the ones with problems.
func summarise(statuses []indexer.Status) SearchInfo {
	info := SearchInfo{Indexers: len(statuses)}
	for _, st := range statuses {
		switch {
		case st.Disabled != "":
			info.Disabled++
			info.Problems = append(info.Problems, IndexerProblem{st.Indexer, problemDisabled, st.Disabled})
		case st.Timeout > 0:
			info.Problems = append(info.Problems, IndexerProblem{st.Indexer, problemTimeout, st.TimeoutText()})
		case len(st.Errors) > 0:
			info.Problems = append(info.Problems, IndexerProblem{st.Indexer, problemError, st.Errors[0].Error()})
		}
	}
	return info
}
