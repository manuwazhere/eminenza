package requests

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"time"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/release"
	"github.com/manuwazhere/eminenza/internal/schedule"
	"github.com/manuwazhere/eminenza/internal/scoring"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/tmdb"
)

// A download of a title marked 2160p, chosen by the program while an indexer
// was silent, is searched again once in the library (message 658, 1), with the
// row, the swap and the ceilings of D48 but another filter, and also with
// AUTO_UPGRADE off:
//   - a 2160p over the size limit, for a 2160p lighter by a quarter at least;
//   - one below 2160p, for a 2160p, also over the limit;
//   - in both cases a 2160p pack of a season that is over may take the place of
//     all its downloads together (wholeSeason), and goes first.
//
// It ends at the first search that every indexer answered (but not when what
// it found was good and could not be taken for something that passes: no room,
// its file not had; grabs.untaken), when the daily band
// is over (14 days from the last send of the season), when the title is no longer marked, and with a
// choice by hand. grabs.silent is the mark; what takes its place inherits
// silent_since, so that the end stays where it was.

// The lighter 2160p weighs lighterNum/lighterDen of the old one at most: for
// less than that another download is not worth it.
const lighterNum, lighterDen = 3, 4

// The old one weighs what it put in the library (inLibrary).
func lighter(size, old int64) bool { return size > 0 && size*lighterDen <= old*lighterNum }

// inLibrary is the weight of what g put in the library: a pack may have given
// some of its episodes only. When no import of g says it, or one does not say
// its size, it is the weight of the release.
func inLibrary(g store.Grab, imports []store.Import) int64 {
	var sum int64
	for _, im := range imports {
		if im.GrabID != g.ID {
			continue
		}
		if im.Size <= 0 {
			return g.Size
		}
		sum += im.Size
	}
	if sum == 0 {
		return g.Size
	}
	return sum
}

// retrySilent is the mark of a download of a title of that quality, chosen by
// the program with names silent: none when it is not to be searched again. A
// 2160p pack of several seasons is not: a season alone frees nothing of it.
func retrySilent(quality int, title string, over bool, names []string) []string {
	info := release.Parse(title)
	res := info.Quality.Resolution
	if quality != scoring.Quality2160 || res == 0 || res >= scoring.Quality2160 && (!over || info.MultiSeason()) {
		return nil
	}
	return names
}

// markRetry writes on g, about to be recorded for p, who was silent in the
// searches that found it.
func (r *run) markRetry(ctx context.Context, g *store.Grab, p *Pick) error {
	if r.req.Quality != scoring.Quality2160 {
		return nil
	}
	var names []string
	for _, e := range sortedCopy([]int{0, p.Episode, p.For}) {
		last, ok := r.silent[[2]int{p.Season, e}] // the one of the season counts for an episode if it is of this run
		if !ok && (e > 0 || p.Episode == 0) {
			read, err := r.Store.ItemSearch(ctx, r.req.ID, p.Season, e)
			if err != nil {
				return err
			}
			last = read.Silent
		}
		names = addNames(names, last...)
	}
	g.Silent, g.SilentSince = retrySilent(r.req.Quality, g.Title, p.Decision.OverLimit, names), r.now()
	return nil
}

// Retried reports whether g, in the library, is still to be searched again for
// a title marked 2160p at the time at.
func Retried(req store.Request, g store.Grab, pol schedule.Policy, at time.Time) bool {
	return g.SearchedAgain() && req.Quality == scoring.Quality2160 && at.Before(g.SilentSince.Add(pol.DailyFor))
}

// RetryAt is when g is searched next: Retry after its send the first time
// (searched zero), then in the bands, that count from the first send.
func RetryAt(g store.Grab, pol schedule.Policy, searched time.Time) time.Time {
	if searched.IsZero() {
		return g.SilentSince.Add(pol.Retry)
	}
	at, _ := pol.Next(time.Time{}, g.SilentSince, searched)
	return at
}

// RetryText is the line of a download searched again, up to the time.
func RetryText(g store.Grab) string {
	what, res := "cerco il 2160p", release.Parse(g.Title).Quality.Resolution
	if res >= scoring.Quality2160 {
		what = "cerco una versione più leggera"
	}
	in := "In libreria in " + strconv.Itoa(res) + "p, " + SizeText(g.Size) + ". "
	if g.Untaken != "" {
		return in + g.Untaken + ": riprovo"
	}
	return in + FromText(g.Silent) + " " + plural(len(g.Silent), "non aveva", "non avevano") + " risposto: " + what
}

// blockedFor is how long a download that is stuck keeps its season waiting.
const blockedFor = 24 * time.Hour

// SeasonBusy reports whether another download of the season of old is on its
// way: nothing is searched until it ends, or the one search that every indexer
// answers would go by while a pack cannot take the place of all. One that is
// stuck (blocked, or complete and not imported) counts for a day from the last
// time it moved; then the episodes are searched one by one.
func SeasonBusy(grabs []store.Grab, old store.Grab, now time.Time) bool {
	return old.Season > 0 && slices.ContainsFunc(grabs, func(g store.Grab) bool {
		if g.ID == old.ID || g.Season != old.Season {
			return false
		}
		switch g.State {
		case store.GrabReserved, store.GrabDownloading:
			return true
		case store.GrabCompleted, store.GrabStalled, store.GrabHeld, store.GrabMissing:
			return now.Sub(g.ProgressAt) < blockedFor
		}
		return false
	})
}

// LastSend is the last send of a download of the season of g, the automatic
// replacements left out, or its mark if later: the searches again and their end
// count from it.
func LastSend(grabs []store.Grab, g store.Grab) time.Time {
	last := g.SilentSince
	for _, o := range grabs {
		if g.Season > 0 && o.Season == g.Season && o.Method != MethodUpgrade && o.SentAt.After(last) {
			last = o.SentAt
		}
	}
	return last
}

