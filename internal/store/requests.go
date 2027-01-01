package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// Request is a movie or a show somebody asked for.
type Request struct {
	ID               int64
	Kind             string // "movie" or "tv"
	TMDBID           int
	Title            string
	OriginalTitle    string
	OriginalLanguage string
	Year             int
	IMDbID           string
	TVDBID           int
	Runtime          int // minutes: the movie, or a typical episode; 0 when unknown
	PosterPath       string
	Followed         bool // shows only: kept up to date by the scheduler
	// SeenSeason: shows only, the highest season the show had when it was
	// followed, or the last one taken on since: a followed show takes on the
	// seasons TMDB lists past it. It never goes down while the show is
	// followed, and is 0 when it is not.
	SeenSeason    int
	TMDBStatus    string    // shows: "Returning Series", "Ended", "Canceled"...; empty until read
	ReleaseDate   time.Time // movie release or show first air date; zero when unknown
	MetaCheckedAt time.Time // when TMDB was last read in full; zero when never
	CompletedAt   time.Time // an ended show with every season sent; zero when not
	CreatedAt     time.Time
	UpdatedAt     time.Time
	// Quality is the one chosen for the title (scoring.Quality1080 and
	// Quality2160), 0 when it follows the settings.
	Quality int
	// ByHand: the person chooses the releases of the title (message 684), the
	// program only searches. Of a new request only: SetByHand changes it.
	ByHand bool
}

// State is where an item of a request stands.
type State string

const (
	StateRequested State = "requested" // waiting for a search
	StateChosen    State = "chosen"    // a release was chosen but not sent
	StateNotFound  State = "not_found" // searched, nothing accepted
	StatePartial   State = "partial"   // a season with some episodes sent, others missing or not aired yet
	StateSent      State = "sent"      // sent to qBittorrent
)

// Item is a movie (season 0, episode 0), a season (episode 0) or an episode
// of a request, with its state.
type Item struct {
	RequestID int64
	Season    int
	Episode   int
	State     State
	Note      string
	UpdatedAt time.Time
}

const requestColumns = `id, kind, tmdb_id, title, original_title, original_language, year, imdb_id, tvdb_id, runtime, poster_path, followed, seen_season, tmdb_status, release_date, meta_checked_at, completed_at, created_at, updated_at, quality, by_hand`

func scanRequest(row interface{ Scan(...any) error }) (Request, error) {
	var r Request
	var created, updated, release, checked, completed int64
	err := row.Scan(&r.ID, &r.Kind, &r.TMDBID, &r.Title, &r.OriginalTitle, &r.OriginalLanguage, &r.Year, &r.IMDbID, &r.TVDBID, &r.Runtime, &r.PosterPath, &r.Followed, &r.SeenSeason,
		&r.TMDBStatus, &release, &checked, &completed, &created, &updated, &r.Quality, &r.ByHand)
	r.CreatedAt, r.UpdatedAt = fromUnix(created), fromUnix(updated)
	r.ReleaseDate, r.MetaCheckedAt, r.CompletedAt = optTime(release), optTime(checked), optTime(completed)
	return r, err
}

// AddRequest stores r (its ID and times are set) with the given items, all
// in the requested state. When a request for the same movie or show exists,
// that one is returned (created is false) with its details refreshed, and
// the items that it does not have yet are added. Followed is only ever
// turned on by asking again, never off, and SeenSeason only ever goes up.
// Quality is of a new request only: SetQuality changes the one of another.
func (s *Store) AddRequest(ctx context.Context, r Request, items []Item) (got Request, created bool, err error) {
	err = s.inTx(ctx, func(tx *sql.Tx) error {
		now := s.unix()
		createdAt := now
		if !r.CreatedAt.IsZero() {
			createdAt = r.CreatedAt.Unix()
		}
		err := tx.QueryRowContext(ctx, `SELECT id FROM requests WHERE kind = ? AND tmdb_id = ?`, r.Kind, r.TMDBID).Scan(&r.ID)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			if r.ID, err = insertRequestRow(ctx, tx, r, createdAt, now); err != nil {
				return err
			}
			created = true
		case err != nil:
			return fmt.Errorf("find request: %w", err)
		default:
			if _, err := tx.ExecContext(ctx, `UPDATE requests SET title = ?, original_title = ?, original_language = ?, year = ?, imdb_id = ?, tvdb_id = ?, runtime = ?, poster_path = ?,
				completed_at = CASE WHEN ? AND followed = 0 THEN 0 ELSE completed_at END,
				followed = MAX(followed, ?),
				seen_season = CASE WHEN ? THEN MAX(seen_season, ?) ELSE seen_season END,
				updated_at = ? WHERE id = ?`,
				r.Title, r.OriginalTitle, r.OriginalLanguage, r.Year, r.IMDbID, r.TVDBID, r.Runtime, r.PosterPath, r.Followed, r.Followed,
				r.Followed, r.SeenSeason, now, r.ID); err != nil {
				return fmt.Errorf("update request: %w", err)
			}
		}
		if err := insertItems(ctx, tx, r.ID, items, now); err != nil {
			return err
		}
		got, err = scanRequest(tx.QueryRowContext(ctx, `SELECT `+requestColumns+` FROM requests WHERE id = ?`, r.ID))
		return err
	})
	if err != nil {
		return Request{}, false, fmt.Errorf("add request: %w", err)
	}
	return got, created, nil
}

