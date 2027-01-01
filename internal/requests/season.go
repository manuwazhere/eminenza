package requests

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/release"
	"github.com/manuwazhere/eminenza/internal/scoring"
	"github.com/manuwazhere/eminenza/internal/search"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/tmdb"
)

// season processes one season of a show: a pack when the season is over and
// a pack within the size limit exists, otherwise the aired episodes one by
// one. A pack over the size limit is used only when no episode can be found, or
// when it is of 1080p or more and the first episode found is below (packsBefore).
func (r *run) season(ctx context.Context, number int) (Outcome, error) {
	o := Outcome{Season: number}
	before := r.items
	sd, err := r.readSeason(ctx, number)
	if err != nil {
		return o, err
	}
	if r.seasonSent(number) && r.sentSince(before, number, 0) {
		return o, ErrItemCovered // its episodes sent meanwhile are read below instead
	}
	// A pack still in the downloader holds the season already (G2-7).
	if o, linked, err := r.sharedPack(ctx, o, number); err != nil || linked {
		return o, err
	}
	now := r.now()
	aired := sd.Aired(now)
	if len(aired) == 0 {
		return r.finish(ctx, o, number, store.StateRequested, "nessun episodio ancora uscito"), nil
	}
	d, opts := r.seasonSearch(sd)
	if opts.Series, err = r.seriesScope(ctx); err != nil {
		return o, err
	}

	sent := r.sentEpisodes(number)
	var lastPacks []*Pick // for when the episodes are not found, the best first

	// A pack, when the season is over and something of it is missing.
	held, err := r.heldPack(ctx, number)
	if err != nil {
		return o, err
	}
	if sd.Complete(now) && !held && slices.ContainsFunc(aired, func(e tmdb.Episode) bool { return !sent[e.Number] }) {
		q, names := search.Query(d, true, r.req.TMDBID, r.show.TVDBID, number, 0)
		rep, err := r.search(ctx, number, 0, names, d.OriginalLanguage, q, opts)
		if err != nil {
			return o, err
		}
		if allFailed(rep.Indexers) {
			return o, r.allFailedError(rep.Indexers) // not searched: nothing changes
		}
		if r.req.ByHand {
			// A pack to choose: the episodes of a season with nothing wait for
			// it, those missing of one that has some are searched too (message 684).
			l := r.leftToChoose(ctx, lookup{rep: rep}, number, 0)
			if l.searchErr != nil {
				return o, l.searchErr
			}
			if l.choice.Fit > 0 && len(r.sentEpisodes(number)) == 0 {
				return r.seasonToChoose(ctx, o, number, l.choice)
			}
			o.ToChoose = l.choice.Fit
		}
		packsOfSeasonFirst(rep, opts.Series)
		// A pack over the limit, or worse than what the season has, only if
		// no episode is found, also when the others are all discarded or
		// cannot be fetched.
		packs, last, err := r.packsFor(ctx, rep, number)
		if err != nil {
			return o, err
		}
		for _, d := range last.Decisions {
			if d.Accepted() {
				lastPacks = append(lastPacks, &Pick{Season: number, Decision: d, Release: rep.Releases[d.ID]})
			}
		}
		if best(packs) != nil && !r.req.ByHand {
			pick, tries, err := r.sendBest(ctx, packs, number, 0)
			if leavesItem(err) {
				return o, err
			}
			if err != nil {
				return r.finish(ctx, o, number, store.StateChosen, sendNote(err), pick), err
			}
			if pick != nil {
				state := store.StateSent
				if r.dry {
					state = store.StateChosen
				}
				return r.finish(ctx, o, number, state, r.packNote(pick), pick), nil
			}
			if p := r.unreadPack(ctx, packs, number); p != nil && len(lastPacks) == 0 {
				lastPacks = append(lastPacks, p)
			}
			if tries.notFetched > 0 {
				// Packs found, and their indexer did not give the file: the
				// season waits for them, tried again shortly, instead of
				// searching every episode (12
				// minutes of searches and «Nessuna release trovata»).
				note := packNotFetchedNote(tries.notFetched, tries.from)
				if at, ok := r.packNotFetched(ctx, number, note); ok {
					o.NotFetched, o.From, o.RetryAt = tries.notFetched, tries.from, at
					return r.finish(ctx, o, number, store.StateChosen, note+": riprovo alle "+at.Local().Format("15:04")), nil
				}
				r.log().Info("packs not fetched, tries over: searching the episodes", "request", r.req.ID, "season", number, "packs", tries.notFetched)
			}
		}
	}

	// Episode by episode. The lock of the request is let go during each
	// search, so what was sent meanwhile (an adoption by hand) is read
	// again before each episode: those episodes are not searched.
	var picks []*Pick
	for _, ep := range aired {
		if r.seasonSent(number) {
			return o, ErrItemCovered // a pack came meanwhile: its state was written by whoever sent it
		}
		maps.Copy(sent, r.sentEpisodes(number))
		if sent[ep.Number] {
			continue
		}
		l := r.episodeLookup(ctx, d, opts, number, ep.Number)
		if errors.Is(l.searchErr, ErrItemCovered) {
			continue // covered meanwhile: the next episodes are still to search
		}
		if l.searchErr != nil {
			if len(picks) == 0 {
				return o, l.searchErr // nothing was done in this season: the state stays as it was
			}
			return r.seasonState(ctx, o, number, sd, now, sent, picks), l.searchErr
		}
		if l.failed() {
			err := r.allFailedError(l.rep.Indexers)
			if len(picks) == 0 {
				return o, err
			}
			return r.seasonState(ctx, o, number, sd, now, sent, picks), err
		}
		if l.sendErr != nil {
			picks = append(picks, l.pick)
			return r.seasonState(ctx, o, number, sd, now, sent, picks), l.sendErr
		}
		pick := l.pick
		if pick == nil {
			o.ToChoose += l.choice.Fit
			if !r.dry {
				r.setEpisode(ctx, number, ep.Number, store.StateNotFound, noPickNote(l))
			}
			continue
		}
		picks = append(picks, pick)
		if pick.Episode == 0 {
			// The pack of the season, found by the search of an episode.
			state := store.StateSent
			if r.dry {
				state = store.StateChosen
			}
			return r.finish(ctx, o, number, state, r.packNote(pick), picks...), nil
		}
		// A release may hold several episodes (S01E01E02): they are done,
		// those TMDB has.
		for _, e := range onSeason(sd, ep.Number, pick.Decision.Info.Episodes) {
			sent[e] = true
			if !r.dry {
				r.setEpisode(ctx, number, e, store.StateSent, "")
			}
		}
	}
	// What was sent during the last search (that episode adopted, or the
	// pack) is read again: the state written below must not undo it.
	if err := r.reload(ctx); err != nil {
		return o, err
	}
	if i := slices.IndexFunc(r.items, func(it store.Item) bool { return it.Season == number && it.Episode == 0 }); i >= 0 && r.items[i].State == store.StateSent {
		if len(picks) == 0 {
			return o, ErrItemCovered
		}
		o.Season, o.State, o.Note = number, r.items[i].State, r.items[i].Note
		for _, p := range picks {
			o.Picks = append(o.Picks, *p)
		}
		return o, nil // what this run sent is told, the state is the one written by whoever sent the rest
	}
	maps.Copy(sent, r.sentEpisodes(number))

	if !slices.ContainsFunc(aired, func(e tmdb.Episode) bool { return !sent[e.Number] }) {
		lastPacks = nil // every episode was found
	}
	if r.req.ByHand {
		return r.seasonState(ctx, o, number, sd, now, sent, picks), nil // no last choice of the program
	}
	discarded := false
	var waits *Silence
	for _, pick := range lastPacks {
		if err := r.sendable(ctx, pick); leftForNow(err) || err == nil && pick.Decision.OverLimit && len(sent) > 0 {
			r.log().Info("last pack left for this search", "request", r.req.ID, "season", number, "release", pick.Release, "reason", err)
			continue
		} else if err != nil {
			return o, err
		}
		if overWaits(pick.Decision.OverLimit, pick.Release.Title, r.req.Quality) {
			if waits, _, err = r.lastWaits(ctx, number); err != nil {
				return o, err
			}
			if waits != nil {
				break
			}
		}
		if !r.dry {
			grab, err := r.send(ctx, pick)
			switch {
			case leavesItem(err):
				return o, err
			case errors.Is(err, errDiscardedTorrent):
				// Nothing sent and nothing to retry: the pack is a torrent
				// already discarded, as if it had not been found.
				discarded = true
				continue
			case err != nil:
				return r.finish(ctx, o, number, store.StateChosen, sendNote(err), pick), err
			}
			pick.Grab = &grab
		}
		state := store.StateSent
		if r.dry {
			state = store.StateChosen
		}
		return r.finish(ctx, o, number, state, lastPackNote(pick), append(picks, pick)...), nil
	}
	if discarded {
		return r.finish(ctx, o, number, store.StateNotFound, allDiscardedNote), nil
	}
	if waits == nil && slices.ContainsFunc(aired, func(e tmdb.Episode) bool { return !sent[e.Number] }) {
		pick, w, _, err := r.sendOverGap(ctx, number)
		switch {
		case leavesItem(err):
			return o, err
		case err != nil && pick == nil:
			return o, err
		case err != nil:
			return r.finish(ctx, o, number, store.StateChosen, sendNote(err), pick), err
		case pick != nil && pick.Episode == 0:
			state := store.StateSent
			if r.dry {
				state = store.StateChosen
			}
			return r.finish(ctx, o, number, state, OverGapNote, append(picks, pick)...), nil
		case pick != nil:
			picks = append(picks, pick)
			for _, e := range onSeason(sd, pick.Episode, pick.Decision.Info.Episodes) {
				if sent[e] {
					continue
				}
				sent[e] = true
				if !r.dry {
					r.setEpisode(ctx, number, e, store.StateSent, OverGapNote)
				}
			}
		}
		waits = w
	}
	o = r.seasonState(ctx, o, number, sd, now, sent, picks)
	if waits != nil {
		if o.Note = waits.Note(time.Time{}, now); !r.dry {
			r.setEpisode(ctx, number, 0, o.State, o.Note)
		}
	}
	return o, nil
}

