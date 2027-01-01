package web

import (
	"context"
	"time"
)

// Position is where somebody stopped in a film or an episode. There is one for
// everybody: a film begun on the phone goes on on the Mac.
type Position struct {
	At       time.Duration
	Duration time.Duration
	When     time.Time
}

// Positions keeps them. In Eminenza it is a table of the database. Finish is a
// film watched to the end: the position is the beginning again, and that it was
// seen is remembered.
type Positions interface {
	Load(ctx context.Context, key string) (Position, bool, error)
	Save(ctx context.Context, key string, p Position) error
	Finish(ctx context.Context, key string, p Position) error
}

// enough is how long one must really watch before the position is written:
// opening a film by mistake does not lose the place of somebody else.
const enough = 10 * time.Second

// enoughToSee is the same for a film that counts as seen on its end titles:
// more, or a jump there by mistake would take the place away.
const enoughToSee = time.Minute

// seen reports whether what is left is only the end titles: then the film
// counts as seen and begins again from the beginning.
func (p Position) seen() bool {
	return p.Duration > 0 && p.Duration-p.At <= min(5*time.Minute, p.Duration*8/100)
}

// atEnd reports whether p is really the end, and not only the end titles. The
// length of a file is not to the second.
func (p Position) atEnd() bool {
	return p.seen() && p.Duration-p.At <= 30*time.Second
}

// keep writes where somebody is, by the rules above. ended is the page saying
// that the film came to its end: then it is seen however little was watched.
func keep(ctx context.Context, to Positions, key string, p Position, watched time.Duration, ended bool) error {
	switch {
	case ended && p.atEnd():
		return to.Finish(ctx, key, p)
	case watched < enough, p.seen() && watched < enoughToSee:
		return nil
	case p.seen():
		return to.Finish(ctx, key, p)
	}
	return to.Save(ctx, key, p)
}
