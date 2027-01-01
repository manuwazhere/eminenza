package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// EngineTorrent is a torrent of the embedded engine as kept in the database.
type EngineTorrent struct {
	Hash   string // the hash the engine lists it under: v1, or v2 cut to 40
	V1, V2 string
	Role   string // "managed", "manual" or "retiring"
	// Metainfo is the .torrent; nil for a magnet whose metadata have not come.
	Metainfo    []byte
	Magnet      string // what it was added from, when not a .torrent
	ContentPath string // where its content is, once its metadata are known
	Trackers    [][]string
	AddedAt     time.Time
	CompleteAt  time.Time // when it was first complete; zero: not yet
	Uploaded    int64     // bytes sent, every run
	Downloaded  int64     // useful bytes received, every run
	Paused      bool      // paused by the person
	IgnoreMax   bool      // seeds on past the maximum ratio
	// OwnedAt: when the engine judged the files at its paths its own,
	// before it asked for any piece (OwnEngineTorrent); zero: not judged,
	// never trusted at a start.
	OwnedAt time.Time
	// Removing: a removal started and not finished (a crash between the
	// mark and the delete of the row): 0 none, 1 without the files, 2 with
	// them. Set by MarkEngineTorrentRemoving only.
	Removing int
	// Invalid: refused by the engine when its metadata came; it comes back
	// stopped at a start. Set by MarkEngineTorrentInvalid only, never
	// taken away: the row goes whole with the torrent.
	Invalid bool
	// Refetch: complete before, and its data asked again by the person
	// (Redownload) and not all there yet: a start goes on with it, where a
	// complete torrent whose files are missing stays stopped.
	Refetch bool
}

