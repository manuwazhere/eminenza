package firstrun

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/manuwazhere/eminenza/internal/config"
	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/requests"
)

const notAPath = "Serve il percorso completo di una cartella, che comincia con «/»."

// names are the folders inside a sentence.
var names = map[string]string{config.DownloadDirKey: "Download", config.MoviesDirKey: "Film", config.TVDirKey: "Serie", config.BackupDirKey: "Copia di sicurezza"}

// FoldersAnswer is what the check of the folders found.
type FoldersAnswer struct {
	OK       bool              `json:"ok"`
	Text     string            `json:"testo"`  // «Stesso disco, si può scrivere, 190 GiB liberi»
	Warnings []string          `json:"avvisi"` // they stop nothing
	Fields   map[string]string `json:"campi"`  // the sentence under each folder refused
	ToMake   []string          `json:"mancano"`
}

// CheckFolders looks at the folders sent (the ones not sent are those in use):
// they are there, a file can be written, and a file of the downloads can be
// linked in the library. What it makes it takes away.
func (s *Service) CheckFolders(ctx context.Context, sent map[string]string) FoldersAnswer {
	set := map[string]string{}
	fields := map[string]string{}
	for _, k := range folderKeys {
		if v, ok := sent[k]; ok {
			if _, err := s.Env.SettingAlone(k, v); err != nil {
				fields[k] = notAPath
				continue
			}
			set[k] = v
		}
	}
	if len(fields) > 0 {
		return FoldersAnswer{Fields: fields, Warnings: []string{}, ToMake: []string{}}
	}
	cfg, err := s.whole(ctx, s.Store, set)
	if err != nil {
		s.logger().Warn("first run: settings not read", "err", err)
		return FoldersAnswer{Text: "Le impostazioni non si possono leggere (vedi il log).", Fields: fields, Warnings: []string{}, ToMake: []string{}}
	}
	// The folder of the copies only when it is another: the disk of the one in
	// use may be away, and nobody must be told to make the folder again.
	before, err := s.inForce(ctx, s.Store)
	a := s.checkFolders(ctx, cfg, set[config.DownloadDirKey] != "", cfg.BackupDir != "" && (err != nil || clean(cfg.BackupDir) != clean(before.BackupDir)))
	if len(a.Fields) > 0 {
		return a
	}
	if err == nil {
		err = Stranded(ctx, s.Store, before, cfg, s.Running)
	}
	var left *StrandedError
	switch {
	case errors.As(err, &left):
		a.OK, a.Text, a.Fields[left.Key] = false, "", left.Text
	case err != nil:
		s.logger().Warn("first run: the files in the folders not read", "err", err)
		a.OK, a.Text = false, "Non si riesce a leggere quali file ci sono già (vedi il log)."
	}
	return a
}

// checkFolders looks at the folders of cfg; the one of the downloads counts with
// our engine, or when it is asked for (downloads), the one of the copies only then.
func (s *Service) checkFolders(ctx context.Context, cfg config.Config, downloads, copies bool) FoldersAnswer {
	ctx, cancel := context.WithTimeout(ctx, folderTimeout)
	defer cancel()
	c := make(chan FoldersAnswer, 1)
	go func() { c <- s.lookAt(cfg, downloads || cfg.Downloader == config.DownloaderEmbedded, copies) }()
	select {
	case a := <-c:
		return a
	case <-ctx.Done():
		return FoldersAnswer{Text: "Il disco di una di queste cartelle non risponde.", Fields: map[string]string{}, Warnings: []string{}, ToMake: []string{}}
	}
}

// folder is one of those checked.
type folder struct {
	key, path string
	free      int64 // 0: not known
}

