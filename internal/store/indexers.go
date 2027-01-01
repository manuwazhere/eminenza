package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// Solver modes of an indexer.
const (
	SolverAuto   = "auto"   // the solver only when the site answers with a challenge
	SolverAlways = "always" // every request through the solver
	SolverNever  = "never"  // never: a challenge is an error
)

// Indexer is an indexer of the embedded engine of definitions.
type Indexer struct {
	ID       int64
	DefID    string // id of the definition
	Origin   string // "catalog" or "local"
	Schema   int    // schema of the definition (11)
	DefSHA   string // git blob hash of DefYAML
	DefYAML  []byte // the definition confirmed, whole
	Name     string
	BaseURL  string            // "" is the first of the links of the definition
	Settings map[string]string // values of the settings of the definition by name
	Enabled  bool
	Solver   string        // SolverAuto, SolverAlways, SolverNever
	Timeout  time.Duration // each request; 0 is INDEXER_TIMEOUT
	AddedAt  time.Time

	// How the last search went; LastAt zero when there was none.
	LastAt    time.Time
	LastOK    bool
	LastCount int
	LastError string
}

// ErrIndexerExists is an indexer added twice from the same definition.
var ErrIndexerExists = errors.New("indexer già aggiunto con questa definizione")

// ErrNoIndexer is an indexer that is not in the table.
var ErrNoIndexer = errors.New("indexer non trovato")

