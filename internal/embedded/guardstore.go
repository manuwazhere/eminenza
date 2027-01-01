package embedded

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"

	"github.com/anacrolix/torrent/metainfo"
	"github.com/anacrolix/torrent/storage"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/indexer"
)

// errEmptyFileInUse is the refusal of a torrent with a file of length 0 that
// is on the disk with data: another torrent's (always with ErrUnsafePaths).
var errEmptyFileInUse = errors.New("a file of length 0 of the torrent is on the disk with data, another torrent's")

// guardedStore is the storage of the engine: the library's file storage,
// with a check before it opens a torrent. The library opens the storage as
// soon as it has the metadata (setInfo), before the engine sees them, and
// the file storage creates every file of length 0 at once, truncating it
// (O_TRUNC) when it is there already. A magnet whose metadata come from
// the peers with a file of length 0 in "X/../Y/f" (or with no name, "Y/f")
// would so empty the file of another torrent in DOWNLOAD_DIR/Y, and the
// film of the library it is a hard link of, before any check of the engine.
// Here the paths are checked first (validPaths), and a file of length 0
// that is on the disk already, not as an empty file, refuses the torrent
// too: an empty file of a torrent is never one with data, so that file is
// another torrent's.
//
// Then the place of the torrent, DOWNLOAD_DIR/name, is claimed: a torrent
// whose place is the one of another torrent of the engine (samePlace) is
// refused with ErrFilesTaken, whatever its files, since its writes would
// land on the other's files. A claim goes when its torrent goes
// (forget); while a removal deletes the files there, the claim is marked
// removing and lets a new torrent through: whenInfo then waits for the end
// of the removal before it asks for any piece (and a .torrent is refused
// with ErrBusy at the add).
//
// A refusal is an error to the library (it drops the metadata and asks the
// peers again: the engine closes its connections) and is kept by hash, for
// whenInfo to put the torrent in error: invalid (ErrUnsafePaths, its
// release discarded by the monitor) or in conflict (ErrFilesTaken, a send
// that failed).
//
// Files on the disk that no torrent of the engine claims (files kept after
// a removal, in hard links with the library) are judged by their contents,
// never by their names, in whenInfo (foreign.go): the torrent asks for no
// piece until the pieces on them are checked; all good, they are its own,
// for seeding and for a removal as well (requests.filesVerdict decides as
// for any torrent); one bad, it is in conflict. A torrent of the database
// judged in an earlier run (owned_at; trust) owns the files at its paths:
// they are not checked again. One not judged (in conflict, or stopped while
// its files were checked) is judged again.
type guardedStore struct {
	storage.ClientImplCloser
	root string                                 // DOWNLOAD_DIR, the storage's base
	path func(storage.FilePathMakerOpts) string // the storage's path of a file under root
	// noEmpty: the files of length 0 are not made, since they would make the
	// folder of a disk that is not there (diskcheck.go). Set before any use.
	noEmpty bool

	// mu guards the fields below; never held while calling the storage or
	// the library, and it takes no other lock.
	mu      sync.Mutex
	refused map[string]error // by the hash the library opens with, lower-case hex
	changed chan struct{}    // closed, and replaced, at every new refusal
	claims  map[string]claim // by that hash too
	trusted map[string]bool  // by every short hash of the torrent: a torrent of the database judged before
}

// claim is the place of a torrent whose storage is open.
type claim struct {
	content  string // DOWNLOAD_DIR/name
	removing bool   // its torrent goes with its files: a new torrent may come
}

func newGuardedStore(inner storage.ClientImplCloser, root string, path func(storage.FilePathMakerOpts) string) *guardedStore {
	return &guardedStore{ClientImplCloser: inner, root: root, path: path, refused: map[string]error{}, changed: make(chan struct{}),
		claims: map[string]claim{}, trusted: map[string]bool{}}
}