func (s *Service) lookAt(cfg config.Config, downloads, copies bool) FoldersAnswer {
	a := FoldersAnswer{Fields: map[string]string{}, Warnings: []string{}, ToMake: []string{}}
	var list []folder
	if downloads && cfg.DownloadDir != "" {
		list = append(list, folder{key: config.DownloadDirKey, path: cfg.DownloadDir})
	}
	if cfg.MoviesDir != "" {
		list = append(list, folder{key: config.MoviesDirKey, path: cfg.MoviesDir})
	}
	if cfg.TVDir != "" {
		list = append(list, folder{key: config.TVDirKey, path: cfg.TVDir})
	}
	if copies {
		list = append(list, folder{key: config.BackupDirKey, path: cfg.BackupDir})
	}
	if len(list) == 0 {
		a.Text = "Nessuna cartella scelta."
		return a
	}
	own := []string{cfg.DataDir, cfg.TorrentStateDir}
	for i := range list {
		f := &list[i]
		if text := s.refuse(f.path, own); text != "" {
			a.Fields[f.key] = text
			continue
		}
		// One in the other: a torrent may have the name of the folder of the
		// movies, and its files would go in the library, and away from it.
		for _, o := range list[:i] {
			switch {
			case same(o.path, f.path):
				a.Fields[f.key] = "È la stessa cartella di «" + names[o.key] + "»: scegline un'altra."
			case within(o.path, f.path):
				a.Fields[f.key] = "Sta dentro la cartella «" + names[o.key] + "»: scegline una accanto."
			case within(f.path, o.path):
				a.Fields[f.key] = "Contiene la cartella «" + names[o.key] + "»: scegline una accanto."
			}
		}
		if a.Fields[f.key] != "" {
			continue
		}
		fi, err := os.Stat(f.path)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			a.Fields[f.key], a.ToMake = "Questa cartella non c'è: si può creare.", append(a.ToMake, f.key)
			continue
		case err != nil:
			a.Fields[f.key] = "Questa cartella non si può leggere: " + reason(err) + "."
			continue
		case !fi.IsDir():
			a.Fields[f.key] = "Questo è un file, non una cartella."
			continue
		}
		sweep(f.path)
		if err := writes(f.path); err != nil {
			a.Fields[f.key] = "Qui Eminenza non può scrivere: " + reason(err) + "."
			continue
		}
		f.free, _ = download.FreeSpace(f.path)
	}
	if len(a.Fields) > 0 {
		return a
	}
	a.OK = true
	if copies {
		b := list[len(list)-1]
		if list = list[:len(list)-1]; len(list) == 0 {
			a.Text = "Si può scrivere"
		}
		if sweep(cfg.DataDir); links(cfg.DataDir, b.path) == nil {
			a.Warnings = append(a.Warnings, "Le copie di sicurezza stanno sullo stesso disco dei dati di Eminenza: se quel disco si rompe si perdono anche loro.")
		}
	}
	if len(list) > 0 {
		a.Text = s.sameDisk(list, &a)
	}
	var full []string
	for _, f := range list {
		if notEmpty(f.path) {
			full = append(full, "«"+names[f.key]+"»")
		}
	}
	if len(full) > 0 {
		a.Warnings = append(a.Warnings, "Ci sono già dei file in "+strings.Join(full, ", ")+": Eminenza non li tocca.")
	}
	return a
}

// sameDisk links a file of the downloads in each folder of the library, which
// is what an import does: only that says whether a movie takes its space once.
func (s *Service) sameDisk(list []folder, a *FoldersAnswer) string {
	can := "si può scrivere"
	free := func(f folder) string {
		if f.free <= 0 {
			return ""
		}
		return ", " + space(f.free) + " liberi"
	}
	if list[0].key != config.DownloadDirKey || len(list) == 1 {
		return "Si può scrivere" + free(list[0])
	}
	var far []string
	for _, f := range list[1:] {
		if err := links(list[0].path, f.path); err != nil {
			s.logger().Info("first run: no hard link between the folders", "from", list[0].path, "to", f.path, "err", err)
			far = append(far, "«"+names[f.key]+"»")
			if n := space(f.free); f.free > 0 {
				far[len(far)-1] += " (" + n + " liberi)"
			}
		}
	}
	if len(far) == 0 {
		return "Stesso disco, " + can + free(list[0])
	}
	a.Warnings = append(a.Warnings, "Fra «Download» e "+strings.Join(far, " e ")+" i file si copiano: finché il torrent resta, un film occupa il doppio. Con le cartelle sullo stesso disco non succede.")
	return "Si può scrivere" + free(list[0]) + " in «Download»"
}

func space(n int64) string {
	const gib = 1 << 30
	if n >= 10*gib {
		return fmt.Sprintf("%d GiB", n/gib)
	}
	return requests.SizeText(n)
}

