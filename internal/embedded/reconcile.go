package embedded

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/anacrolix/torrent/metainfo"
	"github.com/anacrolix/torrent/storage"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/store"
)

// At the start the torrents of the database are added again (restore), and
// what does not match between the database and the disk is reconciled here:
//
//   - a row whose metainfo (or magnet) cannot be read goes from the database;
//     so does one whose files would go outside its folder (validPaths), with
//     no file touched; for any other retiring torrent its files go too, from its content path, when
//     download.FilesRemovable allows it and no other torrent has the same
//     content path: a retiring torrent never leaves files with no torrent;
//   - a retiring torrent with no file of it on the disk goes from the
//     database (it has nothing left to seed);
//   - of one that came with a copy (isCopied) neither: unreadable, it goes
//     without its files, and not before the person goes on; with no file it
//     stays, in «missing files»;
//   - a .torrent in TORRENT_STATE_DIR/torrents/ that no row has is added as a
//     torrent added by hand (manual), never as one of the requests. Since the
//     import of state.json the engine writes nothing there: such a file was
//     left by a binary from before the database (not imported: the database
//     won) or copied there by hand.
//
// A torrent whose state folder is lost (no bolt, no mark) needs nothing
// here: without the mark of a clean stop every torrent is checked again from
// the disk (shutdown.go), and its files make it complete again.

// finishRemoval completes at the start a removal cut halfway: its row was
// marked (removing) before the torrent was dropped, and the row is deleted
// last. The torrent is not added again; with the files (2) they go, from
// the paths of its metadata, only inside the folder of the downloads and
// when no other row has files in the same place (the guard of remove);
// its completed pieces are forgotten, then the row. Its bytes are already
// in the totals with the row. A file already gone is no error; a failure
// leaves the row marked, and the next start tries again.
func (e *Engine) finishRemoval(r store.EngineTorrent, rows []store.EngineTorrent) {
	log := e.log().With("hash", r.Hash, "name", rowName(r), "with_files", r.Removing == 2)
	log.Warn("embedded: removal cut halfway (a stop in the middle): completed now")
	s, err := e.savedSpec(context.Background(), r)
	if err == nil {
		if err := e.pc.Forget(specKey(s)); err != nil {
			log.Warn("embedded: forgetting the pieces of a torrent removed: the row stays, tried again at the next start", "err", err)
			return
		}
	}
	if info := specInfo(s); r.Removing == 2 && err == nil && info != nil {
		content := filepath.Join(e.cfg.DownloadDir, info.BestName())
		other := ""
		for _, o := range rows {
			if o.Hash != r.Hash && o.ContentPath != "" && samePlace(o.ContentPath, content) {
				other = o.Hash
				break
			}
		}
		switch {
		case !download.FilesRemovable(e.cfg.DownloadDir, content):
			log.Warn("embedded: files of a torrent removed left: outside the folder of the downloads", "path", content)
		case other != "":
			log.Warn("embedded: files of a torrent removed left: another torrent has them", "other", other, "path", content)
		default:
			paths := e.paths(info)
			for _, p := range paths {
				if err := os.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
					log.Warn("embedded: removing a file of a torrent removed: the row stays, tried again at the next start", "path", p, "err", err)
					return
				}
			}
			if info.IsDir() && !singleV2(info) {
				pruneEmpty(content, paths)
			}
		}
	}
	e.forgetRow(r.Hash)
}

// dropUnreadable removes a row whose torrent cannot be read; of a retiring
// one, the files too. rows are all the rows of the database.
func (e *Engine) dropUnreadable(r store.EngineTorrent, rows []store.EngineTorrent, cause error) {
	if errors.Is(cause, download.ErrUnsafePaths) {
		// Kept by a binary from before the check (validPaths): not added
		// again, and no file touched, whatever its role: its paths are
		// outside its folder.
		e.log().Warn("embedded: torrent of the database refused, its files would go outside its folder: removed from the database, files left",
			"name", rowName(r), "hash", r.Hash, "role", r.Role, "err", cause)
		e.forgetRow(r.Hash)
		return
	}
	if errors.Is(cause, download.ErrUnsupported) {
		// A torrent of v2 only, kept by a binary from before the refusal
		// (supported): never added, so none of its files is touched.
		e.log().Warn("embedded: torrent of the database not supported (BitTorrent v2 only): removed from the database, files left",
			"name", rowName(r), "hash", r.Hash, "role", r.Role, "err", cause)
		e.forgetRow(r.Hash)
		return
	}
	e.log().Warn("embedded: torrent of the database unreadable: removed from the database", "hash", r.Hash, "role", r.Role, "err", cause)
	if Role(r.Role) == Retiring && !isCopied(r) {
		e.removeContent(r, rows)
	}
	e.forgetRow(r.Hash)
}

// dropRetiringWithoutFiles removes a retiring torrent none of whose files is
// on the disk, and the empty folders it may have left.
func (e *Engine) dropRetiringWithoutFiles(r store.EngineTorrent, info *metainfo.Info) {
	e.log().Warn("embedded: torrent retiring with no file on the disk: removed from the database", "hash", r.Hash)
	if info != nil && info.IsDir() && !singleV2(info) {
		pruneEmpty(filepath.Join(e.cfg.DownloadDir, info.BestName()), e.paths(info))
	}
	e.forgetRow(r.Hash)
}

