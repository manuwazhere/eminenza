package embedded

import (
	"encoding/binary"
	"errors"
	"fmt"
	"iter"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	g "github.com/anacrolix/generics"
	"github.com/anacrolix/torrent/metainfo"
	"github.com/anacrolix/torrent/storage"
	"go.etcd.io/bbolt"
)

// The layout of the library's bolt database of completed pieces, kept so
// that a state folder written before reads the same: a bucket "completion"
// with a bucket for each info hash, and in it the index of a piece (4
// bytes, big endian) with "c" (complete) or "i" (incomplete).
const completionFile = ".torrent.bolt.db"

var (
	completionBucket = []byte("completion")
	completeValue    = []byte("c")
	incompleteValue  = []byte("i")
)

// completion records the completed pieces: in memory, a bitmap for each
// torrent, over a bolt database that keeps them across restarts.
//
// The library's own bolt completion opens a read transaction for every
// piece, and the file storage asks for every piece of a file each time a
// piece of it is complete (allFilePiecesComplete): quadratic in the pieces,
// 58-60% of the CPU of the engine on a DVD of 15,232 pieces (spike, 4
// November). Here a range is read from memory (GetRange); the database is
// read once for each torrent, with one transaction and a cursor, the first
// time the torrent is asked for, and written only when a state changes.
type completion struct {
	db *bbolt.DB

	// setMu orders the changes: the database first, then the memory, so
	// the memory never says what the database does not.
	setMu sync.Mutex

	mu       sync.RWMutex
	torrents map[metainfo.Hash]*bits
	frozen   map[metainfo.Hash]bool // Freeze

	// The close (Close): lastWrite is when a piece state last came (Unix
	// nanoseconds); closed is set, under setMu, once the database is
	// closed: a state that comes after is dropped, not an error.
	lastWrite atomic.Int64
	closed    bool // under setMu
	dropped   atomic.Int64
}

// The close of the database waits for closeQuiet with no piece state
// coming, at most closeWait: the library's hashers may record the pieces
// they just checked after the client is closed (a hasher marks its piece
// once it gets the client's lock back, after Client.Close let it go).
// Variables for the tests.
var (
	closeQuiet = 200 * time.Millisecond
	closeWait  = 2 * time.Second
)

// bits is the record of the pieces of a torrent: known (in the database)
// and complete.
type bits struct {
	known, complete []uint64
}

func (b *bits) get(i int) (known, complete bool) {
	w, m := i/64, uint64(1)<<(i%64)
	if i < 0 || w >= len(b.known) {
		return false, false
	}
	return b.known[w]&m != 0, b.complete[w]&m != 0
}

// unset forgets piece i: not known.
func (b *bits) unset(i int) {
	w, m := i/64, uint64(1)<<(i%64)
	if i < 0 || w >= len(b.known) {
		return
	}
	b.known[w] &^= m
	b.complete[w] &^= m
}

func (b *bits) set(i int, complete bool) {
	w, m := i/64, uint64(1)<<(i%64)
	for w >= len(b.known) {
		b.known, b.complete = append(b.known, 0), append(b.complete, 0)
	}
	b.known[w] |= m
	if complete {
		b.complete[w] |= m
	} else {
		b.complete[w] &^= m
	}
}

var (
	_ storage.PieceCompletion             = (*completion)(nil)
	_ storage.PieceCompletionGetRanger    = (*completion)(nil)
	_ storage.PieceCompletionPersistenter = (*completion)(nil)
)

// newCompletion opens, or creates, the database in dir. Like the library's,
// without a sync of each commit (NoSync): a stop that is not clean is
// covered by the shutdown mark (shutdown.go), and Close syncs.
//
// A database broken by a crash (brokenDatabase) is moved aside, with the
// time in its name, and a new one is made: no piece is known complete, so
// the library checks every piece of every torrent from the disk. Any other
// error (locked by another process, permissions, a full disk, I/O) is an
// error, and the file is left as it is.
func newCompletion(dir string) (*completion, error) {
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return nil, fmt.Errorf("piece completion: %w", err)
	}
	path := filepath.Join(dir, completionFile)
	db, err := bbolt.Open(path, 0o660, &bbolt.Options{Timeout: time.Second})
	if brokenDatabase(err) {
		aside := path + ".broken-" + time.Now().Format("20060102-150405")
		if rerr := os.Rename(path, aside); rerr != nil {
			return nil, fmt.Errorf("piece completion: %w (moving it aside: %v)", err, rerr)
		}
		slog.Default().Warn("embedded: the database of the completed pieces does not open: moved aside, every piece is checked again", "err", err, "moved_to", aside)
		db, err = bbolt.Open(path, 0o660, &bbolt.Options{Timeout: time.Second})
	}
	if err != nil {
		return nil, fmt.Errorf("piece completion: %w", err)
	}
	db.NoSync = true
	return &completion{db: db, torrents: map[metainfo.Hash]*bits{}}, nil
}

