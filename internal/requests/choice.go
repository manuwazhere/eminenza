package requests

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"

	"github.com/manuwazhere/eminenza/internal/release"
	"github.com/manuwazhere/eminenza/internal/scoring"
	"github.com/manuwazhere/eminenza/internal/search"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/tmdb"
)

// The order of choice in a season that has something already (message 540, 4).
// A larger release may be sent though it holds episodes that are there: it is
// decided when it is complete (overlap.go).
//
//   - Season over: the pack of the season, then the releases that give more
//     missing episodes, then those of one episode;
//   - season not over: only what touches nothing that is there, and a larger
//     release when the missing episode is not found alone; its pack too, when
//     its files say that it has the episode and none still to come (message
//     552, 2);
//   - beside a pack on its way whose files are known only a part of the season
//     whose files have no episode of that one (message 552, 2);
//   - a release worse than what is there is always the last choice;
//   - a part of the season that does not say its episodes ("S01 Parte 1") comes
//     after the whole packs, on the same side of the size limit: it is taken
//     only when there is none.
//
// Within a group, and in a season with nothing, the order is the one of the
// ranking. With nothing missing nothing starts.

// The groups, in order.
const (
	fitPack    = 1 + iota // the pack of a season over
	fitPartial            // several missing episodes, season over
	fitPlain              // touches nothing that is there
	fitLarger             // one missing episode, with others that are there
	fitWorse              // worse than an episode that is there
)

// errTooLarge: a larger release is over the size limit (leftForNow).
var errTooLarge = errors.New("the larger release is over the size limit")

// spaceError: there is no room for a larger release (leftForNow).
type spaceError struct {
	size int64
	why  string
}

func (e *spaceError) Error() string {
	return "not enough free space for the larger release (" + SizeText(e.size) + "): " + e.why
}

// seasonView is what a choice for a season looks at.
type seasonView struct {
	season  int
	over    bool
	aired   []int // the episodes of the season on TMDB, aired (AiredCutoff)
	out     []int // those that came out until now, the ones not owed too
	instead bool  // for a release in the place of a download, left out of grabs
	grabs   []store.Grab
	imports []store.Import // those of the request
	profile *scoring.Profile
	target  scoring.Target
	noRoom  func(size int64) error // the guard of the free space
	overOK  bool                   // for a release over the size limit (Pick.overGap)
}

// viewOf reads a season as it is now, the grab without (when not 0) left out.
func (r *run) viewOf(ctx context.Context, season int, without int64) (*seasonView, error) {
	profile, err := r.profileNow(ctx)
	if err != nil {
		return nil, err
	}
	v := &seasonView{season: season, instead: without != 0, over: r.seasonOver(ctx, season), profile: profile, noRoom: r.noRoom}
	eps, err := r.Store.Episodes(ctx, r.req.ID)
	if err != nil {
		return nil, err
	}
	if sd, ok := r.seasons[season]; ok && !slices.ContainsFunc(eps, func(e store.Episode) bool { return e.Season == season }) {
		for _, e := range sd.Episodes {
			eps = append(eps, store.Episode{Season: season, Episode: e.Number, AirDate: e.AirDate, Runtime: e.Runtime, Title: e.Name})
		}
	}
	cutoff := r.now() // by hand, every episode aired; else those the request owes
	if r.auto {
		cutoff = AiredCutoff(r.req, cutoff)
	}
	for _, e := range eps {
		if e.Season != season || e.Episode <= 0 {
			continue
		}
		if EpisodeAired(e, cutoff) {
			v.aired = append(v.aired, e.Episode)
		}
		if EpisodeAired(e, r.now()) {
			v.out = append(v.out, e.Episode)
		}
	}
	if profile != nil {
		v.target = seasonTarget(profile, r.req, eps, season)
	}
	if v.imports, err = r.Store.Imports(ctx, r.req.ID); err != nil {
		return nil, err
	}
	if v.grabs, err = r.Store.Grabs(ctx, r.req.ID); err != nil {
		return nil, err
	}
	v.grabs = slices.DeleteFunc(v.grabs, func(g store.Grab) bool { return g.ID == without })
	return v, nil
}

// with is v with the downloads read in a transaction, where the disk is not
// looked at again.
func (v seasonView) with(grabs []store.Grab, imports []store.Import) *seasonView {
	v.grabs, v.imports, v.noRoom = grabs, imports, nil
	return &v
}

// holders are the downloads that hold any of the episodes.
func (v *seasonView) holders(eps []int, ignore string) []store.Grab {
	if len(eps) == 0 {
		return nil
	}
	return coveringGrabs(v.grabs, v.imports, targetOf(true, v.season, eps), ignore)
}

