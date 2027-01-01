package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// SearchTurn is the turn ReserveSearch gave a search.
type SearchTurn struct {
	At    time.Time // when it may claim its start
	Wrote int64     // the turn it left for the next one
	Short bool      // it follows one of the same action and nobody searched since: it may start at early
	// Capped says the turn left was further than limit from now (a long
	// queue, or the clock went back): the wait was cut to limit.
	Capped bool
}

// ReserveSearch reserves the turn of a search on the indexers: the earliest
// time from now that is not before the turn left by the searches before. The
// turn after it is then pause later. It is one transaction, so two searches,
// of this process or of another, never get the same turn. The turn is a
// place in the queue: the search starts only when ClaimSearch says so.
//
// own and early are for a search that follows one of the same action: when
// the turn left is still own (the one that search left: nobody searched
// since), it may start at early instead. limit is the longest wait: a turn
// further away is cut to it.
func (s *Store) ReserveSearch(ctx context.Context, now time.Time, pause, limit time.Duration, own int64, early time.Time) (SearchTurn, error) {
	t := SearchTurn{At: now}
	err := s.Tx(ctx, func(tx *Store) error {
		p, err := tx.pace(ctx)
		if err != nil {
			return err
		}
		if far := now.Add(limit).UnixMilli(); p.next > far {
			p.next, t.Capped = far, true
		}
		from := time.UnixMilli(p.next)
		if own != 0 && p.next == own {
			from, t.Short = early, true
		}
		if from.After(t.At) {
			t.At = from
		}
		t.Wrote = t.At.Add(pause).UnixMilli()
		p.next = max(p.next, t.Wrote)
		return tx.setPace(ctx, p)
	})
	if err != nil {
		return SearchTurn{}, fmt.Errorf("reserve a search turn: %w", err)
	}
	return t, nil
}

// SearchClaim is the answer of ClaimSearch.
type SearchClaim struct {
	Claim int64     // the search may start now: give it to SearchDone; 0 when it may not
	Busy  bool      // another search is running
	Until time.Time // when it may not: the end of the pause, or when the search running stops counting
	// Capped says the end of the pause was further than pause from now, or
	// the search running counted for longer than hold: neither can be (the
	// clock went back), and they were cut.
	Capped bool
}

// ClaimSearch starts a search whose turn has come, unless another one is
// still running or the pause after the end of the last one is not over
// (from early instead, for a short turn; zero: the pause). A claim counts
// for hold at most: a process killed in the middle of a search does not
// stop the others for longer.
func (s *Store) ClaimSearch(ctx context.Context, now, early time.Time, pause, hold time.Duration) (SearchClaim, error) {
	var c SearchClaim
	err := s.Tx(ctx, func(tx *Store) error {
		p, err := tx.pace(ctx)
		if err != nil {
			return err
		}
		if far := now.Add(pause).UnixMilli(); p.free > far {
			p.free, c.Capped = far, true
		}
		if far := now.Add(hold).UnixMilli(); p.runningUntil > far {
			p.runningUntil, c.Capped = far, true
		}
		if c.Capped {
			if err := tx.setPace(ctx, p); err != nil {
				return err
			}
		}
		if p.running != 0 && p.runningUntil > now.UnixMilli() {
			c.Busy, c.Until = true, time.UnixMilli(p.runningUntil)
			return nil
		}
		from := time.UnixMilli(p.free)
		if !early.IsZero() {
			from = early
		}
		if from.After(now) {
			c.Until = from
			return nil
		}
		p.claims++
		p.running, p.runningUntil = p.claims, now.Add(hold).UnixMilli()
		c.Claim = p.claims
		return tx.setPace(ctx, p)
	})
	if err != nil {
		return SearchClaim{}, fmt.Errorf("claim a search turn: %w", err)
	}
	return c, nil
}

// SearchDone notes that the search of claim ended at end: the next one may
// not start before end + pause. expect is the turn the search left when it
// was reserved: ours says that nobody reserved a turn since, next is the turn
// left now.
func (s *Store) SearchDone(ctx context.Context, end time.Time, pause time.Duration, expect, claim int64) (next int64, ours bool, err error) {
	err = s.Tx(ctx, func(tx *Store) error {
		p, err := tx.pace(ctx)
		if err != nil {
			return err
		}
		ours = expect != 0 && p.next == expect
		after := end.Add(pause).UnixMilli()
		p.next, p.free = max(p.next, after), max(p.free, after)
		if claim != 0 && p.running == claim {
			p.running, p.runningUntil = 0, 0
		}
		next = p.next
		return tx.setPace(ctx, p)
	})
	if err != nil {
		return 0, false, fmt.Errorf("note the end of a search: %w", err)
	}
	return next, ours, nil
}

// paceRow is the row of search_pace, times in Unix milliseconds: next is
// the turn left by the reservations, free the end of the pause after the
// last search, running the claim of the search in progress (0: none).
type paceRow struct {
	next, free, running, runningUntil, claims int64
}

func (s *Store) pace(ctx context.Context) (paceRow, error) {
	var p paceRow
	err := s.q().QueryRowContext(ctx, `SELECT next_at, free_at, running, running_until, claims FROM search_pace WHERE id = 1`).
		Scan(&p.next, &p.free, &p.running, &p.runningUntil, &p.claims)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return paceRow{}, err
	}
	return p, nil
}

func (s *Store) setPace(ctx context.Context, p paceRow) error {
	_, err := s.q().ExecContext(ctx, `INSERT INTO search_pace (id, next_at, free_at, running, running_until, claims) VALUES (1, ?, ?, ?, ?, ?)
		ON CONFLICT (id) DO UPDATE SET next_at = excluded.next_at, free_at = excluded.free_at, running = excluded.running,
		running_until = excluded.running_until, claims = excluded.claims`, p.next, p.free, p.running, p.runningUntil, p.claims)
	return err
}