// The notes of such a search that took nothing.
const (
	RetrySeasonBusy = "un download della stagione è ancora in corso: la voce si cerca quando finisce"
	retryNotLighter = "nessun 2160p più leggero di almeno un quarto"
	retryNo2160     = "nessun 2160p che possa prenderne il posto"
)

// retrying is what UpgradeItem looks for besides D48: nil when old is not to be
// searched again.
type retrying struct {
	heavy bool           // old is a 2160p already
	size  int64          // what old put in the library
	hand  map[int64]bool // the grabs brought back by a person
	over  bool           // the season is over
}

func (s *Service) retryingOf(ctx context.Context, req store.Request, old store.Grab) (*retrying, error) {
	if !old.SearchedAgain() || req.Quality != scoring.Quality2160 {
		return nil, nil
	}
	events, err := s.Store.Events(ctx, req.ID)
	if err != nil {
		return nil, err
	}
	imports, err := s.Store.Imports(ctx, req.ID)
	if err != nil {
		return nil, err
	}
	rt := &retrying{heavy: release.Parse(old.Title).Quality.Resolution >= scoring.Quality2160, size: inLibrary(old, imports), hand: map[int64]bool{}}
	for _, e := range events {
		if e.Kind == EventRevived {
			rt.hand[e.GrabID] = true
		}
	}
	return rt, nil
}

// takes reports whether d may take the place of the old download alone.
func (rt *retrying) takes(d scoring.Decision) bool {
	return d.Accepted() && d.Info.Quality.Resolution >= scoring.Quality2160 && (!rt.heavy || lighter(d.Size, rt.size))
}

func (rt *retrying) note() string {
	if rt.heavy {
		return retryNotLighter
	}
	return retryNo2160
}

// untaken is Grab.Untaken for the release c, found and not taken because of why.
func (rt *retrying) untaken(c upgradeCandidate, why string) string {
	what := "Trovata una versione da "
	switch {
	case c.all != nil:
		what = "Trovato un pacchetto 2160p della stagione da "
	case !rt.heavy:
		what = "Trovata una versione 2160p da "
	}
	return what + SizeText(c.d.Size) + ", ma " + why
}

// untakenWhy is why a release was not taken when it is for something that
// passes by itself; "" when it is not.
func untakenWhy(err error) string {
	var fe *FetchError
	switch {
	case errors.As(err, &fe):
		return "il suo file non si scarica"
	case errors.Is(err, ErrTorrentChecking):
		return "un torrent del titolo è in verifica"
	case errors.Is(err, download.ErrBusy):
		return "il client dei download è occupato"
	case errors.Is(err, ErrAdoptChanged):
		return "intanto i download del titolo sono cambiati"
	}
	return ""
}

// seasonToo reports whether the search of item, one episode, looks for the pack
// of its season as well: only that of the first episode searched again, since
// the others would ask the same.
func (rt *retrying) seasonToo(ctx context.Context, r *run, item store.Grab, grabs []store.Grab) bool {
	if r.req.Kind != string(tmdb.KindShow) || item.Episode == 0 || !r.seasonOver(ctx, item.Season) {
		return false
	}
	return !slices.ContainsFunc(grabs, func(g store.Grab) bool {
		return g.Season == item.Season && g.SearchedAgain() && inTheLibrary(g) && g.Episode < item.Episode
	})
}

// wholeSeason is the first 2160p pack that may take the place of every download
// of the season, all in the library and none chosen by hand: they are all below
// 2160p, or it is lighter by a quarter than all of them together. Its files are
// judged as those of any replacement (unfitFor): one with an episode missing is
// left, or undone.
func (u upgradeAmong) wholeSeason(rt *retrying, decisions []scoring.Decision) *upgradeCandidate {
	if !u.show || !rt.over {
		return nil
	}
	var all []int64
	var sum int64
	below := true
	for _, g := range u.grabs {
		if g.Season != u.old.Season || g.State == store.GrabReplaced {
			continue // what takes its place is there, on its way or not
		}
		info := release.Parse(g.Title)
		if !inTheLibrary(g) || byHand(g) || rt.hand[g.ID] {
			return nil
		}
		if res := info.Quality.Resolution; res == 0 || res >= scoring.Quality2160 {
			below = false
		}
		if info.MultiSeason() {
			sum = -1 // its weight is of the other seasons too
		} else if sum >= 0 {
			sum += inLibrary(g, u.imports)
		}
		all = append(all, g.ID)
	}
	tried := u.tried()
	for _, d := range decisions {
		if !d.Accepted() || d.Info.Quality.Resolution < scoring.Quality2160 || tried[d.ID] || !d.Info.TV || !d.Info.SeasonPack() ||
			d.Info.Part != "" || d.Info.MultiSeason() || d.Info.Season != u.old.Season || !below && !lighter(d.Size, sum) {
			continue
		}
		return &upgradeCandidate{d: d, target: AdoptTarget{Season: u.old.Season}, all: all}
	}
	return nil
}

// retrySince is since when a release that takes the place of all waits: as the
// first of those it replaces.
func retrySince(grabs []store.Grab, all []int64, now time.Time) time.Time {
	since := now
	for _, g := range grabs {
		if slices.Contains(all, g.ID) && g.SearchedAgain() && g.SilentSince.Before(since) {
			since = g.SilentSince
		}
	}
	return since
}

// addNames adds to names those that are not there.
func addNames(names []string, more ...string) []string {
	for _, n := range more {
		if !slices.Contains(names, n) {
			names = append(names, n)
		}
	}
	return names
}