// missing are the aired episodes no download holds.
func (v *seasonView) missing() []int {
	return slices.DeleteFunc(slices.Clone(v.aired), func(e int) bool { return len(v.holders([]int{e}, "")) > 0 })
}

// anything reports whether a download holds something of the season; a held
// pack holds no episode (D42).
func (v *seasonView) anything() bool {
	return slices.ContainsFunc(v.grabs, func(g store.Grab) bool {
		return g.Season == v.season && g.State != store.GrabReplaced && g.State != store.GrabHeld
	})
}

// livePacks are the packs of a season among grabs, but the one of the release
// ignore: not replaced, not one that gave some episodes only, and not one set aside.
func livePacks(grabs []store.Grab, season int, ignore string) []store.Grab {
	return slices.DeleteFunc(slices.Clone(grabs), func(o store.Grab) bool {
		return o.Season != season || o.Episode != 0 || o.ReleaseID == ignore || o.State == store.GrabReplaced || o.State == store.GrabPartial || o.SetAside
	})
}

// fit is how a release found fits a season.
type fit struct {
	group    int
	gives    int  // missing episodes it holds
	overlaps bool // it holds episodes that are there too
	// keeps: some of those stay (worse than them, chosen by hand, or of a
	// download it does not hold whole): its files must be known before.
	keeps bool
	// apart: the season has packs on their way, and this one goes beside them
	// only if its files have no episode of theirs; airing: the pack of a season
	// not over, which must have none still to come.
	apart, airing bool
	// seen: something of the season is set aside for its files (leave.go), and
	// this one is sent only if its own say their episodes.
	seen bool
}

// looks reports whether the files of the release are looked at before it is
// sent, when they can be; sure, whether it is sent only knowing which episodes
// they are.
func (f fit) looks() bool { return f.overlaps || f.sure() }
func (f fit) sure() bool  { return f.apart || f.airing || f.seen }

// fitOf says how the release of g (its Episode 0: the pack), searched for the
// episode wanted (0: the season), fits; its error is why it is left for now.
func (v *seasonView) fitOf(g store.Grab, wanted int) (fit, error) {
	f := fit{group: fitPlain}
	if v.season <= 0 {
		return f, nil
	}
	if d := sameRelease(v.grabs, v.season, g.ReleaseID, g.InfoHash); d != nil {
		// A send resumed, when that download gives the item. The pack chosen by
		// hand for one episode is not the download of its season.
		gives := d.Episode == 0 && d.State != store.GrabHeld && d.State != store.GrabPartial && !d.SetAside
		if wanted > 0 {
			gives = coversGrab(*d, v.imports, targetOf(true, v.season, []int{wanted}))
		}
		if !gives {
			return f, fmt.Errorf("%w (%s, %s)", errGivesNothing, d.Title, stateText(d.State))
		}
		return f, nil
	}
	if g.Episode == 0 && setAsidePacks(v.grabs, v.season) >= setAsideLimit {
		return f, fmt.Errorf("%w: %d packs of S%02d are set aside", errGivesNothing, setAsideLimit, v.season)
	}
	f.seen = (g.Episode == 0 || len(GrabEpisodes(g)) > 1) && slices.ContainsFunc(v.grabs, func(o store.Grab) bool { return o.SetAside && o.Season == v.season })
	// The alternative of a blocked pack is for no episode (wanted 0), and must
	// have none still to come either.
	f.airing = g.Episode == 0 && !v.over && (wanted > 0 || v.instead && len(v.out) > 0)
	eps := v.aired
	if g.Episode > 0 {
		eps = GrabEpisodes(g)
		if len(v.aired) > 0 {
			eps = slices.DeleteFunc(eps, func(e int) bool { return e != g.Episode && !slices.Contains(v.aired, e) })
		}
	}
	var packs []store.Grab
	if g.Episode == 0 {
		packs = livePacks(v.grabs, v.season, g.ReleaseID)
	}
	if len(packs) > 0 && (wanted > 0 || slices.ContainsFunc(packs, knownInside)) {
		if wanted > 0 && len(v.holders([]int{wanted}, g.ReleaseID)) > 0 {
			return f, nil // the episode is covered (reserveFor)
		}
		// Two packs of a season at once only with nothing in common: one that
		// says it is the whole season has something for sure.
		if o := besideWhich(packs, g, wanted); o != nil {
			return f, fmt.Errorf("%w (%s, %s)", errOtherEpisode, o.Title, stateText(o.State))
		}
		f.apart = true
		eps = slices.DeleteFunc(slices.Clone(eps), func(e int) bool { return inPacks(packs, []int{e}) })
	}
	var there []int
	for _, e := range eps {
		if len(v.holders([]int{e}, g.ReleaseID)) > 0 {
			there = append(there, e)
		}
	}
	f.gives, f.overlaps = len(eps)-len(there), len(there) > 0
	if len(packs) > 0 && !f.apart {
		return f, nil // the season is covered (reserveFor)
	}
	if f.gives == 0 && wanted == 0 && v.anything() {
		return f, fmt.Errorf("%w: nothing of S%02d is missing", errGivesNothing, v.season)
	}
	if !f.overlaps || f.gives == 0 {
		switch {
		case f.airing:
			f.group = fitLarger // the episode alone comes first
		case v.over && v.anything() && f.gives > 1:
			f.group = fitPartial
		}
		if !f.apart && !f.airing {
			return f, nil
		}
		return f, v.limits(g, packs)
	}
	olds := v.holders(there, g.ReleaseID)
	worse := v.profile == nil || worseThanThere(v.profile, v.target, g, olds, v.imports) != ""
	f.keeps = worse || slices.ContainsFunc(olds, func(o store.Grab) bool {
		h, ok := oldHolding(o, v.imports)
		return byHand(o) || !ok || !holdingOf(g).has(h)
	})
	switch {
	case worse:
		f.group = fitWorse
	case g.Episode == 0 && !f.airing:
		f.group = fitPack
	case v.over && f.gives > 1:
		f.group = fitPartial
	default:
		f.group = fitLarger
	}
	return f, v.limits(g, packs)
}

