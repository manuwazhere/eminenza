package backup

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/manuwazhere/eminenza/internal/config"
	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/store"
)

const (
	workDir  = "copia-in-corso"  // in DATA_DIR: where a copy is made
	signName = ".eminenza-copie" // in the folder of the copies: it is the right one
	// A name between these two is of a file halfway, for Syncthing.
	tmpPre, tmpPost = ".syncthing.", ".tmp"
	signText        = "Qui Eminenza tiene le copie di sicurezza. Non togliere questo file: senza, le copie si fermano.\n"
	keepDays        = 7

	tick      = time.Minute      // how often the loop looks at the setting
	retry     = 10 * time.Minute // and at a folder that was not good
	retryMax  = 2 * time.Hour    // after one failure upon another
	lookWait  = 20 * time.Second
	writeWait = 30 * time.Minute
	swapWait  = time.Minute // for a replacement of files to end
)

// ourName is the name of a copy: day, hour, installation.
var ourName = regexp.MustCompile(`^eminenza-(\d{8}-\d{6})-([0-9a-f]{8})\.tar\.gz$`)

// Service makes the copies. One at a time.
type Service struct {
	DataDir string
	Store   *store.Store
	// Folder is the folder of the copies as it is now ("": off): read at every
	// look, so that a change counts at once.
	Folder func(ctx context.Context) (string, error)
	// InUse is the configuration in use: the sheet tells its folders.
	InUse   config.Config
	Version string
	Log     *slog.Logger
	Now     func() time.Time // nil: time.Now

	making sync.Mutex
	mu     sync.Mutex
	st     Status
	wake   chan struct{}
	once   sync.Once

	// Tests.
	write func(dst io.Writer, src io.Reader) (int64, error)
}

// Status is what the pages say of the copies.
type Status struct {
	Folder string // "": off
	Last   time.Time
	Name   string // of the last
	Size   int64
	Next   time.Time // zero: off, or at the next try
	Error  string    // in Italian; the last try went wrong
	NoSign bool      // the folder has not the sign: Adopt gives it, if the person says that it is the right one
	Making bool
	Note   string // in Italian: made, but with something to know
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// Status never touches a disk.
func (s *Service) Status() Status {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.st
}

func (s *Service) set(f func(*Status)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f(&s.st)
}

func (s *Service) wakeup() chan struct{} {
	s.once.Do(func() { s.wake = make(chan struct{}, 1) })
	return s.wake
}

// Wake makes the loop look at once: the setting has changed.
func (s *Service) Wake() {
	select {
	case s.wakeup() <- struct{}{}:
	default:
	}
}

// Run makes a copy a day until ctx is done. A folder that is not there stops
// nothing: it is tried again later.
func (s *Service) Run(ctx context.Context) {
	var p pace
	for {
		folder, err := s.Folder(ctx)
		if err != nil {
			s.Log.Warn("backup: read the folder of the copies", "err", err)
		} else if p.due(folder, s.now()) {
			err := s.Daily(ctx)
			if p.did(err); err != nil && ctx.Err() == nil {
				s.Log.Warn("backup: no copy, tried again later", "folder", folder, "in", p.wait().String(), "err", err)
			}
		}
		t := time.NewTimer(tick)
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-t.C:
		case <-s.wakeup():
			t.Stop()
			p = pace{}
		}
	}
}

// pace is when the loop tries: every retry, and longer and longer after one
// failure upon another.
type pace struct {
	folder string
	tried  time.Time
	failed int // in a row
}

func (p *pace) wait() time.Duration {
	return min(retry<<min(max(p.failed-1, 0), 10), retryMax)
}

func (p *pace) due(folder string, now time.Time) bool {
	if folder == p.folder && !p.tried.IsZero() && now.Sub(p.tried) < p.wait() && !now.Before(p.tried) {
		return false
	}
	if folder != p.folder {
		p.failed = 0
	}
	p.folder, p.tried = folder, now
	return true
}

func (p *pace) did(err error) {
	if err == nil {
		p.failed = 0
	} else if !errors.Is(err, ErrBusy) {
		p.failed++
	}
}

