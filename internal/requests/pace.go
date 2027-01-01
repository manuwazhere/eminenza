package requests

import (
	"cmp"
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/manuwazhere/eminenza/internal/store"
)

// Pacer spaces the searches on the indexers by SEARCH_PAUSE, so that
// Prowlarr and the trackers do not disable them. There is one pace for the
// whole app, kept in the database: every path that searches (a round of the
// scheduler, a request just made, «Cerca ora», request search on the command
// line, the search of a blocked download) and every process waits for its
// turn. A search starts at least Pause after the one before started and
// after it ended, even when it lasts longer than the pause: searches never
// run at the same time. Within one action by hand (see Burst) the pause is
// ManualEpisodePause.
type Pacer struct {
	Store PaceStore
	Pause time.Duration
	// Hold is how long a search counts as running at most: a process killed
	// in the middle of one does not stop the others for longer. It is
	// SEARCH_TIMEOUT and a margin; DefaultSearchHold when 0.
	Hold  time.Duration
	Log   *slog.Logger                                     // slog.Default when nil
	Now   func() time.Time                                 // time.Now when nil
	Sleep func(ctx context.Context, d time.Duration) error // a timer when nil
}

// PaceStore is where the pace is kept: the database (store.Store), shared by
// every process.
type PaceStore interface {
	ReserveSearch(ctx context.Context, now time.Time, pause, limit time.Duration, own int64, early time.Time) (store.SearchTurn, error)
	ClaimSearch(ctx context.Context, now, early time.Time, pause, hold time.Duration) (store.SearchClaim, error)
	SearchDone(ctx context.Context, end time.Time, pause time.Duration, expect, claim int64) (next int64, ours bool, err error)
}

// MaxQueuedTurns caps the wait for a turn: at most this many pauses
// (SEARCH_PAUSE). A turn further away comes from a clock that went back (a
// machine started before NTP), which would stop every search until that
// time, or from a long queue (ten «Cerca ora» and the scheduler): the
// database does not tell which. The wait is cut, with a warning that says
// both; the claim (ClaimSearch) still keeps the searches apart.
const MaxQueuedTurns = 10

// DefaultSearchHold is the Hold of a Pacer that gives none: the default
// SEARCH_TIMEOUT and a minute.
const DefaultSearchHold = 4 * time.Minute

// busyPoll is how often a search whose turn has come looks again whether the
// one running has ended: it may be of another process, nothing tells.
const busyPoll = 2 * time.Second

func (p *Pacer) log() *slog.Logger {
	if p.Log != nil {
		return p.Log
	}
	return slog.Default()
}

func (p *Pacer) now() time.Time {
	if p.Now != nil {
		return p.Now()
	}
	return time.Now()
}