// lastWaits is who the last choice of a season, over the size limit, waits for:
// its search and the ones of its missing episodes, which were found nowhere only
// if every indexer answered. waiting are those searched without one (0: the season).
// The search of the season counts only while its pack is searched, the season over
// and no pack held: an old one would never be made again, and its silence stay.
func (r *run) lastWaits(ctx context.Context, season int) (w *Silence, waiting []int, err error) {
	v, err := r.viewOf(ctx, season, 0)
	if err != nil {
		return nil, nil, err
	}
	all := v.missing()
	if held, err := r.heldPack(ctx, season); err != nil {
		return nil, nil, err
	} else if !held && r.seasonOver(ctx, season) {
		all = append([]int{0}, all...)
	}
	for _, e := range all {
		one, err := r.silence(ctx, season, e)
		if err != nil {
			return nil, nil, err
		}
		if one != nil {
			waiting = append(waiting, e)
		}
	}
	w, err = r.silence(ctx, season, all...)
	return w, waiting, err
}

// unreadPack is the first of the packs left because the names of its files do
// not say the episodes: the last choice, nil when there is none.
func (r *run) unreadPack(ctx context.Context, packs search.Report, season int) *Pick {
	for _, d := range packs.Decisions {
		if !d.Accepted() {
			continue
		}
		p := &Pick{Season: season, Decision: d, Release: packs.Releases[d.ID]}
		if err := r.sendable(ctx, p); errors.Is(err, errNamesUnread) && !p.fit.looks() {
			p.last = true
			_, p.apart = isTitles(err)
			return p
		}
	}
	return nil
}

