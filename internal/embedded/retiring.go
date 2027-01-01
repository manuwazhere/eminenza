package embedded

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/anacrolix/torrent"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/store"
)

// A retiring torrent is one of the requests whose request was deleted below
// the minimum ratio, with the removal in the background (NOTES, «Semina e
// rimozione»): it seeds on, and once its ratio reaches the minimum in force
// the engine removes it, with its files. Only the ratio decides, never the
// pause nor a missing file (decided on 10 November):
//
//   - paused, or with a file missing, at the minimum or over it (the minimum
//     lowered meanwhile, or reached before): removed;
//   - paused, or with a file missing, below the minimum: it stays as it is,
//     since it cannot seed; the person resumes it, checks it again or
//     removes it from the Download section.
//
// The removal is checked twice: the ratio at the minimum in two rounds of
// the sampler in a row, then the role, the counters and the minimum read
// again right before it. Its files go only when download.FilesRemovable
// allows it and no other torrent (of the engine or of the database) has the
// same content path; otherwise the torrent goes and its files stay, with a
// warning.

// One that came with a copy of the data (isCopied; package backup) is stricter,
// since what has the names of its files may be of others by now: none goes before
// the person says to go on (Config.Waiting), and then only one whose files, read
// from the disk at this start, are all its own. Any other stays, stopped, and
// takes nothing away.

// isCopied reports whether r was retiring when the data were copied.
func isCopied(r store.EngineTorrent) bool {
	return Role(r.Role) == Retiring && r.OwnedAt.Equal(store.OwnedByCopy)
}

// mayRetire reports whether nothing of a copy holds a retiring torrent: see above.
// Its files are looked at once more: one may have gone since they were read.
func (e *Engine) mayRetire(en *entry) bool {
	if e.cfg.Waiting {
		return false
	}
	return e.wholeIfCopied(en)
}

// wholeIfCopied is false for a retiring torrent of a copy whose files were not
// all read here as its own. Not under mu: it looks at the disk.
func (e *Engine) wholeIfCopied(en *entry) bool {
	e.mu.Lock()
	copied := en.copied
	read := en.missing == "" && !en.startCheck && !en.verifying && !en.judging && !en.refetch
	e.mu.Unlock()
	if !copied {
		return true
	}
	info := infoOf(en.t)
	return read && info != nil && verifiedBytes(verifiedRanges(en.t, info), 0, en.t.Length()) == en.t.Length() &&
		lookFiles(e.cfg.DownloadDir, info).missing == ""
}

// ErrNotComplete is Retire on a torrent not complete.
var ErrNotComplete = errors.New("not complete: a download stopped halfway is removed, not retired")

// retireRounds is how many rounds of the sampler in a row a retiring
// torrent is at the minimum before it is removed.
const retireRounds = 2

// Retire makes a complete torrent of the requests retiring: List and Get
// show it no more, and it goes with its files at the minimum ratio. One
// not complete is refused (ErrNotComplete): a download stopped halfway by
// the deletion of its request is removed at once, with its files (the
// Deleter's rule), never left to fetch the rest nor to seed a part.
func (e *Engine) Retire(_ context.Context, hash string) error {
	en, err := e.control("retire torrent", hash)
	if err != nil {
		return err
	}
	// The role first: one not of the requests is refused for that,
	// complete or not (its first check may be still going).
	e.mu.Lock()
	role := en.role
	e.mu.Unlock()
	if role != Managed && role != Retiring {
		return fmt.Errorf("retire torrent %s: it is %s, not one of the requests", hash, role)
	}
	info := infoOf(en.t)
	if info == nil || verifiedBytes(verifiedRanges(en.t, info), 0, en.t.Length()) < en.t.Length() {
		return fmt.Errorf("retire torrent %s: %w", hash, ErrNotComplete)
	}
	role, err = e.setRole(en, Managed, Retiring)
	switch {
	case err != nil:
		return fmt.Errorf("retire torrent %s: %w", hash, err)
	case role == Retiring:
		return nil
	case role == Managed:
		e.log().Info("embedded: torrent retiring: it goes at the minimum ratio", "hash", en.hash())
		return nil
	}
	return fmt.Errorf("retire torrent %s: it is %s, not one of the requests", hash, role)
}