// refuse is why a folder is not one for the files, whatever is there.
func (s *Service) refuse(path string, own []string) string {
	switch {
	case path == "/":
		return "Serve una cartella, non tutto il disco."
	case system(path):
		return "Questa è una cartella del sistema."
	}
	for _, d := range own {
		if d == "" {
			continue
		}
		if d = absolute(d); same(d, path) || within(d, path) {
			return "Qui stanno i dati di Eminenza: scegline un'altra."
		}
		if within(path, d) {
			return "Questa cartella contiene i dati di Eminenza (" + d + "): scegline una accanto."
		}
	}
	return ""
}

// system reports whether path is, or is in, a folder that is no disk.
func system(path string) bool {
	return slices.ContainsFunc([]string{"/proc", "/sys", "/dev"}, func(d string) bool { return same(d, path) || within(d, path) })
}

// real is path without symbolic links, as far as it is there.
func real(path string) string {
	path = filepath.Clean(path)
	rest := ""
	for p := path; ; {
		if r, err := filepath.EvalSymlinks(p); err == nil {
			return filepath.Join(r, rest)
		}
		up := filepath.Dir(p)
		if up == p {
			return path
		}
		rest = filepath.Join(filepath.Base(p), rest)
		p = up
	}
}

// same reports whether two paths are the same folder, also by another name.
func same(a, b string) bool {
	if filepath.Clean(a) == filepath.Clean(b) || real(a) == real(b) {
		return true
	}
	x, err := os.Stat(a)
	if err != nil {
		return false
	}
	y, err := os.Stat(b)
	return err == nil && os.SameFile(x, y)
}

// within reports whether path is under dir, by its name or by where it is.
func within(dir, path string) bool {
	under := func(d, p string) bool {
		rel, err := filepath.Rel(d, p)
		return err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, "../")
	}
	return under(filepath.Clean(dir), filepath.Clean(path)) || under(real(dir), real(path))
}

// The file of the try: its name and its content say whose it is, so that one
// left by a stop halfway is taken away by the next check, and nothing else is.
const (
	tryPrefix = ".eminenza-prova-"
	tryText   = "Prova di Eminenza: questo file si può togliere.\n"
)

// writes makes a file in dir and takes it away.
func writes(dir string) error {
	p, err := tryFile(dir)
	if err != nil {
		return err
	}
	return os.Remove(p)
}

func tryFile(dir string) (string, error) {
	f, err := os.CreateTemp(dir, tryPrefix+"*")
	if err != nil {
		return "", err
	}
	_, err = f.WriteString(tryText)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(f.Name())
		return "", err
	}
	return f.Name(), nil
}

// links makes a file in from and a hard link to it in to, and takes both away.
func links(from, to string) error {
	p, err := tryFile(from)
	if err != nil {
		return err
	}
	defer os.Remove(p)
	l := filepath.Join(to, filepath.Base(p)+"-link")
	if err := os.Link(p, l); err != nil {
		return err
	}
	return os.Remove(l)
}