func (p *Pacer) sleep(ctx context.Context, d time.Duration) error {
	if p.Sleep != nil {
		return p.Sleep(ctx, d)
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// ManualEpisodePause is the pause between two searches of one action by hand
// (request search on the command line, «Cerca ora» in the interface): the
// episodes of a show, searched one after the other. SEARCH_PAUSE there would
// make a season of ten episodes last minutes for one click.
const ManualEpisodePause = 5 * time.Second

// Burst is one action by hand. Its searches follow each other
// ManualEpisodePause apart as long as no other search (the scheduler, a
// request just made, another action, of any process) took a turn in between;
// when one did, the next waits SEARCH_PAUSE after it, as always. Searches of
// other paths keep SEARCH_PAUSE from the action's.
type Burst struct {
	mu      sync.Mutex // the searches of one Burst may run at the same time (the page «Cerca torrent»)
	next    int64      // the turn left after the last search ended, if still the action's; 0 otherwise
	lastEnd time.Time  // when it ended
}

// last is the turn the action left and when its last search ended.
func (b *Burst) last() (next int64, end time.Time) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.next, b.lastEnd
}

// Turn is the turn of one search, from Wait to Done.
type Turn struct {
	burst *Burst
	wrote int64 // the turn it left when it was reserved
	claim int64 // its claim of the start
}

// Wait reserves the turn of a search and waits for it, or for ctx: until no
// other search is running and the pause after the last one is over. b is the
// action by hand it belongs to, nil for any other search. A nil Pacer, or no
// pause, does not wait. The Turn goes to Done when the search ends.
func (p *Pacer) Wait(ctx context.Context, b *Burst) (Turn, error) {
	return p.WaitNotify(ctx, b, nil)
}

// WaitNotify is Wait that also tells notify, when it is not nil and before
// each sleep, the time the wait is expected to end: the turn reserved at
// first, then the end of the pause or of the search running, as the database
// says it. It is an estimate, a search running may end earlier; the wait
// itself is the one of Wait. notify must not block.
func (p *Pacer) WaitNotify(ctx context.Context, b *Burst, notify func(until time.Time)) (Turn, error) {
	if p == nil || p.Pause <= 0 {
		return Turn{}, ctx.Err()
	}
	t := Turn{burst: b}
	now := p.now()
	var own int64
	var early time.Time
	if b != nil {
		if next, end := b.last(); next != 0 {
			own, early = next, end.Add(ManualEpisodePause)
		}
	}
	limit := p.Pause * MaxQueuedTurns
	turn, err := p.Store.ReserveSearch(ctx, now, p.Pause, limit, own, early)
	if err != nil {
		return t, err
	}
	if turn.Capped {
		p.log().Warn("search turn further away than the longest wait: a long queue, or a clock that went back; wait cut", "max_wait", limit, "max_turns", MaxQueuedTurns)
	}
	t.wrote = turn.Wrote
	if !turn.Short {
		early = time.Time{}
	}
	hold := cmp.Or(p.Hold, DefaultSearchHold)
	for at, until := turn.At, turn.At; ; {
		if d := at.Sub(now); d > 0 {
			if notify != nil {
				notify(until)
			}
			if err := p.sleep(ctx, d); err != nil {
				return t, err
			}
		}
		if err := ctx.Err(); err != nil {
			return t, err
		}
		now = p.now()
		c, err := p.Store.ClaimSearch(ctx, now, early, p.Pause, hold)
		if err != nil {
			return t, err
		}
		if c.Capped {
			p.log().Warn("end of the search pause or search running further away than can be, the clock may have gone back: cut", "pause", p.Pause, "hold", hold)
		}
		if c.Claim != 0 {
			t.claim = c.Claim
			return t, nil
		}
		at, until = c.Until, c.Until
		if poll := now.Add(busyPoll); c.Busy && at.After(poll) {
			at = poll // it may end any moment
		}
	}
}

// doneTries is how many times Done tries to save the end of a search, and
// doneRetryWait the wait between two tries: a search left running in the
// database stops every search, of every process, until its Hold.
const (
	doneTries     = 3
	doneRetryWait = time.Second
)

// Done notes that the search of t has ended: the next waits for the pause
// from now (the next of the same action for ManualEpisodePause, if nobody
// else took a turn meanwhile). It is saved even when ctx is canceled, and
// tried again doneTries times: SearchDone may be repeated.
func (p *Pacer) Done(ctx context.Context, t Turn) error {
	if p == nil || p.Pause <= 0 {
		return nil
	}
	end := p.now()
	ctx = context.WithoutCancel(ctx)
	var next int64
	var ours bool
	for try := 1; ; try++ {
		var err error
		next, ours, err = p.Store.SearchDone(ctx, end, p.Pause, t.wrote, t.claim)
		if err == nil {
			break
		}
		if try == doneTries {
			return err
		}
		p.log().Warn("end of the search not saved, trying again", "try", try, "of", doneTries, "err", err)
		if err := p.sleep(ctx, doneRetryWait); err != nil {
			return err
		}
	}
	if b := t.burst; b != nil {
		b.mu.Lock()
		b.next, b.lastEnd = 0, end
		if ours {
			b.next = next
		}
		b.mu.Unlock()
	}
	return nil
}
