// Package downloadtest has an in-memory Downloader for tests and the
// contract every Downloader must keep (Run), checked against the fake, the
// qBittorrent adapter and any other implementation.
package downloadtest

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/svcerr"
)

// Entry is a torrent held by the fake.
type Entry struct {
	download.Torrent
	// Ours is false for a torrent that is not the app's (with qBittorrent,
	// one in another category): it is never listed, and Get, Files and
	// Delete refuse it.
	Ours  bool
	Files []download.File
}

// Ours is a torrent of the app, to put in a Fake with these files.
func Ours(t download.Torrent, files ...download.File) Entry {
	return Entry{Torrent: t, Ours: true, Files: files}
}

// Theirs is a torrent that is not the app's.
func Theirs(t download.Torrent, files ...download.File) Entry {
	return Entry{Torrent: t, Files: files}
}

// Identity is what a downloader says it is (download.Describer).
type Identity struct {
	Label, Kind, Elsewhere string
}

// Delete is a removal the fake was asked to make.
type Delete struct {
	Hash  string // the hash the torrent is listed under
	Files bool
}

// Fake is an in-memory Downloader. It is safe for concurrent use; its
// fields are read and changed under Lock.
type Fake struct {
	mu sync.Mutex

	Entries []Entry
	Added   []download.AddOptions // every accepted Add
	Deletes []Delete              // every removal made
	Root    string                // what SaveRoot returns
	// Is says what the fake stands for, in its texts and its errors; nil:
	// qBittorrent. Set it before the fake is used.
	Is *Identity
	// Calls counts the calls that came, DeleteTries the removals asked,
	// refused ones too.
	Calls, DeleteTries int

	AddErr    error // Add fails with it (e.g. download.ErrRejected)
	ListErr   error // List fails with it
	DeleteErr error // Delete of a torrent of the app fails with it, and the torrent stays
	// Down makes every call fail as a downloader that does not answer: a
	// service error (svcerr) of kind Unreachable.
	Down bool
	// During, when set, runs at every call before the fake does anything,
	// without its lock: what happens while the downloader answers.
	During func(op string)
	// Dead, when set, is asked before every call, without the lock: true,
	// the service that calls is dead, and the call never came (During does
	// not run, nothing is counted). It may also end the context of the
	// call: with false what is asked is done, and nobody has the answer.
	Dead func(op string) bool
	// OnAdd, when set, shapes every torrent added before it is listed, under
	// the lock: when it was added, where it is, its files.
	OnAdd func(e *Entry)
}

// errDead is what a dead service gets from a call it never made.
var errDead = errors.New("the service is dead: nobody asks")

// Lock locks the fake, for a test that changes its fields while it is used.
func (f *Fake) Lock() { f.mu.Lock() }

// Unlock unlocks the fake.
func (f *Fake) Unlock() { f.mu.Unlock() }

// Seed puts a torrent in the fake, as the app's (ours) or not.
func (f *Fake) Seed(t download.Torrent, ours bool, files ...download.File) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.Entries = append(f.Entries, Entry{Torrent: t, Ours: ours, Files: files})
}

// SaveRoot returns Root.
func (f *Fake) SaveRoot() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.Root
}

// Label, Kind and Elsewhere describe the fake as what it stands for (Is),
// qBittorrent when nothing else is said (download.Describer).
func (f *Fake) Label() string     { return f.is().Label }
func (f *Fake) Kind() string      { return f.is().Kind }
func (f *Fake) Elsewhere() string { return f.is().Elsewhere }

func (f *Fake) is() Identity {
	if f.Is != nil {
		return *f.Is
	}
	return Identity{Label: "qBittorrent", Kind: "qbittorrent", Elsewhere: "in un'altra categoria di qBittorrent"}
}

// arrive is the start of every call: Dead, then During, then the count. A
// call whose context is over never comes, as with a request over the network.
func (f *Fake) arrive(ctx context.Context, op string) error {
	if err := f.over(ctx, op); err != nil {
		return err
	}
	if f.Dead != nil && f.Dead(op) {
		return fmt.Errorf("%s: %w", op, errDead)
	}
	if f.During != nil {
		f.During(op)
	}
	f.mu.Lock()
	f.Calls++
	f.mu.Unlock()
	return nil
}

// answer is the end of a call that went well: with a context that ended
// meanwhile what was asked is done, and the caller has no answer.
func (f *Fake) answer(ctx context.Context, op string, err *error) {
	if *err == nil {
		*err = f.over(ctx, op)
	}
}

func (f *Fake) over(ctx context.Context, op string) error {
	if err := ctx.Err(); err != nil {
		return svcerr.New(f.Label(), svcerr.Unreachable, fmt.Errorf("%s: %w", op, err))
	}
	return nil
}

// down returns the error of a downloader that does not answer, when Down is
// set. Under the lock.
func (f *Fake) down(op string) error {
	if !f.Down {
		return nil
	}
	return svcerr.New(f.Label(), svcerr.Unreachable, fmt.Errorf("%s: fake downloader down", op))
}

