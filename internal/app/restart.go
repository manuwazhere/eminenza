package app

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/view"
)

// RestartFile keeps, in DATA_DIR, when serve last closed well: what the
// Status page measures the last restart with. Only serve writes it, with
// DATA_DIR locked.
const RestartFile = "restart.json"

// restartRecord is RestartFile. While serve runs Stopped is zero: a stop that
// was not clean leaves it so, and no old hour is ever taken for a good one.
type restartRecord struct {
	Started time.Time `json:"started"`
	Stopped time.Time `json:"stopped,omitzero"`
}

// Restart measures one restart: from the end of the last clean close to the
// start of this process, and from there to when the page answers. Nothing of
// it stops the start or the close: what cannot be read or written is a WARN
// and a number that is not told.
type Restart struct {
	path string
	log  *slog.Logger
	prev []byte // the file as this start found it; nil: there was none, or it was not read (First tells)

	mu   sync.Mutex
	boot view.Boot
}

// clockSlack is how much before the stop a start may seem to be: the start of
// a process is known to the hundredth of a second.
const clockSlack = 100 * time.Millisecond

// writeSlack is how long after the last stop the database may still be written
// (a slow disk, a folder copied file by file) before that stop is not the last.
const writeSlack = time.Minute

// writtenSince reports whether the database was written well after stopped, or
// after this file, which a copy of the folder makes new with the rest: by a
// version that does not know the file (up to 0.9.6), or by a command. The
// hour is then not of the last stop. Reading the database does not write it.
func (r *Restart) writtenSince(stopped time.Time) bool {
	last := stopped
	if fi, err := os.Stat(r.path); err == nil && fi.ModTime().After(last) {
		last = fi.ModTime()
	}
	db := store.DBPath(filepath.Dir(r.path))
	for _, p := range []string{db, db + "-wal"} {
		if fi, err := os.Stat(p); err == nil && fi.ModTime().Sub(last) > writeSlack {
			return true
		}
	}
	return false
}

// OpenRestart reads when serve last closed and writes at once that it runs
// now, so that the hour is used only once. start is ProcessStart.
func OpenRestart(dataDir string, start time.Time, log *slog.Logger) *Restart {
	r := &Restart{path: filepath.Join(dataDir, RestartFile), log: log, boot: view.Boot{Started: start}}
	b, err := os.ReadFile(r.path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		r.boot.First = true
	case err != nil:
		log.Warn("last restart: the hour of the last stop not read", "err", err)
	default:
		r.prev = b
		var rec restartRecord
		if err := json.Unmarshal(b, &rec); err != nil {
			log.Warn("last restart: the hour of the last stop not read", "err", err)
			break
		}
		// Round(0): the hours of the wall, as the one of the file is.
		off := start.Round(0).Sub(rec.Stopped)
		if !rec.Stopped.IsZero() && !rec.Stopped.Before(rec.Started) && off >= -clockSlack {
			if r.writtenSince(rec.Stopped) {
				r.boot.Changed = true
			} else {
				r.boot.Off, r.boot.OffKnown = max(off, 0), true
			}
		}
	}
	if err := r.write(restartRecord{Started: start}); err != nil {
		log.Warn("last restart: not saved", "err", err)
		// The old hour must not stay to be read again after a crash.
		if err := os.Remove(r.path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			log.Warn("last restart: the old hour not removed", "err", err)
		}
	}
	return r
}

// Ready notes that the page answers from now, and how the engine is.
func (r *Restart) Ready(d download.Downloader) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.boot.Ready = max(time.Since(r.boot.Started), time.Millisecond)
	if e, ok := d.(interface{ Down() error }); ok {
		r.boot.EngineDown = e.Down() != nil
	}
}

// Boot is what is known of the start.
func (r *Restart) Boot() view.Boot {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.boot
}

// Close is the last thing of a stop, with the engine and the database closed:
// clean says that they closed well. A start that never got to answer leaves
// the file as it found it: the app was off all along.
func (r *Restart) Close(clean bool) {
	boot := r.Boot()
	var err error
	switch {
	case !clean:
		return
	case boot.Ready > 0:
		err = r.write(restartRecord{Started: boot.Started, Stopped: time.Now()})
	case r.prev != nil:
		err = r.writeBytes(r.prev)
	case boot.First:
		err = os.Remove(r.path)
	default:
		return // it was there and could not be read: what the start wrote says that nobody knows
	}
	if err != nil {
		r.log.Warn("last restart: the hour of this stop not saved", "err", err)
	}
}

func (r *Restart) write(rec restartRecord) error {
	b, err := json.Marshal(rec)
	if err != nil {
		return fmt.Errorf("write %s: %w", RestartFile, err)
	}
	return r.writeBytes(append(b, '\n'))
}

// writeBytes writes the file whole or not at all (a temporary one, renamed).
func (r *Restart) writeBytes(b []byte) error {
	tmp := r.path + ".tmp"
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return fmt.Errorf("write %s: %w", RestartFile, err)
	}
	_, err = f.Write(b)
	err = errors.Join(err, f.Sync(), f.Close())
	if err == nil {
		err = os.Rename(tmp, r.path)
	}
	if err != nil {
		os.Remove(tmp)
		return fmt.Errorf("write %s: %w", RestartFile, err)
	}
	return nil
}

// startBefore is now less the age of the process, or now when the age makes no
// sense at the beginning of main. It keeps the clock of now that never jumps.
func startBefore(now time.Time, age time.Duration) time.Time {
	if age < 0 || age > time.Minute {
		return now
	}
	return now.Add(-age)
}
