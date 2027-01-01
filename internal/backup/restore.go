package backup

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/manuwazhere/eminenza/internal/config"
	"github.com/manuwazhere/eminenza/internal/store"
)

// Starting again from a copy. The page of the first start prepares everything in
// DATA_DIR/ripristino, away from the data in use: the copy taken whole
// (sorgente), its files checked and the database brought to this version
// (aperta), and at the confirmation the ones to put in place (dati), with the
// paths changed. The journal is written last: from then on the next start
// (Apply) puts them in place before the database is opened.

const (
	restoreDir  = "ripristino"
	asideDir    = "messi-da-parte"
	arriving    = "in-arrivo" // a copy that is being received
	sourceName  = "sorgente"
	openDir     = "aperta"
	readyDir    = "dati"
	journalName = "diario.json"
	pastName    = "diario-non-riuscito.json" // the journal of one that failed
	failedName  = "non-riuscito.txt"
	asideTime   = "20060102-150405.000"
	maxUpload   = 2 << 30
	filesWait   = 30 * time.Second
)

// Restore is the page's side. One copy at a time.
type Restore struct {
	DataDir string
	// StateDir is where the engine keeps its state (TORRENT_STATE_DIR).
	StateDir string
	Log      *slog.Logger

	receiving sync.Mutex // held while a copy arrives, which may take long
	mu        sync.Mutex // everything else
	opened    *Opened
}

// Opened is a copy checked whole, ready to be confirmed.
type Opened struct {
	Sheet    Sheet
	Contents store.Contents
	KeySet   bool   // the copy has the key of TMDB
	Sum      string // of the file
}

// Source is a copy in a folder of the server.
type Source struct {
	Copy
	Path  string
	Error string // why it cannot be used, in Italian
	Sheet Sheet
}

// Sources lists the copies in folder, the newest first.
func (r *Restore) Sources(ctx context.Context, folder string) ([]Source, error) {
	return within(ctx, folder, filesWait, func(ctx context.Context) ([]Source, error) {
		l, err := list(folder, "")
		if errors.Is(err, fs.ErrNotExist) {
			return nil, ErrLost
		}
		if err != nil {
			return nil, err
		}
		var out []Source
		for _, c := range l[:min(len(l), 60)] {
			s := Source{Copy: c, Path: filepath.Join(folder, c.Name)}
			var err error
			s.Sheet, err = readSheet(s.Path)
			s.Error = Text(err)
			out = append(out, s)
		}
		return out, ctx.Err()
	})
}

// Take opens the copy at path, a file of the server.
func (r *Restore) Take(ctx context.Context, path string) (Opened, error) {
	return within(ctx, filepath.Dir(path), writeWait, func(ctx context.Context) (Opened, error) {
		fi, err := os.Stat(path)
		if err != nil {
			return Opened{}, err
		}
		if !fi.Mode().IsRegular() {
			return Opened{}, ErrNotACopy
		}
		f, err := os.Open(path)
		if err != nil {
			return Opened{}, err
		}
		defer f.Close()
		return r.Open(ctx, f)
	})
}

// Open reads a copy from src, which may be the body of a request, keeps it in
// DATA_DIR and checks all of it. The one opened before goes once this one has
// arrived. One at a time (ErrArriving), and while it arrives the rest answers.
func (r *Restore) Open(ctx context.Context, src io.Reader) (o Opened, err error) {
	if !r.receiving.TryLock() {
		return o, ErrArriving
	}
	defer r.receiving.Unlock()
	if Pending(r.DataDir) {
		return o, ErrPending
	}
	dir := filepath.Join(r.DataDir, restoreDir)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return o, err
	}
	in := filepath.Join(dir, arriving)
	defer func() {
		os.Remove(in)
		os.Remove(dir) // fails unless empty
	}()
	if err := os.Remove(in); err != nil && !errors.Is(err, fs.ErrNotExist) { // of a stop halfway
		return o, err
	}
	if o.Sum, err = r.keep(ctx, in, src); err != nil {
		return o, err
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	if Pending(r.DataDir) { // confirmed meanwhile
		return o, ErrPending
	}
	r.opened = nil
	if err := discard(r.DataDir, arriving); err != nil {
		return o, err
	}
	if err := os.MkdirAll(filepath.Join(dir, openDir), 0o700); err != nil {
		return o, err
	}
	defer func() {
		if err != nil {
			os.RemoveAll(dir)
		}
	}()
	p := filepath.Join(dir, sourceName)
	if err := os.Rename(in, p); err != nil {
		return o, err
	}
	s, err := readSheet(p)
	if err != nil {
		return o, err
	}
	var size int64
	for _, f := range s.Files {
		if f.Size < 0 || f.Size > maxDB {
			return o, ErrTooBig
		}
		size += f.Size
	}
	if err := room(r.DataDir, 3*size); err != nil { // open, ready, and what a migration writes
		return o, err
	}
	tree := filepath.Join(dir, openDir)
	if o.Sheet, err = unpack(ctx, p, tree); err != nil {
		return o, err
	}
	db := filepath.Join(tree, dbName)
	if _, err := store.CheckFile(ctx, db); errors.Is(err, store.ErrSchemaNewer) {
		return o, fmt.Errorf("%w: %v", ErrNewer, err)
	} else if err != nil {
		return o, damaged(err)
	}
	if err := store.CheckTables(ctx, db); err != nil { // before anything is written
		return o, damaged(err)
	}
	st, err := store.Open(db) // an older one is brought to this version
	if err != nil {
		return o, err
	}
	o.Contents, err = st.Contents(ctx)
	if err == nil {
		var v map[string]string
		v, err = st.Settings(ctx)
		o.KeySet = v[config.TMDBKey] != ""
	}
	if err = closed(st, db, err); err != nil {
		return o, err
	}
	r.opened = &o
	return o, nil
}

