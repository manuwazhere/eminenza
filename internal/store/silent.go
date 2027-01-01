package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

// ItemSearch is the last search of an item (season and episode 0: a film,
// episode 0: a season).
type ItemSearch struct {
	SearchedAt time.Time
	Silent     []string  // the indexers on that did not answer
	WaitsSince time.Time // since when its searches have had one silent; zero = all answered
}

func splitNames(s string) []string {
	if s == "" {
		return nil
	}
	return strings.Split(s, "\n")
}

// SaveItemSearch records a search of an item, made now, and the indexers that
// did not answer: WaitsSince stays while there is one.
func (s *Store) SaveItemSearch(ctx context.Context, requestID int64, season, episode int, silent []string) error {
	now, since := s.unix(), int64(0)
	if len(silent) > 0 {
		since = now
	}
	_, err := s.q().ExecContext(ctx, `INSERT INTO item_searches (request_id, season, episode, searched_at, silent, waits_since)
		VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT (request_id, season, episode) DO UPDATE SET searched_at = excluded.searched_at, silent = excluded.silent,
			waits_since = CASE WHEN excluded.waits_since = 0 OR waits_since = 0 THEN excluded.waits_since ELSE waits_since END`,
		requestID, season, episode, now, strings.Join(silent, "\n"), since)
	if err != nil {
		return fmt.Errorf("save the search of an item: %w", err)
	}
	return nil
}

// MarkItemSearch records that a search of an item was tried at a time, whatever
// it gave: only the time changes.
func (s *Store) MarkItemSearch(ctx context.Context, requestID int64, season, episode int, at time.Time) error {
	_, err := s.q().ExecContext(ctx, `INSERT INTO item_searches (request_id, season, episode, searched_at, silent, waits_since) VALUES (?, ?, ?, ?, '', 0)
		ON CONFLICT (request_id, season, episode) DO UPDATE SET searched_at = excluded.searched_at`, requestID, season, episode, at.Unix())
	if err != nil {
		return fmt.Errorf("mark the search of an item: %w", err)
	}
	return nil
}

// ItemSearch reads the last search of an item; the zero value when there is none.
func (s *Store) ItemSearch(ctx context.Context, requestID int64, season, episode int) (ItemSearch, error) {
	var at, since int64
	var silent string
	err := s.q().QueryRowContext(ctx, `SELECT searched_at, silent, waits_since FROM item_searches WHERE request_id = ? AND season = ? AND episode = ?`,
		requestID, season, episode).Scan(&at, &silent, &since)
	if errors.Is(err, sql.ErrNoRows) {
		return ItemSearch{}, nil
	}
	if err != nil {
		return ItemSearch{}, fmt.Errorf("read the search of an item: %w", err)
	}
	return ItemSearch{SearchedAt: optTime(at), Silent: splitNames(silent), WaitsSince: optTime(since)}, nil
}

// RestartWaits starts again from now the waits of a season (or a film), when
// a release is sent for it: what is searched later is another wait.
func (s *Store) RestartWaits(ctx context.Context, requestID int64, season int) error {
	if _, err := s.q().ExecContext(ctx, `UPDATE item_searches SET waits_since = ? WHERE request_id = ? AND season = ? AND waits_since > 0`, s.unix(), requestID, season); err != nil {
		return fmt.Errorf("restart the waits of an item: %w", err)
	}
	return nil
}

func silentUnix(g Grab) int64 {
	if !g.SearchedAgain() {
		return 0
	}
	return g.SilentSince.Unix()
}

// SearchedAgain reports whether the item of g is to be searched again for the
// quality of its title: the last search had an indexer silent, or found what
// could not be taken yet.
func (g Grab) SearchedAgain() bool { return len(g.Silent) > 0 || g.Untaken != "" }

// SetGrabSilent sets who did not answer for a grab still marked, and what was
// found and not taken (Grab.Silent, Untaken); with neither it is not searched
// again.
func (s *Store) SetGrabSilent(ctx context.Context, id int64, names []string, untaken string) error {
	if _, err := s.q().ExecContext(ctx, `UPDATE grabs SET silent = ?1, untaken = ?2, silent_since = CASE ?1 || ?2 WHEN '' THEN 0 ELSE silent_since END
		WHERE id = ?3 AND silent || untaken <> ''`, strings.Join(names, "\n"), untaken, id); err != nil {
		return fmt.Errorf("set the silent indexers of grab %d: %w", id, err)
	}
	return nil
}
