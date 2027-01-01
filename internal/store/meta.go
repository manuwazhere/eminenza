package store

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"time"
)

// Episode is an episode of a season of a show asked for.
type Episode struct {
	RequestID int64
	Season    int
	Episode   int
	AirDate   time.Time // zero when unknown or not scheduled
	Runtime   int       // minutes, 0 when unknown
	// Title is the Italian title on TMDB. Original is the one in the language
	// of the show ("" also when that is Italian), read apart (SetTitles):
	// TitlesRead is false until then.
	Title, Original string
	TitlesRead      bool
}

// Season is a season of a show asked for, as last read from TMDB.
type Season struct {
	RequestID   int64
	Season      int
	AirDate     time.Time
	RefreshedAt time.Time
}

// SetMeta saves what TMDB says about a request: the status of a show, the
// release date (left as it was when zero) and the time the metadata was read
// in full (left as it was when zero).
func (s *Store) SetMeta(ctx context.Context, id int64, status string, release, checked time.Time) error {
	res, err := s.q().ExecContext(ctx, `UPDATE requests SET tmdb_status = ?,
		release_date = CASE WHEN ? > 0 THEN ? ELSE release_date END,
		meta_checked_at = CASE WHEN ? > 0 THEN ? ELSE meta_checked_at END WHERE id = ?`,
		status, optUnix(release), optUnix(release), optUnix(checked), optUnix(checked), id)
	if err != nil {
		return fmt.Errorf("set metadata of request %d: %w", id, err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("request %d: %w", id, ErrNotFound)
	}
	return nil
}

// SetCompleted marks a request completed at the given time, or open again
// when the time is zero.
func (s *Store) SetCompleted(ctx context.Context, id int64, at time.Time) error {
	res, err := s.q().ExecContext(ctx, `UPDATE requests SET completed_at = ? WHERE id = ?`, optUnix(at), id)
	if err != nil {
		return fmt.Errorf("set completed on request %d: %w", id, err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("request %d: %w", id, ErrNotFound)
	}
	return nil
}

// ReplaceSeason replaces a season and all its episodes in one transaction:
// readers see the old season or the new one, never a mix. An episode keeps the
// titles it had when eps does not give them; the original one is to be read
// again when the Italian one is not the same any more, for the two change
// together (an episode gets its title).
func (s *Store) ReplaceSeason(ctx context.Context, requestID int64, season int, airDate time.Time, eps []Episode, refreshed time.Time) error {
	save := func(tx *sql.Tx) error {
		had, err := listEpisodes(ctx, tx, `WHERE request_id = ? AND season = ?`, requestID, season)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM episodes WHERE request_id = ? AND season = ?`, requestID, season); err != nil {
			return fmt.Errorf("clear episodes of season %d: %w", season, err)
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO seasons (request_id, season, air_date, refreshed_at) VALUES (?, ?, ?, ?)
			ON CONFLICT (request_id, season) DO UPDATE SET air_date = excluded.air_date, refreshed_at = excluded.refreshed_at`,
			requestID, season, optUnix(airDate), refreshed.Unix()); err != nil {
			return fmt.Errorf("save season %d: %w", season, err)
		}
		for _, e := range eps {
			if i := slices.IndexFunc(had, func(o Episode) bool { return o.Episode == e.Episode }); i >= 0 && !e.TitlesRead {
				if e.Title == "" || e.Title == had[i].Title {
					e.Title, e.Original, e.TitlesRead = had[i].Title, had[i].Original, had[i].TitlesRead
				}
			}
			if _, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO episodes (request_id, season, episode, air_date, runtime, title, original_title) VALUES (?, ?, ?, ?, ?, ?, ?)`,
				requestID, season, e.Episode, optUnix(e.AirDate), e.Runtime, e.Title, sql.NullString{String: e.Original, Valid: e.TitlesRead}); err != nil {
				return fmt.Errorf("save episode %d of season %d: %w", e.Episode, season, err)
			}
		}
		return nil
	}
	if s.tx != nil {
		return save(s.tx) // inside the transaction of Tx: together with what it writes
	}
	return s.inTx(ctx, save)
}

// Seasons returns the seasons saved for a request, in order.
func (s *Store) Seasons(ctx context.Context, requestID int64) ([]Season, error) {
	rows, err := s.q().QueryContext(ctx, `SELECT request_id, season, air_date, refreshed_at FROM seasons WHERE request_id = ? ORDER BY season`, requestID)
	if err != nil {
		return nil, fmt.Errorf("list seasons of request %d: %w", requestID, err)
	}
	defer rows.Close()
	var out []Season
	for rows.Next() {
		var sn Season
		var air, refreshed int64
		if err := rows.Scan(&sn.RequestID, &sn.Season, &air, &refreshed); err != nil {
			return nil, fmt.Errorf("list seasons of request %d: %w", requestID, err)
		}
		sn.AirDate, sn.RefreshedAt = optTime(air), fromUnix(refreshed)
		out = append(out, sn)
	}
	return out, rows.Err()
}

// Episodes returns the episodes saved for a request, by season and number.
func (s *Store) Episodes(ctx context.Context, requestID int64) ([]Episode, error) {
	eps, err := listEpisodes(ctx, s.q(), `WHERE request_id = ?`, requestID)
	if err != nil {
		return nil, fmt.Errorf("list episodes of request %d: %w", requestID, err)
	}
	return eps, nil
}

func listEpisodes(ctx context.Context, q interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}, where string, args ...any) ([]Episode, error) {
	rows, err := q.QueryContext(ctx, `SELECT request_id, season, episode, air_date, runtime, title, original_title FROM episodes `+where+` ORDER BY season, episode`, args...)
	if err != nil {
		return nil, fmt.Errorf("read the episodes: %w", err)
	}
	defer rows.Close()
	var out []Episode
	for rows.Next() {
		var e Episode
		var air int64
		var original sql.NullString
		if err := rows.Scan(&e.RequestID, &e.Season, &e.Episode, &air, &e.Runtime, &e.Title, &original); err != nil {
			return nil, fmt.Errorf("read the episodes: %w", err)
		}
		e.AirDate, e.Original, e.TitlesRead = optTime(air), original.String, original.Valid
		out = append(out, e)
	}
	return out, rows.Err()
}

// SeasonsToTitle are the saved seasons with an episode whose titles are still
// to be read, the newest requests first.
func (s *Store) SeasonsToTitle(ctx context.Context) ([]Season, error) {
	rows, err := s.q().QueryContext(ctx, `SELECT DISTINCT request_id, season FROM episodes WHERE original_title IS NULL ORDER BY request_id DESC, season`)
	if err != nil {
		return nil, fmt.Errorf("list the seasons without titles: %w", err)
	}
	defer rows.Close()
	var out []Season
	for rows.Next() {
		var sn Season
		if err := rows.Scan(&sn.RequestID, &sn.Season); err != nil {
			return nil, fmt.Errorf("list the seasons without titles: %w", err)
		}
		out = append(out, sn)
	}
	return out, rows.Err()
}

// SetTitles saves the titles of a season as read: Italian and original, by
// episode. One that is not among them has none.
func (s *Store) SetTitles(ctx context.Context, requestID int64, season int, titles map[int][2]string) error {
	return s.Tx(ctx, func(tx *Store) error {
		eps, err := listEpisodes(ctx, tx.q(), `WHERE request_id = ? AND season = ?`, requestID, season)
		if err != nil {
			return err
		}
		for _, e := range eps {
			t := titles[e.Episode]
			if _, err := tx.q().ExecContext(ctx, `UPDATE episodes SET title = ?, original_title = ? WHERE request_id = ? AND season = ? AND episode = ?`,
				t[0], t[1], requestID, season, e.Episode); err != nil {
				return fmt.Errorf("save the titles of season %d of request %d: %w", season, requestID, err)
			}
		}
		return nil
	})
}