// Daily makes the copy of today unless there is one: its name says it, so a
// restart changes nothing.
func (s *Service) Daily(ctx context.Context) error {
	_, err := s.make(ctx, true)
	return err
}

// Make makes a copy now.
func (s *Service) Make(ctx context.Context) error {
	made, err := s.make(ctx, false)
	if err == nil && !made {
		return errors.New("the copies are off")
	}
	return err
}

func (s *Service) make(ctx context.Context, daily bool) (made bool, err error) {
	if !s.making.TryLock() {
		return false, ErrBusy
	}
	defer s.making.Unlock()
	folder, err := s.Folder(ctx)
	if err != nil {
		return false, err
	}
	if folder == "" {
		s.set(func(st *Status) { *st = Status{} })
		return false, nil
	}
	s.set(func(st *Status) {
		if st.Folder != folder {
			*st = Status{Folder: folder}
		}
		st.Making = true
	})
	defer func() {
		s.set(func(st *Status) {
			st.Making, st.Error, st.NoSign = false, Text(err), errors.Is(err, ErrNoSign)
			if err != nil {
				st.Next = time.Time{}
			}
		})
	}()
	id, err := s.id(ctx)
	if err != nil {
		return false, err
	}
	if err := s.sign(ctx, folder, id); err != nil {
		return false, err
	}
	ours, err := within(ctx, folder, lookWait, func(context.Context) ([]Copy, error) { return list(folder, id) })
	if err != nil {
		return false, err
	}
	// Those of a day still to come were made with the clock ahead: they count
	// for nothing, and stay until their day.
	today := s.now().Local().Format("20060102")
	ours = slices.DeleteFunc(ours, func(c Copy) bool { return c.day() > today })
	s.told(ours)
	if daily && slices.ContainsFunc(ours, func(c Copy) bool { return c.day() == today }) {
		return false, nil
	}
	// Before the work on the database: a full disk is told at once. As big as
	// the last one, nearly; place looks again with the true size.
	need := int64(1 << 20)
	if len(ours) > 0 {
		need += ours[0].Size
	}
	if _, err := within(ctx, folder, lookWait, func(context.Context) (any, error) { return nil, room(folder, need) }); err != nil {
		return false, err
	}
	c, note, err := s.one(ctx, folder, id)
	if err != nil {
		return false, err
	}
	s.Log.Info("backup: copy made", "file", filepath.Join(folder, c.Name), "bytes", c.Size)
	s.set(func(st *Status) { st.Note = note })
	ours = append([]Copy{c}, slices.DeleteFunc(ours, func(o Copy) bool { return o.Name == c.Name })...)
	s.told(ours)
	if _, err := within(ctx, folder, writeWait, func(context.Context) (any, error) { return nil, prune(folder, id, ours, c, s.Log) }); err != nil {
		s.Log.Warn("backup: old copies not removed", "err", err)
	}
	return true, nil
}

func (s *Service) told(ours []Copy) {
	next := s.now().Local()
	s.set(func(st *Status) {
		st.Last, st.Name, st.Size = time.Time{}, "", 0
		if len(ours) > 0 {
			st.Last, st.Name, st.Size = ours[0].At, ours[0].Name, ours[0].Size
		}
		st.Next = time.Date(next.Year(), next.Month(), next.Day()+1, 0, 0, 0, 0, next.Location())
	})
}

// id is who this installation is, for its copies: made the first time.
func (s *Service) id(ctx context.Context) (string, error) {
	var id string
	err := s.Store.Tx(ctx, func(tx *store.Store) error {
		v, err := tx.Settings(ctx)
		if err != nil {
			return err
		}
		if id = v[config.BackupIDMark]; len(id) >= 8 {
			return nil
		}
		if id, err = newID(); err != nil {
			return err
		}
		return tx.SetSetting(ctx, config.BackupIDMark, id)
	})
	return id, err
}

func newID() (string, error) {
	b := make([]byte, 16)
	_, err := rand.Read(b)
	return hex.EncodeToString(b), err
}