// Add adds the torrents of magnet links and .torrent files as the app's.
// An http(s) URL is accepted but adds nothing: the fake fetches nothing. A
// torrent that is there already, the app's or not, is refused with
// ErrRejected and nothing is added, as qBittorrent 4.x answers "Fails.". A
// hybrid torrent is listed under its v2 hash cut to 40 digits, as some
// versions of qBittorrent do.
func (f *Fake) Add(ctx context.Context, opts download.AddOptions) (err error) {
	if err := f.arrive(ctx, "add"); err != nil {
		return err
	}
	defer f.answer(ctx, "add", &err)
	if len(opts.URLs) == 0 && len(opts.Files) == 0 {
		return errors.New("add torrent: no urls or files")
	}
	for _, u := range opts.URLs {
		if strings.ContainsAny(u, "\r\n") || strings.TrimSpace(u) == "" {
			return fmt.Errorf("add torrent: invalid url %q", u)
		}
	}
	for _, tf := range opts.Files {
		if len(tf.Data) == 0 {
			return fmt.Errorf("add torrent: empty file %q", tf.Name)
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.down("add torrent"); err != nil {
		return err
	}
	if f.AddErr != nil {
		return fmt.Errorf("add torrent: %w", f.AddErr)
	}
	var adds []Entry
	state := download.StateMeta
	if opts.Paused {
		state = download.StatePaused
	}
	for _, u := range opts.URLs {
		h, err := indexer.MagnetHashes(u)
		if err != nil {
			continue // an address of a .torrent: not fetched
		}
		adds = append(adds, newEntry(h, indexer.MagnetName(u), state, nil))
	}
	for _, tf := range opts.Files {
		h, err := indexer.TorrentHashes(tf.Data)
		if err != nil {
			return fmt.Errorf("add torrent: %w", download.ErrRejected)
		}
		info, err := indexer.ReadTorrent(tf.Data)
		if err != nil {
			return fmt.Errorf("add torrent: %w", download.ErrRejected)
		}
		var files []download.File
		for _, fi := range info.Files {
			files = append(files, download.File{Name: fi.Path, Size: fi.Size, Wanted: true})
		}
		st := download.StateActive
		if opts.Paused {
			st = download.StatePaused
		}
		adds = append(adds, newEntry(h, info.Name, st, files))
	}
	for i, a := range adds {
		for _, e := range append(slices.Clone(f.Entries), adds[:i]...) {
			if e.Has(a.IDs()...) {
				return fmt.Errorf("add torrent %s: already there: %w", a.Hash, download.ErrRejected)
			}
		}
	}
	for i := range adds {
		if f.OnAdd != nil {
			f.OnAdd(&adds[i])
		}
	}
	f.Entries = append(f.Entries, adds...)
	f.Added = append(f.Added, opts)
	return nil
}

// newEntry is a torrent of the app just added, listed under its v1 hash,
// or under its v2 hash cut to 40 digits when it has one.
func newEntry(h indexer.Hashes, name string, state download.State, files []download.File) Entry {
	hash := h.V2Short()
	if hash == "" {
		hash = h.V1
	}
	return Entry{
		Torrent: download.Torrent{Hash: hash, InfoHashV1: h.V1, InfoHashV2: h.V2, Name: name, State: state, Availability: -1},
		Ours:    true, Files: files,
	}
}

// List returns the torrents of the app.
func (f *Fake) List(ctx context.Context) (_ []download.Torrent, err error) {
	if err := f.arrive(ctx, "list"); err != nil {
		return nil, err
	}
	defer f.answer(ctx, "list", &err)
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.down("list torrents"); err != nil {
		return nil, err
	}
	if f.ListErr != nil {
		return nil, fmt.Errorf("list torrents: %w", f.ListErr)
	}
	var out []download.Torrent
	for _, e := range f.Entries {
		if e.Ours {
			out = append(out, e.Torrent)
		}
	}
	return out, nil
}

// find returns the index of the entry with the hash. Under the lock.
func (f *Fake) find(hash string) (int, error) {
	if !download.ValidHash(hash) {
		return -1, fmt.Errorf("invalid info hash %q", hash)
	}
	for i, e := range f.Entries {
		if e.Has(hash) {
			if !e.Ours {
				return -1, fmt.Errorf("torrent %s: %w", hash, download.ErrNotOurs)
			}
			return i, nil
		}
	}
	return -1, fmt.Errorf("torrent %s: %w", hash, download.ErrNoTorrent)
}

// Get returns a torrent of the app.
func (f *Fake) Get(ctx context.Context, hash string) (_ download.Torrent, err error) {
	if err := f.arrive(ctx, "get"); err != nil {
		return download.Torrent{}, err
	}
	defer f.answer(ctx, "get", &err)
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.down("get torrent"); err != nil {
		return download.Torrent{}, err
	}
	i, err := f.find(hash)
	if err != nil {
		return download.Torrent{}, fmt.Errorf("get torrent: %w", err)
	}
	return f.Entries[i].Torrent, nil
}

// Files returns the files of a torrent of the app.
func (f *Fake) Files(ctx context.Context, hash string) (_ []download.File, err error) {
	if err := f.arrive(ctx, "files"); err != nil {
		return nil, err
	}
	defer f.answer(ctx, "files", &err)
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.down("torrent files"); err != nil {
		return nil, err
	}
	i, err := f.find(hash)
	if err != nil {
		return nil, fmt.Errorf("torrent files: %w", err)
	}
	return append([]download.File(nil), f.Entries[i].Files...), nil
}

// Delete removes a torrent of the app and records it.
func (f *Fake) Delete(ctx context.Context, hash string, deleteFiles bool) (err error) {
	if err := f.arrive(ctx, "delete"); err != nil {
		return err
	}
	defer f.answer(ctx, "delete", &err)
	f.mu.Lock()
	defer f.mu.Unlock()
	f.DeleteTries++
	if err := f.down("delete torrent"); err != nil {
		return err
	}
	i, err := f.find(hash)
	if err != nil {
		return fmt.Errorf("delete torrent: %w", err)
	}
	if f.DeleteErr != nil {
		return fmt.Errorf("delete torrent %s: %w", hash, f.DeleteErr)
	}
	f.Deletes = append(f.Deletes, Delete{Hash: f.Entries[i].Hash, Files: deleteFiles})
	f.Entries = append(f.Entries[:i], f.Entries[i+1:]...)
	return nil
}
