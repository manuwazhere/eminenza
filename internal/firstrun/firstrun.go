// Package firstrun is what a new installation needs to be told (message 687,
// 2): the key of TMDB, the folders, the port of the peers. It tries the key,
// looks at the folders for real, and saves all of it together; the page of the
// first start and the Settings page only show its answers, which are in
// Italian. It never touches a file that it did not make.
package firstrun

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/manuwazhere/eminenza/internal/config"
	"github.com/manuwazhere/eminenza/internal/library"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/tmdb"
)

// UPnPKey is the one setting of the page that is also in the Settings form.
const UPnPKey = "TORRENT_UPNP"

// Keys are the fields of the page, with the names they are sent with.
var Keys = []string{config.TMDBKey, config.DownloadDirKey, config.MoviesDirKey, config.TVDirKey, config.BackupDirKey, UPnPKey}

// folderKeys are the folders, in the order of the page.
var folderKeys = []string{config.DownloadDirKey, config.MoviesDirKey, config.TVDirKey, config.BackupDirKey}

const (
	keyTimeout    = 10 * time.Second // TMDB is asked at most this long
	folderTimeout = 20 * time.Second // a disk that does not answer
)

// Service is made by app.NewFirstRun.
type Service struct {
	// Env is the configuration of the environment alone, with the defaults of
	// the installation; Getenv tells a value of it from a default.
	Env    config.Config
	Getenv func(string) string
	Store  *store.Store
	// New: the installation has the defaults of a new one, which «Inizia» saves.
	New bool
	// Drafts: what was written is kept between two answers, in memory: the
	// page of the first start, which works without scripts and never has the
	// key back in its field.
	Drafts bool
	// Partial: one value at a time (the terminal): what else is missing is not
	// asked for, and serve asks for it.
	Partial bool
	// Running is the configuration in use, as far as it is known: until the
	// restart it may have other folders than the database.
	Running config.Config
	// Backup leaves the sign in the folder of the copies just chosen
	// (backup.Service.Adopt); nil: the first copy does.
	Backup  func(ctx context.Context) error
	TMDBURL string // tests: a fake TMDB
	Log     *slog.Logger

	mu    sync.Mutex
	draft map[string]string
}

// State is what the page shows. The key is never in it.
type State struct {
	KeySet   bool // there is a key, saved or just written
	Folders  map[string]string
	UPnP     bool
	Embedded bool   // the engine is ours: it has a folder and a port
	DataDir  string // where the data are, absolute
	New      bool
	Missing  config.Missing
}

