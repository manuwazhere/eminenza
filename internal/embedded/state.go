package embedded

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/anacrolix/torrent/bencode"
	"github.com/anacrolix/torrent/metainfo"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/store"
)

// The torrents of the engine are kept in the app's database (Config.DB): a
// row for each, with its role, its metainfo (or the magnet it came from,
// until its metadata come), and what the engine cannot learn again. The
// completed pieces are in the bolt database of TORRENT_STATE_DIR.

// saveEvery is how often the torrents are saved anyway, for the bytes moved.
const saveEvery = 5 * time.Minute

// saveRetry is how soon a save that failed (the database busy, the disk
// full) is tried again.
const saveRetry = time.Minute

func (e *Engine) log() *slog.Logger { return slog.Default() }

// save writes the torrents, unless the engine is closed: Close saves last.
func (e *Engine) save() error {
	e.mu.Lock()
	closed := e.closed
	e.mu.Unlock()
	if closed {
		return nil
	}
	return e.saveState()
}

// saveState writes what changes of the torrents while they run, and the
// removals that failed before. Saves are one at a time (saveMu), so an older
// state never overwrites a newer one; mu is not held while the database
// writes, and the library is read without it. A failure is a warning with
// the count of failures so far, and the save is tried again later
// (saveRetry): it never stops the engine.
func (e *Engine) saveState() error {
	e.saveMu.Lock()
	defer e.saveMu.Unlock()
	e.mu.Lock()
	entries := make([]*entry, 0, len(e.entries))
	for _, en := range e.entries {
		if en.t != nil {
			entries = append(entries, en)
		}
	}
	e.mu.Unlock()
	rows := make([]store.EngineTorrent, 0, len(entries))
	var moved store.EngineMoved // the new part of the counters, for the totals of all time
	for _, en := range entries {
		st := en.t.Stats()
		var content string
		if info := infoOf(en.t); info != nil {
			content = filepath.Join(e.cfg.DownloadDir, info.BestName())
		}
		e.mu.Lock()
		up, down := en.uploadedBase+st.BytesWrittenData.Int64(), en.downloadedBase+st.BytesReadUsefulData.Int64()
		moved.Uploaded += max(up-en.savedUp, 0)
		moved.Downloaded += max(down-en.savedDown, 0)
		rows = append(rows, store.EngineTorrent{
			Hash: en.hash(), V1: en.hashes.V1, V2: en.hashes.V2, Role: string(en.role), ContentPath: content,
			Trackers: en.trackers, CompleteAt: en.complete, Paused: en.paused, IgnoreMax: en.ignoreMax, Refetch: en.refetch,
			Uploaded:   up,
			Downloaded: down,
		})
		e.mu.Unlock()
	}
	ctx := context.Background()
	err := e.retryDeletes(ctx)
	if err == nil {
		err = e.cfg.DB.SaveEngineTorrents(ctx, rows, moved)
	}
	if err != nil {
		return e.saveFailed("saving the torrents in the database", err)
	}
	// The counters written are in the totals.
	e.mu.Lock()
	e.allTime = addMoved(e.allTime, moved)
	for i, en := range entries {
		en.savedUp, en.savedDown = rows[i].Uploaded, rows[i].Downloaded
	}
	e.mu.Unlock()
	return nil
}

// saveFailed counts a write to the database that failed and tells it.
// Under saveMu.
func (e *Engine) saveFailed(what string, err error) error {
	n := e.saveErrors.Add(1)
	e.log().Warn("embedded: "+what+"; tried again later", "failures", n, "err", err)
	return fmt.Errorf("embedded: %s: %w", what, err)
}

// pendingDelete is a removal from the database that failed: the hash of
// the row, and the bytes its torrent moved since its last save, added to
// the totals when the row goes.
type pendingDelete struct {
	hash  string
	moved store.EngineMoved
}

// retryDeletes removes from the database the torrents whose removal failed
// before. Under saveMu.
func (e *Engine) retryDeletes(ctx context.Context) error {
	for len(e.pendingDeletes) > 0 {
		if err := e.deleteRow(ctx, e.pendingDeletes[0]); err != nil {
			return err
		}
		e.pendingDeletes = e.pendingDeletes[1:]
	}
	return nil
}

// deleteRow deletes the row of a pending removal, its bytes into the
// totals in the same transaction. Under saveMu.
func (e *Engine) deleteRow(ctx context.Context, p pendingDelete) error {
	if err := e.cfg.DB.DeleteEngineTorrent(ctx, p.hash, p.moved); err != nil {
		return err
	}
	e.mu.Lock()
	e.allTime = addMoved(e.allTime, p.moved)
	e.pendingMoved = subMoved(e.pendingMoved, p.moved)
	e.mu.Unlock()
	return nil
}

