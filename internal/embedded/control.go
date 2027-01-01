package embedded

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"sync/atomic"
	"time"

	"github.com/anacrolix/torrent/metainfo"
	"golang.org/x/time/rate"

	"github.com/manuwazhere/eminenza/internal/download"
)

// The engine is a download.Controller: the Download section (phase 2,
// session 5) pauses, resumes and checks again any torrent, whatever its
// role, and changes the speed limits while the engine runs.

var (
	_ download.Controller = (*Engine)(nil)
	_ download.Describer  = (*Engine)(nil)
)

// uploadBurst is the burst of the upload limiter: the library's default
// (MaxAllocPeerRequestDataPerConn). A request for more than the burst would
// never pass the limiter, so it never changes with the limit.
const uploadBurst = 1 << 20

// limitOf is a limit in bytes per second as the limiter takes it: rate.Inf
// for none (0).
func limitOf(bps int64) rate.Limit {
	if bps <= 0 {
		return rate.Inf
	}
	return rate.Limit(bps)
}

// downloadBurst is the burst of the download limiter, as the library sets
// it: a second of the limit, at least 1 MiB. With no limit the reads do not
// ask the limiter at all.
func downloadBurst(bps int64) int {
	if bps <= 0 {
		return 1 << 20
	}
	return int(max(min(bps, math.MaxInt32), 1<<20))
}

// RateLimits returns the speed limits in bytes per second, 0 for none.
func (e *Engine) RateLimits() (down, up int64) {
	e.mu.Lock()
	dl, ul := e.dl, e.ul
	e.mu.Unlock()
	if dl == nil {
		return 0, 0
	}
	of := func(l *rate.Limiter) int64 {
		if l.Limit() == rate.Inf {
			return 0
		}
		return int64(l.Limit())
	}
	return of(dl), of(ul)
}

// SetRateLimits changes the speed limits at once, for every connection, in
// bytes per second; 0 for none.
func (e *Engine) SetRateLimits(_ context.Context, down, up int64) error {
	if down < 0 || up < 0 {
		return fmt.Errorf("set rate limits: %d and %d: not negative", down, up)
	}
	e.mu.Lock()
	err := e.unreachable("set rate limits")
	e.mu.Unlock()
	if err != nil {
		return err
	}
	setLimiter(e.dl, down, downloadBurst(down))
	setLimiter(e.ul, up, uploadBurst)
	e.log().Info("embedded: speed limits changed", "download_bps", down, "upload_bps", up)
	return nil
}

// setLimiter gives a limiter a limit in bytes per second (0 for none) and
// its burst, with no tokens saved up: a limit starts from an empty bucket,
// so no burst passes over it right after it is set (with no limit nothing
// is counted).
func setLimiter(l *rate.Limiter, bps int64, burst int) {
	now := time.Now()
	l.SetBurstAt(now, burst)
	l.SetLimitAt(now, limitOf(bps))
	if bps > 0 {
		if n := int(l.TokensAt(now)); n > 0 {
			l.AllowN(now, n)
		}
	}
}

// control returns the entry with the hash, whatever its role.
func (e *Engine) control(op, hash string) (*entry, error) {
	if !download.ValidHash(hash) {
		return nil, fmt.Errorf("%s: invalid info hash %q", op, hash)
	}
	e.mu.Lock()
	err := e.unreachable(op)
	e.mu.Unlock()
	if err != nil {
		return nil, err
	}
	en, err := e.findAny(hash)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", op, err)
	}
	return en, nil
}

// ListAll returns every torrent of the engine, with its role. It waits for
// the reading until ctx ends (reads.go). Every caller gets its own copy of
// the slice, as with List.
func (e *Engine) ListAll(ctx context.Context) ([]download.Torrent, error) {
	const op = "list all torrents"
	out, err := shared(ctx, e, op, "list all", func() ([]download.Torrent, error) {
		entries, err := e.snapshot(op)
		if err != nil {
			return nil, err
		}
		out := make([]download.Torrent, 0, len(entries))
		for _, en := range entries {
			out = append(out, e.torrentOf(en))
		}
		return out, nil
	})
	return slices.Clone(out), err
}

// Pause stops a torrent on purpose: no data in or out until Resume, also
// after a restart (the row keeps it). A torrent seeding past the maximum
// ratio (resumed there) goes back to the maximum.
func (e *Engine) Pause(_ context.Context, hash string) error {
	en, err := e.control("pause torrent", hash)
	if err != nil {
		return err
	}
	e.mu.Lock()
	was, ignored := en.paused, en.ignoreMax
	en.paused, en.ignoreMax = true, false
	e.mu.Unlock()
	if was {
		if ignored {
			e.save()
		}
		return nil
	}
	e.syncData(en, "pause")
	e.applyBudget()
	e.save() // a failure is told, and the next save tries again
	return nil
}