// limits is why a larger release is not taken: its size, or the free space once
// the packs on their way beside it are complete too.
func (v *seasonView) limits(g store.Grab, packs []store.Grab) error {
	if !v.overOK && v.profile != nil && decideToday(v.profile, v.target, g).OverLimit {
		return errTooLarge
	}
	if v.noRoom == nil {
		return nil
	}
	size := g.Size
	for _, o := range packs {
		if o.State.Active() {
			size += int64(float64(o.Size) * (1 - min(max(o.Progress, 0), 1)))
		}
	}
	err := v.noRoom(size)
	var space *spaceError
	if errors.As(err, &space) {
		return &spaceError{g.Size, space.why}
	}
	return err
}

// besideWhich is the pack of packs that the release of g, searched for the
// episode wanted, cannot go beside, nil when there is none: it must be a part of
// the season, and the files of every other must be known.
func besideWhich(packs []store.Grab, g store.Grab, wanted int) *store.Grab {
	if wanted == 0 || release.Parse(g.Title).Part == "" {
		return &packs[0]
	}
	if i := slices.IndexFunc(packs, func(o store.Grab) bool { return !knownInside(o) }); i >= 0 {
		return &packs[i]
	}
	return nil
}

// inPacks reports whether the files of any of packs, all known, have one of eps.
func inPacks(packs []store.Grab, eps []int) bool {
	return slices.ContainsFunc(packs, func(o store.Grab) bool {
		return slices.ContainsFunc(eps, func(e int) bool { return slices.Contains(o.Gives, e) })
	})
}

// noRoom is the guard of the free space of the automatic replacement (D48,
// AUTO_UPGRADE_MIN_FREE_GB), for a larger release: more than what is missing
// is downloaded.
func (s *Service) noRoom(size int64) error {
	if s.UpgradeMinFree <= 0 {
		return nil
	}
	free, err := s.freeSpace()
	if err != nil {
		return &spaceError{size, err.Error()}
	}
	if free-size < s.UpgradeMinFree {
		return &spaceError{size, SizeText(free) + " free"}
	}
	return nil
}

