package embedded

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"github.com/anacrolix/torrent/metainfo"
	"github.com/anacrolix/torrent/storage"
)

// The pieces are marked complete in the bolt database, without a sync of
// each commit, and before the file storage flushes them: after a stop that
// is not clean (power, a crash of the container) a piece may be complete for
// the database with its data not on the disk, and at the start the library
// does not check it again. The engine keeps a mark of its clean close; when
// the mark is missing, the torrents that may have such pieces are checked
// again from the disk.

// shutdownFile is the mark, in TORRENT_STATE_DIR.
const shutdownFile = "shutdown.json"

type shutdownMark struct {
	// Clean is true once Close has saved everything; the start writes it
	// back as false, so a stop before the next Close is not clean.
	Clean bool `json:"clean"`
	// Closed is the time of the last clean close; zero: none known.
	Closed time.Time `json:"closed,omitzero"`
}

func (e *Engine) shutdownPath() string { return filepath.Join(e.cfg.StateDir, shutdownFile) }

// lastStop is what the start knows of the last stop: clean, or not and then
// the time of the last clean close before it (zero: none known, so every
// torrent is checked again).
type lastStop struct {
	clean  bool
	closed time.Time
}

// closedValue is the time of the last clean close for the log: "none" when
// it is not known.
func (l lastStop) closedValue() slog.Value {
	if l.closed.IsZero() {
		return slog.StringValue("none")
	}
	return slog.TimeValue(l.closed)
}

// readStop reads the mark at the start. No mark and no torrent in the
// database: a first start, clean. No mark with torrents: a stop of a binary
// from before the mark, or a mark lost; taken as not clean, with no time.
func (e *Engine) readStop() (lastStop, error) {
	data, err := os.ReadFile(e.shutdownPath())
	if errors.Is(err, fs.ErrNotExist) {
		rows, err := e.cfg.DB.EngineTorrents(context.Background())
		if err != nil {
			return lastStop{}, fmt.Errorf("embedded: the torrents of the database: %w", err)
		}
		return lastStop{clean: len(rows) == 0}, nil
	}
	if err != nil {
		return lastStop{}, fmt.Errorf("embedded: %s: %w", shutdownFile, err)
	}
	var m shutdownMark
	if err := json.Unmarshal(data, &m); err != nil {
		e.log().Warn("embedded: shutdown mark unreadable: every torrent is checked again", "err", err)
		return lastStop{}, nil
	}
	return lastStop{clean: m.Clean, closed: m.Closed}, nil
}

// markRunning writes the mark as not clean, keeping the time of the last
// clean close: from here a stop without Close is not clean.
func (e *Engine) markRunning(last lastStop) error {
	return e.writeMark(shutdownMark{Clean: false, Closed: last.closed})
}

// markClean writes the mark of a clean close, at the end of Close.
func (e *Engine) markClean() error {
	return e.writeMark(shutdownMark{Clean: true, Closed: e.now()})
}

func (e *Engine) writeMark(m shutdownMark) error {
	data, err := json.Marshal(m)
	if err != nil {
		return fmt.Errorf("embedded: %s: %w", shutdownFile, err)
	}
	return writeAtomic(e.shutdownPath(), data)
}

// checkAgain reports whether a torrent of the state is to be checked again
// from the disk after a stop that was not clean: one not complete (its
// complete pieces may be the ones lost), one that became complete after the
// last clean close, or one with a file changed after it. Without the time
// of the last clean close, all of them. info is nil for a magnet without
// metadata: it has no piece to check.
func checkAgain(last lastStop, complete time.Time, info *metainfo.Info, root string) bool {
	if last.clean || info == nil {
		return false
	}
	if last.closed.IsZero() || complete.IsZero() || complete.After(last.closed) {
		return true
	}
	return changedAfter(root, info, last.closed)
}

// changedAfter reports whether some file of the torrent was changed after t;
// a file not there tells nothing (the check of the files does).
func changedAfter(root string, info *metainfo.Info, t time.Time) bool {
	for _, fi := range info.UpvertedFiles() {
		st, err := os.Stat(filepath.Join(root, storagePath(storage.FilePathMakerOpts{Info: info, File: &fi})))
		if err == nil && st.ModTime().After(t) {
			return true
		}
	}
	return false
}
