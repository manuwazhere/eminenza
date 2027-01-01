// Package store keeps requests, search results and grabs in SQLite.
package store

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/manuwazhere/eminenza/internal/keylock"
	"github.com/manuwazhere/eminenza/internal/runs"
	_ "modernc.org/sqlite" // pure-Go driver, no CGO
)

//go:embed migrations/*.sql
var migrations embed.FS

// Store is the application database. It is safe for concurrent use.
type Store struct {
	db    *sql.DB
	tx    *sql.Tx // set on the Store that Tx passes to its function
	now   func() time.Time
	locks *keylock.Locks
	runs  *runs.Set
	path  string

	// migratedFrom and migratedTo are the schema versions before and after
	// the migrations this process applied in Open (equal when none).
	migratedFrom, migratedTo int
}

// Path is the file of the database, as given to Open.
func (s *Store) Path() string { return s.path }

// RequestLocks are the locks of the requests, one per request ID, shared by
// everything in the process that uses this store: the monitor, the
// searches, the adoptions, the deletions. They hold nothing across
// processes: there the transactions do (see NOTES.md, the lock model).
func (s *Store) RequestLocks() *keylock.Locks { return s.locks }

// RequestSearches are the runs of this process that search for a request,
// by request ID, so that a delete can stop them (see NOTES.md). Like the
// locks, they hold nothing across processes.
func (s *Store) RequestSearches() *runs.Set { return s.runs }

// execer is what *sql.DB and *sql.Tx share.
type execer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// q is the transaction when there is one, otherwise the database.
func (s *Store) q() execer {
	if s.tx != nil {
		return s.tx
	}
	return s.db
}

// Tx runs fn in a transaction that takes the write lock when it begins
// (BEGIN IMMEDIATE), so that what fn reads is still true when it writes, even
// when another process (the server and the command line) uses the same
// database. fn gets a Store whose methods run in the transaction; it must not
// call AddRequest or Tx (ReplaceSeason is the one that runs in it). An error from fn rolls everything back.
func (s *Store) Tx(ctx context.Context, fn func(tx *Store) error) error {
	return s.inTx(ctx, func(tx *sql.Tx) error {
		return fn(&Store{db: s.db, tx: tx, now: s.now, locks: s.locks, runs: s.runs, path: s.path})
	})
}

// fileURI is the SQLite URI of the file at path, absolute or relative. The
// characters an URI reads otherwise are escaped: «?» would start the
// parameters and «#» the fragment (both cut the path: another file was
// opened), «%» an escape (another file, or none). Found on 20 November: the
// database of a subtest named «marked#01» was a file outside its folder,
// the same for every run.
func fileURI(path string) string {
	return "file:" + strings.NewReplacer("%", "%25", "?", "%3f", "#", "%23").Replace(path)
}

// private makes the database at path a file of its owner alone, before SQLite
// opens it: it has the key of TMDB and the logins of the indexers, and the
// folder may be one that everybody reads. SQLite gives the WAL and the shared
// memory the mode of the database; those left by a stop are changed too. What
// cannot be done (a file of another user) is told and stops nothing. An existing
// database is never opened here: closing it would let go the locks that another
// connection of this process has on it.
func private(path string) {
	if f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600); err == nil {
		f.Close()
	}
	for _, p := range []string{path, path + "-wal", path + "-shm"} {
		fi, err := os.Stat(p)
		if err != nil || fi.Mode().Perm()&0o077 == 0 {
			continue
		}
		if err := os.Chmod(p, 0o600); err != nil {
			slog.Default().Warn("the database can be read by other users of this machine", "path", p, "err", err)
		}
	}
}

// Open opens the database at path, creating the file, its directory and the
// schema when needed. The file is readable by its owner only. ":memory:" gives a private in-memory database.
func Open(path string) (*Store, error) {
	dsn := path
	if path != ":memory:" {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return nil, fmt.Errorf("create database directory: %w", err)
		}
		private(path)
		dsn = fileURI(path)
	} else {
		dsn = "file::memory:"
	}
	dsn += "?_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)&_txlock=immediate"
	if path != ":memory:" {
		dsn += "&_pragma=journal_mode(WAL)"
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open database: %w", err)
	}
	// One connection: writes are serialised and an in-memory database stays
	// the same database.
	db.SetMaxOpenConns(1)
	s := &Store{db: db, now: time.Now, locks: &keylock.Locks{}, runs: &runs.Set{}, path: path}
	if err := s.migrate(context.Background()); err != nil {
		db.Close()
		return nil, err
	}
	if from, to := s.Migrated(); to > from && path != ":memory:" {
		// A migration is a change of the data that cannot be undone by
		// the binary of before: the log says when it happened.
		slog.Default().Info("database migrated", "from", from, "to", to, "path", path)
	}
	return s, nil
}

