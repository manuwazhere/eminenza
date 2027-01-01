package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// ScheduleState is whether the scheduler still searches an entry.
type ScheduleState string

const (
	ScheduleActive    ScheduleState = "scheduled"
	ScheduleSuspended ScheduleState = "suspended" // gave up: only a search by hand restarts it
)

// ScheduleKind is where a schedule row comes from (D48).
type ScheduleKind string

const (
	ScheduleItem    ScheduleKind = "item"    // an item of a request: the scheduler makes and searches it
	ScheduleLibrary ScheduleKind = "library" // a library entry searched again for a better release: the scheduler leaves it alone
)

// Schedule is when the scheduler searches an item of a request again. Zero
// times in AirAt (unknown release date) and LastAt (never searched) are
// stored as 0.
type Schedule struct {
	RequestID  int64
	Season     int
	Episode    int
	AirAt      time.Time
	AnchorAt   time.Time
	LastAt     time.Time
	NextAt     time.Time
	Attempts   int // searches that worked
	Failures   int // searches in a row that could not be done
	State      ScheduleState
	LastResult string
	LastNote   string
	Kind       ScheduleKind // empty is ScheduleItem when saved
}

const scheduleColumns = `request_id, season, episode, air_at, anchor_at, last_at, next_at, attempts, failures, state, last_result, last_note, kind`

func optUnix(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.Unix()
}

func optTime(n int64) time.Time {
	if n == 0 {
		return time.Time{}
	}
	return fromUnix(n)
}

func scanSchedule(row interface{ Scan(...any) error }) (Schedule, error) {
	var sc Schedule
	var air, anchor, last, next int64
	err := row.Scan(&sc.RequestID, &sc.Season, &sc.Episode, &air, &anchor, &last, &next, &sc.Attempts, &sc.Failures, &sc.State, &sc.LastResult, &sc.LastNote, &sc.Kind)
	sc.AirAt, sc.AnchorAt, sc.LastAt, sc.NextAt = optTime(air), fromUnix(anchor), optTime(last), fromUnix(next)
	return sc, err
}

// SaveSchedule stores sc, replacing the row of the same item.
func (s *Store) SaveSchedule(ctx context.Context, sc Schedule) error {
	if sc.State == "" {
		sc.State = ScheduleActive
	}
	if sc.Kind == "" {
		sc.Kind = ScheduleItem
	}
	_, err := s.q().ExecContext(ctx, `INSERT INTO search_schedule (`+scheduleColumns+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (request_id, season, episode) DO UPDATE SET air_at = excluded.air_at, anchor_at = excluded.anchor_at,
			last_at = excluded.last_at, next_at = excluded.next_at, attempts = excluded.attempts, failures = excluded.failures, state = excluded.state,
			last_result = excluded.last_result, last_note = excluded.last_note, kind = excluded.kind`,
		sc.RequestID, sc.Season, sc.Episode, optUnix(sc.AirAt), sc.AnchorAt.Unix(), optUnix(sc.LastAt), sc.NextAt.Unix(),
		sc.Attempts, sc.Failures, sc.State, sc.LastResult, sc.LastNote, sc.Kind)
	if err != nil {
		return fmt.Errorf("save schedule %d/%d/%d: %w", sc.RequestID, sc.Season, sc.Episode, err)
	}
	return nil
}

// Schedule returns the schedule of an item, or ErrNotFound.
func (s *Store) Schedule(ctx context.Context, requestID int64, season, episode int) (Schedule, error) {
	sc, err := scanSchedule(s.q().QueryRowContext(ctx, `SELECT `+scheduleColumns+` FROM search_schedule WHERE request_id = ? AND season = ? AND episode = ?`,
		requestID, season, episode))
	if errors.Is(err, sql.ErrNoRows) {
		return Schedule{}, fmt.Errorf("schedule %d/%d/%d: %w", requestID, season, episode, ErrNotFound)
	}
	if err != nil {
		return Schedule{}, fmt.Errorf("get schedule %d/%d/%d: %w", requestID, season, episode, err)
	}
	return sc, nil
}

// Schedules returns the schedules of a request ordered by season and
// episode, or of every request when requestID is 0.
func (s *Store) Schedules(ctx context.Context, requestID int64) ([]Schedule, error) {
	return s.querySchedules(ctx, `SELECT `+scheduleColumns+` FROM search_schedule WHERE (? = 0 OR request_id = ?) ORDER BY request_id, season, episode`, requestID, requestID)
}

func (s *Store) querySchedules(ctx context.Context, query string, args ...any) ([]Schedule, error) {
	rows, err := s.q().QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list schedules: %w", err)
	}
	defer rows.Close()
	var out []Schedule
	for rows.Next() {
		sc, err := scanSchedule(rows)
		if err != nil {
			return nil, fmt.Errorf("list schedules: %w", err)
		}
		out = append(out, sc)
	}
	return out, rows.Err()
}

// DeleteSchedule removes the schedule of an item, if there is one.
func (s *Store) DeleteSchedule(ctx context.Context, requestID int64, season, episode int) error {
	if _, err := s.q().ExecContext(ctx, `DELETE FROM search_schedule WHERE request_id = ? AND season = ? AND episode = ?`, requestID, season, episode); err != nil {
		return fmt.Errorf("delete schedule %d/%d/%d: %w", requestID, season, episode, err)
	}
	return nil
}

// DeleteSeasonSchedule removes the schedules of a season of a request: its
// pack and all its episodes.
func (s *Store) DeleteSeasonSchedule(ctx context.Context, requestID int64, season int) error {
	if _, err := s.q().ExecContext(ctx, `DELETE FROM search_schedule WHERE request_id = ? AND season = ?`, requestID, season); err != nil {
		return fmt.Errorf("delete schedule of season %d of request %d: %w", season, requestID, err)
	}
	return nil
}

// DueAgain makes due now, as new, the searches of a request that which picks,
// given up or not; never those of what is in the library.
func (s *Store) DueAgain(ctx context.Context, requestID int64, now time.Time, which func(Schedule) bool) error {
	rows, err := s.Schedules(ctx, requestID)
	if err != nil {
		return err
	}
	for _, sc := range rows {
		if sc.Kind == ScheduleLibrary || !which(sc) {
			continue
		}
		sc.State, sc.AnchorAt, sc.NextAt, sc.LastResult, sc.LastNote = ScheduleActive, now, now, "", ""
		if err := s.SaveSchedule(ctx, sc); err != nil {
			return err
		}
	}
	return nil
}
