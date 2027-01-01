package embedded

import (
	"errors"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"
)

// A block the storage fails to write (a full disk, a disk in error): with
// no handler the library logs it, puts the block back to be fetched, and
// disallows the torrent's download on its own, which the engine would not
// know (a torrent "downloading" at 0 B/s, let through again only by
// chance, at the next Allow of the brake, the queue or Resume). With a
// handler (SetOnWriteChunkError) the library disallows nothing and calls
// it, in its own goroutine and without its lock, for every block that
// fails: with a full disk hundreds of times. The first call stops the
// torrent as checkWrites does; the others do nothing.

// unknownFile is the file told when the error of a write does not name it.
const unknownFile = "unknown file"

// faultFile is the file of the torrent named by the error of a write, as
// the torrent names its files (relative to root, with "/"); unknownFile
// when the error names none (not a *fs.PathError) or one outside root.
func faultFile(root string, err error) string {
	var pe *fs.PathError
	if !errors.As(err, &pe) {
		return unknownFile
	}
	rel, rerr := filepath.Rel(root, pe.Path)
	if rerr != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return unknownFile
	}
	return filepath.ToSlash(rel)
}

// writeFailed is the library's handler of a block of the torrent it failed
// to write: the first failure stops the torrent, as a piece the storage
// keeps failing to keep (checkWrites): no data in or out, in error ("write
// failed"), until Recheck or Redownload gives it another try. Not for a
// torrent removed, invalid or in conflict (stopped already), nor for one
// being checked again (verifying): in a Redownload a block not written
// during the check is ignored, the library asks for it again, and the
// first failure after the check stops the torrent (review of c, message
// 044, finding 9). Not under mu.
func (e *Engine) writeFailed(en *entry, err error) {
	file := faultFile(e.cfg.DownloadDir, err)
	e.mu.Lock()
	first := !e.closed && slices.Contains(e.entries, en) && en.t != nil &&
		en.missing == "" && !en.verifying && !en.invalid && !en.conflict
	if first {
		en.missing, en.writeFault = file, true
	}
	e.mu.Unlock()
	if !first {
		return
	}
	e.syncData(en, "write failed")
	e.log().Warn("embedded: the disk failed to write a block of the torrent; the torrent is stopped", "hash", en.hash(),
		"file", file, "err", err)
	e.applyBudget()
}