// SetByHand changes who chooses the releases of a request and nothing else.
func (s *Store) SetByHand(ctx context.Context, id int64, byHand bool) error {
	res, err := s.q().ExecContext(ctx, `UPDATE requests SET by_hand = ?, updated_at = ? WHERE id = ?`, byHand, s.unix(), id)
	if err != nil {
		return fmt.Errorf("set who chooses the releases of request %d: %w", id, err)
	}
	if n, err := res.RowsAffected(); err != nil {
		return fmt.Errorf("set who chooses the releases of request %d: %w", id, err)
	} else if n == 0 {
		return fmt.Errorf("request %d: %w", id, ErrNotFound)
	}
	return nil
}

// SetQuality changes the quality of a request and nothing else: it counts from
// the next choice, and nothing there is searched or replaced for it.
func (s *Store) SetQuality(ctx context.Context, id int64, quality int) error {
	res, err := s.q().ExecContext(ctx, `UPDATE requests SET quality = ?, updated_at = ? WHERE id = ?`, quality, s.unix(), id)
	if err != nil {
		return fmt.Errorf("set the quality of request %d: %w", id, err)
	}
	if n, err := res.RowsAffected(); err != nil {
		return fmt.Errorf("set the quality of request %d: %w", id, err)
	} else if n == 0 {
		return fmt.Errorf("request %d: %w", id, ErrNotFound)
	}
	return nil
}

