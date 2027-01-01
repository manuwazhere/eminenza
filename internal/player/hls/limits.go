package hls

import "time"

// Limits are the two numbers the user chose. The space is a setting too
// (PLAYER_SPACE_GIB, Config.Space).
type Limits struct {
	Space   int64 // bytes on the disk for the pieces of everybody
	Viewers int   // how many people may have a film prepared at the same time
}

// DefaultLimits are 4 GiB in all (27 December 2026; before, 2), two people.
var DefaultLimits = Limits{Space: 4 << 30, Viewers: 2}

// share is the part of one person when everybody is there.
func (l Limits) share() int64 { return l.Space / int64(max(l.Viewers, 1)) }

// Behind is how long one can go back in a film of so many bytes a second,
// watched alone with so much space, without its pieces being made again; the
// rest of the space is of what comes.
func Behind(space int64, rate float64) time.Duration {
	all := time.Duration(float64(space) / rate * float64(time.Second))
	return max(all-aheadIn(all), 0)
}

// aheadIn is how much is prepared ahead where so much film fits: less, but
// never under a minute, before there are less than 5 minutes behind.
func aheadIn(fits time.Duration) time.Duration {
	return min(max(fits-behind, leastAhead), ahead)
}

// The rest are choices of ours, measured in the draft (STATO.md).
const (
	pieceLength = 6 * time.Second  // wished: the real one goes from keyframe to keyframe
	ahead       = 3 * time.Minute  // prepared beyond the piece that is being asked for
	leastAhead  = time.Minute      // the least of it, where the space is little
	behind      = 5 * time.Minute  // kept behind before that is shortened
	near        = 3                // pieces it is quicker to wait for than to start again
	reserve     = 512 << 20        // bytes always left on the disk: the database is there too
	gone        = time.Minute      // without a sign, the page is closed: its place is free
	idle        = 2 * time.Minute  // without a request, ffmpeg is stopped (the pieces stay)
	forgotten   = 12 * time.Hour   // then the page has to open the film again
	maxSessions = 100              // remembered, not at work
	indexTime   = 90 * time.Second // a TS of three hours has to be read whole
	inMemory    = time.Second      // what ffmpeg keeps in memory; a piece holds several
	sweepEvery  = 10 * time.Second
)