// sign checks that folder is the one that was chosen, by the sign left in it. A
// folder chosen now gets it; the same one without it is not the same any more:
// the empty folder where a disk was. After a restore the sign there is that of
// the installation of the copy: the new one goes beside it.
func (s *Service) sign(ctx context.Context, folder, id string) error {
	v, err := s.Store.Settings(ctx)
	if err != nil {
		return err
	}
	if v[config.BackupFolderMark] != folder {
		return s.adopt(ctx, folder, id)
	}
	before, err := within(ctx, folder, lookWait, func(context.Context) (before bool, err error) {
		if err := isFolder(folder); err != nil {
			return false, err
		}
		b, err := readSmall(filepath.Join(folder, signName))
		if old := v[config.BackupOldIDMark]; err == nil && old != "" && !signed(b, id) && signed(b, old) {
			return true, nil
		}
		if errors.Is(err, fs.ErrNotExist) || err == nil && !signed(b, id) {
			return false, ErrNoSign
		}
		return false, err
	})
	if before {
		return s.adopt(ctx, folder, id)
	}
	return err
}

// Adopt puts the sign in the folder of the copies: the person says that it is
// the right one.
func (s *Service) Adopt(ctx context.Context) error {
	folder, err := s.Folder(ctx)
	if err != nil {
		return err
	}
	if folder == "" {
		return errors.New("the copies are off")
	}
	id, err := s.id(ctx)
	if err != nil {
		return err
	}
	if err := s.adopt(ctx, folder, id); err != nil {
		return err
	}
	s.Wake()
	return nil
}

func (s *Service) adopt(ctx context.Context, folder, id string) error {
	_, err := within(ctx, folder, lookWait, func(context.Context) (any, error) {
		if err := isFolder(folder); err != nil {
			return nil, err
		}
		p := filepath.Join(folder, signName)
		b, err := readSmall(p)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
		if signed(b, id) {
			return nil, nil
		}
		if len(b) == 0 {
			b = []byte(signText)
		}
		// Another installation may have its copies here: both are written.
		return nil, writeSign(folder, append(b, id+"\n"...))
	})
	if err != nil {
		return err
	}
	return s.Store.SetSetting(ctx, config.BackupFolderMark, folder)
}

// writeSign puts the sign in folder, whole or not at all, under a name that
// Syncthing passes over until it is.
func writeSign(folder string, b []byte) (err error) {
	tmp := filepath.Join(folder, tmpPre+signName+tmpPost)
	if err := os.Remove(tmp); err != nil && !errors.Is(err, fs.ErrNotExist) { // of a stop halfway
		return err
	}
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			os.Remove(tmp)
		}
	}()
	_, err = f.Write(b)
	if serr := f.Sync(); err == nil {
		err = serr
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	if err = os.Rename(tmp, filepath.Join(folder, signName)); err == nil {
		syncDir(folder) // some do not
	}
	return err
}

func signed(b []byte, id string) bool {
	return slices.Contains(strings.Split(string(b), "\n"), id)
}

func isFolder(p string) error {
	fi, err := os.Stat(p)
	if errors.Is(err, fs.ErrNotExist) || err == nil && !fi.IsDir() {
		return ErrLost
	}
	return err
}

func readSmall(p string) ([]byte, error) {
	fi, err := os.Lstat(p)
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() || fi.Size() > maxSmall {
		return nil, fmt.Errorf("%s: not a small file", p)
	}
	return os.ReadFile(p)
}

// Copy is a file of a folder that looks like a copy.
type Copy struct {
	Name string
	Size int64
	At   time.Time // from the name
}

func (c Copy) day() string { return c.At.Format("20060102") }