// keep writes the row of a torrent about to be added, before the library
// has it: a torrent whose row could not be written is not added. A removal
// of the same hash that failed before is done first, or the new row would
// go with it.
func (e *Engine) keep(ctx context.Context, row store.EngineTorrent) error {
	e.saveMu.Lock()
	defer e.saveMu.Unlock()
	if i := slices.IndexFunc(e.pendingDeletes, func(p pendingDelete) bool { return p.hash == row.Hash }); i >= 0 {
		if err := e.deleteRow(ctx, e.pendingDeletes[i]); err != nil {
			return err
		}
		e.pendingDeletes = slices.Delete(e.pendingDeletes, i, i+1)
	}
	return e.cfg.DB.AddEngineTorrent(ctx, row)
}

// forget removes the row of a torrent; a failure is tried again at the next
// save. en is the torrent removed, with its counters read before the
// library let it go (down, up): what they have more than its row goes into
// the totals of all time in the transaction that deletes the row. nil for a
// row with no torrent running (its bytes are those of the row, already
// counted).
func (e *Engine) forget(hash string, en *entry, down, up int64) {
	e.saveMu.Lock()
	defer e.saveMu.Unlock()
	p := pendingDelete{hash: hash}
	if en != nil {
		e.mu.Lock()
		// Under saveMu: no save runs, savedDown and savedUp are those of
		// the row.
		p.moved = store.EngineMoved{Downloaded: max(down-en.savedDown, 0), Uploaded: max(up-en.savedUp, 0)}
		en.savedDown, en.savedUp = max(down, en.savedDown), max(up, en.savedUp)
		e.pendingMoved = addMoved(e.pendingMoved, p.moved)
		e.mu.Unlock()
	}
	if err := e.deleteRow(context.Background(), p); err != nil {
		e.pendingDeletes = append(e.pendingDeletes, p)
		e.saveFailed("removing a torrent from the database", err)
	}
}

// writeAtomic writes a file through a temporary one in the same folder,
// synced and renamed over it: a crash leaves the old file or the new one.
func writeAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	f, err := os.CreateTemp(dir, "."+filepath.Base(path)+".*")
	if err != nil {
		return fmt.Errorf("embedded: write %s: %w", path, err)
	}
	tmp := f.Name()
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp, path)
	}
	if err != nil {
		os.Remove(tmp)
		return fmt.Errorf("embedded: write %s: %w", path, err)
	}
	if d, err := os.Open(dir); err == nil {
		d.Sync()
		d.Close()
	}
	return nil
}

// restore adds the torrents of the database, as they were: role, pause,
// time added, trackers by name, bytes moved. The completed pieces are in the
// bolt database: nothing is downloaded again. What does not match between
// the database and the disk is reconciled (reconcile.go): a torrent whose
// metainfo or magnet cannot be read goes, a retiring one with no file goes,
// and a .torrent left in the state folder with no row comes in by hand.
// What the start saw of the files of the complete ones (surveyDisk) decides
// whether each may download (diskcheck.go).
func (e *Engine) restore(ctx context.Context, disk diskSurvey) error {
	rows, err := e.cfg.DB.EngineTorrents(ctx)
	if err != nil {
		return fmt.Errorf("embedded: the torrents of the database: %w", err)
	}
	overlap := overlapping(rows)
	for _, r := range rows {
		if r.Removing > 0 {
			if disk.gone {
				// Its files may be on the disk that is not there: the
				// next start completes it.
				e.log().Warn("embedded: removal cut halfway left for a start with the disk of the downloads", "name", rowName(r), "hash", r.Hash)
				continue
			}
			e.finishRemoval(r, rows)
			continue
		}
		if older, ok := overlap[r.Hash]; ok {
			// Two torrents in the same place, from before the check of the
			// places (guardedStore): the older one stays, this one goes,
			// its files left (they are the other's too).
			e.log().Warn("embedded: torrent of the database in the place of an older one: removed from the database, files left",
				"name", rowName(r), "hash", r.Hash, "older", older, "path", r.ContentPath)
			e.forgetRow(r.Hash)
			continue
		}
		copied := isCopied(r)
		s, err := e.savedSpec(ctx, r)
		if err != nil && e.cfg.Waiting {
			e.log().Warn("embedded: torrent unreadable after a restore: its row is left until the person goes on", "hash", r.Hash, "err", err)
			continue
		}
		if err != nil {
			e.dropUnreadable(r, rows, err)
			continue
		}
		if Role(r.Role) == Retiring && !copied && !e.cfg.Waiting && !disk.gone && !e.anyFileOf(specInfo(s)) {
			e.dropRetiringWithoutFiles(r, specInfo(s))
			continue
		}
		o := addOpts{role: Role(r.Role), paused: r.Paused, added: r.AddedAt, trackers: r.Trackers, uploaded: r.Uploaded, downloaded: r.Downloaded,
			complete: r.CompleteAt, ignoreMax: r.IgnoreMax, kept: true, owned: !r.OwnedAt.IsZero(), invalid: r.Invalid, refetch: r.Refetch, copied: copied}
		disk.apply(r, &o)
		look, looked := disk.looks[r.Hash]
		switch {
		case o.missing != "":
			if !disk.gone {
				e.log().Warn("embedded: a file of a complete torrent is missing on the disk at the start; the torrent is stopped, nothing is downloaded",
					"hash", r.Hash, "file", o.missing)
			}
		case o.diskHeld:
			// What the completion has of it stays: the library would mark
			// not complete the pieces of the files it does not find.
			e.pc.Freeze(specKey(s))
		case looked && !o.invalid && (copied || e.cfg.FromCopy &&
			(!e.pc.AllComplete(specKey(s), specInfo(s).NumPieces()) || checkAgain(e.last, r.CompleteAt, specInfo(s), e.cfg.DownloadDir))):
			// The files may not be those of the copy: all of them are read
			// with the data stopped, so that one changed here is never
			// fetched over, after a stop that was not clean either. A retiring
			// one at every start, since it takes its files away.
			o.missing, o.startCheck = look.first, true
		case checkAgain(e.last, r.CompleteAt, specInfo(s), e.cfg.DownloadDir):
			// Its pieces are forgotten: the library checks each of them
			// from the disk, as for a torrent added with its files there.
			if err := e.pc.Forget(specKey(s)); err != nil {
				e.log().Warn("embedded: torrent of the database left out", "hash", r.Hash, "err", err)
				continue
			}
			e.log().Info("embedded: torrent checked again after a stop that was not clean", "hash", r.Hash)
		case looked && !o.invalid && !e.pc.AllComplete(specKey(s), specInfo(s).NumPieces()):
			// The files are there and the completion does not have all of
			// its pieces: they were away at an earlier start. Checked from
			// the disk with its data stopped; never fetched over them.
			o.missing, o.startCheck = look.first, true
			e.log().Info("embedded: the files of a complete torrent are back on the disk: checked before anything is downloaded", "hash", r.Hash)
		}
		if err := e.addSpecsWhen(ctx, []spec{s}, []addOpts{o}, false); err != nil {
			e.log().Warn("embedded: torrent of the database left out", "hash", r.Hash, "err", err)
		}
	}
	e.addLeftovers(ctx, rows)
	return nil
}