// State reads what is saved, with what was written over it.
func (s *Service) State(ctx context.Context) (State, error) {
	cfg, err := s.inForce(ctx, s.Store)
	if err != nil {
		return State{}, err
	}
	st := State{KeySet: cfg.TMDBReadToken != "", UPnP: cfg.TorrentUPnP, Embedded: cfg.Downloader == config.DownloaderEmbedded,
		DataDir: absolute(cfg.DataDir), New: s.New, Missing: cfg.Missing(s.New, config.Configured(s.Getenv)),
		Folders: map[string]string{config.DownloadDirKey: cfg.DownloadDir, config.MoviesDirKey: cfg.MoviesDir, config.TVDirKey: cfg.TVDir, config.BackupDirKey: cfg.BackupDir}}
	if s.Drafts && st.New && strings.TrimSpace(s.Getenv(UPnPKey)) == "" {
		st.UPnP = true // the choice of the page, until another is saved
	}
	if st.Missing.Any() {
		if err := s.remembered(ctx, st.Folders); err != nil {
			return State{}, err
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for k, v := range s.draft {
		switch k {
		case config.TMDBKey:
			st.KeySet = st.KeySet || v != ""
		case UPnPKey:
			st.UPnP = v == "true"
		default:
			st.Folders[k] = v
		}
	}
	return st, nil
}

// Keep remembers what was written in the page of the first start until it is
// saved; an empty key is one not written again.
func (s *Service) Keep(sent map[string]string) {
	if !s.Drafts {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.draft == nil {
		s.draft = map[string]string{}
	}
	for _, k := range Keys {
		v, ok := sent[k]
		if v = strings.TrimSpace(v); !ok || k == config.TMDBKey && v == "" {
			continue
		}
		s.draft[k] = v
	}
}

func (s *Service) drafted(key string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.draft[key]
}

func (s *Service) forget(key string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.draft, key)
}

func (s *Service) inForce(ctx context.Context, st *store.Store) (config.Config, error) {
	values, err := st.Settings(ctx)
	if err != nil {
		return config.Config{}, err
	}
	return s.Env.WithSettings(values)
}

// remembered fills the folders nobody says with those the files of the
// database are in: data moved here from another installation, whose
// environment did not come along.
func (s *Service) remembered(ctx context.Context, folders map[string]string) error {
	movies, shows, err := s.Store.LibraryPaths(ctx)
	if err != nil {
		return err
	}
	contents, err := s.Store.EngineContents(ctx)
	if err != nil {
		return err
	}
	contents = slices.DeleteFunc(contents, func(p string) bool { return p == "" })
	depth := func(format, otherwise string) int {
		if format == "" {
			format = otherwise
		}
		return strings.Count(format, "/") + 1
	}
	for _, f := range []struct {
		key   string
		paths []string
		up    int
	}{
		{config.DownloadDirKey, contents, 1},
		{config.MoviesDirKey, movies, depth(s.Env.MovieFormat, library.DefaultMovieFormat)},
		{config.TVDirKey, shows, depth(s.Env.EpisodeFormat, library.DefaultEpisodeFormat)},
	} {
		if folders[f.key] != "" || len(f.paths) == 0 {
			continue
		}
		dir := f.paths[0]
		for range f.up {
			dir = filepath.Dir(dir)
		}
		if dir != "/" && !slices.ContainsFunc(f.paths, func(p string) bool { return !library.Inside(dir, p) }) {
			folders[f.key] = dir
		}
	}
	return nil
}

// Answer is what a try said.
type Answer struct {
	OK   bool   `json:"ok"`
	Text string `json:"testo"`
	// Refused: TMDB answered that the key is not good; not set when it could
	// not be asked.
	Refused bool `json:"rifiutata,omitempty"`
}

// TryKey asks TMDB whether it takes the key; an empty one is the key written
// before, or the one in use. The answer never has the key.
func (s *Service) TryKey(ctx context.Context, key string) Answer {
	key = CleanKey(key)
	if key == "" {
		key = s.drafted(config.TMDBKey)
	}
	if key == "" {
		cfg, err := s.inForce(ctx, s.Store)
		if err != nil {
			s.logger().Warn("first run: settings not read", "err", err)
			return Answer{Text: "Le impostazioni non si possono leggere (vedi il log)."}
		}
		key = cfg.TMDBReadToken
	}
	if key == "" {
		return Answer{Text: "Scrivi prima la chiave."}
	}
	if _, err := s.Env.SettingAlone(config.TMDBKey, key); err != nil {
		return Answer{Text: wrongKey, Refused: true}
	}
	c, err := tmdb.New(tmdb.Options{Token: key, BaseURL: s.TMDBURL})
	if err == nil {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, keyTimeout)
		defer cancel()
		err = c.Check(ctx)
	}
	switch {
	case err == nil:
		return Answer{OK: true, Text: "La chiave funziona"}
	case errors.Is(err, tmdb.ErrUnauthorized):
		return Answer{Text: wrongKey, Refused: true}
	}
	s.logger().Warn("first run: the key of TMDB could not be tried", "err", strings.ReplaceAll(err.Error(), key, "…"))
	return Answer{Text: "TMDB non risponde: controlla la connessione a internet e riprova."}
}

const wrongKey = "TMDB non accetta questa chiave. Serve il «Read Access Token», quello lungo: la chiave corta non va."

// CleanKey takes away what comes along with a key that is copied.
func CleanKey(k string) string {
	k = strings.TrimSpace(k)
	if len(k) > 7 && strings.EqualFold(k[:7], "bearer ") {
		k = strings.TrimSpace(k[7:])
	}
	return k
}

// Saved is what Save did: with Fields nothing was written.
type Saved struct {
	Fields  map[string]string // the sentence under each field refused
	Changed []string          // the names of the values that changed
}

// Save writes together what was sent (Keys; one not there stays as it is, and
// so does an empty key), after trying it: the key with TMDB, the folders on the
// disk, and that no file is left behind (Stranded). A new installation gets its
// downloader and its indexers written too. It counts from the next start.
//
// A key TMDB refuses is not saved; one that could not be tried is, since the
// person may be without internet: the Status page tells.
func (s *Service) Save(ctx context.Context, sent map[string]string) (Saved, error) {
	sent = maps.Clone(sent)
	if k, ok := sent[config.TMDBKey]; ok {
		if k = CleanKey(k); k == "" {
			k = s.drafted(config.TMDBKey)
		}
		if sent[config.TMDBKey] = k; k == "" {
			delete(sent, config.TMDBKey)
		}
	}
	cur, err := s.inForce(ctx, s.Store)
	if err != nil {
		return Saved{}, err
	}
	fields := map[string]string{}
	set := map[string]string{}
	for _, k := range Keys {
		v, ok := sent[k]
		if !ok {
			continue
		}
		cfg, err := s.Env.WithSettings(map[string]string{k: v})
		if err != nil && !errors.Is(err, config.ErrBindNeedsDNS) {
			switch k {
			case config.TMDBKey:
				fields[k] = wrongKey
			case UPnPKey:
				fields[k] = "Una delle due scelte."
			default:
				fields[k] = notAPath
			}
			continue
		}
		if err != nil {
			continue // told by the check of the whole
		}
		if norm := cfg.SavedValue(k); norm != cur.SavedValue(k) {
			set[k] = norm
		}
	}
	if len(fields) == 0 && set[config.TMDBKey] != "" {
		if a := s.TryKey(ctx, set[config.TMDBKey]); a.Refused {
			fields[config.TMDBKey] = a.Text
			s.forget(config.TMDBKey)
		}
	}
	next, err := s.whole(ctx, s.Store, set)
	if err != nil {
		return Saved{}, err
	}
	need := next.Missing(s.New, config.Configured(s.Getenv))
	if s.Partial {
		need = config.Missing{}
	}
	for k, missing := range map[string]bool{config.TMDBKey: need.TMDB, config.DownloadDirKey: need.DownloadDir, config.MoviesDirKey: need.MoviesDir, config.TVDirKey: need.TVDir} {
		if missing && fields[k] == "" {
			fields[k] = "Scegli una cartella."
			if k == config.TMDBKey {
				fields[k] = "Serve la chiave: si crea gratis sul sito di TMDB."
			}
		}
	}
	_, downloads := set[config.DownloadDirKey]
	backup := set[config.BackupDirKey] != ""
	folders := s.Drafts || slices.ContainsFunc(folderKeys, func(k string) bool { _, ok := set[k]; return ok && (k != config.BackupDirKey || backup) })
	if folders && len(fields) == 0 && next.DownloadDir+next.MoviesDir+next.TVDir+next.BackupDir != "" {
		a := s.checkFolders(ctx, next, downloads, backup)
		maps.Copy(fields, a.Fields)
		if !a.OK && len(fields) == 0 {
			return Saved{}, errors.New(a.Text)
		}
	}
	if len(fields) > 0 {
		return Saved{Fields: fields}, nil
	}
	if s.New {
		// They were defaults: from now on they are choices, and the mark goes.
		set[config.DownloaderKey], set[config.IndexersKey] = next.Downloader, next.IndexerMode
	}
	err = s.Store.Tx(ctx, func(tx *store.Store) error {
		now, err := s.inForce(ctx, tx)
		if err != nil {
			return err
		}
		next, err := s.whole(ctx, tx, set)
		if err != nil {
			return err
		}
		if err := next.Check(); err != nil && !s.Partial {
			return err
		}
		if err := Stranded(ctx, tx, now, next, s.Running); err != nil {
			return err
		}
		for _, k := range slices.Sorted(maps.Keys(set)) {
			if err := tx.SetSetting(ctx, k, set[k]); err != nil {
				return err
			}
		}
		if s.Partial {
			return nil // still new, until «Inizia»
		}
		return tx.UnsetSetting(ctx, config.NewInstallMark)
	})
	var left *StrandedError
	if errors.As(err, &left) {
		return Saved{Fields: map[string]string{left.Key: left.Text}}, nil
	}
	if err != nil {
		return Saved{}, err
	}
	out := Saved{Changed: slices.DeleteFunc(config.SavedKeys(), func(k string) bool { _, ok := set[k]; return !ok })}
	s.logger().Info("settings saved", "keys", out.Changed)
	if backup && s.Backup != nil {
		if err := s.Backup(ctx); err != nil { // the first copy tries again, and tells
			s.logger().Warn("no sign left in the folder of the copies", "err", err)
		}
	}
	return out, nil
}

// whole is the configuration with what the database has and set over it.
func (s *Service) whole(ctx context.Context, st *store.Store, set map[string]string) (config.Config, error) {
	values, err := st.Settings(ctx)
	if err != nil {
		return config.Config{}, err
	}
	maps.Copy(values, set)
	return s.Env.WithSettings(values)
}

func (s *Service) logger() *slog.Logger {
	if s.Log == nil {
		return slog.Default()
	}
	return s.Log
}

// StrandedError refuses a change that would leave files behind.
type StrandedError struct{ Key, Text string }

func (e *StrandedError) Error() string { return e.Key + ": " + e.Text }

// Stranded refuses a change of the folders that the database cannot follow: it
// remembers whole paths, and moves no file. What would happen otherwise:
//
//   - DOWNLOAD_DIR with torrents in the engine that have files: it looks for the
//     content of each in the folder it is told, so the complete ones would stop
//     in «missing files», the others start again from nothing, and the next save
//     would write the new path over the old one. The folder their files are in
//     (home) is always taken; a magnet without its metadata has no file;
//   - MOVIES_DIR or TV_DIR with files of the library out of the new one: they
//     could not be watched, replaced or deleted any more, and a better release
//     would be downloaded only to fail at the import;
//   - the downloader changed with torrents in the engine: nobody would have them.
//
// A folder that holds the old one is fine for the library. before and after are
// the configuration with the values of the database, now and next; running, when
// it is known, is the one in use, which may still have the folders of before: a
// file imported there since the save counts too. The environment is not looked
// at: who changes it does it as before.
func Stranded(ctx context.Context, st *store.Store, before, after config.Config, running ...config.Config) error {
	contents, err := st.EngineContents(ctx)
	if err != nil {
		return err
	}
	if n := len(contents); n > 0 && before.Downloader == config.DownloaderEmbedded && after.Downloader != before.Downloader {
		return &StrandedError{config.DownloaderKey, fmt.Sprintf("Nel motore integrato %s: prima toglili dalla pagina Download.", count(n, "c'è un torrent", "ci sono %d torrent"))}
	}
	if after.Downloader == config.DownloaderEmbedded && clean(after.DownloadDir) != clean(before.DownloadDir) {
		if dir, n := home(contents, after.DownloadDir); n > 0 {
			return &StrandedError{config.DownloadDirKey, fmt.Sprintf("Qui non si può: in Download %s con i file in «%s». Lascia quella cartella, o prima toglili dalla pagina Download.",
				count(n, "c'è un torrent", "ci sono %d torrent"), dir)}
		}
	}
	movies, shows, err := st.LibraryPaths(ctx)
	if err != nil {
		return err
	}
	for _, l := range []struct {
		key   string
		dir   func(config.Config) string
		paths []string
	}{{config.MoviesDirKey, moviesDir, movies}, {config.TVDirKey, tvDir, shows}} {
		now := l.dir(after)
		if clean(l.dir(before)) == clean(now) {
			continue
		}
		left := slices.DeleteFunc(l.paths, func(p string) bool {
			// One out of all the folders of before is out already.
			return library.Inside(now, p) || l.dir(before) != "" && !slices.ContainsFunc(append(running, before), func(c config.Config) bool {
				return l.dir(c) != "" && library.Inside(l.dir(c), p)
			})
		})
		if n := len(left); n > 0 {
			return &StrandedError{l.key, fmt.Sprintf("Qui non si può: nella libreria %s fuori da questa cartella (per esempio «%s»). Eminenza non sposta i file, e quelli non li saprebbe più guardare, sostituire o eliminare. Scegli la cartella di prima, o una che la contiene.",
				count(n, "c'è un file", "ci sono %d file"), left[0])}
		}
	}
	return nil
}

func moviesDir(c config.Config) string { return c.MoviesDir }
func tvDir(c config.Config) string     { return c.TVDir }

// home is the folder the engine has to be opened on to find the files of its
// torrents, and how many of them have theirs out of asked: 0 when asked is that
// folder, or when no torrent has files. The engine keeps all of them in one
// folder; a row left behind by an older change does not count against the others.
func home(contents []string, asked string) (dir string, out int) {
	in, all := map[string]int{}, 0
	for _, p := range contents {
		if p == "" {
			continue
		}
		all++
		d := filepath.Dir(p)
		if in[d]++; dir == "" || in[d] >= in[dir] {
			dir = d
		}
	}
	if asked = clean(asked); all == 0 || in[asked] == in[dir] {
		return asked, 0
	}
	return dir, all - in[asked]
}

// Kept is a folder of the database that serve found leaving files behind when it
// started: something came in the old one between the save and the restart, or
// somebody wrote the database by hand.
type Kept struct {
	Key   string
	Saved string // the value of the database
	InUse string // the folder used, which is another only for DOWNLOAD_DIR
	Text  string // for the person
}

// AtStart looks at the folders of cfg that come from the database (values)
// before anything uses them, and gives the configuration to start with.
// Nothing is written: the engine opened on a folder without the files of its
// torrents would download them again, or stop the complete ones, and write the
// new paths over the right ones; so it stays on theirs until they are gone or
// the folder is put back. The library is used as it says, and what is out of it
// is told. A folder of the environment is never looked at.
func AtStart(ctx context.Context, st *store.Store, cfg config.Config, values map[string]string) (config.Config, []Kept, error) {
	var out []Kept
	if v := values[config.DownloadDirKey]; v != "" && cfg.Downloader == config.DownloaderEmbedded {
		contents, err := st.EngineContents(ctx)
		if err != nil {
			return cfg, nil, err
		}
		if dir, n := home(contents, cfg.DownloadDir); n > 0 {
			out = append(out, Kept{config.DownloadDirKey, v, dir, fmt.Sprintf("Eminenza usa ancora «%s»: in Download %s con i file lì. Per tenere quella cartella, scrivila qui e salva. Per passare a «%s», togli i torrent dalla pagina Download e riavvia.",
				dir, count(n, "c'è un torrent", "ci sono %d torrent"), cfg.DownloadDir)})
			cfg.DownloadDir = dir
		}
	}
	if values[config.MoviesDirKey]+values[config.TVDirKey] == "" {
		return cfg, out, nil
	}
	movies, shows, err := st.LibraryPaths(ctx)
	if err != nil {
		return cfg, nil, err
	}
	for _, l := range []struct {
		key, dir string
		paths    []string
	}{{config.MoviesDirKey, cfg.MoviesDir, movies}, {config.TVDirKey, cfg.TVDir, shows}} {
		if values[l.key] == "" {
			continue
		}
		left := slices.DeleteFunc(l.paths, func(p string) bool { return library.Inside(l.dir, p) })
		if n := len(left); n > 0 {
			out = append(out, Kept{l.key, values[l.key], l.dir, fmt.Sprintf("Nella libreria %s fuori da questa cartella (per esempio «%s»): Eminenza non li sa guardare, sostituire o eliminare. Scegli una cartella che li contiene.",
				count(n, "c'è un file", "ci sono %d file"), left[0])})
		}
	}
	return cfg, out, nil
}

func count(n int, one, more string) string {
	if n == 1 {
		return one
	}
	return fmt.Sprintf(more, n)
}

func clean(p string) string {
	if p == "" {
		return ""
	}
	return filepath.Clean(p)
}

func absolute(p string) string {
	if a, err := filepath.Abs(p); err == nil {
		return a
	}
	return p
}