// AddIndexer adds an indexer and returns its id.
func (s *Store) AddIndexer(ctx context.Context, ix Indexer) (int64, error) {
	if ix.Solver == "" {
		ix.Solver = SolverAuto
	}
	if ix.Settings == nil {
		ix.Settings = map[string]string{}
	}
	settings, err := json.Marshal(ix.Settings)
	if err != nil {
		return 0, fmt.Errorf("add indexer: %w", err)
	}
	if ix.AddedAt.IsZero() {
		ix.AddedAt = time.Now()
	}
	res, err := s.q().ExecContext(ctx, `INSERT INTO indexers (def_id, origin, schema, def_sha, def_yaml, name, base_url, settings, enabled, solver, timeout_s, added_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		ix.DefID, ix.Origin, ix.Schema, ix.DefSHA, ix.DefYAML, ix.Name, ix.BaseURL, string(settings), ix.Enabled, ix.Solver, timeoutSeconds(ix.Timeout), ix.AddedAt.Unix())
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE constraint failed") {
			return 0, fmt.Errorf("add indexer %s: %w", ix.DefID, ErrIndexerExists)
		}
		return 0, fmt.Errorf("add indexer %s: %w", ix.DefID, err)
	}
	return res.LastInsertId()
}

func timeoutSeconds(d time.Duration) any {
	if d <= 0 {
		return nil
	}
	return int64((d + time.Second - 1) / time.Second)
}

const indexerColumns = `id, def_id, origin, schema, def_sha, def_yaml, name, base_url, settings, enabled, solver, timeout_s, added_at, last_at, last_ok, last_count, last_error`

func scanIndexer(sc interface{ Scan(...any) error }) (Indexer, error) {
	var ix Indexer
	var settings string
	var timeout, lastAt, lastOK, lastCount sql.NullInt64
	var lastErr sql.NullString
	var added int64
	if err := sc.Scan(&ix.ID, &ix.DefID, &ix.Origin, &ix.Schema, &ix.DefSHA, &ix.DefYAML, &ix.Name, &ix.BaseURL, &settings, &ix.Enabled, &ix.Solver,
		&timeout, &added, &lastAt, &lastOK, &lastCount, &lastErr); err != nil {
		return Indexer{}, err
	}
	if err := json.Unmarshal([]byte(settings), &ix.Settings); err != nil {
		return Indexer{}, fmt.Errorf("settings of indexer %d: %w", ix.ID, err)
	}
	ix.Timeout = time.Duration(timeout.Int64) * time.Second
	ix.AddedAt = time.Unix(added, 0)
	if lastAt.Valid {
		ix.LastAt = time.Unix(lastAt.Int64, 0)
	}
	ix.LastOK, ix.LastCount, ix.LastError = lastOK.Int64 == 1, int(lastCount.Int64), lastErr.String
	return ix, nil
}

// Indexers returns every indexer, by id.
func (s *Store) Indexers(ctx context.Context) ([]Indexer, error) {
	rows, err := s.q().QueryContext(ctx, `SELECT `+indexerColumns+` FROM indexers ORDER BY id`)
	if err != nil {
		return nil, fmt.Errorf("list indexers: %w", err)
	}
	defer rows.Close()
	var out []Indexer
	for rows.Next() {
		ix, err := scanIndexer(rows)
		if err != nil {
			return nil, fmt.Errorf("list indexers: %w", err)
		}
		out = append(out, ix)
	}
	return out, rows.Err()
}

// FindIndexer returns an indexer by its id, or by the id of its definition.
func (s *Store) FindIndexer(ctx context.Context, key string) (Indexer, error) {
	where, arg := `def_id = ?`, any(key)
	if n, err := strconv.ParseInt(key, 10, 64); err == nil {
		where, arg = `id = ?`, n
	}
	ix, err := scanIndexer(s.q().QueryRowContext(ctx, `SELECT `+indexerColumns+` FROM indexers WHERE `+where, arg))
	if errors.Is(err, sql.ErrNoRows) {
		return Indexer{}, fmt.Errorf("%s: %w", key, ErrNoIndexer)
	}
	if err != nil {
		return Indexer{}, fmt.Errorf("find indexer %s: %w", key, err)
	}
	return ix, nil
}

func (s *Store) updateIndexer(ctx context.Context, id int64, set string, args ...any) error {
	res, err := s.q().ExecContext(ctx, `UPDATE indexers SET `+set+` WHERE id = ?`, append(args, id)...)
	if err != nil {
		return fmt.Errorf("update indexer %d: %w", id, err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("indexer %d: %w", id, ErrNoIndexer)
	}
	return nil
}

// SetIndexerEnabled enables or disables an indexer.
func (s *Store) SetIndexerEnabled(ctx context.Context, id int64, on bool) error {
	return s.updateIndexer(ctx, id, `enabled = ?`, on)
}

// SetIndexerTimeout sets the timeout of each request of an indexer; 0 goes
// back to INDEXER_TIMEOUT.
func (s *Store) SetIndexerTimeout(ctx context.Context, id int64, d time.Duration) error {
	return s.updateIndexer(ctx, id, `timeout_s = ?`, timeoutSeconds(d))
}

// SetIndexerSolver sets the solver mode of an indexer.
func (s *Store) SetIndexerSolver(ctx context.Context, id int64, mode string) error {
	switch mode {
	case SolverAuto, SolverAlways, SolverNever:
	default:
		return fmt.Errorf("solver %q: want auto, always or never", mode)
	}
	return s.updateIndexer(ctx, id, `solver = ?`, mode)
}

// SetIndexerSettings replaces the values of the settings of an indexer.
func (s *Store) SetIndexerSettings(ctx context.Context, id int64, settings map[string]string) error {
	if settings == nil {
		settings = map[string]string{}
	}
	b, err := json.Marshal(settings)
	if err != nil {
		return fmt.Errorf("settings of indexer %d: %w", id, err)
	}
	return s.updateIndexer(ctx, id, `settings = ?`, string(b))
}

// RecordIndexerSearch keeps how the last search of an indexer went.
func (s *Store) RecordIndexerSearch(ctx context.Context, id int64, at time.Time, ok bool, count int, errText string) error {
	var e any
	if errText != "" {
		e = errText
	}
	return s.updateIndexer(ctx, id, `last_at = ?, last_ok = ?, last_count = ?, last_error = ?`, at.Unix(), ok, count, e)
}

// SolverCookies are the cookies and the user agent a solver got for a host.
type SolverCookies struct {
	Cookies   []*http.Cookie
	UserAgent string
	SolvedAt  time.Time
	// Solver tells which solver they came from (a mark, not its address); ""
	// for those of a login, for those saved up to 0.9.6 and with no cookie.
	Solver string
}

type storedCookie struct {
	Name  string `json:"name"`
	Value string `json:"value"`
	// Solver is SolverCookies.Solver, the same in every cookie of a row: a
	// version that does not know it reads the rest.
	Solver string `json:"solver,omitempty"`
}

// IndexerCookies returns what the solver got for each host of an indexer.
func (s *Store) IndexerCookies(ctx context.Context, id int64) (map[string]SolverCookies, error) {
	rows, err := s.q().QueryContext(ctx, `SELECT host, cookies, user_agent, solved_at FROM indexer_cookies WHERE indexer_id = ?`, id)
	if err != nil {
		return nil, fmt.Errorf("indexer cookies: %w", err)
	}
	defer rows.Close()
	out := map[string]SolverCookies{}
	for rows.Next() {
		var host, raw, ua string
		var at int64
		if err := rows.Scan(&host, &raw, &ua, &at); err != nil {
			return nil, fmt.Errorf("indexer cookies: %w", err)
		}
		var cs []storedCookie
		if err := json.Unmarshal([]byte(raw), &cs); err != nil {
			return nil, fmt.Errorf("indexer cookies of %s: %w", host, err)
		}
		sc := SolverCookies{UserAgent: ua, SolvedAt: time.Unix(at, 0)}
		for _, c := range cs {
			sc.Cookies = append(sc.Cookies, &http.Cookie{Name: c.Name, Value: c.Value})
			sc.Solver = c.Solver
		}
		out[host] = sc
	}
	return out, rows.Err()
}

// SaveIndexerCookies keeps what the solver got for a host of an indexer, in
// place of what was there.
func (s *Store) SaveIndexerCookies(ctx context.Context, id int64, host string, c SolverCookies) error {
	cs := make([]storedCookie, 0, len(c.Cookies))
	for _, k := range c.Cookies {
		cs = append(cs, storedCookie{Name: k.Name, Value: k.Value, Solver: c.Solver})
	}
	raw, err := json.Marshal(cs)
	if err != nil {
		return err
	}
	if _, err := s.q().ExecContext(ctx, `INSERT INTO indexer_cookies (indexer_id, host, cookies, user_agent, solved_at) VALUES (?, ?, ?, ?, ?)
		ON CONFLICT (indexer_id, host) DO UPDATE SET cookies = excluded.cookies, user_agent = excluded.user_agent, solved_at = excluded.solved_at`,
		id, host, string(raw), c.UserAgent, c.SolvedAt.Unix()); err != nil {
		return fmt.Errorf("save indexer cookies: %w", err)
	}
	return nil
}

// DeleteIndexerCookies forgets what the solver got for a host of an indexer
// (a challenge came back).
func (s *Store) DeleteIndexerCookies(ctx context.Context, id int64, host string) error {
	if _, err := s.q().ExecContext(ctx, `DELETE FROM indexer_cookies WHERE indexer_id = ? AND host = ?`, id, host); err != nil {
		return fmt.Errorf("delete indexer cookies: %w", err)
	}
	return nil
}

// DeleteIndexer removes an indexer and, with it, the cookies of its solver,
// in one transaction.
func (s *Store) DeleteIndexer(ctx context.Context, id int64) error {
	return s.inTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM indexer_cookies WHERE indexer_id = ?`, id); err != nil {
			return fmt.Errorf("delete indexer %d: %w", id, err)
		}
		res, err := tx.ExecContext(ctx, `DELETE FROM indexers WHERE id = ?`, id)
		if err != nil {
			return fmt.Errorf("delete indexer %d: %w", id, err)
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return fmt.Errorf("indexer %d: %w", id, ErrNoIndexer)
		}
		return nil
	})
}

// ErrDefinitionChanged is a definition replaced since the plan that would
// replace it was shown: nothing is changed, a new plan is needed.
var ErrDefinitionChanged = errors.New("la definizione è cambiata da quando è stata mostrata")

// ReplaceIndexerDefinition puts a new definition in place of the one of an
// indexer, only while the one saved is still fromSHA (the one of the plan
// shown); otherwise nothing changes and the error is ErrDefinitionChanged.
// baseURL is the domain chosen after it (” is the first of the links).
func (s *Store) ReplaceIndexerDefinition(ctx context.Context, id int64, fromSHA, toSHA string, def []byte, name, baseURL string) error {
	res, err := s.q().ExecContext(ctx, `UPDATE indexers SET def_sha = ?, def_yaml = ?, name = ?, base_url = ? WHERE id = ? AND def_sha = ?`,
		toSHA, def, name, baseURL, id, fromSHA)
	if err != nil {
		return fmt.Errorf("replace definition of indexer %d: %w", id, err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		if _, err := s.FindIndexer(ctx, strconv.FormatInt(id, 10)); err != nil {
			return err
		}
		return fmt.Errorf("indexer %d: %w", id, ErrDefinitionChanged)
	}
	return nil
}
