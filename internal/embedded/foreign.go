package embedded

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sync"

	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/metainfo"

	"github.com/manuwazhere/eminenza/internal/download"
)

// errStopped is checkForeign's when the torrent or the engine closed
// meanwhile: nothing to decide.
var errStopped = errors.New("closed while its files were checked")

// errCheckFailed is a judgement that left pieces whose completion is not
// known after knowRest checked them twice (checkFailedNow).
var errCheckFailed = errors.New("pieces of unknown completion after the judgement")

// checkForeign judges the files of a torrent that are on the disk before it
// asks for any piece, unless the torrent is one of the database judged in
// an earlier run (trust: its files are its own). A file there is judged by its contents,
// never by its name: no torrent of the engine claims it (guardedStore), so
// it may be the torrent's own (kept after a removal, added again to seed)
// or another torrent's (a release with the same name and other contents).
// A file with another size is another's at once; otherwise every piece
// that touches one of those files is checked, one at a time in the order
// of the torrent (read only: no piece is asked for, so nothing is written),
// and all must match. A piece that also
// touches a file not there cannot match: in conflict as well. The error is
// ErrFilesTaken for a conflict, errStopped when closed meanwhile.
func (e *Engine) checkForeign(en *entry, t *torrent.Torrent, info *metainfo.Info) error {
	e.mu.Lock()
	hs := en.hashes
	e.mu.Unlock()
	if e.guard.isTrusted(hs) {
		return nil
	}
	var there []*torrent.File
	for _, f := range t.Files() {
		if f.Length() == 0 {
			continue // judged by guardedStore.check: an empty file there is harmless
		}
		p := filepath.Join(e.cfg.DownloadDir, filepath.FromSlash(filePath(info, f)))
		fi, err := os.Stat(p)
		switch {
		case errors.Is(err, os.ErrNotExist):
			continue
		case err != nil:
			return fmt.Errorf("%s: not readable (%v): %w", p, err, download.ErrFilesTaken)
		case !fi.Mode().IsRegular():
			return fmt.Errorf("%s: not a file: %w", p, download.ErrFilesTaken)
		case fi.Size() != f.Length():
			return fmt.Errorf("%s: %d bytes on the disk, %d in the torrent: %w", p, fi.Size(), f.Length(), download.ErrFilesTaken)
		}
		there = append(there, f)
	}
	if len(there) == 0 {
		return e.knowRest(t, nil)
	}
	pieces := map[int]bool{}
	for _, f := range there {
		for i := f.BeginPieceIndex(); i < f.EndPieceIndex(); i++ {
			pieces[i] = true
		}
	}
	// In the order of the file, not the map's: read at random, the
	// read-ahead of the kernel reads much the disk does not need (on the
	// the server, 1.39 times the file: message 086).
	order := slices.Sorted(maps.Keys(pieces))
	e.log().Info("embedded: files of a new torrent already on the disk: its pieces on them are checked before any download",
		"hash", en.hash(), "files", len(there), "pieces", len(pieces))
	testHookForeignStart()
	e.mu.Lock()
	en.verifying = true // shown as checking, out of the queue, the brake and the check of the files
	e.mu.Unlock()
	defer func() {
		e.mu.Lock()
		en.verifying = false
		e.mu.Unlock()
		e.applyBudget()
	}()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		select {
		case <-e.stop:
		case <-t.Closed():
		case <-ctx.Done():
		}
		cancel()
	}()
	testHookForeignCheck()
	for _, i := range order {
		if err := t.Piece(i).VerifyDataContext(ctx); err != nil && ctx.Err() == nil {
			return fmt.Errorf("piece %d not checked: %v: %w", i, err, download.ErrFilesTaken)
		}
		if ctx.Err() != nil {
			return errStopped
		}
		// Marked already: since v1.63.0 (#1221, #1225) the check of a piece
		// returns after its mark.
		if !t.PieceState(i).Complete {
			return fmt.Errorf("piece %d of the files on the disk does not match: %w", i, download.ErrFilesTaken)
		}
	}
	return e.knowRest(t, pieces)
}

// knowRestConc is how many pieces knowRest has the library check at once:
// each waits for its own, and the hashers of the torrent take them.
const knowRestConc = 64

// knowRest makes known the completion of the pieces checkForeign did not
// read (those of files not on the disk): with no first check of the
// library (DisableInitialPieceCheck), a piece of unknown completion is
// never asked for. Each is checked by the library: there is no data, the
// hash fails at once, and the library marks it not complete by itself; the
// result counts for nothing else (not a conflict). Pieces still unknown
// are checked once more; then errCheckFailed. errStopped when closed
// meanwhile.
func (e *Engine) knowRest(t *torrent.Torrent, read map[int]bool) error {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		select {
		case <-e.stop:
		case <-t.Closed():
		case <-ctx.Done():
		}
		cancel()
	}()
	unknown := func() []int {
		var out []int
		for i := range t.NumPieces() {
			if !read[i] && (!t.PieceState(i).Ok || testHookKnowRestSkip(i)) {
				out = append(out, i)
			}
		}
		return out
	}
	for range 2 {
		left := unknown()
		if len(left) == 0 {
			return nil
		}
		var wg sync.WaitGroup
		sem := make(chan struct{}, knowRestConc)
		for _, i := range left {
			if testHookKnowRestSkip(i) {
				continue
			}
			sem <- struct{}{}
			wg.Add(1)
			go func() {
				defer wg.Done()
				defer func() { <-sem }()
				_ = t.Piece(i).VerifyDataContext(ctx) // a hash that fails is the answer: not complete
			}()
		}
		wg.Wait()
		if ctx.Err() != nil {
			return errStopped
		}
	}
	if left := unknown(); len(left) > 0 {
		return fmt.Errorf("%d pieces, the first %d: %w", len(left), left[0], errCheckFailed)
	}
	return nil
}

// testHookKnowRestSkip reports whether knowRest leaves the piece unchecked:
// a test leaves pieces of unknown completion. Since v1.64 the library's
// storage says "known incomplete" for a piece whose data are missing, so
// unknown() counts a piece skipped here as unknown, as it was before.
// Always false in production.
var testHookKnowRestSkip = func(int) bool { return false }

// testHookForeignCheck runs when checkForeign starts to check the pieces on
// the files there: a test stops the engine there.
var testHookForeignCheck = func() {}

// testHookForeignStart runs when checkForeign has found files there, before
// it sets verifying: a test holds the judgement there (judging).
var testHookForeignStart = func() {}