// lastPackNote is the note of a season sent with a pack that is the last
// choice.
func lastPackNote(p *Pick) string {
	if p.last {
		return "pacchetto stagione con " + lastWhy(p) + ": nessun episodio trovato"
	}
	if p.fit.overlaps {
		return "pacchetto stagione: le puntate mancanti non si trovano da sole"
	}
	if !p.Decision.OverLimit {
		return "pacchetto stagione sotto il " + below(release.Parse(p.Release.Title)) + ": nessun episodio trovato"
	}
	return "pacchetto stagione sopra il limite: nessun episodio trovato"
}

// below is the resolution a pack that waited for the episodes is under: 2160p,
// for a title marked for it, when it is of 1080p or more.
func below(info release.Info) string {
	if info.Quality.Resolution >= scoring.MinResolution {
		return "2160p"
	}
	return "1080p"
}

// heldPack reports whether the season has a held pack (D42), or one on its way
// whose files are known, or enough set aside (OnlyEpisodes): its episodes are
// searched, and no other pack.
func (r *run) heldPack(ctx context.Context, season int) (bool, error) {
	grabs, err := r.Store.Grabs(ctx, r.req.ID)
	return OnlyEpisodes(grabs, season), err
}

// splitPacks splits the packs found for a season that has nothing: those sent
// before any episode is searched, and the last ones (lastTier). The rejected
// ones are in both.
func splitPacks(rep search.Report) (now, last search.Report) {
	over := false // one of 1080p or more over the limit
	for _, d := range rep.Decisions {
		over = over || d.Accepted() && d.Tier() == 1
	}
	keep := func(want bool) search.Report {
		out := rep
		out.Decisions = slices.DeleteFunc(slices.Clone(rep.Decisions), func(d scoring.Decision) bool {
			return d.Accepted() && lastTier(d.Tier(), over, d.Prefer) != want
		})
		return out
	}
	return keep(false), keep(true)
}