// Resume starts again a torrent paused on purpose, or one whose seeding is
// done at the maximum ratio: that one seeds on past the maximum until it is
// paused (ignoreMax, kept in its row). Not one with a file missing: that
// one is checked again first (Recheck). A download resumed joins the queue
// when it is full; a torrent waiting in the queue is not paused, and Resume
// does nothing to it.
func (e *Engine) Resume(_ context.Context, hash string) error {
	en, err := e.control("resume torrent", hash)
	if err != nil {
		return err
	}
	var over bool
	if info := infoOf(en.t); info != nil {
		size := en.t.Length()
		over = e.seedOver(en, verifiedBytes(verifiedRanges(en.t, info), 0, size) == size, en.t.Stats(), size)
	}
	e.mu.Lock()
	missing, was, fault, invalid := en.missing, en.paused, en.writeFault, en.invalid
	if invalid {
		e.mu.Unlock()
		return fmt.Errorf("resume torrent %s: %w", hash, download.ErrUnsafePaths)
	}
	if en.conflict {
		e.mu.Unlock()
		return fmt.Errorf("resume torrent %s: %w", hash, download.ErrFilesTaken)
	}
	if en.checkFailed {
		e.mu.Unlock()
		return fmt.Errorf("resume torrent %s: its check failed: check it again first", hash)
	}
	if missing == "" {
		en.paused = false
		if over {
			en.ignoreMax = true
		}
	}
	e.mu.Unlock()
	if missing != "" && fault {
		return fmt.Errorf("resume torrent %s: the disk keeps failing to keep a piece of %s: check it again first", hash, missing)
	}
	if missing != "" {
		return fmt.Errorf("resume torrent %s: a file is missing (%s): check it again first", hash, missing)
	}
	if !was && !over {
		return nil
	}
	e.applyBudget() // first: a download resumed may wait in the queue
	e.release(en, "resume")
	e.save()
	return nil
}

// Recheck checks every piece of a torrent again from the disk, in the
// background: until the last piece is checked the torrent is settling
// (verifying), and at 100% it is not imported meanwhile. A torrent stopped
// for a missing file stays stopped while it is checked: if the check finds
// all the data it had (the file put back), it starts again; if it finds
// less, it goes back in error, and nothing is fetched (Redownload does).
func (e *Engine) Recheck(_ context.Context, hash string) error {
	return e.verify("check torrent again", hash, false)
}

// Redownload takes a torrent stopped for a missing file out of its error
// and checks its data again, fetching what is not there: the pieces of the
// file missing come again from the peers. A torrent paused stays paused.
func (e *Engine) Redownload(_ context.Context, hash string) error {
	return e.verify("download torrent again", hash, true)
}

