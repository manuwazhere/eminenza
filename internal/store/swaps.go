package store

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// The journal of a swap of library files (D36, migration 020). A swap
// replaces files already in the library with new ones: BeginSwap writes the
// journal (state placing) before any file is placed, CommitSwap is the point
// of no return (state committed, the imports rows swapped), FinishSwap
// deletes the journal when everything is on disk. A journal found at a later
// start says how far the swap got.

// Swap states.
const (
	SwapPlacing   = "placing"
	SwapCommitted = "committed"
)

var (
	// ErrSwapExists: a swap of that new grab is already in the journal.
	ErrSwapExists = errors.New("a swap of that grab is already journalled")
	// ErrSwapState: the swap is not in the state the call needs.
	ErrSwapState = errors.New("the swap is not in the right state")
)

// SwapFile is one new library file of a swap. Temp is its hidden temporary
// path (same folder as Dest); Dev and Ino identify the temporary file and
// are zero until CommitSwap.
type SwapFile struct {
	Temp     string
	Dest     string
	Source   string
	Method   string // "hardlink", "copy" or "existing"; what the imports row will say
	Size     int64
	Season   int
	Episode  int // the first one when the file holds several
	Subtitle bool
	Dev, Ino uint64
}

// Swap is a journalled swap with its files and its old files.
type Swap struct {
	ID        int64
	RequestID int64
	NewGrabID int64
	State     string
	CreatedAt time.Time
	Files     []SwapFile // in the order they were given to BeginSwap
	Old       []string   // the old library files the swap replaces, as given: whoever removes them takes away every new Dest first
}

// FileIdent is the device and inode of a file.
type FileIdent struct{ Dev, Ino uint64 }

// run runs fn in a transaction: this one when the store already is one,
// otherwise a new one.
func (s *Store) run(ctx context.Context, fn func(tx *Store) error) error {
	if s.tx != nil {
		return fn(s)
	}
	return s.Tx(ctx, fn)
}

