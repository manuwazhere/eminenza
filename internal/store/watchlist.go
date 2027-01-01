package store

import (
	"context"
	"fmt"
	"time"
)

// WatchItem is a title on the list of the person: a movie or a show that is
// not necessarily requested.
type WatchItem struct {
	Kind       string // "movie" or "tv"
	TMDBID     int
	Title      string
	Year       int
	PosterPath string
	AddedAt    time.Time
}

// WatchlistAdd puts a title on the list. A title already on it keeps its
// place (and its date): adding it again changes nothing.
func (s *Store) WatchlistAdd(ctx context.Context, it WatchItem) error {
	_, err := s.q().ExecContext(ctx, `INSERT INTO watchlist (kind, tmdb_id, title, year, poster_path, added_at) VALUES (?, ?, ?, ?, ?, ?) ON CONFLICT (kind, tmdb_id) DO NOTHING`,
		it.Kind, it.TMDBID, it.Title, it.Year, it.PosterPath, s.unix())
	if err != nil {
		return fmt.Errorf("add to watchlist: %w", err)
	}
	return nil
}

// WatchlistRemove takes a title off the list; one that is not on it is not an error.
func (s *Store) WatchlistRemove(ctx context.Context, kind string, tmdbID int) error {
	if _, err := s.q().ExecContext(ctx, `DELETE FROM watchlist WHERE kind = ? AND tmdb_id = ?`, kind, tmdbID); err != nil {
		return fmt.Errorf("remove from watchlist: %w", err)
	}
	return nil
}

// Watchlist returns the list, the latest added first.
func (s *Store) Watchlist(ctx context.Context) ([]WatchItem, error) {
	rows, err := s.q().QueryContext(ctx, `SELECT kind, tmdb_id, title, year, poster_path, added_at FROM watchlist ORDER BY added_at DESC, rowid DESC`)
	if err != nil {
		return nil, fmt.Errorf("list watchlist: %w", err)
	}
	defer rows.Close()
	var out []WatchItem
	for rows.Next() {
		var it WatchItem
		var at int64
		if err := rows.Scan(&it.Kind, &it.TMDBID, &it.Title, &it.Year, &it.PosterPath, &at); err != nil {
			return nil, fmt.Errorf("list watchlist: %w", err)
		}
		it.AddedAt = fromUnix(at)
		out = append(out, it)
	}
	return out, rows.Err()
}