func (r *Restore) keep(ctx context.Context, p string, src io.Reader) (sum string, err error) {
	f, err := os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	var n int64
	for n <= maxUpload {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		if err := room(r.DataDir, 64<<20); err != nil {
			return "", err
		}
		m, err := io.CopyN(io.MultiWriter(f, h), src, 16<<20)
		n += m
		if errors.Is(err, io.EOF) {
			return hex.EncodeToString(h.Sum(nil)), f.Close()
		}
		if err != nil {
			return "", err
		}
	}
	return "", ErrTooBig
}

// closed closes st, whose file must then be whole alone.
func closed(st *store.Store, path string, err error) error {
	if cerr := st.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	for _, x := range []string{"-wal", "-journal"} {
		if fi, err := os.Stat(path + x); err == nil && fi.Size() > 0 {
			return fmt.Errorf("the prepared database still has its %s", x)
		}
	}
	return nil
}

// Opened is the copy that waits for the confirmation.
func (r *Restore) Opened() (Opened, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.opened == nil {
		return Opened{}, false
	}
	return *r.opened, true
}

// Plan is what a confirmation does, shown before it.
type Plan struct {
	Opened  Opened
	Folders map[string]string // from now on
	Moved   bool              // some are not those of the copy
	Found   int
	Missing int
	Example string // a file that is not there
	Token   string // Confirm wants the one of the plan that was shown
}

// Plan looks for the files of the copy with the folders chosen ("" or not there:
// that of the copy). ErrOutside: with these folders it cannot be done.
func (r *Restore) Plan(ctx context.Context, folders map[string]string) (Plan, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.plan(ctx, folders)
}

func (r *Restore) plan(ctx context.Context, folders map[string]string) (Plan, error) {
	if r.opened == nil {
		return Plan{}, errors.New("no copy is open")
	}
	if err := r.stateElsewhere(); err != nil {
		return Plan{Opened: *r.opened}, err
	}
	p := Plan{Opened: *r.opened, Folders: map[string]string{}}
	for _, k := range []string{config.DownloadDirKey, config.MoviesDirKey, config.TVDirKey} {
		p.Folders[k] = clean(folders[k])
		if p.Folders[k] == "" {
			p.Folders[k] = clean(p.Opened.Sheet.Folders[k])
		}
	}
	move := mover(p.Opened.Sheet, p.Folders)
	files := slices.Clone(p.Opened.Contents.Files)
	if move != nil {
		p.Moved = true
		st, err := store.OpenExisting(filepath.Join(r.DataDir, restoreDir, openDir, dbName))
		if err != nil {
			return p, err
		}
		all, err := st.AllPaths(ctx)
		st.Close()
		if err != nil {
			return p, err
		}
		for _, f := range all {
			if _, err := move(f); err != nil {
				return p, err
			}
		}
		for i, f := range files {
			if files[i], err = move(f); err != nil {
				return p, err
			}
		}
	}
	missing, err := gone(ctx, files)
	if err != nil {
		return p, err
	}
	p.Found, p.Missing = len(files)-len(missing), len(missing)
	if len(missing) > 0 {
		p.Example = missing[0]
	}
	h := sha256.New()
	fmt.Fprintf(h, "%s\x00%d\x00%d", p.Opened.Sum, p.Found, p.Missing)
	for _, k := range slices.Sorted(maps.Keys(p.Folders)) {
		fmt.Fprintf(h, "\x00%s=%s", k, p.Folders[k])
	}
	p.Token = hex.EncodeToString(h.Sum(nil))
	return p, nil
}

