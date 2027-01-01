// Package schedule decides when an episode or a movie is searched again.
// It holds no state: the time of the last search and the other inputs come
// from the caller, so the rules are plain functions.
package schedule

import "time"

// Policy is the timing of the automatic searches. All times count from the
// reference time of an entry (see Reference).
type Policy struct {
	Delay    time.Duration // wait after the release date before the first search
	Fast     time.Duration // interval between searches while the entry is young
	FastFor  time.Duration // how long the fast interval lasts
	DailyFor time.Duration // until this age one search a day, then one a week
	GiveUp   time.Duration // age at which the automatic search is suspended; 0 = never
	Retry    time.Duration // wait after a search that could not be done (Prowlarr or TMDB down)
}

const (
	daily  = 24 * time.Hour
	weekly = 7 * daily
)

// Reference is the time the intervals and the give-up limit count from: the
// later of the release date plus the delay and anchor. The anchor is when
// the entry was created, followed or last restarted by a manual search, so
// something released years ago starts from the fast interval when it is
// asked for, and gives up counting from then. A zero air date (unknown) is
// ignored.
func (p Policy) Reference(air, anchor time.Time) time.Time {
	if air.IsZero() {
		return anchor
	}
	if due := air.Add(p.Delay); due.After(anchor) {
		return due
	}
	return anchor
}

// Next returns when the entry is to be searched next. last is the time of
// the last search, zero when there was none. The first search is at the
// reference time; after that, one interval after the last search, which
// depends on the age of the entry at that moment, and never before the
// reference time (a search by hand before the release date does not bring
// the next one forward). ok is false when that time falls at or after the
// give-up limit: the automatic search is suspended.
//
// A manual search restarts an entry: call Next again with the time of the
// search as anchor and last.
func (p Policy) Next(air, anchor, last time.Time) (at time.Time, ok bool) {
	ref := p.Reference(air, anchor)
	at = ref
	if !last.IsZero() {
		at = last.Add(p.interval(last.Sub(ref)))
		if at.Before(ref) {
			at = ref
		}
	}
	if p.GiveUp > 0 && !at.Before(ref.Add(p.GiveUp)) {
		return at, false
	}
	return at, true
}

// NextAfterFailure returns when to try again after a search that could not
// be done: Retry after now. The failed search is not an attempt: the time of
// the last search stays as it is and so does the band the entry is in, so a
// night with Prowlarr down moves no entry towards the weekly searches.
// Like Next, never before the reference time, and ok is false past the
// give-up limit.
func (p Policy) NextAfterFailure(air, anchor, now time.Time) (at time.Time, ok bool) {
	ref := p.Reference(air, anchor)
	at = now.Add(p.Retry)
	if at.Before(ref) {
		at = ref
	}
	if p.GiveUp > 0 && !at.Before(ref.Add(p.GiveUp)) {
		return at, false
	}
	return at, true
}

// interval is the wait after a search made when the entry was age old.
func (p Policy) interval(age time.Duration) time.Duration {
	switch {
	case age < p.FastFor:
		return p.Fast
	case age < p.DailyFor:
		return daily
	}
	return weekly
}