// ratioOf is the ratio of a torrent from fresh counters; 0 without its
// metadata.
func (e *Engine) ratioOf(en *entry, stats torrent.TorrentStats, size int64) float64 {
	e.mu.Lock()
	up, down := en.uploadedBase, en.downloadedBase
	e.mu.Unlock()
	return seedRatio(up+stats.BytesWrittenData.Int64(), down+stats.BytesReadUsefulData.Int64(), size)
}

// checkRetiring counts the rounds a retiring torrent is at the minimum
// ratio, and removes it at the retireRounds-th. The sampler's.
func (e *Engine) checkRetiring(en *entry, stats torrent.TorrentStats, size int64) {
	e.mu.Lock()
	role, minimum, away := en.role, e.seedMin, e.diskAway()
	e.mu.Unlock()
	if role != Retiring || size <= 0 || away {
		// With the disk away its files would stay there with no torrent.
		return
	}
	at := e.ratioOf(en, stats, size) >= minimum && e.mayRetire(en)
	e.mu.Lock()
	if at {
		en.retireHits++
	} else {
		en.retireHits = 0
	}
	due := en.retireHits >= retireRounds
	e.mu.Unlock()
	if due {
		e.retireNow(en)
	}
}

// retireNow removes a retiring torrent at the minimum ratio, once the role,
// the counters and the minimum read again say so.
func (e *Engine) retireNow(en *entry) {
	info := infoOf(en.t)
	if info == nil {
		return
	}
	if !e.mayRetire(en) {
		e.mu.Lock()
		en.retireHits = 0
		e.mu.Unlock()
		return
	}
	size := en.t.Length()
	ratio := e.ratioOf(en, en.t.Stats(), size)
	e.mu.Lock()
	role, minimum := en.role, e.seedMin
	if role != Retiring || ratio < minimum {
		en.retireHits = 0
		e.mu.Unlock()
		return
	}
	e.mu.Unlock()
	content := filepath.Join(e.cfg.DownloadDir, info.BestName())
	files := download.FilesRemovable(e.cfg.DownloadDir, content)
	if other := e.sharedContent(en, content); other != "" {
		files = false
		e.log().Warn("embedded: files of a retiring torrent left: another torrent has them", "hash", en.hash(), "other", other, "path", content)
	}
	err := e.remove(en, en.hash(), files, Retiring, removeAny)
	if errors.Is(err, download.ErrFilesKept) {
		files, err = false, nil // told by remove
	}
	if err != nil {
		e.log().Warn("embedded: removing a retiring torrent at the minimum ratio", "hash", en.hash(), "err", err)
		return
	}
	removed := ""
	if files {
		removed = content
	}
	e.log().Info("embedded: retiring torrent removed at the minimum ratio", "hash", en.hash(), "ratio", ratio, "minimum", minimum,
		"path", content, "files_removed", removed)
}

// sharedContent returns the hash of another torrent, of the engine or kept
// in the database, with the content path; "" when none.
func (e *Engine) sharedContent(en *entry, content string) string {
	e.mu.Lock()
	entries := make([]*entry, 0, len(e.entries))
	for _, o := range e.entries {
		if o != en && o.t != nil {
			entries = append(entries, o)
		}
	}
	e.mu.Unlock()
	for _, o := range entries {
		if info := infoOf(o.t); info != nil && samePlace(filepath.Join(e.cfg.DownloadDir, info.BestName()), content) {
			return o.hash()
		}
	}
	rows, err := e.cfg.DB.EngineTorrents(context.Background())
	if err != nil {
		// Not known: the files stay.
		e.log().Warn("embedded: reading the torrents of the database before removing files", "err", err)
		return "(database not readable)"
	}
	for _, r := range rows {
		if r.Hash != en.hash() && r.ContentPath != "" && samePlace(r.ContentPath, content) {
			return r.Hash
		}
	}
	return ""
}

// samePlace reports whether two content paths are the same files: the same
// path, or one inside the other (a torrent of a folder and one of a file in
// it), as the adoptions check for a torrent they replace.
func samePlace(a, b string) bool {
	a, b = filepath.Clean(a), filepath.Clean(b)
	if a == b {
		return true
	}
	inside := func(dir, p string) bool {
		rel, err := filepath.Rel(dir, p)
		return err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
	}
	return inside(a, b) || inside(b, a)
}