func clean(p string) string {
	if p = trimmed(p); p == "" {
		return ""
	}
	return filepath.Clean(p)
}

// mover is where a path of the copy goes with the folders of now: nil when they
// are the same. A path out of all the folders of the copy is ErrOutside: it
// would stay behind, and with it the rule that all of them move or none.
func mover(s Sheet, to map[string]string) func(string) (string, error) {
	type pair struct{ from, to string }
	var pairs []pair
	changed := false
	for k, t := range to {
		if from := clean(s.Folders[k]); from != "" {
			pairs = append(pairs, pair{from, t})
			changed = changed || from != t
		}
	}
	if !changed {
		return nil
	}
	if from := clean(s.Folders[saveKey]); from != "" && !slices.ContainsFunc(pairs, func(p pair) bool { return p.from == from }) {
		t := from // qBittorrent says its own paths, and its folder is not chosen here
		if s.Downloader == config.DownloaderEmbedded {
			t = to[config.DownloadDirKey]
		}
		pairs = append(pairs, pair{from, t})
	}
	slices.SortFunc(pairs, func(a, b pair) int { return len(b.from) - len(a.from) }) // the innermost wins
	return func(p string) (string, error) {
		for _, x := range pairs {
			if p == x.from {
				return x.to, nil
			}
			if rest, ok := strings.CutPrefix(p, strings.TrimSuffix(x.from, "/")+"/"); ok {
				return filepath.Join(x.to, rest), nil
			}
		}
		return "", fmt.Errorf("%w: %s", ErrOutside, p)
	}
}

// ErrPlanChanged: what was shown is not what would be done now.
var ErrPlanChanged = errors.New("the plan has changed")

// Confirm prepares the data of the copy and writes the journal: the next start
// puts them in place. key is a key of TMDB in place of the one of the copy (""
// keeps it). Until the journal is there nothing has happened.
func (r *Restore) Confirm(ctx context.Context, folders map[string]string, key, token string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if Pending(r.DataDir) { // pressed twice: the first is the one
		return ErrPending
	}
	p, err := r.plan(ctx, folders)
	if err != nil {
		return err
	}
	if p.Token != token {
		return ErrPlanChanged
	}
	dir := filepath.Join(r.DataDir, restoreDir)
	ready := filepath.Join(dir, readyDir)
	if err := os.RemoveAll(ready); err != nil {
		return err
	}
	if err := os.CopyFS(ready, os.DirFS(filepath.Join(dir, openDir))); err != nil {
		return err
	}
	// Another installation from now on: the one of the copy may still be there,
	// and neither removes the copies of the other.
	id, err := newID()
	if err != nil {
		return err
	}
	now := time.Now()
	set := map[string]string{config.RestoredMark: p.Opened.Sheet.Taken.UTC().Format(time.RFC3339), config.FromCopyMark: strconv.FormatInt(now.Unix(), 10),
		config.BackupIDMark: id, config.BackupOldIDMark: p.Opened.Sheet.Install}
	for k, v := range p.Folders {
		if v != "" {
			set[k] = v
		}
	}
	// They may have been in the environment alone, which did not come along.
	for k, v := range map[string]string{config.DownloaderKey: p.Opened.Sheet.Downloader, config.IndexersKey: p.Opened.Sheet.Indexers, config.TMDBKey: trimmed(key)} {
		if v != "" {
			set[k] = v
		}
	}
	db := filepath.Join(ready, dbName)
	st, err := store.OpenExisting(db)
	if err != nil {
		return err
	}
	err = st.Adapt(ctx, mover(p.Opened.Sheet, p.Folders), set, []string{config.NewInstallMark, config.RefillMark})
	if err = closed(st, db, err); err != nil {
		return err
	}
	j := journal{Phase: phaseAside, Aside: filepath.Join(asideDir, now.Format(asideTime)), Copy: p.Opened.Sheet}
	for _, f := range p.Opened.Sheet.Files {
		sum, size, err := hashOf(filepath.Join(ready, filepath.FromSlash(f.Name)))
		if err != nil {
			return err
		}
		j.Files = append(j.Files, File{f.Name, size, sum})
	}
	if err := syncTree(ready); err != nil {
		return err
	}
	if err := j.write(r.DataDir); err != nil {
		os.Remove(filepath.Join(dir, journalName)) // said not done: not done
		return err
	}
	r.Log.Info("restore: ready, done at the next start", "taken", p.Opened.Sheet.Taken, "version", p.Opened.Sheet.Version, "moved", p.Moved, "missing", p.Missing)
	return nil
}