// OpenTorrent opens the storage of a torrent after the checks, and claims
// its place; refused, the storage is not called and the error is
// ErrUnsafePaths or ErrFilesTaken. A refusal of the storage itself (since
// v1.63.0 it checks the paths of the files on the disk: a symbolic link out
// of DOWNLOAD_DIR, a folder or another thing where a file goes; or any other
// error) is kept as a conflict (ErrFilesTaken): it is the disk, not the
// torrent, and without a refusal kept a magnet would only see the library
// ask for its metadata again, never an error.
func (g *guardedStore) OpenTorrent(ctx context.Context, info *metainfo.Info, ih metainfo.Hash) (storage.TorrentImpl, error) {
	hash := ih.HexString()
	if err := g.check(info); err != nil {
		g.refuse(hash, err)
		return storage.TorrentImpl{}, err
	}
	if err := g.claim(hash, filepath.Join(g.root, info.BestName())); err != nil {
		g.refuse(hash, err)
		return storage.TorrentImpl{}, err
	}
	if g.noEmpty && len(info.Files) > 0 && !info.HasV2() {
		// They hold no byte: the pieces and the other files stay the same.
		cut := *info
		cut.Files = slices.DeleteFunc(slices.Clone(info.Files), func(fi metainfo.FileInfo) bool { return fi.Length == 0 })
		info = &cut
	}
	ti, err := g.ClientImplCloser.OpenTorrent(ctx, info, ih)
	if err != nil {
		g.mu.Lock()
		delete(g.claims, hash)
		g.mu.Unlock()
		if !errors.Is(err, download.ErrUnsafePaths) {
			err = fmt.Errorf("the storage refused it: %w: %w", err, download.ErrFilesTaken)
		}
		g.refuse(hash, err)
	}
	return ti, err
}

// claim takes the place of a torrent, unless another torrent has it.
func (g *guardedStore) claim(hash, content string) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	for h, c := range g.claims {
		if h != hash && !c.removing && samePlace(c.content, content) {
			return fmt.Errorf("%s: the place of the torrent %s: %w", content, h, download.ErrFilesTaken)
		}
	}
	g.claims[hash] = claim{content: content}
	return nil
}

// trust marks a torrent of the database started again that was judged in
// an earlier run (its owned_at): the files at its paths are its own.
func (g *guardedStore) trust(hs indexer.Hashes) {
	g.mu.Lock()
	defer g.mu.Unlock()
	for _, h := range shortHashes(hs) {
		g.trusted[h] = true
	}
}

// isTrusted reports whether a torrent was marked by trust.
func (g *guardedStore) isTrusted(hs indexer.Hashes) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return slices.ContainsFunc(shortHashes(hs), func(h string) bool { return g.trusted[h] })
}

// unclaim leaves the place of a torrent in conflict to others: it never
// writes there.
func (g *guardedStore) unclaim(hs indexer.Hashes) {
	g.mu.Lock()
	defer g.mu.Unlock()
	for _, h := range shortHashes(hs) {
		delete(g.claims, h)
	}
}

// removing marks the claim of a torrent whose files are being deleted.
func (g *guardedStore) removing(hs indexer.Hashes) {
	g.mu.Lock()
	defer g.mu.Unlock()
	for _, h := range shortHashes(hs) {
		if c, ok := g.claims[h]; ok {
			c.removing = true
			g.claims[h] = c
		}
	}
}

// check is validPaths, then no file of length 0 already on the disk but as
// an empty file (followed if a link: the truncation would follow it too).
func (g *guardedStore) check(info *metainfo.Info) error {
	if err := validPaths(info); err != nil {
		return err
	}
	for _, f := range info.UpvertedFiles() {
		if f.Length != 0 {
			continue
		}
		p := filepath.Join(g.root, g.path(storage.FilePathMakerOpts{Info: info, File: &f}))
		if fi, err := os.Stat(p); err == nil && (!fi.Mode().IsRegular() || fi.Size() != 0) {
			return fmt.Errorf("file %q: %w: %w", p, errEmptyFileInUse, download.ErrUnsafePaths)
		}
	}
	return nil
}

// refuse keeps a refusal and wakes who waits for one.
func (g *guardedStore) refuse(hash string, err error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if _, ok := g.refused[hash]; ok {
		return
	}
	g.refused[hash] = err
	close(g.changed)
	g.changed = make(chan struct{})
}

// refusal returns the refusal of a torrent of these hashes, nil if none,
// and a channel closed at the next refusal of any torrent.
func (g *guardedStore) refusal(hs indexer.Hashes) (error, <-chan struct{}) {
	g.mu.Lock()
	defer g.mu.Unlock()
	for _, h := range shortHashes(hs) {
		if err, ok := g.refused[h]; ok {
			return err, g.changed
		}
	}
	return nil, g.changed
}

// forget drops the refusal, the claim and the trust of a torrent that goes
// (or was never added).
func (g *guardedStore) forget(hs indexer.Hashes) {
	g.mu.Lock()
	defer g.mu.Unlock()
	for _, h := range shortHashes(hs) {
		delete(g.refused, h)
		delete(g.claims, h)
		delete(g.trusted, h)
	}
}

// shortHashes are the hashes a torrent may be opened with by the library:
// v1, or v2 cut to 40 (its canonical short hash).
func shortHashes(hs indexer.Hashes) []string {
	var out []string
	if hs.V1 != "" {
		out = append(out, hs.V1)
	}
	if len(hs.V2) >= 40 {
		out = append(out, hs.V2[:40])
	}
	return out
}