// ordered returns the order in which n releases, given in the one of the
// ranking, are tried for the episode wanted (0: the season); pick is the
// release i. One over the size limit is never put before those within it.
func (v *seasonView) ordered(n, wanted int, pick func(i int) *Pick) []int {
	grab := func(i int) store.Grab { return pick(i).asGrab() }
	out := make([]int, n)
	for i := range out {
		out[i] = i
	}
	if !v.anything() && (v.over || wanted == 0) {
		return out
	}
	fits, single := make([]fit, n), -1
	for i := range out {
		f, err := v.fitOf(grab(i), wanted)
		if err != nil {
			f.group = fitWorse + 1 // left when its turn comes
		} else if single < 0 && !f.overlaps && f.gives == 1 {
			single = i
		}
		fits[i] = f
	}
	// With a whole pack there, a part of the season is after it, wherever it is.
	if slices.ContainsFunc(out, func(i int) bool { return fits[i].group <= fitWorse && wholePack(pick(i)) }) {
		for i := range fits {
			if fits[i].group < fitWorse && isPart(pick(i)) {
				fits[i].group = fitWorse
			}
		}
	}
	for i, f := range fits {
		if f.group == fitPartial && (pick(i).Decision.OverLimit || decideToday(v.profile, v.target, grab(i)).OverLimit) {
			fits[i].group = fitPlain // where the ranking has it: after those within the limit
			continue
		}
		// Several episodes below 1080p come before one alone only if not worse.
		if f.group == fitPartial && single >= 0 && worseThanThere(v.profile, v.target, grab(i), []store.Grab{grab(single)}, nil) != "" {
			fits[i].group = fitPlain
			if f.overlaps {
				fits[i].group = fitLarger
			}
		}
	}
	slices.SortStableFunc(out, func(a, b int) int {
		c := cmp.Compare(fits[a].group, fits[b].group)
		if c == 0 && fits[a].group == fitPartial {
			c = cmp.Compare(fits[b].gives, fits[a].gives)
		}
		return c
	})
	return out
}

// isPart reports whether the release of p is a part of its season that does not
// say its episodes.
func isPart(p *Pick) bool { return release.Parse(p.Release.Title).Part != "" }

// wholePack reports whether the release of p is the pack of its whole season,
// within the size limit.
func wholePack(p *Pick) bool {
	return p.Episode == 0 && !p.Decision.OverLimit && isSeasonPack(p.Release.Title) && !isPart(p)
}

// asGrab is the release of a pick as the download it would be.
func (p *Pick) asGrab() store.Grab {
	return store.Grab{Season: p.Season, Episode: p.Episode, ReleaseID: p.Release.ID(), InfoHash: p.Release.InfoHash, Title: p.Release.Title, Size: p.Release.Size}
}

// largerGoneNote is the note of a larger release no longer in the downloader.
const largerGoneNote = "release più grande non più fra i download: scartata, le puntate che mancano tornano da cercare"

// EventLargerGone is its event.
const EventLargerGone = "larger_gone"

// largerGone ends a release of several episodes no longer in the downloader,
// when others hold some of them: it was sent for the ones missing, which are
// searched again without it. Any other one is waited for, as always (a pack is
// counted, countMissingPack).
func (s *Service) largerGone(ctx context.Context, g store.Grab, log *slog.Logger) (bool, error) {
	eps := GrabEpisodes(g)
	if g.Season <= 0 || byHand(g) || g.Method == MethodUpgrade || len(eps) < 2 {
		return false, nil
	}
	v, err := s.viewWithout(ctx, g)
	if err != nil || len(v.holders(eps, "")) == 0 {
		return false, err
	}
	g.State, g.Note = store.GrabReplaced, largerGoneNote
	err = s.Store.Tx(ctx, func(tx *store.Store) error {
		if err := tx.UpdateGrab(ctx, g); err != nil {
			return err
		}
		if err := discardGrab(ctx, tx, g, "non più fra i download"); err != nil {
			return err
		}
		if err := tx.AddEvent(ctx, store.Event{RequestID: g.RequestID, GrabID: g.ID, Kind: EventLargerGone, Message: largerGoneNote + ": " + g.Title}); err != nil {
			return err
		}
		return reopenItemsIn(ctx, tx, log, g, v.grabs, store.StateRequested, largerGoneNote, s.now())
	})
	if err != nil {
		return false, fmt.Errorf("close the larger release %d: %w", g.ID, err)
	}
	log.Warn("larger release gone from the downloader: its missing episodes are searched again")
	return true, nil
}

// blockedRangeNote is the note of a blocked release of several episodes given
// up for releases that hold some of them.
const blockedRangeNote = "release di più puntate bloccata: le puntate si trovano anche separate, tornano da cercare"