// list are the copies in folder by their name, the newest first: those of the
// installation id, or all with "".
func list(folder, id string) ([]Copy, error) {
	es, err := os.ReadDir(folder)
	if err != nil {
		return nil, err
	}
	var out []Copy
	for _, e := range es {
		m := ourName.FindStringSubmatch(e.Name())
		if m == nil || id != "" && m[2] != id[:8] || !e.Type().IsRegular() {
			continue
		}
		at, err := time.ParseInLocation("20060102-150405", m[1], time.Local)
		fi, ierr := e.Info()
		if err == nil && ierr == nil {
			out = append(out, Copy{Name: e.Name(), Size: fi.Size(), At: at})
		}
	}
	slices.SortFunc(out, func(a, b Copy) int { return strings.Compare(b.Name, a.Name) })
	return out, nil
}

// one makes a copy in DATA_DIR and puts it whole in folder.
func (s *Service) one(ctx context.Context, folder, id string) (Copy, string, error) {
	work := filepath.Join(s.DataDir, workDir)
	if err := os.RemoveAll(work); err != nil { // of a stop halfway
		return Copy{}, "", err
	}
	defer os.RemoveAll(work)
	tree := filepath.Join(work, "dati")
	if err := os.MkdirAll(tree, 0o700); err != nil {
		return Copy{}, "", err
	}
	// A replacement of files going on has its journal in the database: old, it
	// would be of no use. They last seconds; one that is stuck comes along.
	for end := time.Now().Add(swapWait); time.Now().Before(end); {
		c, err := s.Store.Contents(ctx)
		if err != nil {
			return Copy{}, "", err
		}
		if c.Swaps == 0 {
			break
		}
		select {
		case <-ctx.Done():
			return Copy{}, "", ctx.Err()
		case <-time.After(time.Second):
		}
	}
	var need int64 = 16 << 20
	for _, p := range []string{store.DBPath(s.DataDir), store.DBPath(s.DataDir) + "-wal"} {
		if fi, err := os.Stat(p); err == nil {
			need += 2 * fi.Size()
		}
	}
	if err := room(s.DataDir, need); err != nil {
		return Copy{}, "", err
	}
	db := filepath.Join(tree, dbName)
	if err := s.Store.CopyTo(ctx, db); err != nil {
		return Copy{}, "", err
	}
	schema, err := store.CheckFile(ctx, db)
	if err != nil {
		return Copy{}, "", err
	}
	names := slices.Clone(smallFiles)
	own, _ := os.ReadDir(filepath.Join(s.DataDir, indexerDir))
	for _, e := range own {
		names = append(names, indexerDir+"/"+e.Name())
	}
	for _, n := range names {
		b, err := readSmall(filepath.Join(s.DataDir, filepath.FromSlash(n)))
		if err != nil || !Allowed(n) {
			if err != nil && !errors.Is(err, fs.ErrNotExist) {
				s.Log.Warn("backup: file left out of the copy", "file", n, "err", err)
			}
			continue
		}
		to := filepath.Join(tree, filepath.FromSlash(n))
		if err := os.MkdirAll(filepath.Dir(to), 0o700); err != nil {
			return Copy{}, "", err
		}
		if err := os.WriteFile(to, b, 0o600); err != nil {
			return Copy{}, "", err
		}
	}
	at := s.now().Local().Truncate(time.Second)
	sheet := Sheet{Format: format, Version: s.Version, Schema: schema, Taken: at, Install: id, Downloader: s.InUse.Downloader, Indexers: s.InUse.IndexerMode,
		Folders: map[string]string{config.DownloadDirKey: s.InUse.DownloadDir, config.MoviesDirKey: s.InUse.MoviesDir, config.TVDirKey: s.InUse.TVDir, saveKey: s.InUse.QBTSavePath}}
	for _, n := range append([]string{dbName}, names...) {
		sum, size, err := hashOf(filepath.Join(tree, filepath.FromSlash(n)))
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return Copy{}, "", err
		}
		sheet.Files = append(sheet.Files, File{n, size, sum})
	}
	name := fmt.Sprintf("eminenza-%s-%s.tar.gz", at.Format("20060102-150405"), id[:8])
	made := filepath.Join(work, name)
	if err := pack(ctx, made, tree, sheet); err != nil {
		return Copy{}, "", err
	}
	note, err := within(ctx, folder, writeWait, func(ctx context.Context) (string, error) { return s.place(ctx, made, folder, id) })
	if err != nil {
		return Copy{}, "", err
	}
	fi, err := os.Stat(made)
	if err != nil {
		return Copy{}, "", err
	}
	return Copy{Name: name, Size: fi.Size(), At: at}, note, nil
}

