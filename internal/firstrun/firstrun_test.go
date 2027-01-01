package firstrun

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/config"
	"github.com/manuwazhere/eminenza/internal/store"
)

const goodKey, badKey = "chiave-buona-123", "chiave-cattiva-456"

type site struct {
	*Service
	dir string // with download, film and serie in it
	log *bytes.Buffer
}

// newSite is a new installation, with a TMDB that takes goodKey only.
func newSite(t *testing.T, environ map[string]string) *site {
	t.Helper()
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+goodKey {
			w.WriteHeader(http.StatusUnauthorized)
			fmt.Fprint(w, `{"status_code":7}`)
			return
		}
		fmt.Fprint(w, `{}`)
	}))
	t.Cleanup(fake.Close)
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "data", store.DBFile))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	getenv := func(k string) string {
		if k == "DATA_DIR" {
			return filepath.Join(dir, "data")
		}
		return environ[k]
	}
	env, err := config.LoadEnv(getenv, true)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetSetting(t.Context(), config.NewInstallMark, "1"); err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{"download", "film", "serie"} {
		if err := os.Mkdir(filepath.Join(dir, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	var log bytes.Buffer
	return &site{dir: dir, log: &log, Service: &Service{Env: env, Getenv: getenv, Store: st, New: true, Drafts: true, TMDBURL: fake.URL,
		Log: slog.New(slog.NewTextHandler(&log, &slog.HandlerOptions{Level: slog.LevelDebug}))}}
}

func (s *site) at(name string) string { return filepath.Join(s.dir, name) }

func (s *site) good() map[string]string {
	return map[string]string{config.TMDBKey: goodKey, config.DownloadDirKey: s.at("download"), config.MoviesDirKey: s.at("film"), config.TVDirKey: s.at("serie"), UPnPKey: "true"}
}

func (s *site) values(t *testing.T) map[string]string {
	t.Helper()
	v, err := s.Store.Settings(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return v
}

// The key is asked to TMDB; a refusal and a TMDB that is not there are two
// different answers, and no answer nor the log has the key.
func TestTryKey(t *testing.T) {
	s := newSite(t, nil)
	var said []string
	try := func(key string) Answer {
		a := s.TryKey(t.Context(), key)
		b, _ := json.Marshal(a)
		said = append(said, string(b))
		return a
	}
	if a := try(""); a.OK || a.Refused || !strings.Contains(a.Text, "Scrivi prima") {
		t.Errorf("no key: %+v", a)
	}
	if a := try(" Bearer " + goodKey + "\n"); !a.OK || a.Text != "La chiave funziona" {
		t.Errorf("good: %+v", a)
	}
	if a := try(badKey); a.OK || !a.Refused || !strings.Contains(a.Text, "non accetta") {
		t.Errorf("bad: %+v", a)
	}
	if a := try("due parole"); a.OK || !a.Refused {
		t.Errorf("no key at all: %+v", a)
	}
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { <-r.Context().Done() }))
	defer slow.Close()
	s.TMDBURL = slow.URL
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	if a := s.TryKey(ctx, goodKey); a.OK || a.Refused || !strings.Contains(a.Text, "non risponde") {
		t.Errorf("slow: %+v", a)
	}
	s.TMDBURL = "http://127.0.0.1:1"
	if a := try(goodKey); a.OK || a.Refused || !strings.Contains(a.Text, "non risponde") {
		t.Errorf("not there: %+v", a)
	}
	if all := strings.Join(said, "") + s.log.String(); strings.Contains(all, goodKey) || strings.Contains(all, badKey) {
		t.Errorf("the key is said: %s", all)
	}
}

func left(t *testing.T, dir string) []string {
	t.Helper()
	var out []string
	filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if strings.HasPrefix(filepath.Base(p), tryPrefix) {
			out = append(out, p)
		}
		return nil
	})
	return out
}