// Migrated are the schema versions of the database before and after the
// migrations Open applied in this process: equal when it applied none (the
// database was up to date, or another process migrated it meanwhile).
func (s *Store) Migrated() (from, to int) { return s.migratedFrom, s.migratedTo }

// ErrSchemaBehind is returned by OpenExisting for a database that is not
// there or that this binary would migrate: the commands that open it so do
// not hold the lock of the data folder, and only serve and the commands that
// hold it migrate.
var ErrSchemaBehind = errors.New("database da creare o da aggiornare")

// OpenExisting opens the database at path without creating it and without
// migrating it: a file that is not there, or a schema older than this binary,
// is ErrSchemaBehind; one newer is ErrSchemaNewer, as with Open. It is for
// the commands that run without the lock of the data folder, alongside serve.
func OpenExisting(path string) (*Store, error) {
	behind := func(what string) error {
		return fmt.Errorf("%w: %s; avvia serve, oppure un comando che cambia la cartella dei dati (per esempio request search) con il servizio fermo", ErrSchemaBehind, what)
	}
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		return nil, behind("il database " + path + " non esiste")
	}
	// mode=rw: never create the file, even if it goes between the check
	// above and the open.
	dsn := fileURI(path) + "?mode=rw&_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)&_txlock=immediate"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open database: %w", err)
	}
	db.SetMaxOpenConns(1)
	s := &Store{db: db, now: time.Now, locks: &keylock.Locks{}, runs: &runs.Set{}, path: path}
	current, last, err := s.versions(context.Background())
	if err != nil {
		db.Close()
		if _, serr := os.Stat(path); errors.Is(serr, os.ErrNotExist) {
			return nil, behind("il database " + path + " non esiste")
		}
		return nil, err
	}
	switch {
	case current > last:
		db.Close()
		return nil, schemaNewer(current, last)
	case current < last:
		db.Close()
		return nil, behind(fmt.Sprintf("il database è alla versione %d, questo binario arriva alla %d", current, last))
	}
	return s, nil
}

// Close closes the database.
func (s *Store) Close() error { return s.db.Close() }

// ErrSchemaNewer is returned by Open for a database whose schema a newer
// binary migrated: this one does not know it, and writing to it could
// spoil it.
var ErrSchemaNewer = errors.New("database più nuovo di questo binario")

// migrate applies the migrations not applied yet, in file name order. The
// schema version is PRAGMA user_version. A database at a version past the
// last migration of this binary is refused (ErrSchemaNewer), with nothing
// written. Two processes that open the same database at once (serve and a
// command) both start: each migration is applied in a transaction that
// takes the write lock when it begins, and is skipped there if the other
// applied it meanwhile.
func (s *Store) migrate(ctx context.Context) error {
	current, last, err := s.versions(ctx)
	if err != nil {
		return err
	}
	if current > last {
		return schemaNewer(current, last)
	}
	s.migratedFrom, s.migratedTo = current, current
	names, err := migrationNames()
	if err != nil {
		return err
	}
	for _, name := range names {
		version, _, _ := strings.Cut(name, "_")
		n, err := strconv.Atoi(version)
		if err != nil {
			return fmt.Errorf("migration %s: name must start with a number", name)
		}
		if n <= current {
			continue
		}
		body, err := migrations.ReadFile("migrations/" + name)
		if err != nil {
			return fmt.Errorf("read migration %s: %w", name, err)
		}
		applied, err := s.apply(ctx, n, string(body))
		if err != nil {
			return fmt.Errorf("apply migration %s: %w", name, err)
		}
		if applied {
			s.migratedTo = n
		}
	}
	return nil
}

func schemaNewer(current, last int) error {
	return fmt.Errorf("%w: il database è alla versione %d, questo binario arriva alla %d: usa un binario più recente oppure ripristina il backup fatto prima dell'aggiornamento",
		ErrSchemaNewer, current, last)
}