// insertRequestRow inserts the row of a new request and returns its ID.
func insertRequestRow(ctx context.Context, q execer, r Request, createdAt, now int64) (int64, error) {
	if !r.Followed {
		r.SeenSeason = 0 // a show not followed has seen nothing
	}
	res, err := q.ExecContext(ctx, `INSERT INTO requests (kind, tmdb_id, title, original_title, original_language, year, imdb_id, tvdb_id, runtime, poster_path, followed, seen_season, release_date, created_at, updated_at, quality, by_hand)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		r.Kind, r.TMDBID, r.Title, r.OriginalTitle, r.OriginalLanguage, r.Year, r.IMDbID, r.TVDBID, r.Runtime, r.PosterPath, r.Followed, r.SeenSeason, optUnix(r.ReleaseDate), createdAt, now, r.Quality, r.ByHand)
	if err != nil {
		return 0, fmt.Errorf("insert request: %w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, fmt.Errorf("insert request: %w", err)
	}
	return id, nil
}

// insertItems adds the items of a request, all requested, those it has already left alone.
func insertItems(ctx context.Context, q execer, id int64, items []Item, now int64) error {
	for _, it := range items {
		if _, err := q.ExecContext(ctx, `INSERT OR IGNORE INTO request_items (request_id, season, episode, state, note, updated_at) VALUES (?, ?, ?, ?, '', ?)`,
			id, it.Season, it.Episode, StateRequested, now); err != nil {
			return fmt.Errorf("insert item: %w", err)
		}
	}
	return nil
}

// AddNewRequest stores a request that does not exist yet, with its items,
// in the transaction of Tx (the only place AddRequest cannot be used: it
// begins a transaction of its own). It does what AddRequest does for a new
// request and nothing else; ErrDuplicate when the movie or show has a
// request already, which it leaves as it is.
func (s *Store) AddNewRequest(ctx context.Context, r Request, items []Item) (Request, error) {
	if s.tx == nil {
		return Request{}, errors.New("add new request: not in a transaction")
	}
	var id int64
	err := s.tx.QueryRowContext(ctx, `SELECT id FROM requests WHERE kind = ? AND tmdb_id = ?`, r.Kind, r.TMDBID).Scan(&id)
	switch {
	case err == nil:
		return Request{}, fmt.Errorf("add new request: %w", ErrDuplicate)
	case !errors.Is(err, sql.ErrNoRows):
		return Request{}, fmt.Errorf("find request: %w", err)
	}
	now := s.unix()
	createdAt := now
	if !r.CreatedAt.IsZero() {
		createdAt = r.CreatedAt.Unix()
	}
	if id, err = insertRequestRow(ctx, s.tx, r, createdAt, now); err != nil {
		return Request{}, err
	}
	if err := insertItems(ctx, s.tx, id, items, now); err != nil {
		return Request{}, err
	}
	got, err := scanRequest(s.tx.QueryRowContext(ctx, `SELECT `+requestColumns+` FROM requests WHERE id = ?`, id))
	if err != nil {
		return Request{}, fmt.Errorf("get request %d: %w", id, err)
	}
	return got, nil
}

// AddItems adds items (all requested) to a request that exists, those it
// has already left alone, and touches the request. ErrNotFound when the
// request is gone. It is for the transaction of Tx, where a season is added
// together with something else (a torrent linked to it).
func (s *Store) AddItems(ctx context.Context, requestID int64, items []Item) error {
	if s.tx == nil {
		return errors.New("add items: not in a transaction")
	}
	res, err := s.tx.ExecContext(ctx, `UPDATE requests SET updated_at = ? WHERE id = ?`, s.unix(), requestID)
	if err != nil {
		return fmt.Errorf("touch request %d: %w", requestID, err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return insertItems(ctx, s.tx, requestID, items, s.unix())
}

// Request returns the request with the given ID, or ErrNotFound.
func (s *Store) Request(ctx context.Context, id int64) (Request, error) {
	r, err := scanRequest(s.q().QueryRowContext(ctx, `SELECT `+requestColumns+` FROM requests WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return Request{}, fmt.Errorf("request %d: %w", id, ErrNotFound)
	}
	if err != nil {
		return Request{}, fmt.Errorf("get request %d: %w", id, err)
	}
	return r, nil
}

// RequestByTMDB returns the request for a movie or show, or ErrNotFound.
func (s *Store) RequestByTMDB(ctx context.Context, kind string, tmdbID int) (Request, error) {
	r, err := scanRequest(s.q().QueryRowContext(ctx, `SELECT `+requestColumns+` FROM requests WHERE kind = ? AND tmdb_id = ?`, kind, tmdbID))
	if errors.Is(err, sql.ErrNoRows) {
		return Request{}, ErrNotFound
	}
	if err != nil {
		return Request{}, fmt.Errorf("get request by tmdb id: %w", err)
	}
	return r, nil
}