// verify checks every piece of a torrent again in the background; with
// fetch the torrent with a missing file gets its data again (Redownload).
func (e *Engine) verify(op, hash string, fetch bool) error {
	en, err := e.control(op, hash)
	if err != nil {
		return err
	}
	e.mu.Lock()
	invalid, conflict, diskHeld := en.invalid, en.conflict, en.diskHeld
	e.mu.Unlock()
	if diskHeld {
		return fmt.Errorf("%s %s: %w", op, hash, download.ErrDiskGone)
	}
	if invalid {
		// Refused by the storage, before or after its metadata.
		return fmt.Errorf("%s %s: %w", op, hash, download.ErrUnsafePaths)
	}
	if conflict {
		// Its files are another torrent's: never checked as its own.
		return fmt.Errorf("%s %s: %w", op, hash, download.ErrFilesTaken)
	}
	info := infoOf(en.t)
	if info == nil {
		return fmt.Errorf("%s %s: no metadata yet", op, hash)
	}
	if fetch {
		if err := e.askRefetch(en); err != nil {
			return fmt.Errorf("%s %s: %w", op, hash, err)
		}
	}
	before := verifiedBytes(verifiedRanges(en.t, info), 0, en.t.Length())
	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		return fmt.Errorf("%s %s: %w", op, hash, e.unreachable(op))
	}
	if en.verifying {
		e.mu.Unlock()
		return nil
	}
	if en.invalid {
		e.mu.Unlock()
		return fmt.Errorf("%s %s: %w", op, hash, download.ErrUnsafePaths)
	}
	if en.conflict {
		e.mu.Unlock()
		return fmt.Errorf("%s %s: %w", op, hash, download.ErrFilesTaken)
	}
	if en.inWhenInfo {
		// Its judgement or its start is on (whenInfo, up to DownloadAll):
		// that check may have read its files before they were all there (a
		// file copied in meanwhile), so the Recheck is kept (recheckAfter)
		// and starts at the end of whenInfo (endWhenInfo), once whatever
		// the number asked meanwhile; a Redownload fetches there only if a
		// file is missing then. After invalid and conflict, whose errors
		// always come out (message 068); D46.
		en.recheckAfter = true
		en.recheckFetch = en.recheckFetch || fetch
		e.mu.Unlock()
		return nil
	}
	if en.checkFailed {
		// Its judgement left pieces of unknown completion (knowRest), and
		// whenInfo is over: Recheck and Redownload judge it again, as at
		// its add (checkForeign, then marked and every piece asked for).
		en.checkFailed, en.judging, en.inWhenInfo = false, true, true
		keep := en.judgeKeep
		e.wg.Add(1)
		e.mu.Unlock()
		e.syncData(en, "judge again")
		e.applyBudget()
		go e.whenInfo(en, keep)
		return nil
	}
	missing, paused, fault, startCheck := en.missing, en.paused, en.writeFault, en.startCheck
	if missing != "" && !fault && !en.complete.IsZero() && !en.refetch {
		// A complete torrent has them all: after a restart the library
		// counts none of the pieces of a file that is not there, and what
		// it had before tells nothing.
		before = en.t.Length()
	}
	if fetch && missing == "" {
		e.mu.Unlock()
		return fmt.Errorf("%s %s: no file is missing", op, hash)
	}
	// Out of the error while it is checked: the check of the files waits
	// for the end (checkFiles skips a torrent verifying). A torrent stopped
	// and only checked again keeps its data stopped until the end
	// (checkHeld): the check fetches nothing.
	en.missing, en.writeFault, en.verifying, en.startCheck = "", false, true, false
	en.checkHeld = missing != "" && !fetch
	e.wg.Add(1) // Close waits for it to end
	e.mu.Unlock()
	// Another try for a storage that failed to keep a piece (checkWrites):
	// its count starts again.
	en.t.ForgetMarkCompleteFailures()
	// Its pieces not known in the database while it is checked (the
	// library keeps them in memory): a piece found not complete whose state
	// comes after the close is left not known, never complete, and the
	// library checks it again at the next start.
	if err := e.pc.Forget(en.t.InfoHash()); err != nil {
		e.log().Warn("embedded: forgetting the pieces of a torrent checked again", "hash", en.hash(), "err", err)
	}
	// A torrent checked again does not count for the queue meanwhile: out
	// of it if it was there, its data still held (queueHeld) until the end.
	e.applyBudget()
	if fetch && !paused {
		e.release(en, "download again")
	}
	go func() {
		defer e.wg.Done()
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		go func() {
			select {
			case <-e.stop:
				cancel()
			case <-ctx.Done():
			}
		}()
		// Since v1.63.0 (#1221, #1225) the check returns once the pieces
		// are marked in the storage: what it found is read at once.
		err := en.t.VerifyDataContext(ctx)
		if ctx.Err() != nil {
			// Cut by the close: the pieces not checked yet are not known in
			// the database, and the library checks them at the next start.
			e.mu.Lock()
			en.verifying, en.checkHeld = false, false
			e.mu.Unlock()
			e.log().Info("embedded: check again cut by the close: the pieces left are checked at the next start", "hash", en.hash())
			return
		}
		if h := testHookVerifySettled.Load(); h != nil {
			(*h)(false)
		}
		ranges := verifiedRanges(en.t, info)
		after := verifiedBytes(ranges, 0, en.t.Length())
		if startCheck {
			// No file is missing: the one told is the first with data wrong.
			missing = pieceFile(info, en.t.Files(), firstGap(ranges, info))
		}
		if h := testHookVerifySettled.Load(); h != nil {
			(*h)(true)
		}
		e.mu.Lock()
		if !slices.Contains(e.entries, en) {
			// Removed meanwhile (Delete, the end of its seeding: they do not
			// wait for a check): what the check found is not its own any
			// more, and nothing is decided or allowed on it (found by the
			// fourth review of 21 November, note 1). As remove looks.
			en.verifying, en.checkHeld = false, false
			e.mu.Unlock()
			e.log().Info("embedded: check again cut: the torrent was removed", "hash", en.hash())
			return
		}
		en.verifying, en.checkHeld, en.filesAt = false, false, time.Time{}
		lost := missing != "" && !fetch && after < before
		if lost {
			en.missing, en.writeFault = missing, fault
		}
		paused = en.paused
		e.mu.Unlock()
		// It counts for the queue again: it may wait there, and the data
		// the queue held are given back if it does not.
		e.applyBudget()
		if err != nil && ctx.Err() == nil && !errors.Is(err, context.Canceled) {
			e.log().Warn("embedded: checking a torrent again", "hash", en.hash(), "err", err)
		}
		// Its data as its flags want them now, whatever happened during the
		// check (R1.3: the brake let go meanwhile).
		switch {
		case lost:
			e.syncData(en, "check end")
			e.log().Warn("embedded: torrent checked again, data still missing: it stays stopped", "hash", en.hash(), "file", missing,
				"bytes_before", before, "bytes_after", after)
		case missing != "" && !fetch && !paused:
			// The data are all back: the torrent goes again, unless it
			// waits in the queue.
			e.release(en, "data back")
			e.log().Info("embedded: torrent checked again, its data are back", "hash", en.hash())
		default:
			e.syncData(en, "check end")
			e.log().Info("embedded: torrent checked again", "hash", en.hash(), "bytes", after)
		}
	}()
	return nil
}