// BeginSwap writes the journal in one transaction: the header in state
// placing, the files (Dev and Ino ignored) and the old files the swap
// replaces (as given; removing them is always "Old minus every new Dest"). It returns the
// swap id, which the temporary names are made with. ErrSwapExists when the
// new grab already has a journal.
func (s *Store) BeginSwap(ctx context.Context, requestID, newGrabID int64, files []SwapFile, old []string) (int64, error) {
	var id int64
	err := s.run(ctx, func(tx *Store) error {
		var n int
		if err := tx.q().QueryRowContext(ctx, `SELECT COUNT(*) FROM library_swaps WHERE new_grab_id = ?`, newGrabID).Scan(&n); err != nil {
			return fmt.Errorf("check journal: %w", err)
		}
		if n > 0 {
			return fmt.Errorf("grab %d: %w", newGrabID, ErrSwapExists)
		}
		res, err := tx.q().ExecContext(ctx, `INSERT INTO library_swaps (request_id, new_grab_id, state, created_at) VALUES (?, ?, ?, ?)`,
			requestID, newGrabID, SwapPlacing, tx.unix())
		if err != nil {
			return fmt.Errorf("journal swap: %w", err)
		}
		if id, err = res.LastInsertId(); err != nil {
			return fmt.Errorf("journal swap: %w", err)
		}
		for _, f := range files {
			if _, err := tx.q().ExecContext(ctx, `INSERT INTO library_swap_files (swap_id, temp, dest, source, method, size, season, episode, subtitle) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				id, f.Temp, f.Dest, f.Source, f.Method, f.Size, f.Season, f.Episode, f.Subtitle); err != nil {
				return fmt.Errorf("journal swap file %s: %w", f.Dest, err)
			}
		}
		for _, d := range old {
			if _, err := tx.q().ExecContext(ctx, `INSERT OR IGNORE INTO library_swap_old (swap_id, dest) VALUES (?, ?)`, id, d); err != nil {
				return fmt.Errorf("journal old file %s: %w", d, err)
			}
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return id, nil
}

// CommitSwap is the point of no return, in one transaction: the swap goes to
// committed with the device and inode of each file (idents, by Dest; every
// file needs one), all imports rows of the replaced grabs and those of the
// old files are deleted, and
// the new rows are written from the journal with a plain INSERT: a dest that
// is already taken fails the whole transaction and the swap stays placing.
// extra, when not nil, runs last in the same transaction (grab states,
// events); its error rolls everything back. ErrNotFound for an unknown swap,
// ErrSwapState when it is not placing. Called on the store of a Tx it joins
// that transaction.
func (s *Store) CommitSwap(ctx context.Context, swapID int64, idents map[string]FileIdent, replacedGrabs []int64, extra func(tx *Store) error) error {
	return s.run(ctx, func(tx *Store) error {
		sw, err := tx.swap(ctx, swapID)
		if err != nil {
			return err
		}
		if sw.State != SwapPlacing {
			return fmt.Errorf("swap %d is %s: %w", swapID, sw.State, ErrSwapState)
		}
		for _, f := range sw.Files {
			if _, ok := idents[f.Dest]; !ok {
				return fmt.Errorf("swap %d: no device and inode for %s", swapID, f.Dest)
			}
		}
		for _, g := range replacedGrabs {
			if _, err := tx.q().ExecContext(ctx, `DELETE FROM imports WHERE request_id = ? AND grab_id = ?`, sw.RequestID, g); err != nil {
				return fmt.Errorf("commit swap: delete imports of grab %d: %w", g, err)
			}
		}
		// The rows of the old files of grabs replaced a part at a time.
		if _, err := tx.q().ExecContext(ctx, `DELETE FROM imports WHERE request_id = ? AND dest IN (SELECT dest FROM library_swap_old WHERE swap_id = ?)`, sw.RequestID, swapID); err != nil {
			return fmt.Errorf("commit swap: delete the imports of the old files: %w", err)
		}
		for _, f := range sw.Files {
			id := idents[f.Dest]
			if _, err := tx.q().ExecContext(ctx, `UPDATE library_swap_files SET dev = ?, ino = ? WHERE swap_id = ? AND dest = ?`, int64(id.Dev), int64(id.Ino), swapID, f.Dest); err != nil {
				return fmt.Errorf("commit swap: %w", err)
			}
			if _, err := tx.q().ExecContext(ctx, `INSERT INTO imports (request_id, grab_id, season, episode, source, dest, method, size, at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				sw.RequestID, sw.NewGrabID, f.Season, f.Episode, f.Source, f.Dest, f.Method, f.Size, tx.unix()); err != nil {
				return fmt.Errorf("commit swap: add import %s: %w", f.Dest, err)
			}
		}
		if _, err := tx.q().ExecContext(ctx, `UPDATE library_swaps SET state = ? WHERE id = ?`, SwapCommitted, swapID); err != nil {
			return fmt.Errorf("commit swap: %w", err)
		}
		// The confirmed replacement is done: nothing to redo by a retry.
		if _, err := tx.q().ExecContext(ctx, `DELETE FROM library_replacements WHERE new_grab_id = ?`, sw.NewGrabID); err != nil {
			return fmt.Errorf("commit swap: %w", err)
		}
		if extra != nil {
			return extra(tx)
		}
		return nil
	})
}

// SetSwapFileMethod records how a temporary file was really made ("hardlink",
// "copy" or "existing"): the journal is written before the files are placed,
// with a guess. Only while the swap is placing.
func (s *Store) SetSwapFileMethod(ctx context.Context, swapID int64, dest, method string) error {
	res, err := s.q().ExecContext(ctx, `UPDATE library_swap_files SET method = ? WHERE swap_id = ? AND dest = ? AND (SELECT state FROM library_swaps WHERE id = ?) = ?`,
		method, swapID, dest, swapID, SwapPlacing)
	if err != nil {
		return fmt.Errorf("set method of swap file %s: %w", dest, err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("swap %d file %s: %w", swapID, dest, ErrNotFound)
	}
	return nil
}

// SetSwapFileIdent records the device and inode now held by the temporary
// file of dest, after recovery made it again from the source: the journal
// always says which file is the new one.
func (s *Store) SetSwapFileIdent(ctx context.Context, swapID int64, dest string, id FileIdent) error {
	res, err := s.q().ExecContext(ctx, `UPDATE library_swap_files SET dev = ?, ino = ? WHERE swap_id = ? AND dest = ?`,
		int64(id.Dev), int64(id.Ino), swapID, dest)
	if err != nil {
		return fmt.Errorf("set ident of swap file %s: %w", dest, err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("swap %d file %s: %w", swapID, dest, ErrNotFound)
	}
	return nil
}

// FinishSwap deletes the journal of a swap (files and old list with it).
// ErrNotFound when there is none (already finished: callers may ignore it).
func (s *Store) FinishSwap(ctx context.Context, swapID int64) error {
	res, err := s.q().ExecContext(ctx, `DELETE FROM library_swaps WHERE id = ?`, swapID)
	if err != nil {
		return fmt.Errorf("finish swap %d: %w", swapID, err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("swap %d: %w", swapID, ErrNotFound)
	}
	return nil
}

// Swap returns one journalled swap; ErrNotFound when there is none.
func (s *Store) Swap(ctx context.Context, swapID int64) (Swap, error) {
	return s.swap(ctx, swapID)
}

func (s *Store) swap(ctx context.Context, swapID int64) (Swap, error) {
	sws, err := s.swaps(ctx, `WHERE id = ?`, swapID)
	if err != nil {
		return Swap{}, err
	}
	if len(sws) == 0 {
		return Swap{}, fmt.Errorf("swap %d: %w", swapID, ErrNotFound)
	}
	return sws[0], nil
}

// ListSwaps returns every journalled swap, oldest first: what the monitor
// resumes at its first round.
func (s *Store) ListSwaps(ctx context.Context) ([]Swap, error) {
	return s.swaps(ctx, ``)
}

// HasSwap reports whether the request has a journalled swap.
func (s *Store) HasSwap(ctx context.Context, requestID int64) (bool, error) {
	return s.exists(ctx, `SELECT COUNT(*) FROM library_swaps WHERE request_id = ?`, requestID)
}

// HasSwapForGrab reports whether the new grab has a journalled swap: no
// import of that grab starts while it has.
func (s *Store) HasSwapForGrab(ctx context.Context, grabID int64) (bool, error) {
	return s.exists(ctx, `SELECT COUNT(*) FROM library_swaps WHERE new_grab_id = ?`, grabID)
}

func (s *Store) exists(ctx context.Context, query string, arg int64) (bool, error) {
	var n int
	if err := s.q().QueryRowContext(ctx, query, arg).Scan(&n); err != nil {
		return false, fmt.Errorf("check journal: %w", err)
	}
	return n > 0, nil
}

func (s *Store) swaps(ctx context.Context, where string, args ...any) ([]Swap, error) {
	rows, err := s.q().QueryContext(ctx, `SELECT id, request_id, new_grab_id, state, created_at FROM library_swaps `+where+` ORDER BY id`, args...)
	if err != nil {
		return nil, fmt.Errorf("list swaps: %w", err)
	}
	var out []Swap
	for rows.Next() {
		var sw Swap
		var at int64
		if err := rows.Scan(&sw.ID, &sw.RequestID, &sw.NewGrabID, &sw.State, &at); err != nil {
			rows.Close()
			return nil, fmt.Errorf("list swaps: %w", err)
		}
		sw.CreatedAt = fromUnix(at)
		out = append(out, sw)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, fmt.Errorf("list swaps: %w", err)
	}
	rows.Close() // one connection: the next queries wait for it
	for i := range out {
		if err := s.loadSwap(ctx, &out[i]); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func (s *Store) loadSwap(ctx context.Context, sw *Swap) error {
	rows, err := s.q().QueryContext(ctx, `SELECT temp, dest, source, method, size, season, episode, subtitle, dev, ino FROM library_swap_files WHERE swap_id = ? ORDER BY id`, sw.ID)
	if err != nil {
		return fmt.Errorf("list swap files: %w", err)
	}
	for rows.Next() {
		var f SwapFile
		var dev, ino int64
		if err := rows.Scan(&f.Temp, &f.Dest, &f.Source, &f.Method, &f.Size, &f.Season, &f.Episode, &f.Subtitle, &dev, &ino); err != nil {
			rows.Close()
			return fmt.Errorf("list swap files: %w", err)
		}
		f.Dev, f.Ino = uint64(dev), uint64(ino)
		sw.Files = append(sw.Files, f)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return fmt.Errorf("list swap files: %w", err)
	}
	rows, err = s.q().QueryContext(ctx, `SELECT dest FROM library_swap_old WHERE swap_id = ? ORDER BY rowid`, sw.ID)
	if err != nil {
		return fmt.Errorf("list swap old files: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var d string
		if err := rows.Scan(&d); err != nil {
			return fmt.Errorf("list swap old files: %w", err)
		}
		sw.Old = append(sw.Old, d)
	}
	return rows.Err()
}

// SaveReplacement records, for a new grab, an old grab it replaces in the
// library and the library files (dests of its imports rows) that were
// confirmed to go away. Called inside the transaction of the confirmation;
// calling it again for the same pair adds the missing dests.
func (s *Store) SaveReplacement(ctx context.Context, requestID, newGrabID, oldGrabID int64, dests []string) error {
	return s.run(ctx, func(tx *Store) error {
		for _, d := range dests {
			if _, err := tx.q().ExecContext(ctx, `INSERT OR IGNORE INTO library_replacements (request_id, new_grab_id, old_grab_id, dest) VALUES (?, ?, ?, ?)`,
				requestID, newGrabID, oldGrabID, d); err != nil {
				return fmt.Errorf("save replacement of grab %d by grab %d: %w", oldGrabID, newGrabID, err)
			}
		}
		return nil
	})
}

// Replacements returns the confirmed replacement of a new grab: old grab id
// to its saved dests, sorted. Empty when there is none.
func (s *Store) Replacements(ctx context.Context, newGrabID int64) (map[int64][]string, error) {
	rows, err := s.q().QueryContext(ctx, `SELECT old_grab_id, dest FROM library_replacements WHERE new_grab_id = ? ORDER BY old_grab_id, dest`, newGrabID)
	if err != nil {
		return nil, fmt.Errorf("read replacements of grab %d: %w", newGrabID, err)
	}
	defer rows.Close()
	out := map[int64][]string{}
	for rows.Next() {
		var old int64
		var d string
		if err := rows.Scan(&old, &d); err != nil {
			return nil, fmt.Errorf("read replacements of grab %d: %w", newGrabID, err)
		}
		out[old] = append(out[old], d)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read replacements of grab %d: %w", newGrabID, err)
	}
	return out, nil
}

// DeleteReplacements forgets the confirmed replacement of a new grab (no
// error when there is none).
func (s *Store) DeleteReplacements(ctx context.Context, newGrabID int64) error {
	if _, err := s.q().ExecContext(ctx, `DELETE FROM library_replacements WHERE new_grab_id = ?`, newGrabID); err != nil {
		return fmt.Errorf("delete replacements of grab %d: %w", newGrabID, err)
	}
	return nil
}