// SetEngineTorrentRole saves the role of a torrent, and nothing else: the
// engine saves a change of role at once (an adoption, a release, a
// retirement), not at its next save. A row not kept is ErrNotFound.
func (s *Store) SetEngineTorrentRole(ctx context.Context, hash, role string) error {
	res, err := s.q().ExecContext(ctx, `UPDATE engine_torrents SET role = ? WHERE hash = ?`, role, hash)
	if err != nil {
		return fmt.Errorf("set role of engine torrent %s: %w", hash, err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("set role of engine torrent %s: %w", hash, ErrNotFound)
	}
	return nil
}

// MarkEngineTorrentRemoving marks the row of a torrent the engine is about
// to drop (1: without its files, 2: with them), before it does anything: a
// crash halfway leaves the mark, and the next start completes the removal.
// A row not kept is ErrNotFound.
func (s *Store) MarkEngineTorrentRemoving(ctx context.Context, hash string, mode int) error {
	if mode != 1 && mode != 2 {
		return fmt.Errorf("mark engine torrent %s removing: mode %d", hash, mode)
	}
	res, err := s.q().ExecContext(ctx, `UPDATE engine_torrents SET removing = ? WHERE hash = ?`, mode, hash)
	if err != nil {
		return fmt.Errorf("mark engine torrent %s removing: %w", hash, err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("mark engine torrent %s removing: %w", hash, ErrNotFound)
	}
	return nil
}

// MarkEngineTorrentInvalid marks the row of a torrent the engine refused
// when its metadata came, for a reason that depends on the torrent alone
// (files outside its folder, two at the same place; not an empty file
// another torrent has, D8): at the next start it comes back stopped and
// invalid at once, without asking for its metadata again. A row not kept
// (removed meanwhile) is ErrNotFound.
func (s *Store) MarkEngineTorrentInvalid(ctx context.Context, hash string) error {
	res, err := s.q().ExecContext(ctx, `UPDATE engine_torrents SET invalid = 1 WHERE hash = ?`, hash)
	if err != nil {
		return fmt.Errorf("mark engine torrent %s invalid: %w", hash, err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("mark engine torrent %s invalid: %w", hash, ErrNotFound)
	}
	return nil
}

// AddEngineTorrent keeps a torrent the engine is about to add. One already
// kept is ErrDuplicate.
func (s *Store) AddEngineTorrent(ctx context.Context, t EngineTorrent) error {
	trackers, err := json.Marshal(nonNil(t.Trackers))
	if err != nil {
		return fmt.Errorf("add engine torrent %s: %w", t.Hash, err)
	}
	res, err := s.q().ExecContext(ctx, `INSERT INTO engine_torrents (hash, v1, v2, role, metainfo, magnet, content_path, trackers, added_at, complete_at, uploaded, downloaded, paused, ignore_max, owned_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (hash) DO NOTHING`,
		t.Hash, t.V1, t.V2, t.Role, t.Metainfo, t.Magnet, t.ContentPath, string(trackers), unixOrZero(t.AddedAt), unixOrZero(t.CompleteAt),
		t.Uploaded, t.Downloaded, t.Paused, t.IgnoreMax, unixOrZero(t.OwnedAt))
	if err != nil {
		return fmt.Errorf("add engine torrent %s: %w", t.Hash, err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("add engine torrent %s: %w", t.Hash, ErrDuplicate)
	}
	return nil
}

// OwnEngineTorrent marks a torrent judged: the files at its paths are its
// own (none on the disk, or all matching by hash), from at. The time of a
// torrent judged already stays. metainfo, when not nil, is kept with it
// (a magnet whose metadata came), and so is content, its place, when not "": a
// torrent judged has both in the database before it writes a file. A row not kept (removed meanwhile) is ErrNotFound.
func (s *Store) OwnEngineTorrent(ctx context.Context, hash string, metainfo []byte, content string, at time.Time) error {
	res, err := s.q().ExecContext(ctx, `UPDATE engine_torrents SET owned_at = CASE WHEN owned_at = 0 THEN ? ELSE owned_at END,
		metainfo = COALESCE(?, metainfo), content_path = COALESCE(NULLIF(?, ''), content_path) WHERE hash = ?`, max(unixOrZero(at), 1), metainfo, content, hash)
	if err != nil {
		return fmt.Errorf("own engine torrent %s: %w", hash, err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("own engine torrent %s: %w", hash, ErrNotFound)
	}
	return nil
}

// ErrEngineTorrentsKept is ImportEngineTorrents with torrents kept already.
var ErrEngineTorrentsKept = errors.New("the database has torrents of the engine already")

// ErrEngineTotalsKept is ImportEngineTorrents with no torrent kept but
// totals of all time not at zero: the rows of the torrents were emptied by
// hand and the totals not (the procedure of the reimport empties both).
// The import would add the bytes of the torrents to totals that may have
// them already.
var ErrEngineTotalsKept = errors.New("the totals of all time of the engine are not at zero")

// ImportEngineTorrents keeps the torrents of a state file of the engine, all
// or none, and only while no torrent is kept: ErrEngineTorrentsKept
// otherwise. One with its metadata is kept as judged (OwnedAt), as the
// migration does for the rows of before: the binary of the state file had
// no judgement of the files.
func (s *Store) ImportEngineTorrents(ctx context.Context, ts []EngineTorrent) error {
	return s.Tx(ctx, func(tx *Store) error {
		var n int
		if err := tx.q().QueryRowContext(ctx, `SELECT COUNT(*) FROM engine_torrents`).Scan(&n); err != nil {
			return fmt.Errorf("import engine torrents: %w", err)
		}
		if n > 0 {
			return fmt.Errorf("import engine torrents: %d kept: %w", n, ErrEngineTorrentsKept)
		}
		var totals EngineMoved
		if err := tx.q().QueryRowContext(ctx, `SELECT downloaded, uploaded FROM engine_totals WHERE id = 1`).Scan(&totals.Downloaded, &totals.Uploaded); err != nil {
			return fmt.Errorf("import engine torrents: %w", err)
		}
		if totals != (EngineMoved{}) {
			return fmt.Errorf("import engine torrents: totals %+v: %w", totals, ErrEngineTotalsKept)
		}
		var moved EngineMoved
		for _, t := range ts {
			if t.Metainfo != nil && t.OwnedAt.IsZero() {
				t.OwnedAt = t.AddedAt
				if t.OwnedAt.IsZero() {
					t.OwnedAt = time.Unix(1, 0)
				}
			}
			if err := tx.AddEngineTorrent(ctx, t); err != nil {
				return fmt.Errorf("import engine torrents: %w", err)
			}
			moved.Downloaded += t.Downloaded
			moved.Uploaded += t.Uploaded
		}
		return tx.addEngineTotals(ctx, moved)
	})
}

// SaveEngineTorrents writes what changes of kept torrents while they run:
// the v2 hash, the role, the content path, the trackers, the time first
// complete, the bytes moved, the pause, the flag on the maximum ratio and the
// one of data asked again. A
// metainfo or a content path already kept is never taken away (an empty one
// given keeps it); one given is kept. A torrent
// not kept (removed meanwhile) is not added back. moved, the bytes the
// torrents moved since their last save, is added to the totals of all time
// (EngineTotals). All in one transaction.
func (s *Store) SaveEngineTorrents(ctx context.Context, ts []EngineTorrent, moved EngineMoved) error {
	return s.Tx(ctx, func(tx *Store) error {
		if err := tx.addEngineTotals(ctx, moved); err != nil {
			return err
		}
		for _, t := range ts {
			trackers, err := json.Marshal(nonNil(t.Trackers))
			if err != nil {
				return fmt.Errorf("save engine torrent %s: %w", t.Hash, err)
			}
			_, err = tx.q().ExecContext(ctx, `UPDATE engine_torrents SET v2 = ?, role = ?, metainfo = COALESCE(?, metainfo), content_path = COALESCE(NULLIF(?, ''), content_path), trackers = ?,
				complete_at = ?, uploaded = ?, downloaded = ?, paused = ?, ignore_max = ?, refetch = ? WHERE hash = ?`,
				t.V2, t.Role, t.Metainfo, t.ContentPath, string(trackers), unixOrZero(t.CompleteAt), t.Uploaded, t.Downloaded, t.Paused, t.IgnoreMax, t.Refetch, t.Hash)
			if err != nil {
				return fmt.Errorf("save engine torrent %s: %w", t.Hash, err)
			}
		}
		return nil
	})
}

// DeleteEngineTorrent forgets a torrent, and adds moved, the bytes it moved
// since its last save, to the totals of all time, in the same transaction:
// the bytes of a torrent removed stay counted. One not kept is not an error.
func (s *Store) DeleteEngineTorrent(ctx context.Context, hash string, moved EngineMoved) error {
	return s.Tx(ctx, func(tx *Store) error {
		if err := tx.addEngineTotals(ctx, moved); err != nil {
			return err
		}
		if _, err := tx.q().ExecContext(ctx, `DELETE FROM engine_torrents WHERE hash = ?`, hash); err != nil {
			return fmt.Errorf("delete engine torrent %s: %w", hash, err)
		}
		return nil
	})
}

// EngineMoved are bytes the embedded engine received (useful data) and sent.
type EngineMoved struct {
	Downloaded, Uploaded int64
}

// EngineTotals returns the bytes the embedded engine received and sent of
// all time, as saved: those of the torrents removed, and those of the
// torrents kept up to their last save.
func (s *Store) EngineTotals(ctx context.Context) (EngineMoved, error) {
	var m EngineMoved
	if err := s.q().QueryRowContext(ctx, `SELECT downloaded, uploaded FROM engine_totals WHERE id = 1`).Scan(&m.Downloaded, &m.Uploaded); err != nil {
		return EngineMoved{}, fmt.Errorf("engine totals: %w", err)
	}
	return m, nil
}

// addEngineTotals adds bytes moved to the totals of all time; negative
// parts count as none.
func (s *Store) addEngineTotals(ctx context.Context, m EngineMoved) error {
	m.Downloaded, m.Uploaded = max(m.Downloaded, 0), max(m.Uploaded, 0)
	if m == (EngineMoved{}) {
		return nil
	}
	if _, err := s.q().ExecContext(ctx, `UPDATE engine_totals SET downloaded = downloaded + ?, uploaded = uploaded + ? WHERE id = 1`, m.Downloaded, m.Uploaded); err != nil {
		return fmt.Errorf("engine totals: %w", err)
	}
	return nil
}

// EngineTorrents returns the kept torrents, in the order they were added.
func (s *Store) EngineTorrents(ctx context.Context) ([]EngineTorrent, error) {
	rows, err := s.q().QueryContext(ctx, `SELECT hash, v1, v2, role, metainfo, magnet, content_path, trackers, added_at, complete_at, uploaded, downloaded, paused, ignore_max, removing, owned_at, invalid, refetch
		FROM engine_torrents ORDER BY added_at, rowid`)
	if err != nil {
		return nil, fmt.Errorf("list engine torrents: %w", err)
	}
	defer rows.Close()
	var out []EngineTorrent
	for rows.Next() {
		var t EngineTorrent
		var trackers string
		var added, complete, owned int64
		if err := rows.Scan(&t.Hash, &t.V1, &t.V2, &t.Role, &t.Metainfo, &t.Magnet, &t.ContentPath, &trackers, &added, &complete,
			&t.Uploaded, &t.Downloaded, &t.Paused, &t.IgnoreMax, &t.Removing, &owned, &t.Invalid, &t.Refetch); err != nil {
			return nil, fmt.Errorf("list engine torrents: %w", err)
		}
		if err := json.Unmarshal([]byte(trackers), &t.Trackers); err != nil {
			return nil, fmt.Errorf("list engine torrents: trackers of %s: %w", t.Hash, err)
		}
		if len(t.Trackers) == 0 {
			t.Trackers = nil
		}
		t.AddedAt, t.CompleteAt, t.OwnedAt = timeOrZero(added), timeOrZero(complete), timeOrZero(owned)
		out = append(out, t)
	}
	return out, rows.Err()
}

func nonNil(tiers [][]string) [][]string {
	if tiers == nil {
		return [][]string{}
	}
	return tiers
}

// unixOrZero is t in Unix seconds, 0 for the zero time.
func unixOrZero(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.Unix()
}

// timeOrZero is unixOrZero back.
func timeOrZero(n int64) time.Time {
	if n == 0 {
		return time.Time{}
	}
	return time.Unix(n, 0)
}