// brokenDatabase reports whether bbolt.Open failed on a file that is not a
// sound database: not one at all, a wrong checksum, another version.
func brokenDatabase(err error) bool {
	return errors.Is(err, bbolt.ErrInvalid) || errors.Is(err, bbolt.ErrChecksum) || errors.Is(err, bbolt.ErrVersionMismatch)
}

// Persistent tells the file storage that the completion outlives the
// process: a restart does not check the pieces again.
func (c *completion) Persistent() bool { return true }

// load returns the bits of a torrent, reading them from the database the
// first time: one read transaction, a cursor over its bucket.
func (c *completion) load(ih metainfo.Hash) (*bits, error) {
	c.mu.RLock()
	b, ok := c.torrents[ih]
	c.mu.RUnlock()
	if ok {
		return b, nil
	}
	b = &bits{}
	c.setMu.Lock()
	closed := c.closed
	c.setMu.Unlock()
	if closed {
		return b, nil // nothing known after the close
	}
	err := c.db.View(func(tx *bbolt.Tx) error {
		top := tx.Bucket(completionBucket)
		if top == nil {
			return nil
		}
		bk := top.Bucket(ih[:])
		if bk == nil {
			return nil
		}
		cur := bk.Cursor()
		for k, v := cur.First(); k != nil; k, v = cur.Next() {
			if len(k) != 4 {
				continue
			}
			i := int(binary.BigEndian.Uint32(k))
			switch string(v) {
			case string(completeValue):
				b.set(i, true)
			case string(incompleteValue):
				b.set(i, false)
			}
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("piece completion of %s: %w", ih.HexString(), err)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if there, ok := c.torrents[ih]; ok {
		return there, nil // loaded meanwhile
	}
	c.torrents[ih] = b
	return b, nil
}

// Get returns the completion of a piece; not Ok when it is not recorded.
func (c *completion) Get(pk metainfo.PieceKey) (storage.Completion, error) {
	b, err := c.load(pk.InfoHash)
	if err != nil {
		return storage.Completion{Err: err}, err
	}
	c.mu.RLock()
	known, complete := b.get(pk.Index)
	c.mu.RUnlock()
	return storage.Completion{Ok: known, Complete: complete}, nil
}

// GetRange returns the completion of the pieces from begin to end, read
// from memory in blocks under the lock and handed out without it: no
// allocation as long as the range (the file storage asks from the first
// piece of a file to its end, and stops at the first incomplete).
func (c *completion) GetRange(ih metainfo.Hash, begin, end int) iter.Seq[storage.Completion] {
	return func(yield func(storage.Completion) bool) {
		b, err := c.load(ih)
		if err != nil {
			for range end - begin {
				if !yield(storage.Completion{Err: err}) {
					return
				}
			}
			return
		}
		var block [64]storage.Completion
		for i := begin; i < end; {
			n := min(len(block), end-i)
			c.mu.RLock()
			for j := range n {
				known, complete := b.get(i + j)
				block[j] = storage.Completion{Ok: known, Complete: complete}
			}
			c.mu.RUnlock()
			for _, cn := range block[:n] {
				if !yield(cn) {
					return
				}
			}
			i += n
		}
	}
}

// Set records the completion of a piece: in the database only when it
// changes, and in memory only once the database has it. Unknown (None, the
// file storage says so of a piece recorded complete whose file has not the
// length it should) removes the record, as the library's bolt completion
// does: the piece is not known, and is checked again.
func (c *completion) Set(pk metainfo.PieceKey, state g.Option[bool]) error {
	if h := testHookMarkPiece.Load(); h != nil && state.Ok {
		(*h)(pk, state.Value)
	}
	c.mu.RLock()
	frozen := c.frozen[pk.InfoHash]
	c.mu.RUnlock()
	if frozen {
		return nil
	}
	c.lastWrite.Store(time.Now().UnixNano())
	b, err := c.load(pk.InfoHash)
	if err != nil {
		return err
	}
	c.setMu.Lock()
	defer c.setMu.Unlock()
	if c.closed {
		c.drop(pk)
		return nil
	}
	c.mu.RLock()
	known, was := b.get(pk.Index)
	c.mu.RUnlock()
	if !state.Ok && !known || state.Ok && known && was == state.Value {
		return nil
	}
	var key [4]byte
	binary.BigEndian.PutUint32(key[:], uint32(pk.Index))
	err = c.db.Update(func(tx *bbolt.Tx) error {
		if !state.Ok {
			top := tx.Bucket(completionBucket)
			if top == nil {
				return nil
			}
			bk := top.Bucket(pk.InfoHash[:])
			if bk == nil {
				return nil
			}
			return bk.Delete(key[:])
		}
		top, err := tx.CreateBucketIfNotExists(completionBucket)
		if err != nil {
			return err
		}
		bk, err := top.CreateBucketIfNotExists(pk.InfoHash[:])
		if err != nil {
			return err
		}
		value := incompleteValue
		if state.Value {
			value = completeValue
		}
		return bk.Put(key[:], value)
	})
	if err != nil {
		return fmt.Errorf("piece completion of %s, piece %d: %w", pk.InfoHash.HexString(), pk.Index, err)
	}
	c.mu.Lock()
	if state.Ok {
		b.set(pk.Index, state.Value)
	} else {
		b.unset(pk.Index)
	}
	c.mu.Unlock()
	return nil
}

// Freeze keeps the records of a torrent as they are until the process ends:
// for one held because the disk of the downloads is not there, whose files
// the library does not find (diskcheck.go).
func (c *completion) Freeze(ih metainfo.Hash) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.frozen == nil {
		c.frozen = map[metainfo.Hash]bool{}
	}
	c.frozen[ih] = true
}

// AllComplete reports whether the n pieces of a torrent are all recorded
// complete.
func (c *completion) AllComplete(ih metainfo.Hash, n int) bool {
	for cn := range c.GetRange(ih, 0, n) {
		if cn.Err != nil || !cn.Ok || !cn.Complete {
			return false
		}
	}
	return true
}

// Forget removes every record of a torrent, from the database and from
// memory: for a torrent removed.
func (c *completion) Forget(ih metainfo.Hash) error {
	c.lastWrite.Store(time.Now().UnixNano())
	c.setMu.Lock()
	defer c.setMu.Unlock()
	if c.closed {
		return nil
	}
	err := c.db.Update(func(tx *bbolt.Tx) error {
		top := tx.Bucket(completionBucket)
		if top == nil {
			return nil
		}
		if err := top.DeleteBucket(ih[:]); err != nil && !errors.Is(err, bbolt.ErrBucketNotFound) {
			return err
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("piece completion of %s: forget: %w", ih.HexString(), err)
	}
	c.mu.Lock()
	delete(c.torrents, ih)
	c.mu.Unlock()
	return nil
}

// Close waits for the piece states still coming (closeQuiet with none, at
// least closeQuiet in all, at most closeWait), then syncs the database (its commits are not synced,
// NoSync) and closes it. A state that comes after is dropped (drop).
func (c *completion) Close() error {
	// The quiet counts from the last state or from now, whichever is later:
	// a hasher let go by the client's close may not have written yet.
	begin := time.Now()
	deadline := begin.Add(closeWait)
	for {
		last := time.Unix(0, c.lastWrite.Load())
		if last.Before(begin) {
			last = begin
		}
		since := time.Since(last)
		if since >= closeQuiet || time.Now().After(deadline) {
			break
		}
		time.Sleep(min(closeQuiet-since, 20*time.Millisecond))
	}
	c.setMu.Lock()
	defer c.setMu.Unlock()
	if c.closed {
		return nil
	}
	c.closed = true
	return errors.Join(c.db.Sync(), c.db.Close())
}

// drop counts a piece state that came after the close, and tells of the
// first with a WARN (the later ones only count). It is not recorded: the
// piece stays as the database had it, and one not known is checked again at
// the next start. A recheck forgets the states of its torrent first
// (Engine.verify), so a piece found not complete there is never left
// recorded complete. Under setMu.
func (c *completion) drop(pk metainfo.PieceKey) {
	if c.dropped.Add(1) == 1 {
		slog.Default().Warn("embedded: a piece state came after the database of the pieces was closed: not recorded, the piece is checked again at the next start if not known",
			"hash", pk.InfoHash.HexString(), "piece", pk.Index, "dropped", 1)
	}
}

// testHookMarkPiece runs when the library marks a piece complete or not (Set,
// not for unknown): a test makes the mark of a piece slow. Atomic: the
// library marks from its own goroutines.
var testHookMarkPiece atomic.Pointer[func(pk metainfo.PieceKey, complete bool)]
