package embedded

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"
)

// The file storage flushes a file only when a piece completes it (the patch
// flush-completed-file of the library): a flush of the whole file for every
// piece made the checks wait for the disk, and with them the downloads (the
// library asks for no more than 64 MiB not yet checked). The data of the
// other pieces reach the disk with the kernel's writeback, and with the
// flushes here: every flushEvery, or sooner once flushBytes came in since
// the last one, so that the data not yet on the disk stay few in the cache
// of the container. A piece recorded complete whose data were lost in a
// crash is found by the check after a stop that was not clean (shutdown.go).
//
// flushEvery: 5 s, so a slow download is on the disk within seconds.
// flushBytes: 256 MiB, about 5 s of writing for the SATA disk of the server (about
// 50 MB/s sustained) and 3 s of a 90 MB/s network: the flush that follows
// takes about as long as the data took to come. Variables for the tests.
var (
	flushEvery = 5 * time.Second
	flushBytes = int64(256 << 20)
)

// flushWarnEvery is how often, at most, the log tells that the flushes keep
// failing (a full disk, a disk in error): the first failure at once, then
// one line with the failures in a row. A variable for the tests.
var flushWarnEvery = time.Minute

// FlushFailures returns the flushes in the background that failed in a row
// up to now, 0 once one works: for the Status page.
func (e *Engine) FlushFailures() int64 { return e.flushStreak.Load() }

// flusher flushes, in the background, the files of the torrents that got
// data since the last flush. A flush that fails is counted and told
// (tellFlushes); it changes nothing of the pieces (they are checked again
// after a stop that was not clean). On the same round it looks at the
// files of every torrent on the disk (checkAllFiles).
func (e *Engine) flusher() {
	defer e.wg.Done()
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	last := e.now()
	var warned time.Time // the last line about failures
	for {
		select {
		case <-e.stop:
			return
		case <-tick.C:
		}
		entries, err := e.snapshot("flush")
		if err != nil {
			continue
		}
		e.checkAllFiles(entries)
		var come int64
		for _, en := range entries {
			st := en.t.Stats()
			come += st.BytesReadUsefulData.Int64() - en.flushedRead
		}
		if come <= 0 {
			// Nothing came: the speed measured at the next flush is of the
			// data from now, not from the last flush, which may be hours
			// before (outcome 355).
			last = e.now()
			continue
		}
		if come < flushBytes && e.now().Sub(last) < flushEvery {
			continue
		}
		for _, en := range entries {
			st := en.t.Stats()
			read := st.BytesReadUsefulData.Int64()
			if read == en.flushedRead {
				continue
			}
			e.tellFlush(en.hash(), e.flushFiles(en), &warned, time.Now())
			en.flushedRead = read
		}
		e.flushes.Add(1)
		e.measureArrival(come, e.now().Sub(last))
		last = e.now()
	}
}

// tellFlush counts a flush in the background and tells of it: a failure at
// once when it is the first in a row, then at most every flushWarnEvery
// (warned: the last line, the flusher's) with the failures in a row; the
// first flush that works after failures with an INFO.
func (e *Engine) tellFlush(hash string, err error, warned *time.Time, now time.Time) {
	if err != nil {
		e.flushErrors.Add(1)
		streak := e.flushStreak.Add(1)
		if streak == 1 || now.Sub(*warned) >= flushWarnEvery {
			e.log().Warn("embedded: flushing the files of a torrent in the background", "hash", hash, "err", err,
				"failures_in_a_row", streak, "failures", e.flushErrors.Load())
			*warned = now
		}
		return
	}
	if streak := e.flushStreak.Swap(0); streak > 0 {
		e.log().Info("embedded: the flushes in the background work again", "failures_in_a_row", streak)
		*warned = time.Time{}
	}
}

// checkAllFiles looks at the files on the disk of every torrent, whatever
// its role, whose last look is older than filesCheckEvery: a file deleted
// by hand stops its torrent within about that time, whether or not anyone
// lists the torrents (checkFiles). One stopped already, or without its
// metadata, is left alone. So is the storage failing to keep a piece
// (checkWrites), at every round.
func (e *Engine) checkAllFiles(entries []*entry) {
	now := e.now()
	for _, en := range entries {
		if infoOf(en.t) != nil {
			e.checkWrites(en)
		}
		e.mu.Lock()
		due := en.missing == "" && (en.filesAt.IsZero() || now.Sub(en.filesAt) >= filesCheckAfter())
		e.mu.Unlock()
		if !due {
			continue
		}
		if info := infoOf(en.t); info != nil {
			e.checkFiles(en, verifiedRanges(en.t, info))
		}
	}
}

// flushFiles flushes every file of the torrent that is on the disk; one not
// there is not an error (the check of the files tells of it).
func (e *Engine) flushFiles(en *entry) error {
	info := infoOf(en.t)
	if info == nil {
		return nil
	}
	var errs []error
	for _, f := range en.t.Files() {
		if err := fsyncFile(filepath.Join(e.cfg.DownloadDir, filepath.FromSlash(filePath(info, f)))); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// fsyncFile flushes a file to the disk; a variable for the tests.
var fsyncFile = syncFile

func syncFile(path string) error {
	f, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("flush %s: %w", path, err)
	}
	err = f.Sync()
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return fmt.Errorf("flush %s: %w", path, err)
	}
	return nil
}
