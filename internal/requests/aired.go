package requests

import (
	"time"

	"github.com/manuwazhere/eminenza/internal/store"
)

// AiredCutoff is the instant an episode must not be after to count as aired
// for a request. The backlog is what had aired when the request was made; a
// followed show goes on from there, so its cutoff is now.
func AiredCutoff(req store.Request, now time.Time) time.Time {
	if !req.Followed && req.CreatedAt.Before(now) {
		return req.CreatedAt
	}
	return now
}

// EpisodeAired reports whether e had aired by cutoff (see AiredCutoff). An
// episode with no air date is not aired; one aired exactly at the cutoff is.
func EpisodeAired(e store.Episode, cutoff time.Time) bool {
	return !e.AirDate.IsZero() && !e.AirDate.After(cutoff)
}