// lastTier reports whether a pack of a tier waits for the episodes: one over
// the size limit, and, with one of 1080p or more over it (over), one below
// 1080p, which comes after that (message 652). For a title marked for a
// resolution (prefer) any that is not of it waits: the episodes may be.
func lastTier(tier int, over bool, prefer int) bool {
	return tier%2 == 1 || (over || prefer > 0) && scoring.Class(tier) > 0
}

// lastFound are the saved packs of a season, by ID, that wait for the episodes
// (splitPacks), among the accepted ones that known does not say; quality is the
// one of the title.
func lastFound(found []store.FoundRelease, quality int, known func(store.FoundRelease) bool) map[string]bool {
	whole, prefer := wholeWithin(found, known), scoring.PreferOf(quality)
	tier := func(f store.FoundRelease) int {
		return scoring.Tier(release.Parse(f.Title), f.OverLimit, whole, prefer)
	}
	ok := func(f store.FoundRelease) bool { return f.Status == store.FoundAccepted && !known(f) }
	over := slices.ContainsFunc(found, func(f store.FoundRelease) bool { return ok(f) && tier(f) == 1 })
	out := map[string]bool{}
	for _, f := range found {
		if ok(f) && lastTier(tier(f), over, prefer) {
			out[f.ReleaseID] = true
		}
	}
	return out
}