// migrationNames are the embedded migrations, in file name order.
func migrationNames() ([]string, error) {
	entries, err := migrations.ReadDir("migrations")
	if err != nil {
		return nil, fmt.Errorf("read migrations: %w", err)
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		names = append(names, e.Name())
	}
	sort.Strings(names)
	return names, nil
}

// versions are the schema version of the database and the last one this
// binary knows.
func (s *Store) versions(ctx context.Context) (current, last int, err error) {
	if err := s.q().QueryRowContext(ctx, "PRAGMA user_version").Scan(&current); err != nil {
		return 0, 0, fmt.Errorf("read schema version: %w", err)
	}
	names, err := migrationNames()
	if err != nil {
		return 0, 0, err
	}
	for _, name := range names {
		version, _, _ := strings.Cut(name, "_")
		if n, err := strconv.Atoi(version); err == nil {
			last = max(last, n)
		}
	}
	return current, last, nil
}

// foreignKeysOff is the first line of a migration that must run with foreign
// keys off (rebuilding a table other tables refer to). PRAGMA foreign_keys
// does nothing inside a transaction, so it is set around it.
const foreignKeysOff = "-- foreign_keys=off"

// apply applies one migration in a transaction; applied is false when
// another process applied it meanwhile.
func (s *Store) apply(ctx context.Context, version int, script string) (applied bool, err error) {
	// One connection for the whole migration, so that the pragma and the
	// transaction are on the same one.
	conn, err := s.db.Conn(ctx)
	if err != nil {
		return false, err
	}
	defer conn.Close()
	if strings.HasPrefix(script, foreignKeysOff) {
		if _, err := conn.ExecContext(ctx, "PRAGMA foreign_keys = OFF"); err != nil {
			return false, err
		}
		defer func() {
			if _, e := conn.ExecContext(context.WithoutCancel(ctx), "PRAGMA foreign_keys = ON"); e != nil && err == nil {
				err = e
			}
		}()
	}
	// BEGIN IMMEDIATE (_txlock): the write lock now, so that the version
	// read below stays true until the commit.
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	var current int
	if err := tx.QueryRowContext(ctx, "PRAGMA user_version").Scan(&current); err != nil {
		return false, fmt.Errorf("read schema version: %w", err)
	}
	if current >= version {
		return false, nil // applied by another process meanwhile
	}
	// Load the schema before the script. PRAGMA user_version reads the file
	// header and does not reload the schema this connection keeps in memory,
	// which can be older than the file if another process migrated it; an
	// ALTER TABLE ... DROP COLUMN checks its column while it is prepared,
	// against that schema, and fails with "no such column" on a column that
	// is there. A real read of sqlite_schema brings the schema up to date.
	var objects int
	if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_schema").Scan(&objects); err != nil {
		return false, fmt.Errorf("load schema: %w", err)
	}
	if _, err := tx.ExecContext(ctx, script); err != nil {
		return false, err
	}
	if strings.HasPrefix(script, foreignKeysOff) {
		// The rebuilt schema must still be consistent before it is kept.
		rows, err := tx.QueryContext(ctx, "PRAGMA foreign_key_check")
		if err != nil {
			return false, err
		}
		broken := rows.Next()
		rows.Close()
		if broken {
			return false, errors.New("foreign key check failed after the migration")
		}
	}
	// PRAGMA does not take parameters; version is a number we parsed.
	if _, err := tx.ExecContext(ctx, "PRAGMA user_version = "+strconv.Itoa(version)); err != nil {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}

// Errors returned by the store.
var (
	ErrNotFound  = errors.New("not found")
	ErrDuplicate = errors.New("already exists")
)

// SetClock changes the clock that dates what the store writes. It is for
// tests, which need an import made a month ago.
func (s *Store) SetClock(now func() time.Time) { s.now = now }

func (s *Store) unix() int64 { return s.now().Unix() }

func fromUnix(n int64) time.Time { return time.Unix(n, 0) }

// inTx runs fn in a transaction.
func (s *Store) inTx(ctx context.Context, fn func(tx *sql.Tx) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin transaction: %w", err)
	}
	defer tx.Rollback()
	if err := fn(tx); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit transaction: %w", err)
	}
	return nil
}
