package store

import (
	"context"
	"fmt"
	"strings"
)

// How an absolute matching was decided (absolute_map.how, migration 025).
const (
	MapAuto      = "auto"      // every row matched and one order only
	MapConfirmed = "confirmed" // a plan confirmed by hand
)

// MapRow is one file of a pack in absolute numbering matched to season and
// episodes First..Last of TMDB (First = Last for one episode).
type MapRow struct {
	Path   string // relative to the torrent
	Season int
	First  int
	Last   int
}

// SetAbsoluteMap replaces the matching of torrent hash for the request with
// rows, in one transaction (this one when the store already is one).
func (s *Store) SetAbsoluteMap(ctx context.Context, requestID int64, hash, how string, rows []MapRow) error {
	return s.run(ctx, func(tx *Store) error {
		if _, err := tx.q().ExecContext(ctx, `DELETE FROM absolute_map WHERE request_id = ? AND info_hash = ?`, requestID, hash); err != nil {
			return fmt.Errorf("clear absolute map: %w", err)
		}
		now := tx.unix()
		for _, r := range rows {
			if _, err := tx.q().ExecContext(ctx, `INSERT INTO absolute_map (request_id, info_hash, path, season, first, last, how, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
				requestID, hash, r.Path, r.Season, r.First, r.Last, how, now); err != nil {
				return fmt.Errorf("absolute map %s: %w", r.Path, err)
			}
		}
		return nil
	})
}

// AbsoluteMap returns the matching of torrent hash for the request, by
// season, first episode and path; how is "" when there is none.
func (s *Store) AbsoluteMap(ctx context.Context, requestID int64, hash string) (rows []MapRow, how string, err error) {
	q, err := s.q().QueryContext(ctx, `SELECT path, season, first, last, how FROM absolute_map WHERE request_id = ? AND info_hash = ? ORDER BY season, first, path`, requestID, hash)
	if err != nil {
		return nil, "", fmt.Errorf("read absolute map: %w", err)
	}
	defer q.Close()
	for q.Next() {
		var r MapRow
		if err := q.Scan(&r.Path, &r.Season, &r.First, &r.Last, &how); err != nil {
			return nil, "", fmt.Errorf("read absolute map: %w", err)
		}
		rows = append(rows, r)
	}
	if err := q.Err(); err != nil {
		return nil, "", fmt.Errorf("read absolute map: %w", err)
	}
	return rows, how, nil
}

// MapInUse reports whether a download of the request still uses the matching of
// torrent hash: one of its grabs has the torrent and is not replaced, or its
// torrent has still to go. One that nobody uses is of a torrent that went.
func (s *Store) MapInUse(ctx context.Context, requestID int64, hash string) (bool, error) {
	var n int
	err := s.q().QueryRowContext(ctx, `SELECT COUNT(*) FROM grabs WHERE request_id = ? AND (state <> ? OR remove_pending = 1)
		AND (info_hash = ? COLLATE NOCASE OR (' ' || extra_hashes || ' ') LIKE ?)`, requestID, GrabReplaced, hash, "% "+strings.ToLower(hash)+" %").Scan(&n)
	if err != nil {
		return false, fmt.Errorf("downloads of the matching of %s: %w", hash, err)
	}
	return n > 0, nil
}

// forgetMap forgets the matching of torrent hash when no download of the request
// uses it any more.
func (s *Store) forgetMap(ctx context.Context, requestID int64, hash string) error {
	if hash == "" {
		return nil
	}
	used, err := s.MapInUse(ctx, requestID, hash)
	if err != nil || used {
		return err
	}
	return s.DeleteAbsoluteMap(ctx, requestID, hash)
}

// forgetMapsOf calls do, that deletes grabs of the request, and forgets the
// matchings of their torrents (those of where) that no other download uses.
func (s *Store) forgetMapsOf(ctx context.Context, requestID int64, do func() error, where string, args ...any) error {
	grabs, err := s.queryGrabs(ctx, where, args...)
	if err != nil {
		return err
	}
	if err := do(); err != nil {
		return err
	}
	for _, g := range grabs {
		if err := s.forgetMap(ctx, requestID, g.InfoHash); err != nil {
			return err
		}
	}
	return nil
}

// DeleteAbsoluteMap forgets the matching of torrent hash for the request.
func (s *Store) DeleteAbsoluteMap(ctx context.Context, requestID int64, hash string) error {
	if _, err := s.q().ExecContext(ctx, `DELETE FROM absolute_map WHERE request_id = ? AND info_hash = ? COLLATE NOCASE`, requestID, hash); err != nil {
		return fmt.Errorf("delete absolute map: %w", err)
	}
	return nil
}
