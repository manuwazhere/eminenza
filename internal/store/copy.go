package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"slices"
	"strconv"
	"time"
)

// What a copy of the database needs (message 687, 4; package backup): a whole
// copy made while the program works, and the paths in it changed when it comes
// back on other folders.

// CopyTo writes a whole copy of the database in a new file at path, as it is at
// one moment (VACUUM INTO). It reads from a connection of its own: the pages and
// the engine go on meanwhile.
func (s *Store) CopyTo(ctx context.Context, path string) error {
	if s.path == ":memory:" {
		return errors.New("copy the database: it is in memory")
	}
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("copy the database: %s is there already", path)
	}
	db, err := sql.Open("sqlite", fileURI(s.path)+"?mode=rw&_pragma=busy_timeout(5000)")
	if err != nil {
		return fmt.Errorf("copy the database: %w", err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if _, err := db.ExecContext(ctx, "VACUUM INTO ?", fileURI(path)); err != nil {
		return fmt.Errorf("copy the database: %w", err)
	}
	return nil
}

// CheckFile reads the whole database at path, which nobody uses, and says its
// schema version: one that is not whole is an error, one newer than this binary
// is ErrSchemaNewer. It writes nothing.
func CheckFile(ctx context.Context, path string) (schema int, err error) {
	db, err := sql.Open("sqlite", fileURI(path)+"?mode=ro")
	if err != nil {
		return 0, fmt.Errorf("check the database: %w", err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	var said string
	if err := db.QueryRowContext(ctx, "PRAGMA quick_check(1)").Scan(&said); err != nil {
		return 0, fmt.Errorf("check the database: %w", err)
	}
	if said != "ok" {
		return 0, fmt.Errorf("check the database: %s", said)
	}
	current, last, err := (&Store{db: db}).versions(ctx)
	if err != nil {
		return 0, err
	}
	if current > last {
		return current, schemaNewer(current, last)
	}
	if current == 0 {
		return 0, errors.New("check the database: it is empty")
	}
	return current, nil
}

// CheckTables refuses a database that has something that works by itself, or is
// not a table of rows: this program makes no trigger, no view and no virtual
// table, and one in a copy would run at the first write.
func CheckTables(ctx context.Context, path string) error {
	db, err := sql.Open("sqlite", fileURI(path)+"?mode=ro")
	if err != nil {
		return fmt.Errorf("check the tables: %w", err)
	}
	defer db.Close()
	var name string
	err = db.QueryRowContext(ctx, `SELECT type || ' ' || name FROM sqlite_schema
		WHERE type NOT IN ('table', 'index') OR sql LIKE 'CREATE VIRTUAL%' LIMIT 1`).Scan(&name)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("check the tables: %w", err)
	}
	return fmt.Errorf("check the tables: %q is not of this program", name)
}

// PathColumn is a column with whole paths of files in it. Of a Memory nothing is
// ever read, written or removed: it only says where a file came from, so a path
// that cannot be moved stays as it is instead of stopping everything.
type PathColumn struct {
	Table, Column string
	Memory        bool
}

// PathColumns are all of them, besides the settings. TestEveryColumnIsJudged
// fails for a column that is neither here nor among the ones without paths.
var PathColumns = []PathColumn{
	{"imports", "source", true}, {"imports", "dest", false},
	{"engine_torrents", "content_path", false},
	{"library_swap_files", "temp", false}, {"library_swap_files", "dest", false}, {"library_swap_files", "source", false},
	{"library_swap_old", "dest", false},
	{"library_replacements", "dest", false},
}

// byItself are the torrents that the engine would ask data for at a start: not
// complete, or complete and never judged its own (owned_at), which it takes as
// new ones.
const byItself = `(complete_at = 0 OR owned_at = 0)`

// OwnedByCopy is the OwnedAt of a retiring torrent that came with a copy: its
// files were judged its own where the copy was made, and here they may be of
// others. In the row, so that it goes with it, and no other torrent has it: the
// time of a torrent judged already never changes (OwnEngineTorrent).
var OwnedByCopy = time.Unix(2, 0)

// movedMark goes before a path already changed, so that two folders that trade
// places never have two rows with the same path meanwhile.
const movedMark = "\x01"

// Adapt makes the database of a copy ready to be used here, all of it or
// nothing: every path through move (nil: they stay), the settings set and unset,
// and no torrent that downloads by itself. An error of move stops everything.
//
// Of the torrents of the engine: the ones not complete, or never judged by the
// engine, are paused; a download
// asked again is not asked any more (a complete torrent without its files stays
// stopped, in «missing files»), and a removal that was going on leaves the
// files, which may be of others by now. For the same reason a torrent that was to
// go at the minimum ratio (retiring) is marked OwnedByCopy: the engine removes it
// only when it finds it whole here. One never whole, and one whose replacement
// was done (remove_pending: what else it serves is for the requests to say), is
// of the person now (manual). A replacement of files of the library cut halfway
// takes no old file away nor writes over one.
func (s *Store) Adapt(ctx context.Context, move func(path string) (string, error), set map[string]string, unset []string) error {
	return s.Tx(ctx, func(tx *Store) error {
		if move != nil {
			for _, c := range PathColumns {
				if err := tx.movePaths(ctx, c, move); err != nil {
					return fmt.Errorf("%s.%s: %w", c.Table, c.Column, err)
				}
			}
		}
		for _, q := range []string{
			`UPDATE engine_torrents SET paused = 1 WHERE paused = 0 AND ` + byItself,
			`UPDATE engine_torrents SET refetch = 0 WHERE refetch <> 0`,
			`UPDATE engine_torrents SET removing = 1 WHERE removing = 2`,
			`UPDATE engine_torrents SET owned_at = ` + strconv.FormatInt(OwnedByCopy.Unix(), 10) + ` WHERE role = 'retiring' AND NOT ` + byItself,
			`UPDATE engine_torrents SET role = 'manual' WHERE role = 'retiring' AND ` + byItself + ` OR role = 'managed' AND ` + grabOf(`g.remove_pending = 1`) +
				` AND NOT ` + grabOf(`g.remove_pending = 0 AND g.state <> 'replaced'`),
			`DELETE FROM library_swap_old`,
		} {
			if _, err := tx.q().ExecContext(ctx, q); err != nil {
				return fmt.Errorf("stop the torrents of the copy: %w", err)
			}
		}
		for k, v := range set {
			if err := tx.SetSetting(ctx, k, v); err != nil {
				return err
			}
		}
		for _, k := range unset {
			if err := tx.UnsetSetting(ctx, k); err != nil {
				return err
			}
		}
		return nil
	})
}

// grabOf is the condition of a row of engine_torrents that a grab as in where is
// of, by any of its hashes.
func grabOf(where string) string {
	return `EXISTS (SELECT 1 FROM grabs g WHERE ` + where + ` AND (g.info_hash <> '' AND lower(g.info_hash) IN (hash, v1, v2)
		OR instr(lower(g.extra_hashes), hash) > 0))`
}

func (s *Store) movePaths(ctx context.Context, c PathColumn, move func(string) (string, error)) error {
	paths, err := s.pathsOf(ctx, c)
	if err != nil {
		return err
	}
	for _, p := range paths {
		to, err := move(p)
		if err != nil && !c.Memory {
			return err
		}
		if err != nil || to == p {
			continue
		}
		if _, err := s.q().ExecContext(ctx, fmt.Sprintf(`UPDATE %s SET %s = ? WHERE %s = ?`, c.Table, c.Column, c.Column), movedMark+to, p); err != nil {
			return err
		}
	}
	_, err = s.q().ExecContext(ctx, fmt.Sprintf(`UPDATE %s SET %s = substr(%s, 2) WHERE substr(%s, 1, 1) = ?`, c.Table, c.Column, c.Column, c.Column), movedMark)
	return err
}

// pathsOf are the different paths of a column; "" is no path.
func (s *Store) pathsOf(ctx context.Context, c PathColumn) ([]string, error) {
	rows, err := s.q().QueryContext(ctx, fmt.Sprintf(`SELECT DISTINCT %s FROM %s WHERE %s <> '' ORDER BY 1`, c.Column, c.Table, c.Column))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// AllPaths are the different paths of PathColumns that have to move with the
// folders: not those of a Memory.
func (s *Store) AllPaths(ctx context.Context) ([]string, error) {
	var out []string
	for _, c := range PathColumns {
		if c.Memory {
			continue
		}
		p, err := s.pathsOf(ctx, c)
		if err != nil {
			return nil, fmt.Errorf("read the paths of %s.%s: %w", c.Table, c.Column, err)
		}
		out = append(out, p...)
	}
	slices.Sort(out)
	return slices.Compact(out), nil
}

// Contents is what a copy has in it, for who chooses it.
type Contents struct {
	Movies, Shows, Torrents int
	Files                   []string // of the library, and of the complete torrents
	Swaps                   int      // replacements of files going on
	Halfway                 int      // torrents that would download by themselves
	Retiring                int      // torrents that go by themselves at the minimum ratio
}

// Contents counts them.
func (s *Store) Contents(ctx context.Context) (Contents, error) {
	var c Contents
	err := s.q().QueryRowContext(ctx, `SELECT (SELECT count(*) FROM requests WHERE kind = 'movie'), (SELECT count(*) FROM requests WHERE kind = 'tv'),
		(SELECT count(*) FROM engine_torrents), (SELECT count(*) FROM library_swaps),
		(SELECT count(*) FROM engine_torrents WHERE `+byItself+`),
		(SELECT count(*) FROM engine_torrents WHERE role = 'retiring' AND removing = 0)`).Scan(&c.Movies, &c.Shows, &c.Torrents, &c.Swaps, &c.Halfway, &c.Retiring)
	if err != nil {
		return c, fmt.Errorf("count what is in the database: %w", err)
	}
	rows, err := s.q().QueryContext(ctx, `SELECT dest FROM imports UNION SELECT content_path FROM engine_torrents WHERE complete_at > 0 AND content_path <> '' ORDER BY 1`)
	if err != nil {
		return c, fmt.Errorf("read the files of the database: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err != nil {
			return c, fmt.Errorf("read the files of the database: %w", err)
		}
		c.Files = append(c.Files, p)
	}
	return c, rows.Err()
}