// packsBefore is rep, the releases found for an episode, with the saved packs of
// its season of 1080p or more over the size limit before them, when the best of
// them is below 1080p: only for a season over that has nothing (message 652).
// For a title marked 2160p the packs of a better class than that episode, and
// those of its class within the limit, which would come before it anyway.
func (r *run) packsBefore(ctx context.Context, rep search.Report, season, episode int) (search.Report, error) {
	b := best(rep)
	if season <= 0 || episode <= 0 || b == nil || !b.Low() || r.noSave {
		return rep, nil
	}
	v, err := r.viewOf(ctx, season, 0)
	if err != nil || !v.over || v.anything() {
		return rep, err
	}
	if held, err := r.heldPack(ctx, season); err != nil || held {
		return rep, err
	}
	found, err := r.Found(ctx, r.req.ID, season, 0)
	if err != nil {
		return rep, err
	}
	grabbed := map[string]bool{}
	for _, g := range v.grabs {
		grabbed[g.ReleaseID] = true
		for _, id := range g.IDs() {
			grabbed[id] = true
		}
	}
	var packs []scoring.Decision
	releases := map[string]indexer.Release{}
	maps.Copy(releases, rep.Releases)
	for _, f := range found {
		p := pickOfFound(season, 0, f)
		d := p.Decision
		d.ID, d.Name, d.Size, d.Seeders, d.Info, d.Prefer = f.ReleaseID, f.Title, f.Size, f.Seeders, release.Parse(f.Title), scoring.PreferOf(r.req.Quality)
		if f.Status != store.FoundAccepted || !packBefore(d, *b) || knownRelease(r.excluded, f) || knownRelease(grabbed, f) {
			continue
		}
		if _, ok := releases[d.ID]; ok {
			continue // found for the episode too, and ranked there
		}
		releases[d.ID] = p.Release
		packs = append(packs, d)
	}
	if len(packs) == 0 {
		return rep, nil
	}
	r.log().Info("only episodes of a worse class: the packs that waited come first", "request", r.req.ID, "season", season, "episode", episode, "packs", len(packs))
	rep.Releases, rep.Decisions = releases, append(packs, rep.Decisions...)
	return rep, nil
}

// packBefore reports whether a saved pack that waited for the episodes comes
// before the best release of the first of them.
func packBefore(pack, ep scoring.Decision) bool {
	p, e := pack.Tier(), ep.Tier()
	if scoring.Class(p) != scoring.Class(e) {
		return scoring.Class(p) < scoring.Class(e) && lastTier(p, true, pack.Prefer)
	}
	return pack.Prefer > 0 && p%2 == 0
}

// packsOfSeasonFirst puts, among the accepted releases of the search of a
// season and within the same tier (scoring.Decision.Tier), the packs of several
// seasons not all free after the others (message 416, K4c): a pack of the
// season comes first, then the pack of the series, then the episodes.
func packsOfSeasonFirst(rep search.Report, sc *search.Series) {
	if sc == nil {
		return
	}
	var at []int
	var ds []scoring.Decision
	for i, d := range rep.Decisions {
		if d.Accepted() {
			at, ds = append(at, i), append(ds, d)
		}
	}
	partial := func(d scoring.Decision) int {
		if info := release.Parse(rep.Releases[d.ID].Title); info.MultiSeason() && search.PackUse(info, sc, 0) != nil {
			return 1
		}
		return 0
	}
	// The ranking has the better tier first: the key keeps it so.
	key := func(d scoring.Decision) int { return 2*d.Tier() + partial(d) }
	slices.SortStableFunc(ds, func(a, b scoring.Decision) int { return key(a) - key(b) })
	for k, i := range at {
		rep.Decisions[i] = ds[k]
	}
}

// packNotFetched tells the scheduler that the packs of a season could not
// be fetched (Service.PackNotFetched): ok when the season waits for them,
// tried again at retryAt. Without a scheduler the episodes are searched, as
// before.
func (r *run) packNotFetched(ctx context.Context, season int, note string) (time.Time, bool) {
	if r.PackNotFetched == nil || r.noSchedule {
		return time.Time{}, false
	}
	return r.PackNotFetched(ctx, r.req.ID, season, note)
}

// seasonSearch returns the show details and the search options for the
// episodes and the pack of a season.
func (r *run) seasonSearch(sd tmdb.Season) (tmdb.Details, search.Options) {
	runtime := r.runtime(sd.Runtime(), r.show.EpisodeRuntime, true)
	opts := search.Options{NoYear: r.NoYear, Runtime: runtime, Animation: r.show.Animation(), SeasonEpisodes: len(sd.Episodes), Excluded: r.excluded}
	for _, e := range sd.Episodes {
		opts.KnownEpisodes = append(opts.KnownEpisodes, e.Number)
	}
	opts.FirstYear, opts.LastYear = showYears(r.show)
	d := r.show.Details
	d.ID = r.req.TMDBID
	return d, opts
}