// overlapping finds the rows in the same place as an older row (by
// AddedAt, then hash): each with the hash of the older one. Only rows whose
// place is sure count: not being removed, with metadata that can be read
// (a magnet without them, or an unreadable row, has no sure place; the
// check of the places, guardedStore, judges it when its metadata come).
func overlapping(rows []store.EngineTorrent) map[string]string {
	live := slices.DeleteFunc(slices.Clone(rows), func(r store.EngineTorrent) bool {
		if r.Removing > 0 || r.ContentPath == "" || r.Metainfo == nil {
			return true
		}
		_, err := fileSpec(r.Metainfo)
		return err != nil
	})
	slices.SortFunc(live, func(a, b store.EngineTorrent) int {
		if c := a.AddedAt.Compare(b.AddedAt); c != 0 {
			return c
		}
		return strings.Compare(a.Hash, b.Hash)
	})
	out := map[string]string{}
	for i, r := range live {
		for _, o := range live[:i] {
			if _, gone := out[o.Hash]; !gone && samePlace(o.ContentPath, r.ContentPath) {
				out[r.Hash] = o.Hash
				break
			}
		}
	}
	return out
}

// specKey is the hash the library keeps the pieces of a spec under, in the
// completion: its InfoHash, v1, or else v2 cut to 20 bytes.
func specKey(s spec) metainfo.Hash {
	if s.ts.InfoHash.IsZero() && s.ts.InfoHashV2.Ok {
		return *s.ts.InfoHashV2.Value.ToShort()
	}
	return s.ts.InfoHash
}

// specInfo is the metadata of a spec, nil for a magnet without them.
func specInfo(s spec) *metainfo.Info {
	if len(s.ts.InfoBytes) == 0 {
		return nil
	}
	var info metainfo.Info
	if err := bencode.Unmarshal(s.ts.InfoBytes, &info); err != nil {
		return nil
	}
	return &info
}

// savedSpec is a torrent of the database: from its metainfo, or else from
// its magnet.
func (e *Engine) savedSpec(ctx context.Context, r store.EngineTorrent) (spec, error) {
	if r.Metainfo != nil {
		return fileSpec(r.Metainfo)
	}
	if r.Magnet == "" {
		return spec{}, errors.New("no metainfo and no magnet")
	}
	s, err := e.urlSpec(ctx, r.Magnet)
	if err != nil && !errors.Is(err, download.ErrRejected) {
		return spec{}, err
	}
	return s, err
}
