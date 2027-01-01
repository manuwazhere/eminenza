// Package backup makes the copies of the data of Eminenza and starts again from
// one (message 687, 4).
//
// A copy is one file, eminenza-YYYYMMDD-HHMMSS-<installation>.tar.gz: first the
// sheet (Sheet), then the database as VACUUM INTO writes it and the small files
// it needs. What can be fetched or made again stays out: the catalog of the
// indexers, the pieces of the player, the state of the engine (the torrents are
// in the database, their files are checked again from the disk).
package backup

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Sheet is the first entry of a copy: what it is, and the sums of the rest.
type Sheet struct {
	Format  int       `json:"format"`
	Version string    `json:"version"`
	Schema  int       `json:"schema"`
	Taken   time.Time `json:"taken"`
	Install string    `json:"install"`
	// Folders are those in use, by the name of their variable: they may have
	// been in the environment alone, as Downloader and Indexers.
	Folders    map[string]string `json:"folders"`
	Downloader string            `json:"downloader"`
	Indexers   string            `json:"indexers"`
	Files      []File            `json:"files"`
}

// File is an entry of a copy.
type File struct {
	Name   string `json:"name"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

const (
	format    = 1
	sheetName = "eminenza.json"
	dbName    = "eminenza.db" // store.DBPath
	maxSheet  = 1 << 20
	maxSmall  = 4 << 20 // a file that is not the database
	maxDB     = 8 << 30
)

// smallFiles are the files of the data folder that a copy takes besides the
// database, and indexerDir the definitions of indexers written by the person
// (TestTheNamesAreThoseOfTheOthers holds them to who writes them).
var smallFiles = []string{"link.key", "peer-port.json", "catalogo/login.json"}

const indexerDir = "indexer"

var plainName = regexp.MustCompile(`^[^/\x00-\x1f\\]+$`)

// Allowed reports whether a copy may have an entry of that name: nothing else is
// ever written in the data folder.
func Allowed(name string) bool {
	if name == dbName || slices.Contains(smallFiles, name) {
		return true
	}
	dir, base := path.Split(name)
	return dir == indexerDir+"/" && base != "." && base != ".." && plainName.MatchString(base)
}

// Errors of a copy that cannot be used. Text says them in Italian.
var (
	ErrNotACopy = errors.New("not a copy of Eminenza")
	ErrDamaged  = errors.New("the copy is damaged")
	ErrNewer    = errors.New("the copy is of a newer version")
	ErrTooBig   = errors.New("the copy is too big")
	ErrNoSpace  = errors.New("not enough space")
	ErrStuck    = errors.New("the disk does not answer")
	ErrLost     = errors.New("the folder of the copies is not there")
	ErrNoSign   = errors.New("the folder of the copies has not the sign of this installation")
	ErrBusy     = errors.New("a copy is being made")
	ErrOutside  = errors.New("a path is out of the folders of the copy")
	ErrState    = errors.New("the state of the engine is in a folder of its own, with something in it")
	ErrArriving = errors.New("another copy is arriving")
	ErrPending  = errors.New("a restore is confirmed already, and waits for the restart")
)

// Text is an error as the person reads it.
func Text(err error) string {
	switch {
	case err == nil:
		return ""
	case errors.Is(err, ErrNotACopy):
		return "Questo file non è una copia di Eminenza."
	case errors.Is(err, ErrDamaged):
		return "Questa copia è rovinata: scegline un'altra."
	case errors.Is(err, ErrNewer):
		return "Questa copia è di una versione più nuova di Eminenza: aggiorna il programma, poi riprova."
	case errors.Is(err, ErrTooBig):
		return "Questa copia è troppo grande."
	case errors.Is(err, ErrNoSpace), errors.Is(err, syscall.ENOSPC), errors.Is(err, syscall.EDQUOT):
		return "Non c'è abbastanza spazio sul disco."
	case errors.Is(err, ErrStuck):
		return "Il disco delle copie non risponde."
	case errors.Is(err, ErrLost):
		return "La cartella delle copie non c'è: forse il disco è staccato o ancora chiuso."
	case errors.Is(err, ErrNoSign):
		return "La cartella delle copie è vuota o non è quella di prima: di solito il suo disco è staccato o ancora chiuso. Le copie riprendono da sole quando torna; tutto il resto funziona."
	case errors.Is(err, ErrBusy):
		return "Una copia è già in corso."
	case errors.Is(err, ErrOutside):
		return "Questa copia non si può usare con altre cartelle: ricorda file che stanno fuori dalle cartelle di prima. Usa le stesse cartelle della copia."
	case errors.Is(err, ErrState):
		return "La memoria del motore sta in una cartella a parte (TORRENT_STATE_DIR) che non è vuota: è di altri torrent. Togli quella riga dalla configurazione, o svuota la cartella, poi riavvia e riprova."
	case errors.Is(err, ErrArriving):
		return "Un'altra copia sta già arrivando: aspetta che finisca, poi riprova."
	case errors.Is(err, ErrPending):
		return "Il ripristino è già confermato: aspetta che Eminenza riparta."
	case errors.Is(err, fs.ErrPermission):
		return "Nella cartella mancano i permessi."
	case errors.Is(err, syscall.EROFS):
		return "Il disco è in sola lettura."
	}
	return "Il disco dà un errore (vedi il log)."
}

func hashOf(p string) (sum string, size int64, err error) {
	f, err := os.Open(p)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	h := sha256.New()
	size, err = io.Copy(h, f)
	return hex.EncodeToString(h.Sum(nil)), size, err
}

// pack writes the archive at dst from the files of dir named in sheet.
func pack(ctx context.Context, dst, dir string, sheet Sheet) (err error) {
	f, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	defer func() {
		if cerr := f.Close(); err == nil {
			err = cerr
		}
	}()
	zw := gzip.NewWriter(f)
	tw := tar.NewWriter(zw)
	b, err := json.MarshalIndent(sheet, "", "  ")
	if err != nil {
		return err
	}
	head := func(name string, size int64) error {
		return tw.WriteHeader(&tar.Header{Name: name, Mode: 0o600, Size: size, ModTime: sheet.Taken, Typeflag: tar.TypeReg})
	}
	if err := head(sheetName, int64(len(b))); err != nil {
		return err
	}
	if _, err := tw.Write(b); err != nil {
		return err
	}
	for _, e := range sheet.Files {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := head(e.Name, e.Size); err != nil {
			return err
		}
		in, err := os.Open(filepath.Join(dir, filepath.FromSlash(e.Name)))
		if err != nil {
			return err
		}
		_, err = io.Copy(tw, in)
		in.Close()
		if err != nil {
			return err
		}
	}
	if err := tw.Close(); err != nil {
		return err
	}
	if err := zw.Close(); err != nil {
		return err
	}
	return f.Sync()
}

// damaged is what a reading of the archive that stops halfway means; an error
// of the disk is itself.
func damaged(err error) error {
	var pe *fs.PathError
	if errors.As(err, &pe) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	return fmt.Errorf("%w: %v", ErrDamaged, err)
}

type archive struct {
	f  *os.File
	tr *tar.Reader
}

// openArchive opens a copy and reads its sheet.
func openArchive(p string) (*archive, Sheet, error) {
	var s Sheet
	// Never a pipe, which would wait for ever.
	fi, err := os.Stat(p)
	if err != nil {
		return nil, s, err
	}
	if !fi.Mode().IsRegular() {
		return nil, s, ErrNotACopy
	}
	f, err := os.Open(p)
	if err != nil {
		return nil, s, err
	}
	fail := func(err error) (*archive, Sheet, error) { f.Close(); return nil, s, err }
	zr, err := gzip.NewReader(f)
	if err != nil {
		return fail(fmt.Errorf("%w: %v", ErrNotACopy, err))
	}
	a := &archive{f, tar.NewReader(zr)}
	h, err := a.tr.Next()
	if err != nil {
		return fail(fmt.Errorf("%w: %v", ErrNotACopy, err))
	}
	if h.Name != sheetName || h.Typeflag != tar.TypeReg || h.Size > maxSheet {
		return fail(ErrNotACopy)
	}
	b, err := io.ReadAll(a.tr)
	if err != nil {
		return fail(damaged(err))
	}
	if err := json.Unmarshal(b, &s); err != nil || s.Format < 1 || s.Install == "" {
		return fail(ErrNotACopy)
	}
	if s.Format > format {
		return fail(ErrNewer)
	}
	return a, s, nil
}

// readSheet is the sheet alone of a copy.
func readSheet(p string) (Sheet, error) {
	a, s, err := openArchive(p)
	if err != nil {
		return s, err
	}
	return s, a.f.Close()
}

// unpack checks the whole copy at p, and writes its files under dir unless dir
// is empty. Only the files of the sheet, each once, whole, under a name that is
// allowed: no folder, no link, nothing else.
func unpack(ctx context.Context, p, dir string) (Sheet, error) {
	a, s, err := openArchive(p)
	if err != nil {
		return s, err
	}
	defer a.f.Close()
	left := map[string]File{}
	for _, f := range s.Files {
		limit := int64(maxSmall)
		if f.Name == dbName {
			limit = maxDB
		}
		if _, twice := left[f.Name]; twice || !Allowed(f.Name) || f.Size < 0 {
			return s, fmt.Errorf("%w: entry %q", ErrDamaged, f.Name)
		}
		if f.Size > limit {
			return s, ErrTooBig
		}
		left[f.Name] = f
	}
	if _, ok := left[dbName]; !ok || len(left) > 2000 {
		return s, fmt.Errorf("%w: its sheet is not good", ErrDamaged)
	}
	for {
		if err := ctx.Err(); err != nil {
			return s, err
		}
		h, err := a.tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return s, damaged(err)
		}
		f, ok := left[h.Name]
		if !ok || h.Typeflag != tar.TypeReg || h.Size != f.Size {
			return s, fmt.Errorf("%w: entry %q", ErrDamaged, h.Name)
		}
		delete(left, h.Name)
		sum := sha256.New()
		out := io.Writer(sum)
		var file *os.File
		if dir != "" {
			to := filepath.Join(dir, filepath.FromSlash(f.Name))
			if err := os.MkdirAll(filepath.Dir(to), 0o700); err != nil {
				return s, err
			}
			if file, err = os.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600); err != nil {
				return s, err
			}
			out = io.MultiWriter(sum, file)
		}
		_, err = io.Copy(out, a.tr)
		if file != nil {
			if serr := file.Sync(); err == nil {
				err = serr
			}
			if cerr := file.Close(); err == nil {
				err = cerr
			}
		}
		if err != nil {
			return s, damaged(err)
		}
		if hex.EncodeToString(sum.Sum(nil)) != f.SHA256 {
			return s, fmt.Errorf("%w: the sum of %q is another", ErrDamaged, f.Name)
		}
	}
	if len(left) > 0 {
		return s, fmt.Errorf("%w: %d files are missing", ErrDamaged, len(left))
	}
	// The end of the archive has the sum of all of it.
	if _, err := io.Copy(io.Discard, a.tr); err != nil {
		return s, damaged(err)
	}
	return s, nil
}

// hung counts, by place, the calls of within that were left and are still
// there: a disk that does not answer holds each of them for ever.
var hung = struct {
	sync.Mutex
	n map[string]int
}{n: map[string]int{}}

// within runs f, on a disk that may never answer, for at most limit. where is
// the place it works on: while a call left there has not come back, another is
// ErrStuck at once, or they would pile up.
func within[T any](ctx context.Context, where string, limit time.Duration, f func(ctx context.Context) (T, error)) (T, error) {
	type result struct {
		v   T
		err error
	}
	hung.Lock()
	n := hung.n[where]
	hung.Unlock()
	if n > 0 {
		var zero T
		return zero, ErrStuck
	}
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	c := make(chan result, 1)
	left, over := false, false // under hung
	go func() {
		v, err := f(ctx)
		c <- result{v, err}
		hung.Lock()
		defer hung.Unlock()
		if over = true; left {
			if hung.n[where]--; hung.n[where] == 0 {
				delete(hung.n, where)
			}
		}
	}()
	select {
	case r := <-c:
		if errors.Is(r.err, context.DeadlineExceeded) {
			r.err = ErrStuck
		}
		return r.v, r.err
	case <-ctx.Done():
		hung.Lock()
		if !over {
			left = true
			hung.n[where]++
		}
		hung.Unlock()
		var zero T
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return zero, ErrStuck
		}
		return zero, ctx.Err()
	}
}

func syncDir(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}

// writeWhole writes a file that is there whole or not at all.
func writeWhole(p string, b []byte) error {
	tmp := p + ".tmp"
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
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
	if err := os.Rename(tmp, p); err != nil {
		return err
	}
	return syncDir(filepath.Dir(p))
}

func trimmed(s string) string { return strings.TrimSpace(s) }
