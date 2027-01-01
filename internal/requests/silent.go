package requests

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/release"
	"github.com/manuwazhere/eminenza/internal/scoring"
	"github.com/manuwazhere/eminenza/internal/store"
)

// Before the program takes a release over the size limit, every indexer that is
// on must have answered the search that found it (message 656, 1): with one
// down the choice falls more easily on those that have only huge ones. The
// release is not taken, nor one after it (a 720p within the limit would come
// before a 1080p over it), and the item is searched again: first after
// SEARCH_RETRY_MINUTES, then in its bands (schedule.Policy). Once the daily band
// is over what is there is taken. Within the limit, and by hand, nothing waits.

// ResultSilent is the LastResult of a row whose release waits for an indexer.
const ResultSilent = "silent"

// Silence is who a release over the size limit waits for.
type Silence struct {
	Names []string
	Since time.Time // since when; zero = unknown
}

// silentOf lists the indexers of a search that did not answer (allFailed).
func silentOf(statuses []indexer.Status) []string {
	var out []string
	for _, st := range statuses {
		if !usable(st) && !slices.Contains(out, st.Indexer) {
			out = append(out, st.Indexer)
		}
	}
	return out
}

// SilentText begins the note of what waits for an indexer.
const SilentText = "Trovata solo sopra il limite. "

// Note is the note of what waits, tried again at at (zero: not said).
func (w Silence) Note(at, now time.Time) string {
	note := SilentText + FromText(w.Names) + " " + NotGiven(len(w.Names)) + " risposto: "
	switch at, now := at.Local(), now.Local(); {
	case at.IsZero():
		note += "riprovo più tardi."
	case at.Format(time.DateOnly) == now.Format(time.DateOnly):
		note += "riprovo alle " + at.Format("15:04") + "."
	default:
		note += "riprovo il " + at.Format("02/01") + " alle " + at.Format("15:04") + "."
	}
	note += " Per prenderla subito scegli da «Release trovate»."
	if !w.Since.IsZero() && now.Sub(w.Since) >= 24*time.Hour {
		note += " Se un indexer resta giù, si può spegnere nella pagina Indexers."
	}
	return note
}

// overWaits reports whether a release waits for the silent indexers: over the
// size limit, and not a 2160p for a title marked for it, which is taken at once
// and made lighter later.
func overWaits(over bool, title string, quality int) bool {
	return over && !(quality == scoring.Quality2160 && release.Parse(title).Quality.Resolution >= scoring.Quality2160)
}

// silence is who did not answer the last searches of the items of a season
// (episode 0: its pack; a film: 0, 0), those whose daily band is over left out;
// nil when nobody.
func (r *run) silence(ctx context.Context, season int, episodes ...int) (*Silence, error) {
	if r.Bands == nil {
		return nil, nil
	}
	var out Silence
	for _, e := range episodes {
		last, err := r.Store.ItemSearch(ctx, r.req.ID, season, e)
		if err != nil {
			return nil, err
		}
		if names, ok := r.silent[[2]int{season, e}]; ok {
			last.Silent = names // of a run that saves nothing too
		}
		if len(last.Silent) == 0 {
			continue
		}
		pol, now := r.Bands(r.req.Kind), r.now()
		from := last.WaitsSince
		row, err := r.Store.Schedule(ctx, r.req.ID, season, e)
		if err == nil && row.Kind != store.ScheduleLibrary {
			from = pol.Reference(row.AirAt, row.AnchorAt)
		} else if err != nil && !errors.Is(err, store.ErrNotFound) {
			return nil, err
		}
		if !from.IsZero() && now.Sub(from) >= pol.DailyFor {
			continue
		}
		for _, n := range last.Silent {
			if !slices.Contains(out.Names, n) {
				out.Names = append(out.Names, n)
			}
		}
		if s := last.WaitsSince; !s.IsZero() && (out.Since.IsZero() || s.Before(out.Since)) {
			out.Since = s
		}
	}
	if len(out.Names) == 0 {
		return nil, nil
	}
	return &out, nil
}

// waits is who the pick, chosen by the search of the episode (0: the season),
// waits for; nil when it can be sent. A pack found with an episode was found by
// the search of the season, perhaps (packsBefore).
func (r *run) waits(ctx context.Context, p *Pick, episode int) (*Silence, error) {
	if !overWaits(p.Decision.OverLimit, p.Release.Title, r.req.Quality) {
		return nil, nil
	}
	if p.Episode == 0 && episode > 0 {
		return r.silence(ctx, p.Season, 0, episode)
	}
	return r.silence(ctx, p.Season, episode)
}

// altWaits reports whether why, of alternatives, is that they wait for an
// indexer: not a search without an alternative.
func altWaits(why string) bool { return strings.HasPrefix(why, SilentText) }

// answered are the alternatives of a blocked download for the search of
// episode, up to the first that waits for an indexer; why, when none is left.
func (s *Service) answered(ctx context.Context, req store.Request, season, episode int, alts []store.FoundRelease) ([]store.FoundRelease, string, error) {
	r := &run{Service: s, req: req, auto: true}
	for i, f := range alts {
		w, err := r.waits(ctx, pickOfFound(season, episode, f), episode)
		if err != nil {
			return nil, "", err
		}
		if w == nil {
			continue
		}
		if i == 0 {
			return nil, w.Note(time.Time{}, s.now()), nil
		}
		return alts[:i], "", nil
	}
	return alts, "", nil
}