// sweep takes away the files of a try that was cut: ours by name and by
// content, and not of a try going on.
func sweep(dir string) {
	left, _ := filepath.Glob(filepath.Join(strings.NewReplacer(`\`, `\\`, `*`, `\*`, `?`, `\?`, `[`, `\[`).Replace(dir), tryPrefix+"*"))
	for _, p := range left {
		fi, err := os.Lstat(p)
		if err != nil || !fi.Mode().IsRegular() || fi.Size() > int64(len(tryText)) || time.Since(fi.ModTime()) < time.Minute {
			continue
		}
		if b, err := os.ReadFile(p); err == nil && strings.HasPrefix(tryText, string(b)) {
			os.Remove(p)
		}
	}
}

func notEmpty(dir string) bool {
	d, err := os.Open(dir)
	if err != nil {
		return false
	}
	defer d.Close()
	names, _ := d.Readdirnames(1)
	return len(names) > 0
}

// reason is an error of the disk in a few words.
func reason(err error) string {
	switch {
	case errors.Is(err, fs.ErrPermission):
		return "mancano i permessi"
	case errors.Is(err, syscall.EROFS):
		return "il disco è in sola lettura"
	case errors.Is(err, syscall.ENOSPC):
		return "il disco è pieno"
	case errors.Is(err, syscall.ENOTDIR):
		return "una parte del percorso è un file"
	case errors.Is(err, fs.ErrNotExist):
		return "non c'è"
	}
	return "il disco dà un errore"
}

// Make makes a folder, with those above it.
func (s *Service) Make(ctx context.Context, path string) Answer {
	path = strings.TrimSpace(path)
	if _, err := s.Env.SettingAlone(config.DownloadDirKey, path); err != nil || path == "" {
		return Answer{Text: notAPath}
	}
	path = filepath.Clean(path)
	if text := s.refuse(path, []string{s.Env.DataDir, s.Env.TorrentStateDir}); text != "" {
		return Answer{Text: text}
	}
	ctx, cancel := context.WithTimeout(ctx, folderTimeout)
	defer cancel()
	c := make(chan error, 1)
	go func() { c <- os.MkdirAll(path, 0o775) }()
	select {
	case err := <-c:
		if err != nil {
			s.logger().Info("first run: folder not made", "path", path, "err", err)
			return Answer{Text: "La cartella non si può creare: " + reason(err) + "."}
		}
	case <-ctx.Done():
		return Answer{Text: "Il disco non risponde."}
	}
	s.logger().Info("folder made", "path", path)
	return Answer{OK: true, Text: "Cartella creata: " + path}
}

// Dir is a folder of a Listing.
type Dir struct {
	Name string `json:"nome"`
	Path string `json:"percorso"`
}

// Listing is a folder as «Sfoglia…» shows it: the names of the folders in it,
// and never anything of its files.
type Listing struct {
	Path  string `json:"percorso"`
	Up    string `json:"su"` // "" at the top
	Dirs  []Dir  `json:"cartelle"`
	More  bool   `json:"altre"` // not all of them
	Error string `json:"errore,omitempty"`
}

const (
	maxDirs    = 500   // folders shown
	maxEntries = 20000 // names read, files included
)

// Browse lists the folders in path; one that is not there gives the first above
// it that is.
func (s *Service) Browse(ctx context.Context, path string) Listing {
	if path = strings.TrimSpace(path); path == "" {
		path = "/"
	}
	if !filepath.IsAbs(path) || strings.ContainsFunc(path, unicode.IsControl) {
		return Listing{Path: "/", Dirs: []Dir{}, Error: notAPath}
	}
	ctx, cancel := context.WithTimeout(ctx, folderTimeout)
	defer cancel()
	c := make(chan Listing, 1)
	go func() { c <- browse(filepath.Clean(path)) }()
	select {
	case l := <-c:
		return l
	case <-ctx.Done():
		return Listing{Path: filepath.Clean(path), Up: up(filepath.Clean(path)), Dirs: []Dir{}, Error: "Il disco non risponde."}
	}
}

func browse(path string) Listing {
	for path != "/" {
		if fi, err := os.Stat(path); err == nil && fi.IsDir() || errors.Is(err, fs.ErrPermission) {
			break
		}
		path = filepath.Dir(path)
	}
	l := Listing{Path: path, Up: up(path), Dirs: []Dir{}}
	if system(path) {
		l.Error = "Questa è una cartella del sistema."
		return l
	}
	d, err := os.Open(path)
	if err != nil {
		l.Error = "Questa cartella non si può leggere: " + reason(err) + "."
		return l
	}
	defer d.Close()
	for read := 0; ; {
		es, err := d.ReadDir(256)
		for _, e := range es {
			n := e.Name()
			p := filepath.Join(path, n)
			if strings.HasPrefix(n, ".") || !utf8.ValidString(n) || strings.ContainsFunc(n, unicode.IsControl) || !isDir(e, p) || system(p) {
				continue
			}
			l.Dirs = append(l.Dirs, Dir{n, p})
		}
		read += len(es)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			l.Error = "Questa cartella non si può leggere tutta: " + reason(err) + "."
			break
		}
		if len(l.Dirs) > maxDirs || read >= maxEntries {
			l.More = true
			break
		}
	}
	if len(l.Dirs) > maxDirs {
		l.Dirs, l.More = l.Dirs[:maxDirs], true
	}
	slices.SortFunc(l.Dirs, func(a, b Dir) int {
		if c := strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)); c != 0 {
			return c
		}
		return strings.Compare(a.Name, b.Name)
	})
	return l
}

func up(path string) string {
	if path == "/" {
		return ""
	}
	return filepath.Dir(path)
}

func isDir(e fs.DirEntry, path string) bool {
	if e.Type()&fs.ModeSymlink != 0 {
		fi, err := os.Stat(path)
		return err == nil && fi.IsDir()
	}
	return e.IsDir()
}