// saveKey is the folder of qBittorrent, only of the environment: files taken
// with it before the embedded engine are remembered under it.
const saveKey = "QBT_SAVE_PATH"

// place puts the copy made in folder, which may be on another disk: under the
// name that Syncthing passes over (its own of a file halfway), read again
// there, and then a rename.
func (s *Service) place(ctx context.Context, made, folder, id string) (note string, err error) {
	left, _ := os.ReadDir(folder)
	for _, e := range left { // ours, of a stop halfway
		n, ok := strings.CutPrefix(e.Name(), tmpPre)
		n, tmp := strings.CutSuffix(n, tmpPost)
		if m := ourName.FindStringSubmatch(n); ok && tmp && m != nil && m[2] == id[:8] && e.Type().IsRegular() {
			os.Remove(filepath.Join(folder, e.Name()))
		}
	}
	name := filepath.Base(made)
	tmp, to := filepath.Join(folder, tmpPre+name+tmpPost), filepath.Join(folder, name)
	if _, err := os.Lstat(to); err == nil {
		return "", fmt.Errorf("%s is there already", to)
	}
	fi, err := os.Stat(made)
	if err != nil {
		return "", err
	}
	if err := room(folder, fi.Size()+(1<<20)); err != nil {
		return "", err
	}
	in, err := os.Open(made)
	if err != nil {
		return "", err
	}
	defer in.Close()
	out, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return "", err
	}
	defer func() {
		if err != nil {
			os.Remove(tmp)
		}
	}()
	write := s.write
	if write == nil {
		write = io.Copy
	}
	_, err = write(out, in)
	if err == nil {
		// Read by the group of the folder and by nobody else; without it, by
		// nobody but us.
		if cerr := groupOf(folder, out); cerr != nil {
			note = "La copia la può leggere solo Eminenza: il gruppo della cartella non si può dare."
			s.Log.Warn("backup: the group of the folder not given to the copy", "err", cerr)
		} else {
			err = out.Chmod(0o640)
		}
	}
	if serr := out.Sync(); err == nil {
		err = serr
	}
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return "", err
	}
	if _, err = unpack(ctx, tmp, ""); err != nil {
		return "", err
	}
	if err = ctx.Err(); err != nil { // given up meanwhile
		return "", err
	}
	if err = os.Rename(tmp, to); err != nil {
		return "", err
	}
	if serr := syncDir(folder); serr != nil {
		s.Log.Info("backup: the folder does not sync", "err", serr)
	}
	return note, nil
}

// prune removes the copies of this installation that are not wanted any more:
// the last of each of the last keepDays days with one stay. made is not touched.
// A file is ours by its name and by its sheet.
func prune(folder, id string, ours []Copy, made Copy, log *slog.Logger) error {
	var errs []error
	days := map[string]bool{made.day(): true}
	for _, c := range ours {
		if c.Name == made.Name {
			continue
		}
		if !days[c.day()] && len(days) < keepDays {
			days[c.day()] = true
			continue
		}
		p := filepath.Join(folder, c.Name)
		if sheet, err := readSheet(p); err != nil || sheet.Install != id {
			log.Info("backup: old file left, not surely a copy of ours", "file", p, "err", err)
			continue
		}
		if err := os.Remove(p); err != nil {
			errs = append(errs, err)
			continue
		}
		log.Info("backup: old copy removed", "file", p)
	}
	return errors.Join(errs...)
}

// room is ErrNoSpace when dir has not need bytes free; what is not known is
// left to the writing.
func room(dir string, need int64) error {
	if free, err := download.FreeSpace(dir); err == nil && free < need {
		return fmt.Errorf("%w: %d bytes free of %d in %s", ErrNoSpace, free, need, dir)
	}
	return nil
}