// Requests returns every request, the newest first.
func (s *Store) Requests(ctx context.Context) ([]Request, error) {
	rows, err := s.q().QueryContext(ctx, `SELECT `+requestColumns+` FROM requests ORDER BY id DESC`)
	if err != nil {
		return nil, fmt.Errorf("list requests: %w", err)
	}
	defer rows.Close()
	var out []Request
	for rows.Next() {
		r, err := scanRequest(rows)
		if err != nil {
			return nil, fmt.Errorf("list requests: %w", err)
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// Items returns the items of a request ordered by season and episode.
func (s *Store) Items(ctx context.Context, requestID int64) ([]Item, error) {
	out, err := s.queryItems(ctx, `SELECT request_id, season, episode, state, note, updated_at FROM request_items WHERE request_id = ? ORDER BY season, episode`, requestID)
	if err != nil {
		return nil, fmt.Errorf("list items of request %d: %w", requestID, err)
	}
	return out, nil
}

func (s *Store) queryItems(ctx context.Context, query string, args ...any) ([]Item, error) {
	rows, err := s.q().QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list items: %w", err)
	}
	defer rows.Close()
	var out []Item
	for rows.Next() {
		var it Item
		var updated int64
		if err := rows.Scan(&it.RequestID, &it.Season, &it.Episode, &it.State, &it.Note, &updated); err != nil {
			return nil, fmt.Errorf("list items: %w", err)
		}
		it.UpdatedAt = fromUnix(updated)
		out = append(out, it)
	}
	return out, rows.Err()
}

// SentWithoutGrab returns the items sent, of the requests not completed, that
// no grab holds by its season and episode alone: a grab of more episodes and
// the files imported may still cover them (requests.reopenLost looks). Those of
// a season whose episodes are known are not among them: each season with
// something sent, of a request completed too, is one item of episode 0 with no
// state and the time of the last one written. A request with a replacement in
// the library under way has none.
func (s *Store) SentWithoutGrab(ctx context.Context) ([]Item, error) {
	return s.queryItems(ctx, `SELECT * FROM (SELECT i.request_id, i.season, i.episode, i.state, i.note, i.updated_at
		FROM request_items i JOIN requests r ON r.id = i.request_id
		WHERE i.state = ? AND r.completed_at = 0
		AND NOT EXISTS (SELECT 1 FROM grabs g WHERE g.request_id = i.request_id AND g.season = i.season AND g.state <> ?
			AND (i.episode = 0 OR g.episode = i.episode OR (g.episode = 0 AND g.state NOT IN (?, ?))))
		AND NOT EXISTS (SELECT 1 FROM episodes e WHERE i.season > 0 AND e.request_id = i.request_id AND e.season = i.season
			AND e.episode > 0 AND i.episode IN (0, e.episode))
		UNION ALL SELECT request_id, season, 0, '', '', MAX(updated_at)
		FROM request_items WHERE season > 0 GROUP BY request_id, season HAVING SUM(state = ?) > 0) i
		WHERE NOT EXISTS (SELECT 1 FROM grabs g WHERE g.request_id = i.request_id AND g.remove_pending = 1)
		AND NOT EXISTS (SELECT 1 FROM library_swaps w WHERE w.request_id = i.request_id)
		AND NOT EXISTS (SELECT 1 FROM library_replacements p WHERE p.request_id = i.request_id)
		ORDER BY i.request_id, i.season, i.episode`, StateSent, GrabReplaced, GrabHeld, GrabPartial, StateSent)
}

// SetItem sets the state and note of an item, adding the item when it does
// not exist (an episode of a season downloaded episode by episode).
func (s *Store) SetItem(ctx context.Context, requestID int64, season, episode int, state State, note string) error {
	now := s.unix()
	_, err := s.q().ExecContext(ctx, `INSERT INTO request_items (request_id, season, episode, state, note, updated_at) VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT (request_id, season, episode) DO UPDATE SET state = excluded.state, note = excluded.note, updated_at = excluded.updated_at`,
		requestID, season, episode, state, note, now)
	if err != nil {
		return fmt.Errorf("set item %d/%d/%d: %w", requestID, season, episode, err)
	}
	return nil
}

// DropUnsentEpisodes removes the items of the episodes of a season that are
// not sent (not found, chosen, requested...): a pack of the season was sent,
// and covers them. The episodes sent stay.
func (s *Store) DropUnsentEpisodes(ctx context.Context, requestID int64, season int) error {
	_, err := s.q().ExecContext(ctx, `DELETE FROM request_items WHERE request_id = ? AND season = ? AND episode > 0 AND state <> ?`,
		requestID, season, StateSent)
	if err != nil {
		return fmt.Errorf("drop the episodes not sent of %d/%d: %w", requestID, season, err)
	}
	return nil
}

// SetFollowing turns the following of a request on or off (block 1b). Turned
// on, the request is reopened if it was completed (the episodes that aired
// since are wanted too) and SeenSeason goes up to seen, never down; turned
// off, SeenSeason goes back to 0, so that following it again later takes on
// the seasons listed then, not those of today. Whether the request is a show
// is checked by the caller.
func (s *Store) SetFollowing(ctx context.Context, id int64, followed bool, seen int) error {
	res, err := s.q().ExecContext(ctx, `UPDATE requests SET followed = ?,
		completed_at = CASE WHEN ? THEN 0 ELSE completed_at END,
		seen_season = CASE WHEN ? THEN MAX(seen_season, ?) ELSE 0 END, updated_at = ? WHERE id = ?`,
		followed, followed, followed, seen, s.unix(), id)
	if err != nil {
		return fmt.Errorf("set following on request %d: %w", id, err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("request %d: %w", id, ErrNotFound)
	}
	return nil
}

// RaiseSeen raises SeenSeason of a followed request to n (a season taken
// on); it never lowers it, and leaves a request that is not followed as it is.
func (s *Store) RaiseSeen(ctx context.Context, id int64, n int) error {
	res, err := s.q().ExecContext(ctx, `UPDATE requests SET seen_season = CASE WHEN followed = 1 THEN MAX(seen_season, ?) ELSE seen_season END, updated_at = ? WHERE id = ?`, n, s.unix(), id)
	if err != nil {
		return fmt.Errorf("raise seen season of request %d to %d: %w", id, n, err)
	}
	if c, _ := res.RowsAffected(); c == 0 {
		return fmt.Errorf("request %d: %w", id, ErrNotFound)
	}
	return nil
}

// DeleteSeason removes one season of a request: its items, its episodes and
// its reading from TMDB, its saved searches and schedule, its grabs and its
// imports, and the matching of a torrent that no other download uses. The request and its other seasons stay, and so do its events (the
// history) and its discarded releases (a release discarded stays so).
// ErrNotFound when the request has no item of that season.
func (s *Store) DeleteSeason(ctx context.Context, requestID int64, season int) error {
	if season <= 0 {
		return fmt.Errorf("delete season %d of request %d: not a season", season, requestID)
	}
	res, err := s.q().ExecContext(ctx, `DELETE FROM request_items WHERE request_id = ? AND season = ?`, requestID, season)
	if err != nil {
		return fmt.Errorf("delete season %d of request %d: %w", season, requestID, err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("season %d of request %d: %w", season, requestID, ErrNotFound)
	}
	return s.forgetMapsOf(ctx, requestID, func() error {
		for _, table := range []string{"episodes", "seasons", "found_releases", "search_schedule", "imports", "grabs"} {
			if _, err := s.q().ExecContext(ctx, `DELETE FROM `+table+` WHERE request_id = ? AND season = ?`, requestID, season); err != nil {
				return fmt.Errorf("delete season %d of request %d from %s: %w", season, requestID, table, err)
			}
		}
		return nil
	}, `request_id = ? AND season = ?`, requestID, season)
}

// DeleteSpecial removes the rows of one special (an episode of season 0 of a
// show): its item, its saved searches and schedule row, and the grabs and
// imports given (rows of season 0 of the request; the ones a torrent or a file
// shared with another special keep are not given). The episode row of the
// saved season 0 and everything of the other specials and seasons stay, and
// so do the request and its events. Call it inside a transaction with the
// others of a delete.
func (s *Store) DeleteSpecial(ctx context.Context, requestID int64, episode int, grabIDs, importIDs []int64) error {
	if episode <= 0 {
		return fmt.Errorf("delete special %d of request %d: not a special", episode, requestID)
	}
	for _, table := range []string{"request_items", "found_releases", "search_schedule"} {
		if _, err := s.q().ExecContext(ctx, `DELETE FROM `+table+` WHERE request_id = ? AND season = 0 AND episode = ?`, requestID, episode); err != nil {
			return fmt.Errorf("delete special %d of request %d from %s: %w", episode, requestID, table, err)
		}
	}
	// In a fixed order, as DeleteSeason: the imports, then the grabs.
	for _, part := range []struct {
		table string
		ids   []int64
	}{{"imports", importIDs}, {"grabs", grabIDs}} {
		for _, id := range part.ids {
			if _, err := s.q().ExecContext(ctx, `DELETE FROM `+part.table+` WHERE id = ? AND request_id = ? AND season = 0`, id, requestID); err != nil {
				return fmt.Errorf("delete special %d of request %d from %s: %w", episode, requestID, part.table, err)
			}
		}
	}
	return nil
}

// DeleteRequest removes a request with everything that belongs to it.
func (s *Store) DeleteRequest(ctx context.Context, id int64) error {
	res, err := s.q().ExecContext(ctx, `DELETE FROM requests WHERE id = ?`, id)
	if err != nil {
		return fmt.Errorf("delete request %d: %w", id, err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("request %d: %w", id, ErrNotFound)
	}
	return nil
}
