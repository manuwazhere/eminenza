package requests

import (
	"cmp"
	"context"
	"errors"
	"slices"

	"github.com/manuwazhere/eminenza/internal/release"
	"github.com/manuwazhere/eminenza/internal/scoring"
	"github.com/manuwazhere/eminenza/internal/store"
)

// OverGapNote is the note of a release over the size limit taken for the
// episodes that are missing (message 656, 1).
const OverGapNote = "Sopra il limite: le puntate che mancano non si trovano altrove."

// overGap are the releases over the size limit with missing episodes and others
// that are there, the very last choice of a season: only once each missing
// episode was searched alone (the caller knows it) and nothing accepted was
// found. First the one with more missing episodes, then the better class, then
// the lightest. Everything else is as for a larger release within the limit
// (choice.go): the free space, what it takes the place of, what it only gives.
// Never a pack of several seasons.
func (r *run) overGap(ctx context.Context, season int) ([]*Pick, error) {
	v, err := r.viewOf(ctx, season, 0)
	if err != nil {
		return nil, err
	}
	missing := v.missing()
	if !v.anything() || len(missing) == 0 {
		return nil, nil
	}
	discarded, err := r.Store.Discarded(ctx, r.req.ID)
	if err != nil {
		return nil, err
	}
	held, err := r.heldPack(ctx, season)
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	for _, g := range v.grabs {
		seen[g.ReleaseID] = true
		for _, id := range g.IDs() {
			seen[id] = true
		}
	}
	var out []*Pick
	for _, e := range append([]int{0}, missing...) {
		found, err := r.Found(ctx, r.req.ID, season, e)
		if err != nil {
			return nil, err
		}
		for _, f := range found {
			if f.Status != store.FoundAccepted || knownRelease(discarded, f) || knownRelease(seen, f) {
				continue
			}
			p := pickFor(season, e, f)
			err := r.sendable(ctx, p)
			if err == nil && e > 0 {
				return nil, nil // this episode is found without it
			}
			if !errors.Is(err, errTooLarge) || held && p.Episode == 0 || release.Parse(f.Title).MultiSeason() {
				continue
			}
			p.overGap, p.Decision.OverLimit = true, true
			p.Decision.Info, p.Decision.Prefer = release.Parse(f.Title), scoring.PreferOf(r.req.Quality)
			if err := r.sendable(ctx, p); err != nil || !p.fit.overlaps || p.fit.gives == 0 {
				if err != nil {
					r.log().Info("release over the limit for the missing episodes left", "request", r.req.ID, "season", season, "release", f.Title, "reason", err.Error())
				}
				continue
			}
			seen[f.ReleaseID] = true
			out = append(out, p)
		}
	}
	slices.SortStableFunc(out, func(a, b *Pick) int {
		return cmp.Or(cmp.Compare(b.fit.gives, a.fit.gives), cmp.Compare(a.Decision.Tier(), b.Decision.Tier()), cmp.Compare(a.Release.Size, b.Release.Size))
	})
	return out, nil
}

// sendOverGap sends the first of overGap that can be had. pick is nil when none
// is sent; w is who it waits for, with the episodes searched without them. An
// error of send that is not of the release comes with its pick.
func (r *run) sendOverGap(ctx context.Context, season int) (pick *Pick, w *Silence, waiting []int, err error) {
	if err := r.mayChoose(ctx, r.req.ID, ByProgram); err != nil {
		return nil, nil, nil, err
	}
	picks, err := r.overGap(ctx, season)
	if err != nil {
		return nil, nil, nil, err
	}
	for i, p := range picks {
		if i >= maxDownloadTries {
			break
		}
		if overWaits(true, p.Release.Title, r.req.Quality) {
			if w, waiting, err := r.lastWaits(ctx, season); err != nil || w != nil {
				return nil, w, waiting, err
			}
		}
		if r.dry {
			return p, nil, nil, nil
		}
		grab, err := r.send(ctx, p)
		var fetch *fetchError
		switch {
		case err == nil:
			p.Grab = &grab
			r.log().Info("release over the size limit sent for the missing episodes", "request", r.req.ID, "season", season, "release", p.Release, "gives", p.fit.gives)
			return p, nil, nil, nil
		case leavesItem(err):
			return nil, nil, nil, err
		case leftForNow(err), errors.Is(err, errDiscardedTorrent), errors.As(err, &fetch), refusedForGood(err):
			r.log().Warn("release over the limit for the missing episodes not sent, trying the next one", "request", r.req.ID, "release", p.Release, "err", err)
		default:
			return p, nil, nil, err
		}
	}
	return nil, nil, nil, nil
}