// seriesScope is what the search of a season knows of the other seasons for
// a pack of several seasons (deviation 13): the regular seasons of the show
// with their episodes, and the free ones: in the request, with no grab (but
// one replaced) and nothing of them sent.
func (r *run) seriesScope(ctx context.Context) (*search.Series, error) {
	grabs, err := r.Store.Grabs(ctx, r.req.ID)
	if err != nil {
		return nil, err
	}
	sc := &search.Series{Episodes: regularSeasons(r.show), Free: map[int]bool{}, Asked: map[int]bool{}}
	for _, it := range r.items {
		if it.Season > 0 && it.Episode == 0 {
			sc.Free[it.Season], sc.Asked[it.Season] = true, true
		}
	}
	for _, it := range r.items {
		if it.State == store.StateSent || it.State == store.StatePartial {
			delete(sc.Free, it.Season)
		}
	}
	for _, g := range grabs {
		if g.State != store.GrabReplaced {
			delete(sc.Free, g.Season)
		}
	}
	return sc, nil
}

// showYears returns the first and the last year the seasons of a show came
// out (the specials do not count); zero when TMDB says none.
func showYears(sh tmdb.Show) (first, last int) {
	first = sh.Year
	for _, sn := range sh.Seasons {
		if sn.Number <= 0 || sn.AirDate.IsZero() {
			continue
		}
		y := sn.AirDate.Year()
		if first == 0 || y < first {
			first = y
		}
		last = max(last, y)
	}
	return first, max(first, last)
}

// episodeLookup searches for one episode and sends the best release.
func (r *run) episodeLookup(ctx context.Context, d tmdb.Details, opts search.Options, season, episode int) lookup {
	q, names := search.Query(d, true, r.req.TMDBID, r.show.TVDBID, season, episode)
	return r.lookup(ctx, season, episode, names, d.OriginalLanguage, q, opts)
}

// seasonState sets the state of a season downloaded episode by episode.
func (r *run) seasonState(ctx context.Context, o Outcome, number int, sd tmdb.Season, now time.Time, sent map[int]bool, picks []*Pick) Outcome {
	have := 0
	for _, ep := range sd.Episodes {
		if sent[ep.Number] {
			have++
		}
	}
	state, note := store.StatePartial, fmt.Sprintf("%d di %d episodi inviati", have, len(sd.Episodes))
	switch {
	case r.dry:
		state, note = store.StateChosen, fmt.Sprintf("%d episodi scelti, %d di %d già inviati", len(picks), have, len(sd.Episodes))
		if len(picks) == 0 {
			state, note = store.StateNotFound, "nessun episodio trovato"
		}
	case have == len(sd.Episodes):
		state, note = store.StateSent, "tutti gli episodi inviati"
	case have == 0:
		state, note = store.StateNotFound, fmt.Sprintf("nessun episodio trovato (%d usciti su %d)", len(sd.Aired(now)), len(sd.Episodes))
	}
	if state != store.StateSent {
		note = cmp.Or(r.toChooseNote(ctx, number, have, len(sd.Episodes)), note)
	}
	return r.finish(ctx, o, number, state, note, picks...)
}

func (r *run) setEpisode(ctx context.Context, season, episode int, state store.State, note string) {
	if err := r.Store.SetItem(ctx, r.req.ID, season, episode, state, note); err != nil {
		r.log().Error("save episode state", "request", r.req.ID, "season", season, "episode", episode, "err", err)
	}
}

// seasonSent reports whether the saved state of a season is sent.
func (r *run) seasonSent(season int) bool {
	return slices.ContainsFunc(r.items, func(it store.Item) bool {
		return it.Season == season && it.Episode == 0 && it.State == store.StateSent
	})
}

// sentEpisodes returns the episodes of a season already sent, from the saved
// states.
func (r *run) sentEpisodes(season int) map[int]bool {
	sent := map[int]bool{}
	for _, it := range r.items {
		if it.Season == season && it.Episode > 0 && it.State == store.StateSent {
			sent[it.Episode] = true
		}
	}
	return sent
}
