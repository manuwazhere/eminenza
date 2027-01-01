package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// WatchedKey is a film (season and episode 0) or an episode in the table of
// what was watched: the title, which stays the same when its file or its
// request changes.
type WatchedKey struct {
	Kind    string // "movie" or "tv"
	TMDBID  int
	Season  int
	Episode int
}

// Watched is how far a film or an episode was watched, by anybody.
type Watched struct {
	WatchedKey
	Position  time.Duration // where to go on from; 0 = from the beginning
	Duration  time.Duration // of the file it was watched in; 0 = unknown
	WatchedAt time.Time
	SeenAt    time.Time // the last time it was watched to the end; zero = never
	HiddenAt  time.Time // taken away from «Continua a guardare»; zero when not
}

// Watched returns the row of k, and whether there is one.
func (s *Store) Watched(ctx context.Context, k WatchedKey) (Watched, bool, error) {
	w := Watched{WatchedKey: k}
	var position, duration, at int64
	var seen, hidden sql.NullInt64
	err := s.q().QueryRowContext(ctx, `SELECT position_ms, duration_ms, watched_at, seen_at, hidden_at FROM watched WHERE kind = ? AND tmdb_id = ? AND season = ? AND episode = ?`,
		k.Kind, k.TMDBID, k.Season, k.Episode).Scan(&position, &duration, &at, &seen, &hidden)
	if errors.Is(err, sql.ErrNoRows) {
		return Watched{}, false, nil
	}
	if err != nil {
		return Watched{}, false, fmt.Errorf("read what was watched: %w", err)
	}
	w.Position, w.Duration = time.Duration(position)*time.Millisecond, time.Duration(duration)*time.Millisecond
	w.WatchedAt = fromUnix(at)
	if seen.Valid {
		w.SeenAt = fromUnix(seen.Int64)
	}
	if hidden.Valid {
		w.HiddenAt = fromUnix(hidden.Int64)
	}
	return w, true, nil
}

// AllWatched returns every row.
func (s *Store) AllWatched(ctx context.Context) ([]Watched, error) {
	rows, err := s.q().QueryContext(ctx, `SELECT kind, tmdb_id, season, episode, position_ms, duration_ms, watched_at, coalesce(seen_at, 0), coalesce(hidden_at, 0) FROM watched`)
	if err != nil {
		return nil, fmt.Errorf("read what was watched: %w", err)
	}
	defer rows.Close()
	var out []Watched
	for rows.Next() {
		var w Watched
		var position, duration, at, seen, hidden int64
		if err := rows.Scan(&w.Kind, &w.TMDBID, &w.Season, &w.Episode, &position, &duration, &at, &seen, &hidden); err != nil {
			return nil, fmt.Errorf("read what was watched: %w", err)
		}
		w.Position, w.Duration = time.Duration(position)*time.Millisecond, time.Duration(duration)*time.Millisecond
		w.WatchedAt = fromUnix(at)
		if seen != 0 {
			w.SeenAt = fromUnix(seen)
		}
		if hidden != 0 {
			w.HiddenAt = fromUnix(hidden)
		}
		out = append(out, w)
	}
	return out, rows.Err()
}

// SavePosition writes where somebody is in k. When it was seen to the end
// stays; if it was hidden, it is not any more.
func (s *Store) SavePosition(ctx context.Context, k WatchedKey, position, duration time.Duration, at time.Time) error {
	return s.saveWatched(ctx, k, position, duration, at, nil)
}

// MarkSeen writes that k was watched to the end: its position is the
// beginning again.
func (s *Store) MarkSeen(ctx context.Context, k WatchedKey, duration time.Duration, at time.Time) error {
	return s.saveWatched(ctx, k, 0, duration, at, at.Unix())
}

// HideWatched takes a title away from «Continua a guardare»: all its rows, so
// that none of them brings it back. Where it is stays.
func (s *Store) HideWatched(ctx context.Context, kind string, tmdbID int, at time.Time) error {
	if _, err := s.q().ExecContext(ctx, `UPDATE watched SET hidden_at = ? WHERE kind = ? AND tmdb_id = ?`, at.Unix(), kind, tmdbID); err != nil {
		return fmt.Errorf("hide what was watched: %w", err)
	}
	return nil
}

func (s *Store) saveWatched(ctx context.Context, k WatchedKey, position, duration time.Duration, at time.Time, seen any) error {
	_, err := s.q().ExecContext(ctx, `INSERT INTO watched (kind, tmdb_id, season, episode, position_ms, duration_ms, watched_at, seen_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (kind, tmdb_id, season, episode) DO UPDATE SET position_ms = excluded.position_ms, duration_ms = excluded.duration_ms,
			watched_at = excluded.watched_at, seen_at = coalesce(excluded.seen_at, seen_at), hidden_at = NULL`,
		k.Kind, k.TMDBID, k.Season, k.Episode, position.Milliseconds(), duration.Milliseconds(), at.Unix(), seen)
	if err != nil {
		return fmt.Errorf("write what was watched: %w", err)
	}
	return nil
}