// countBlockedRange counts a search of a blocked automatic release of several
// episodes without a release that holds all those missing, while one that
// holds the one searched is there: after NoAltSearchesLimit of them it is
// replaced, its torrent goes as any replaced one, and its missing episodes are
// searched each on its own (message 540: when the larger one blocks, the
// missing one is searched again). n is the count, 0 when it is not counted: a
// pack is held instead (countNoAlternative), and one with nothing better on
// the site stays as it is.
func (s *Service) countBlockedRange(ctx context.Context, g store.Grab, log *slog.Logger) (dropped bool, n int, err error) {
	if g.State != store.GrabStalled || g.Season <= 0 || g.Episode == 0 || byHand(g) || g.Method == MethodUpgrade || len(GrabEpisodes(g)) < 2 {
		return false, 0, nil
	}
	v, err := s.viewWithout(ctx, g)
	if err != nil {
		return false, 0, err
	}
	wanted := firstFree(v, append([]int{g.Episode}, GrabEpisodes(g)...))
	if wanted == 0 {
		return false, 0, nil
	}
	req, err := s.Store.Request(ctx, g.RequestID)
	if err != nil {
		return false, 0, err
	}
	found, err := s.Found(ctx, g.RequestID, g.Season, wanted)
	if err != nil {
		return false, 0, err
	}
	out, err := s.Store.Discarded(ctx, g.RequestID)
	if err != nil {
		return false, 0, err
	}
	r := &run{Service: s, req: req, auto: true}
	if !slices.ContainsFunc(found, func(f store.FoundRelease) bool {
		p := pickFor(g.Season, wanted, f)
		return f.Status == store.FoundAccepted && !knownRelease(out, f) && sameRelease([]store.Grab{g}, g.Season, f.ReleaseID, f.InfoHash) == nil &&
			slices.Contains(GrabEpisodes(p.asGrab()), wanted) && coversAll(release.Parse(f.Title), g.Season, []int{wanted}) && r.fits(ctx, p, v) == nil
	}) {
		return false, 0, nil
	}
	if n = g.NoAltSearches + 1; n < NoAltSearchesLimit {
		return false, n, s.Store.SetNoAltSearches(ctx, g.ID, n)
	}
	err = s.Store.Tx(ctx, func(tx *store.Store) error {
		if err := replaceIn(ctx, tx, []store.Grab{g}, blockedRangeNote, blockedReason+"le puntate si trovano separate"); err != nil {
			return err
		}
		if err := tx.SetNoAltSearches(ctx, g.ID, 0); err != nil {
			return err
		}
		if err := tx.AddEvent(ctx, store.Event{RequestID: g.RequestID, GrabID: g.ID, Kind: EventReplaced, Message: blockedRangeNote + ": " + g.Title}); err != nil {
			return err
		}
		return searchGoneIn(ctx, tx, log, g, blockedRangeNote, s.now())
	})
	if err != nil {
		return false, n, fmt.Errorf("give up the blocked release %d: %w", g.ID, err)
	}
	log.Warn("blocked release of several episodes given up: they are searched one by one", "searches", n)
	return true, n, nil
}

// orderFound puts the accepted releases of the search of an item in the order
// they are tried.
func (r *run) orderFound(ctx context.Context, rep search.Report, season, episode int) (search.Report, error) {
	if season <= 0 || r.req.Kind != string(tmdb.KindShow) {
		return rep, nil
	}
	v, err := r.viewOf(ctx, season, 0)
	if err != nil {
		return rep, err
	}
	var at []int
	var ds []scoring.Decision
	for i, d := range rep.Decisions {
		if d.Accepted() {
			at, ds = append(at, i), append(ds, d)
		}
	}
	order := v.ordered(len(ds), episode, func(i int) *Pick {
		p := &Pick{Season: season, Episode: episode, Decision: ds[i], Release: rep.Releases[ds[i].ID]}
		p.asPack()
		return p
	})
	rep.Decisions = slices.Clone(rep.Decisions)
	for k, i := range order {
		rep.Decisions[at[k]] = ds[i]
	}
	return rep, nil
}

// packsFor splits the packs found for a season: those to send now, and the
// ones for when no episode is found, or none of 1080p (packsBefore): when the
// season has nothing those over the size limit, and with one of 1080p or more
// among them those below it too (splitPacks); worse than what is there
// otherwise.
func (r *run) packsFor(ctx context.Context, rep search.Report, season int) (now, last search.Report, err error) {
	v, err := r.viewOf(ctx, season, 0)
	if err != nil {
		return now, last, err
	}
	if !v.anything() {
		now, last := splitPacks(rep)
		return now, last, nil
	}
	pick := func(d scoring.Decision) *Pick { return &Pick{Season: season, Decision: d, Release: rep.Releases[d.ID]} }
	whole := slices.ContainsFunc(rep.Decisions, func(d scoring.Decision) bool { return d.Accepted() && wholePack(pick(d)) })
	keep := func(want bool) search.Report {
		out := rep
		out.Decisions = slices.DeleteFunc(slices.Clone(rep.Decisions), func(d scoring.Decision) bool {
			f, err := v.fitOf(pick(d).asGrab(), 0)
			later := f.group == fitWorse || whole && isPart(pick(d)) // with a whole pack, a part is after it
			return d.OverLimit || err == nil && later != want || err != nil && want
		})
		return out
	}
	return keep(false), keep(true), nil
}