// forgetRow removes a row and the .torrent a binary from before the
// database kept for it, so that the file does not come back as a torrent
// added by hand.
func (e *Engine) forgetRow(hash string) {
	e.forget(hash, nil, 0, 0)
	e.removeLegacyTorrentFile(hash)
}

// removeLegacyTorrentFile removes the .torrent a binary from before the
// database kept in torrents/; none is not an error.
func (e *Engine) removeLegacyTorrentFile(hash string) {
	if err := os.Remove(e.torrentFilePath(hash)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		e.log().Warn("embedded: removing a .torrent kept by a binary from before the database", "hash", hash, "err", err)
	}
}

// removeContent removes the content of a retiring torrent whose metainfo
// cannot be read, from its content path: a file, or the folder of the
// torrent with all it has. Not when FilesRemovable refuses, nor when another
// torrent has the same content path: then the files stay, with a warning.
func (e *Engine) removeContent(r store.EngineTorrent, rows []store.EngineTorrent) {
	if !download.FilesRemovable(e.cfg.DownloadDir, r.ContentPath) {
		if r.ContentPath != "" {
			e.log().Warn("embedded: files of a retiring torrent left: outside the folder of the downloads", "hash", r.Hash, "path", r.ContentPath)
		}
		return
	}
	for _, o := range rows {
		if o.Hash != r.Hash && filepath.Clean(o.ContentPath) == filepath.Clean(r.ContentPath) {
			e.log().Warn("embedded: files of a retiring torrent left: another torrent has them", "hash", r.Hash, "other", o.Hash, "path", r.ContentPath)
			return
		}
	}
	if err := os.RemoveAll(r.ContentPath); err != nil {
		e.log().Warn("embedded: removing the files of a retiring torrent", "hash", r.Hash, "path", r.ContentPath, "err", err)
		return
	}
	e.log().Info("embedded: files of a retiring torrent removed", "hash", r.Hash, "path", r.ContentPath)
}

// paths are the files of a torrent under DOWNLOAD_DIR, as the storage keeps
// them.
func (e *Engine) paths(info *metainfo.Info) []string {
	var out []string
	for _, fi := range info.UpvertedFiles() {
		out = append(out, filepath.Join(e.cfg.DownloadDir, storagePath(storage.FilePathMakerOpts{Info: info, File: &fi})))
	}
	return out
}

// anyFileOf reports whether some file of the torrent is on the disk; none
// for a torrent without metadata.
func (e *Engine) anyFileOf(info *metainfo.Info) bool {
	if info == nil {
		return false
	}
	for _, p := range e.paths(info) {
		if _, err := os.Stat(p); err == nil {
			return true
		}
	}
	return false
}

// addLeftovers adds as torrents added by hand the .torrent files of
// torrents/ that no row of the database had (rows: all of them, at the
// start, those removed meanwhile included).
func (e *Engine) addLeftovers(ctx context.Context, rows []store.EngineTorrent) {
	dir := filepath.Join(e.cfg.StateDir, "torrents")
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return
	}
	if err != nil {
		e.log().Warn("embedded: reading the .torrent files of the state folder", "dir", dir, "err", err)
		return
	}
	known := map[string]bool{}
	for _, r := range rows {
		for _, h := range []string{r.Hash, r.V1, r.V2} {
			if h != "" {
				known[strings.ToLower(h)] = true
			}
		}
	}
	for _, de := range entries {
		if de.IsDir() || !strings.HasSuffix(de.Name(), ".torrent") {
			continue
		}
		path := filepath.Join(dir, de.Name())
		data, err := os.ReadFile(path)
		if err != nil {
			e.log().Warn("embedded: .torrent of the state folder unreadable: left as it is", "file", path, "err", err)
			continue
		}
		hs, err := indexer.TorrentHashes(data)
		if err != nil {
			e.log().Warn("embedded: .torrent of the state folder unreadable: left as it is", "file", path, "err", err)
			continue
		}
		if known[strings.ToLower(hs.V1)] || known[strings.ToLower(hs.V2)] || known[strings.ToLower(hs.Primary())] {
			continue
		}
		s, err := fileSpec(data)
		if err != nil {
			e.log().Warn("embedded: .torrent of the state folder unreadable: left as it is", "file", path, "err", err)
			continue
		}
		// Not trusted: nothing says it was judged, so checkForeign judges
		// the files at its paths before any piece is asked for.
		o := addOpts{role: Manual, added: e.now(), trackers: s.ts.Trackers}
		if err := e.addSpecsWhen(ctx, []spec{s}, []addOpts{o}, false); err != nil {
			e.log().Warn("embedded: .torrent of the state folder with no row in the database not added", "file", path, "err", err)
			continue
		}
		known[strings.ToLower(hs.Primary())] = true
		e.log().Warn("embedded: .torrent of the state folder with no row in the database: added as a torrent added by hand", "file", path, "hash", hs.Primary())
	}
}

// rowName is the name of the torrent of a row, from its metainfo; "" when
// it cannot be read.
func rowName(r store.EngineTorrent) string {
	if r.Metainfo == nil {
		return ""
	}
	mi, err := metainfo.Load(bytes.NewReader(r.Metainfo))
	if err != nil {
		return ""
	}
	info, err := mi.UnmarshalInfo()
	if err != nil {
		return ""
	}
	return info.BestName()
}
