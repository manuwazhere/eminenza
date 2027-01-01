package requests

import (
	"cmp"
	"context"
	"fmt"
	"slices"

	"github.com/manuwazhere/eminenza/internal/release"
	"github.com/manuwazhere/eminenza/internal/scoring"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/tmdb"
)

// The most resolution taken by itself (message 593, 1). It counts when a release
// is chosen, never when what there is is compared: a release above it is refused
// by the search (scoring.HoldToMax), and one accepted by a search made before the
// maximum changed is refused when the saved list is read (OverMax). By hand
// it is taken with «Accetta comunque», as the others refused.

// maxFor is the maximum for the request now: the quality chosen for the title
// (message 654) before the one of the settings; 0 when there is none. The only
// place that decides between the two.
func (s *Service) maxFor(ctx context.Context, req store.Request) (int, error) {
	if req.Quality > 0 {
		return req.Quality, nil
	}
	if s.MaxResolution == nil {
		return 0, nil
	}
	n, err := s.MaxResolution(ctx, isShow(req))
	if err != nil {
		return 0, fmt.Errorf("read the maximum resolution: %w", err)
	}
	return n, nil
}

func isShow(req store.Request) bool { return req.Kind == string(tmdb.KindShow) }

// OverMax refuses, in a saved list, the accepted releases above most, and with
// a quality chosen for the title takes back those refused only for a maximum
// that is not there any more: what a search made now would do. most is that
// quality, or the maximum of the settings. A new slice when one changes.
func OverMax(found []store.FoundRelease, most int, req store.Request) []store.FoundRelease {
	var out []store.FoundRelease
	for i, f := range found {
		res := int(release.Parse(f.Title).Quality.Resolution)
		above := most > 0 && res > most
		refused := f.Status == store.FoundRejected && f.ReasonCode == scoring.CodeOverMax
		if !above && !refused || above && !refused && f.Status != store.FoundAccepted {
			continue
		}
		if !above && req.Quality == scoring.QualityAuto {
			continue // from the next search
		}
		if out == nil {
			out = append(out, found...)
		}
		if !above {
			out[i].Status, out[i].ReasonCode, out[i].Reason = store.FoundAccepted, "", ""
			continue
		}
		out[i].Status, out[i].ReasonCode, out[i].Reason = store.FoundRejected, scoring.CodeOverMax, scoring.OverMaxNote(res, most, isShow(req), req.Quality > 0)
	}
	if out == nil {
		return found
	}
	return out
}

// wholeWithin reports whether a saved list has an accepted release within the
// size limit that is not a part of a season (scoring.Tier).
func wholeWithin(found []store.FoundRelease, known func(store.FoundRelease) bool) bool {
	return slices.ContainsFunc(found, func(f store.FoundRelease) bool {
		return f.Status == store.FoundAccepted && !f.OverLimit && !known(f) && release.Parse(f.Title).Part == ""
	})
}

// ByTier is a saved list with the accepted releases in the tiers of today
// (scoring.Tier), each in the order it had: a list saved before message 652 had
// every one within the size limit first. quality is the one of the title: with
// 2160 the lightest comes first among those of 2160p over the limit, as in
// scoring.RankTarget. A new slice when one moves.
func ByTier(found []store.FoundRelease, quality int) []store.FoundRelease {
	prefer := scoring.PreferOf(quality)
	whole := wholeWithin(found, func(store.FoundRelease) bool { return false })
	key := func(f store.FoundRelease) int {
		if f.Status != store.FoundAccepted {
			return 6
		}
		return scoring.Tier(release.Parse(f.Title), f.OverLimit, whole, prefer)
	}
	order := func(a, b store.FoundRelease) int {
		k := key(a)
		if c := cmp.Compare(k, key(b)); c != 0 || prefer == 0 || k != 1 {
			return c
		}
		return cmp.Compare(unitSize(a), unitSize(b))
	}
	if slices.IsSortedFunc(found, order) {
		return found
	}
	found = slices.Clone(found)
	slices.SortStableFunc(found, order)
	return found
}

// unitSize is the size of a saved release for one of its episodes, or of its
// seasons for a pack: the lists of an item have releases of the same kind.
func unitSize(f store.FoundRelease) int64 {
	info := release.Parse(f.Title)
	return f.Size / int64(max(1, len(info.Episodes), len(info.Seasons)))
}

// Found is the saved search of an item with the maximum and the order of today:
// what anything choosing by itself reads.
func (s *Service) Found(ctx context.Context, requestID int64, season, episode int) ([]store.FoundRelease, error) {
	found, err := s.Store.Found(ctx, requestID, season, episode)
	if err != nil || len(found) == 0 {
		return found, err
	}
	req, err := s.Store.Request(ctx, requestID)
	if err != nil {
		return nil, err
	}
	most, err := s.maxFor(ctx, req)
	if err != nil {
		return nil, err
	}
	return ByTier(OverMax(found, most, req), req.Quality), nil
}