// firstGap is the first piece the ranges do not cover (rangesOf).
func firstGap(ranges [][2]int64, info *metainfo.Info) int {
	var end int64
	for _, r := range ranges {
		if r[0] > end {
			break
		}
		end = r[1]
	}
	return int(end / info.PieceLength)
}

// askRefetch marks a complete torrent whose data are asked again, in the
// database before any of them is: a stop halfway leaves its files missing on
// purpose, and the next start goes on (diskcheck.go). The mark goes when the
// torrent is complete again (the sampler), or when a file of it goes
// missing again (checkFiles).
func (e *Engine) askRefetch(en *entry) error {
	e.mu.Lock()
	ask := en.missing != "" && !en.complete.IsZero() && !en.refetch
	if ask {
		en.refetch = true
	}
	e.mu.Unlock()
	if !ask {
		return nil
	}
	if err := e.save(); err != nil {
		e.mu.Lock()
		en.refetch = false
		e.mu.Unlock()
		return fmt.Errorf("keeping it in the database: %w", err)
	}
	return nil
}

// testHookVerifySettled runs in a check again once the marks are done:
// before what the check found is read (false) and after (true). Nil in
// production.
var testHookVerifySettled atomic.Pointer[func(afterRead bool)]

// Adopt makes a torrent added by hand one of the requests: List and Get
// show it from now on.
func (e *Engine) Adopt(_ context.Context, hash string) error {
	en, err := e.control("adopt torrent", hash)
	if err != nil {
		return err
	}
	role, err := e.setRole(en, Manual, Managed)
	switch {
	case err != nil:
		return fmt.Errorf("adopt torrent %s: %w", hash, err)
	case role == Managed, role == Manual:
		return nil
	}
	return fmt.Errorf("adopt torrent %s: it is %s, not added by hand", hash, role)
}

// setRole changes the role of a torrent from one to another and saves it
// at once (only the role, under saveMu, so that no save writes it
// meanwhile): if the database does not take it, the role in memory goes
// back and the error is returned, so that memory and database never
// disagree (an adoption whose role was not saved would come back as a
// torrent added by hand at the next start). It returns the role the
// torrent had; another than from is left as it is, with no error.
func (e *Engine) setRole(en *entry, from, to Role) (Role, error) {
	e.saveMu.Lock()
	defer e.saveMu.Unlock()
	e.mu.Lock()
	role := en.role
	if role != from {
		e.mu.Unlock()
		return role, nil
	}
	en.role = to
	if to == Retiring {
		en.retireHits = 0
	}
	e.mu.Unlock()
	if err := e.cfg.DB.SetEngineTorrentRole(context.Background(), en.hash(), string(to)); err != nil {
		e.mu.Lock()
		en.role = role
		e.mu.Unlock()
		return role, fmt.Errorf("saving the role %s: %w", to, err)
	}
	return role, nil
}

// Release gives back to the hand a torrent of the requests: the inverse of
// Adopt, for an adoption whose grab could not be recorded. A torrent added
// by hand already is left as it is; a retiring one is refused. Whether a
// grab still uses it is for the caller to check.
func (e *Engine) Release(_ context.Context, hash string) error {
	en, err := e.control("release torrent", hash)
	if err != nil {
		return err
	}
	role, err := e.setRole(en, Managed, Manual)
	switch {
	case err != nil:
		return fmt.Errorf("release torrent %s: %w", hash, err)
	case role == Manual, role == Managed:
		return nil
	}
	return fmt.Errorf("release torrent %s: it is %s, not of the requests", hash, role)
}

// FilesOf returns the files of a torrent of any role, as Files does for
// those of the requests: for the plan that links a torrent added by hand.
func (e *Engine) FilesOf(_ context.Context, hash string) ([]download.File, error) {
	en, err := e.control("torrent files", hash)
	if err != nil {
		return nil, err
	}
	return e.filesOf(en), nil
}

// seedRatio is the ratio of a torrent: bytes sent over bytes received; for
// a torrent not downloaded by the engine (complete when it was added,
// adopted, counters lost: received under its size), bytes sent over its
// size. 0 without a size.
func seedRatio(uploaded, downloaded, size int64) float64 {
	if size <= 0 {
		return 0
	}
	if downloaded < size {
		return float64(uploaded) / float64(size)
	}
	return float64(uploaded) / float64(downloaded)
}