func syncTree(root string) error {
	return filepath.WalkDir(root, func(p string, _ fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		f, err := os.Open(p)
		if err != nil {
			return err
		}
		defer f.Close()
		return f.Sync()
	})
}

// The phases of the journal.
const (
	phaseAside = "da-parte" // what is there goes aside
	phasePlace = "a-posto"  // the files of the copy go in place
	phaseBack  = "indietro" // it could not be done: everything as it was
)

type journal struct {
	Phase string `json:"phase"`
	Aside string `json:"aside"` // in DATA_DIR
	Copy  Sheet  `json:"copy"`
	Files []File `json:"files"` // as prepared
	// Placed: phasePlace was reached, so files of the copy may be in place.
	Placed bool `json:"placed,omitempty"`
	// Moved are the names put aside, written with phasePlace.
	Moved []string `json:"moved,omitempty"`
	Why   string   `json:"why,omitempty"`
}

func (j journal) write(dataDir string) error {
	b, err := json.MarshalIndent(j, "", "  ")
	if err != nil {
		return err
	}
	return writeWhole(filepath.Join(dataDir, restoreDir, journalName), b)
}

// replaced is everything of the data folder that a restore puts aside: the
// database with what SQLite keeps beside it, the small files, the definitions
// written by the person, and the state of the engine, which is of the torrents
// of before.
func replaced() []string {
	return slices.Concat([]string{dbName + "-wal", dbName + "-shm", dbName + "-journal", dbName}, smallFiles, []string{indexerDir, "torrent"})
}

// StopAt is called after every step of Apply; for the tests, which stop there or
// kill the process.
var StopAt = func(string) error { return nil }

type stopped struct{ error }

func (s stopped) Unwrap() error { return s.error }

// Restored is what Apply did.
type Restored struct {
	Done  bool
	Aside string // where the data of before are; "" when there were none
	Sheet Sheet
	Error string // in Italian: it could not be done, and the data are those of before
}

// Apply does the restore that was confirmed, if there is one. The caller holds
// the lock of the data folder, and nobody has the database open. It may be
// stopped at any moment: the next call goes on from there. One that cannot be
// done puts everything back and says it in Restored.Error; an error means that
// not even that was possible, and that the database must not be opened.
func Apply(dataDir string, log *slog.Logger) (Restored, error) {
	dir := filepath.Join(dataDir, restoreDir)
	b, err := os.ReadFile(filepath.Join(dir, journalName))
	if errors.Is(err, fs.ErrNotExist) {
		// Prepared and never confirmed, or done and not yet cleaned.
		if msg, err := os.ReadFile(filepath.Join(dir, failedName)); err == nil {
			return Restored{Error: string(msg)}, nil
		}
		return Restored{}, discard(dataDir, "")
	}
	if err != nil {
		return Restored{}, fmt.Errorf("restore: %w", err)
	}
	var j journal
	if err := json.Unmarshal(b, &j); err != nil {
		return Restored{}, fmt.Errorf("restore: its journal: %w", err)
	}
	a := applying{dataDir: dataDir, aside: filepath.Join(dataDir, j.Aside), ready: filepath.Join(dir, readyDir), j: j, log: log}
	if j.Phase != phaseBack {
		err := a.forward()
		var st stopped
		if err == nil {
			return a.done()
		}
		if errors.As(err, &st) {
			return Restored{}, err
		}
		log.Error("restore: it cannot be done, the data of before come back", "err", err)
		a.j.Phase, a.j.Why = phaseBack, Text(err)
		if err := a.j.write(dataDir); err != nil {
			return Restored{}, fmt.Errorf("restore: %w", err)
		}
	}
	if err := a.back(); err != nil {
		return Restored{}, fmt.Errorf("restore: the data of before do not come back, they are in %s: %w", a.aside, err)
	}
	why := "Il ripristino non è riuscito e i dati sono quelli di prima. " + a.j.Why
	if err := writeWhole(filepath.Join(dir, failedName), []byte(why)); err != nil {
		return Restored{}, err
	}
	return Restored{Error: why}, os.Rename(filepath.Join(dir, journalName), filepath.Join(dir, pastName))
}