func TestCheckFolders(t *testing.T) {
	s := newSite(t, nil)
	a := s.CheckFolders(t.Context(), s.good())
	if !a.OK || !strings.HasPrefix(a.Text, "Stesso disco, si può scrivere, ") || !strings.HasSuffix(a.Text, " liberi") || len(a.Warnings) != 0 {
		t.Errorf("good: %+v", a)
	}
	// Files that are there already: said, and left as they are. A file of a try
	// that was cut goes; one of the person with a name like it stays.
	mine := filepath.Join(s.at("film"), tryPrefix+"mio")
	cut := filepath.Join(s.at("film"), tryPrefix+"123")
	for p, text := range map[string]string{filepath.Join(s.at("film"), "Un film.mkv"): "film", mine: "cose mie", cut: tryText} {
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		old := time.Now().Add(-time.Hour)
		os.Chtimes(p, old, old)
	}
	a = s.CheckFolders(t.Context(), s.good())
	if !a.OK || len(a.Warnings) != 1 || !strings.Contains(a.Warnings[0], "già dei file in «Film»") {
		t.Errorf("with files: %+v", a)
	}
	if got := left(t, s.dir); !slices.Equal(got, []string{mine}) {
		t.Errorf("left: %q", got)
	}
	os.WriteFile(s.at("file"), nil, 0o644)
	if err := os.Symlink(s.at("data"), s.at("altrove")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(s.at("download"), s.at("scarica")); err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct{ key, path, want string }{
		"not there":           {config.TVDirKey, s.at("nuova"), "si può creare"},
		"a file":              {config.TVDirKey, s.at("file"), "un file"},
		"relative":            {config.TVDirKey, "serie", "percorso completo"},
		"the whole disk":      {config.TVDirKey, "/", "tutto il disco"},
		"of the system":       {config.TVDirKey, "/proc/self", "del sistema"},
		"the same":            {config.TVDirKey, s.at("film"), "stessa cartella di «Film»"},
		"the same by a link":  {config.MoviesDirKey, s.at("scarica"), "stessa cartella di «Download»"},
		"in the downloads":    {config.MoviesDirKey, s.at("download/film"), "dentro la cartella «Download»"},
		"holds another":       {config.MoviesDirKey, s.dir, "dati di Eminenza"},
		"the data":            {config.DownloadDirKey, s.at("data"), "dati di Eminenza"},
		"in the data":         {config.DownloadDirKey, s.at("data/x"), "dati di Eminenza"},
		"the data, by a link": {config.DownloadDirKey, s.at("altrove/x"), "dati di Eminenza"},
	} {
		sent := s.good()
		sent[c.key] = c.path
		a := s.CheckFolders(t.Context(), sent)
		if a.OK || !strings.Contains(a.Fields[c.key], c.want) {
			t.Errorf("%s: %+v, want %q", name, a, c.want)
		}
		if (name == "not there") != slices.Equal(a.ToMake, []string{c.key}) {
			t.Errorf("%s: to make %q", name, a.ToMake)
		}
	}
	sent := s.good()
	sent[config.MoviesDirKey], sent[config.TVDirKey] = s.at("serie/film"), s.at("serie")
	if a := s.CheckFolders(t.Context(), sent); !strings.Contains(a.Fields[config.TVDirKey], "Contiene la cartella «Film»") {
		t.Errorf("one in the other: %+v", a)
	}
	if os.Geteuid() != 0 {
		os.Chmod(s.at("serie"), 0o555)
		defer os.Chmod(s.at("serie"), 0o755)
		if a := s.CheckFolders(t.Context(), s.good()); a.OK || !strings.Contains(a.Fields[config.TVDirKey], "non può scrivere: mancano i permessi") {
			t.Errorf("no permission: %+v", a)
		}
	}
}

// Two disks are a warning and no refusal. It needs a second file system that
// can be written: /dev/shm, when the tests are not on it.
func TestCheckFoldersOnTwoDisks(t *testing.T) {
	s := newSite(t, nil)
	far, err := os.MkdirTemp("/dev/shm", "eminenza-test-")
	if err != nil {
		t.Skip("no second disk")
	}
	defer os.RemoveAll(far)
	if links(s.at("download"), far) == nil {
		t.Skip("the same disk")
	}
	list := []folder{{key: config.DownloadDirKey, path: s.at("download"), free: 5 << 30}, {key: config.MoviesDirKey, path: far, free: 20 << 30}, {key: config.TVDirKey, path: s.at("serie")}}
	var a FoldersAnswer
	text := s.sameDisk(list, &a)
	if text != "Si può scrivere, 5,0 GiB liberi in «Download»" || len(a.Warnings) != 1 || !strings.Contains(a.Warnings[0], "«Film» (20 GiB liberi) i file si copiano") {
		t.Errorf("%q %q", text, a.Warnings)
	}
	if got := append(left(t, s.dir), left(t, far)...); len(got) != 0 {
		t.Errorf("left: %q", got)
	}
}

func TestMakeAndBrowse(t *testing.T) {
	s := newSite(t, nil)
	if a := s.Make(t.Context(), s.at("nuovi/film")); !a.OK {
		t.Errorf("make: %+v", a)
	}
	if fi, err := os.Stat(s.at("nuovi/film")); err != nil || !fi.IsDir() {
		t.Error(err)
	}
	for _, p := range []string{"", "film", "/proc/x", "/", s.at("data/film")} {
		if a := s.Make(t.Context(), p); a.OK {
			t.Errorf("made %q", p)
		}
	}
	os.WriteFile(s.at("Film privato.mkv"), []byte("x"), 0o644)
	os.Mkdir(s.at(".nascosta"), 0o755)
	os.Symlink(s.at("film"), s.at("Collegata"))
	l := s.Browse(t.Context(), s.dir)
	var names []string
	for _, d := range l.Dirs {
		names = append(names, d.Name)
	}
	if want := []string{"Collegata", "data", "download", "film", "nuovi", "serie"}; !slices.Equal(names, want) || l.Up != filepath.Dir(s.dir) || l.More || l.Error != "" {
		t.Errorf("%+v, want %q", l, want)
	}
	if b, _ := json.Marshal(l); strings.Contains(string(b), "privato") {
		t.Errorf("a file is named: %s", b)
	}
	if l := s.Browse(t.Context(), s.at("film/non/ancora")); l.Path != s.at("film") {
		t.Errorf("not there: %+v", l)
	}
	if l := s.Browse(t.Context(), "/"); l.Up != "" || slices.ContainsFunc(l.Dirs, func(d Dir) bool { return d.Name == "proc" || d.Name == "sys" || d.Name == "dev" }) {
		t.Errorf("the top: %+v", l)
	}
	for _, p := range []string{"/proc", "/sys/kernel", "/dev", s.at("film/../../../../../../../../proc")} {
		if l := s.Browse(t.Context(), p); len(l.Dirs) != 0 || l.Error == "" {
			t.Errorf("%s: %+v", p, l)
		}
	}
	os.Symlink("/proc", s.at("film/p"))
	if l := s.Browse(t.Context(), s.at("film")); len(l.Dirs) != 0 {
		t.Errorf("a link to /proc: %+v", l)
	}
	if l := s.Browse(t.Context(), "film"); l.Error == "" {
		t.Errorf("relative: %+v", l)
	}
	for i := range maxDirs + 10 {
		os.Mkdir(s.at(fmt.Sprintf("serie/%04d", i)), 0o755)
	}
	if l := s.Browse(t.Context(), s.at("serie")); len(l.Dirs) != maxDirs || !l.More {
		t.Errorf("%d folders, more %t", len(l.Dirs), l.More)
	}
}

// «Inizia»: all or nothing, the choices of a new installation written, the mark
// gone. What is missing or not good is told under its field.
func TestSave(t *testing.T) {
	s := newSite(t, nil)
	before := s.values(t)
	for name, c := range map[string]struct {
		change map[string]string
		field  string
	}{
		"no key":        {map[string]string{config.TMDBKey: ""}, config.TMDBKey},
		"key refused":   {map[string]string{config.TMDBKey: badKey}, config.TMDBKey},
		"no folder":     {map[string]string{config.MoviesDirKey: ""}, config.MoviesDirKey},
		"not there":     {map[string]string{config.DownloadDirKey: s.at("x")}, config.DownloadDirKey},
		"not a folder":  {map[string]string{config.TVDirKey: "x"}, config.TVDirKey},
		"no such value": {map[string]string{UPnPKey: "forse"}, UPnPKey},
	} {
		sent := s.good()
		for k, v := range c.change {
			sent[k] = v
		}
		got, err := s.Save(t.Context(), sent)
		if err != nil || got.Fields[c.field] == "" || len(got.Changed) != 0 {
			t.Errorf("%s: %+v, %v", name, got, err)
		}
		if v := s.values(t); fmt.Sprint(v) != fmt.Sprint(before) {
			t.Fatalf("%s: written %v", name, v)
		}
	}
	got, err := s.Save(t.Context(), s.good())
	if err != nil || len(got.Fields) != 0 {
		t.Fatalf("%+v, %v", got, err)
	}
	want := map[string]string{config.TMDBKey: goodKey, config.DownloadDirKey: s.at("download"), config.MoviesDirKey: s.at("film"), config.TVDirKey: s.at("serie"),
		UPnPKey: "true", config.DownloaderKey: "embedded", config.IndexersKey: "embedded"}
	if v := s.values(t); fmt.Sprint(v) != fmt.Sprint(want) {
		t.Errorf("saved %v, want %v", v, want)
	}
	if strings.Contains(s.log.String()+fmt.Sprint(got), goodKey) {
		t.Errorf("the key is said: %s", s.log)
	}
}

// Without internet the key is saved as it is: it could not be tried.
func TestSaveWithTMDBAway(t *testing.T) {
	s := newSite(t, nil)
	s.TMDBURL = "http://127.0.0.1:1"
	if got, err := s.Save(t.Context(), s.good()); err != nil || len(got.Fields) != 0 {
		t.Errorf("%+v, %v", got, err)
	}
}

// What was written is kept between two answers, the key without ever being
// said; one that TMDB refuses is not.
func TestDrafts(t *testing.T) {
	s := newSite(t, nil)
	st, err := s.State(t.Context())
	if err != nil || st.KeySet || !st.UPnP || !st.Embedded || !filepath.IsAbs(st.DataDir) || st.Missing != (config.Missing{TMDB: true, DownloadDir: true, MoviesDir: true, TVDir: true}) {
		t.Fatalf("%+v, %v", st, err)
	}
	s.Keep(map[string]string{config.TMDBKey: goodKey, config.MoviesDirKey: s.at("film"), UPnPKey: "false"})
	s.Keep(map[string]string{config.TMDBKey: "", config.TVDirKey: s.at("serie")})
	st, _ = s.State(t.Context())
	if !st.KeySet || st.UPnP || st.Folders[config.MoviesDirKey] != s.at("film") || st.Folders[config.TVDirKey] != s.at("serie") || strings.Contains(fmt.Sprintf("%+v", st), goodKey) {
		t.Errorf("%+v", st)
	}
	if a := s.TryKey(t.Context(), ""); !a.OK {
		t.Errorf("the key written before: %+v", a)
	}
	sent := s.good()
	sent[config.TMDBKey] = ""
	if got, err := s.Save(t.Context(), sent); err != nil || len(got.Fields) != 0 || s.values(t)[config.TMDBKey] != goodKey {
		t.Errorf("%+v, %v", got, err)
	}
	b := newSite(t, nil)
	b.Keep(map[string]string{config.TMDBKey: badKey})
	sent = b.good()
	sent[config.TMDBKey] = ""
	b.Save(t.Context(), sent)
	if st, _ := b.State(t.Context()); st.KeySet {
		t.Error("the key refused is kept")
	}
}

// Later, from the Settings page: only what changed, and never a folder that
// leaves files behind.
func TestChangingTheFoldersLater(t *testing.T) {
	s := newSite(t, nil)
	if _, err := s.Save(t.Context(), s.good()); err != nil {
		t.Fatal(err)
	}
	s.New, s.Drafts, s.draft = false, false, nil
	for _, d := range []string{"altri", "altri/film", "altri/serie", "download2", "download3"} {
		os.Mkdir(s.at(d), 0o755)
	}
	ctx := t.Context()
	save := func(k, v string) Saved {
		t.Helper()
		got, err := s.Save(ctx, map[string]string{k: v})
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	if got := save(config.TMDBKey, ""); len(got.Changed)+len(got.Fields) != 0 {
		t.Errorf("an empty key: %+v", got)
	}
	if got := save(config.MoviesDirKey, s.at("altri/film")); !slices.Equal(got.Changed, []string{config.MoviesDirKey}) {
		t.Errorf("an empty library: %+v", got)
	}
	req, _, err := s.Store.AddRequest(ctx, store.Request{Kind: "movie", TMDBID: 1, Title: "Uno", Year: 2000}, []store.Item{{}})
	if err != nil {
		t.Fatal(err)
	}
	dest := s.at("altri/film/Uno (2000) [tmdbid-1]/Uno (2000).mkv")
	if err := s.Store.AddImport(ctx, store.Import{RequestID: req.ID, GrabID: 1, Source: "/x", Dest: dest, Method: "hardlink"}); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{s.at("film"), ""} {
		if got := save(config.MoviesDirKey, p); !strings.Contains(got.Fields[config.MoviesDirKey], "c'è un file fuori da questa cartella") || !strings.Contains(got.Fields[config.MoviesDirKey], dest) {
			t.Errorf("the library left behind for %q: %+v", p, got)
		}
	}
	if a := s.CheckFolders(ctx, map[string]string{config.MoviesDirKey: s.at("film")}); a.OK || a.Fields[config.MoviesDirKey] == "" {
		t.Errorf("the check does not say it: %+v", a)
	}
	if got := save(config.MoviesDirKey, s.at("altri")); len(got.Fields) != 0 {
		t.Errorf("a folder that holds the old one: %+v", got)
	}
	if got := save(config.TVDirKey, s.at("download2")); len(got.Fields) != 0 {
		t.Errorf("the shows, with no file: %+v", got)
	}
	if got := save(config.DownloadDirKey, s.at("film")); len(got.Fields) != 0 {
		t.Errorf("the downloads, with no torrent: %+v", got)
	}
	if err := s.Store.AddEngineTorrent(ctx, store.EngineTorrent{Hash: strings.Repeat("a", 40), V1: strings.Repeat("a", 40), Role: "manual", Magnet: "magnet:?x"}); err != nil {
		t.Fatal(err)
	}
	if got := save(config.DownloadDirKey, s.at("download3")); len(got.Fields) != 0 {
		t.Errorf("the downloads, with a magnet that has no file: %+v", got)
	}
	addTorrent(t, s.Store, "b", s.at("download3/Film"))
	if got := save(config.DownloadDirKey, s.at("download")); !strings.Contains(got.Fields[config.DownloadDirKey], "c'è un torrent con i file in «"+s.at("download3")+"»") {
		t.Errorf("the downloads, with a torrent: %+v", got)
	}
	now, err := s.inForce(ctx, s.Store)
	if err != nil {
		t.Fatal(err)
	}
	next := now
	next.Downloader = config.DownloaderQBittorrent
	if err := Stranded(ctx, s.Store, now, next); err == nil {
		t.Error("another downloader, with a torrent in the engine")
	}
}

func addTorrent(t *testing.T, st *store.Store, letter, content string) {
	t.Helper()
	h := strings.Repeat(letter, 40)
	if err := st.AddEngineTorrent(t.Context(), store.EngineTorrent{Hash: h, V1: h, Role: "managed", Magnet: "magnet:?x", ContentPath: content}); err != nil {
		t.Fatal(err)
	}
}

// Between the save of a folder and the restart serve still works in the one of
// before: the folder with the files is always taken back, and no other leaves
// behind what came meanwhile.
func TestWhatComesBeforeTheRestart(t *testing.T) {
	s := newSite(t, nil)
	ctx := t.Context()
	if _, err := s.Save(ctx, s.good()); err != nil {
		t.Fatal(err)
	}
	s.New, s.Drafts, s.draft = false, false, nil
	running, err := s.inForce(ctx, s.Store)
	if err != nil {
		t.Fatal(err)
	}
	s.Running = running
	for _, d := range []string{"download2", "download3", "film2", "film3"} {
		os.Mkdir(s.at(d), 0o755)
	}
	save := func(download, movies string) map[string]string {
		t.Helper()
		got, err := s.Save(ctx, map[string]string{config.DownloadDirKey: s.at(download), config.MoviesDirKey: s.at(movies)})
		if err != nil {
			t.Fatal(err)
		}
		return got.Fields
	}
	if f := save("download2", "film2"); len(f) != 0 {
		t.Fatal(f)
	}
	addTorrent(t, s.Store, "a", s.at("download/Film"))
	req, _, err := s.Store.AddRequest(ctx, store.Request{Kind: "movie", TMDBID: 1, Title: "Uno", Year: 2000}, []store.Item{{}})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Store.AddImport(ctx, store.Import{RequestID: req.ID, GrabID: 1, Source: "/x", Dest: s.at("film/Uno/Uno.mkv"), Method: "hardlink"}); err != nil {
		t.Fatal(err)
	}
	if f := save("download3", "film2"); !strings.Contains(f[config.DownloadDirKey], "«"+s.at("download")+"»") {
		t.Errorf("a third folder of the downloads: %v", f)
	}
	if f := save("download2", "film3"); !strings.Contains(f[config.MoviesDirKey], s.at("film/Uno/Uno.mkv")) {
		t.Errorf("a third folder of the movies: %v", f)
	}
	if a := s.CheckFolders(ctx, map[string]string{config.MoviesDirKey: s.at("film3")}); a.Fields[config.MoviesDirKey] == "" {
		t.Errorf("the check does not say it: %+v", a)
	}

	// The restart: the engine stays where the files are, the library is told.
	start := func() (config.Config, []Kept) {
		t.Helper()
		values := s.values(t)
		cfg, err := s.Env.WithSettings(values)
		if err != nil {
			t.Fatal(err)
		}
		cfg, kept, err := AtStart(ctx, s.Store, cfg, values)
		if err != nil {
			t.Fatal(err)
		}
		return cfg, kept
	}
	cfg, kept := start()
	if cfg.DownloadDir != s.at("download") || cfg.MoviesDir != s.at("film2") || len(kept) != 2 || kept[0].Saved != s.at("download2") || kept[0].InUse != s.at("download") || kept[1].Key != config.MoviesDirKey {
		t.Errorf("%s, %s, %+v", cfg.DownloadDir, cfg.MoviesDir, kept)
	}
	if f := save("download", "film"); len(f) != 0 {
		t.Errorf("back to the folders with the files: %v", f)
	}
	if cfg, kept := start(); cfg.DownloadDir != s.at("download") || len(kept) != 0 {
		t.Errorf("%s, %+v", cfg.DownloadDir, kept)
	}
	// The same folders in the environment alone: never looked at.
	cfg.DownloadDir, cfg.MoviesDir = s.at("download2"), s.at("film2")
	if got, kept, err := AtStart(ctx, s.Store, cfg, nil); err != nil || got.DownloadDir != s.at("download2") || len(kept) != 0 {
		t.Errorf("the environment: %s, %+v, %v", got.DownloadDir, kept, err)
	}
}

// A row that an older change left in another folder does not move the engine
// from the folder of all the others.
func TestHome(t *testing.T) {
	for _, c := range []struct {
		contents   string
		asked, dir string
		out        int
	}{
		{"", "/a", "/a", 0},
		{" , ", "/a", "/a", 0}, // magnets without metadata
		{"/a/x,/a/y", "/a/", "/a", 0},
		{"/a/x,/a/y", "/b", "/a", 2},
		{"/a/x,", "", "/a", 1},
		{"/old/x,/a/y,/a/z", "/a", "/a", 0},
		{"/old/x,/a/y,/a/z", "/old", "/a", 2},
		{"/old/x,/a/y", "/a", "/a", 0},
		{"/old/x,/a/y", "/b", "/a", 2},
	} {
		var contents []string
		for _, p := range strings.Split(c.contents, ",") {
			contents = append(contents, strings.TrimSpace(p))
		}
		if dir, out := home(contents, c.asked); dir != c.dir || out != c.out {
			t.Errorf("%q asked %q: %q %d, want %q %d", c.contents, c.asked, dir, out, c.dir, c.out)
		}
	}
}

// Data moved here without their environment: the folders are read from the
// files the database knows, and only the right ones are taken.
func TestDataMovedHere(t *testing.T) {
	s := newSite(t, nil)
	ctx := t.Context()
	film, _, err := s.Store.AddRequest(ctx, store.Request{Kind: "movie", TMDBID: 1, Title: "Uno", Year: 2000}, []store.Item{{}})
	if err != nil {
		t.Fatal(err)
	}
	show, _, err := s.Store.AddRequest(ctx, store.Request{Kind: "tv", TMDBID: 2, Title: "Due", Year: 2001}, []store.Item{{Season: 1}})
	if err != nil {
		t.Fatal(err)
	}
	for _, im := range []store.Import{{RequestID: film.ID, GrabID: 1, Dest: s.at("film/Uno (2000)/Uno.mkv")}, {RequestID: show.ID, GrabID: 2, Season: 1, Episode: 1, Dest: s.at("serie/Due (2001)/Season 01/Due.mkv")}} {
		im.Source, im.Method = "/x", "hardlink"
		if err := s.Store.AddImport(ctx, im); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Store.AddEngineTorrent(ctx, store.EngineTorrent{Hash: strings.Repeat("b", 40), V1: strings.Repeat("b", 40), Role: "manual", ContentPath: s.at("download/Uno")}); err != nil {
		t.Fatal(err)
	}
	st, err := s.State(ctx)
	if err != nil || st.Folders[config.DownloadDirKey] != s.at("download") || st.Folders[config.MoviesDirKey] != s.at("film") || st.Folders[config.TVDirKey] != s.at("serie") {
		t.Errorf("%+v, %v", st, err)
	}
	for _, k := range folderKeys[:3] { // the folder of the copies leaves nothing behind
		os.MkdirAll(s.at("altra"), 0o755)
		sent := s.good()
		sent[k] = s.at("altra")
		if got, err := s.Save(ctx, sent); err != nil || got.Fields[k] == "" {
			t.Errorf("%s elsewhere: %+v, %v", k, got, err)
		}
	}
	if got, err := s.Save(ctx, s.good()); err != nil || len(got.Fields) != 0 {
		t.Errorf("%+v, %v", got, err)
	}
}