type applying struct {
	dataDir, aside, ready string
	j                     journal
	log                   *slog.Logger
}

func there(p string) bool {
	_, err := os.Lstat(p)
	return !errors.Is(err, fs.ErrNotExist)
}

func shift(from, to string) error {
	if err := os.MkdirAll(filepath.Dir(to), 0o700); err != nil {
		return err
	}
	if there(to) {
		return fmt.Errorf("%s is there already", to)
	}
	if err := os.Rename(from, to); err != nil {
		return err
	}
	if err := syncDir(filepath.Dir(to)); err != nil {
		return err
	}
	return syncDir(filepath.Dir(from))
}

func (a *applying) step(name string) error {
	if err := StopAt(name); err != nil {
		return stopped{err}
	}
	return nil
}

func (a *applying) at(dir, name string) string { return filepath.Join(dir, filepath.FromSlash(name)) }

func (a *applying) forward() error {
	if a.j.Phase == phaseAside {
		for _, f := range a.j.Files { // before anything moves
			if sum, _, err := hashOf(a.at(a.ready, f.Name)); err != nil {
				return err
			} else if sum != f.SHA256 {
				return fmt.Errorf("%w: %s", ErrDamaged, f.Name)
			}
		}
		if err := a.step("checked"); err != nil {
			return err
		}
		if err := os.MkdirAll(a.aside, 0o700); err != nil {
			return err
		}
		if err := syncDir(filepath.Dir(a.aside)); err != nil {
			return err
		}
		for _, n := range replaced() {
			if from := a.at(a.dataDir, n); there(from) {
				if err := shift(from, a.at(a.aside, n)); err != nil {
					return err
				}
			}
			if err := a.step("aside " + n); err != nil {
				return err
			}
		}
		next := a.j
		for _, n := range replaced() {
			if there(a.at(a.aside, n)) {
				next.Moved = append(next.Moved, n)
			}
		}
		next.Phase, next.Placed = phasePlace, true
		if err := next.write(a.dataDir); err != nil {
			return err
		}
		a.j = next
		if err := a.step("journal"); err != nil {
			return err
		}
	}
	for _, f := range a.j.Files {
		from, to := a.at(a.ready, f.Name), a.at(a.dataDir, f.Name)
		switch {
		case there(from):
			if err := shift(from, to); err != nil {
				return err
			}
		case !there(to):
			return fmt.Errorf("%w: %s is gone", ErrDamaged, f.Name)
		}
		if err := a.step("place " + f.Name); err != nil {
			return err
		}
	}
	return nil
}

func (a *applying) done() (Restored, error) {
	if err := os.Remove(filepath.Join(a.dataDir, restoreDir, journalName)); err != nil {
		return Restored{}, err
	}
	if err := a.step("done"); err != nil {
		return Restored{}, err
	}
	if err := os.RemoveAll(filepath.Join(a.dataDir, restoreDir)); err != nil {
		a.log.Warn("restore: done, what it used is left", "err", err)
	}
	out := Restored{Done: true, Aside: a.aside, Sheet: a.j.Copy}
	if len(a.j.Moved) == 0 {
		out.Aside = ""
	}
	a.log.Warn("restore: done, the data are those of the copy", "taken", a.j.Copy.Taken, "version", a.j.Copy.Version, "before", out.Aside)
	return out, nil
}

// back undoes: what was placed goes back to where it was prepared, what was
// put aside returns. Which is which is never told by what is missing: a file is
// of the copy only once some may have been placed (Placed) and with the sum of
// the journal.
func (a *applying) back() error {
	for _, f := range a.j.Files {
		from, to := a.at(a.dataDir, f.Name), a.at(a.ready, f.Name)
		if a.j.Placed && !there(to) && there(from) {
			sum, _, err := hashOf(from)
			if err != nil {
				return err
			}
			if sum == f.SHA256 {
				if err := shift(from, to); err != nil {
					return err
				}
			}
		}
		if err := a.step("unplace " + f.Name); err != nil {
			return err
		}
	}
	names := replaced()
	slices.Reverse(names)
	for _, n := range names {
		if from := a.at(a.aside, n); there(from) {
			to := a.at(a.dataDir, n)
			if n == indexerDir { // its folder may be left empty
				os.Remove(to)
			}
			if there(to) { // of nobody known: kept, out of the way
				if err := shift(to, a.at(a.aside+"-altro", n)); err != nil {
					return err
				}
			}
			if err := shift(from, to); err != nil {
				return err
			}
		}
		if err := a.step("back " + n); err != nil {
			return err
		}
	}
	return nil
}
