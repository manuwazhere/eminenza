//go:build linux

package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"html"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/anacrolix/torrent/bencode"
	"github.com/anacrolix/torrent/metainfo"

	"github.com/manuwazhere/eminenza/internal/app"
	"github.com/manuwazhere/eminenza/internal/config"
	"github.com/manuwazhere/eminenza/internal/firstrun"
	"github.com/manuwazhere/eminenza/internal/store"
)

const savedKey = "chiave-segreta-del-primo-avvio"

// fakeKeyTMDB takes savedKey only, and has one movie; asked counts the requests.
func fakeKeyTMDB(t *testing.T) (base string, asked *atomic.Int64) {
	t.Helper()
	asked = new(atomic.Int64)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked.Add(1)
		if r.Header.Get("Authorization") != "Bearer "+savedKey {
			w.WriteHeader(http.StatusUnauthorized)
		}
		fmt.Fprint(w, `{"page":1,"total_pages":1,"results":[{"id":192,"media_type":"movie","title":"Il nome della rosa","original_title":"Der Name der Rose","release_date":"1986-09-24"}]}`)
	}))
	t.Cleanup(srv.Close)
	return srv.URL, asked
}

// newSiteWith is the server in a process of its own with this environment
// alone, on loopback and with nothing outside to reach.
func newSiteWith(t *testing.T, dir string, environ ...string) *pageSite {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s := &pageSite{t: t, exe: os.Args[0], addr: l.Addr().String(), data: filepath.Join(dir, "data"), done: make(chan error, 1)}
	l.Close()
	s.cmd = exec.Command(s.exe, "serve")
	s.cmd.Env = append([]string{serveChildEnv + "=1", "HOME=" + dir, "TZ=UTC", "LISTEN_ADDR=" + s.addr, "DATA_DIR=" + s.data, "LOG_LEVEL=debug",
		"TORRENT_BIND=127.0.0.1", "TORRENT_DNS=127.0.0.1:1", "INDEXER_CATALOG_URL=http://127.0.0.1:1"}, environ...)
	s.cmd.Stderr = &s.log
	if err := s.cmd.Start(); err != nil {
		t.Fatal(err)
	}
	go func() { s.done <- s.cmd.Wait() }()
	t.Cleanup(func() { s.cmd.Process.Kill() })
	return s
}

func (s *pageSite) stop() string {
	s.t.Helper()
	s.cmd.Process.Signal(syscall.SIGTERM)
	code, log := s.ended()
	if code != 0 {
		s.t.Fatalf("stop: %d\n%s", code, log)
	}
	return log
}

// where is where GET path ends up, after the redirects.
func (s *pageSite) where(path string) (at, body string) {
	s.t.Helper()
	s.get("/healthz")
	resp, err := fresh.Get("http://" + s.addr + path)
	if err != nil {
		s.t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.Request.URL.Path, string(b)
}

// configLine is the configuration in use as the log of a start says it.
func configLine(log string) string {
	m := regexp.MustCompile(`msg="starting eminenza" version=(?:"[^"]*"|\S+) (config\..*)`).FindStringSubmatch(log)
	if m == nil {
		return ""
	}
	return m[1]
}

// The first start with nothing in the environment: only the page answers and
// nothing else runs, also when it is stopped halfway; «Inizia» restarts the
// same process with the engine and the embedded indexers; the start after has
// no page. The key is in no log.
func TestTheFirstStart(t *testing.T) {
	base, asked := fakeKeyTMDB(t)
	dir := t.TempDir()
	for _, d := range []string{"scarica", "film", "serie"} {
		os.Mkdir(filepath.Join(dir, d), 0o755)
	}
	s := newSiteWith(t, dir, tmdbEnv+"="+base)
	if at, page := s.where("/stato"); at != "/benvenuto" || !strings.Contains(page, "Benvenuto in Eminenza") {
		t.Fatalf("at %s\n%s", at, page)
	}
	log := s.stop()
	if !strings.Contains(log, "primo avvio: apri questo indirizzo") || !strings.Contains(log, "url=http://"+s.addr+"/") {
		t.Errorf("the log does not say where: %s", log)
	}
	for _, no := range []string{"embedded:", "download monitor", "scheduler", "tmdb", "starting eminenza"} {
		if strings.Contains(log, no) {
			t.Errorf("%q runs: %s", no, log)
		}
	}
	if n := asked.Load(); n != 0 {
		t.Errorf("TMDB asked %d times", n)
	}

	s = newSiteWith(t, dir, tmdbEnv+"="+base)
	if got := s.get("/healthz"); got != "ok\n" {
		t.Errorf("healthz: %q", got)
	}
	if _, err := app.LockCommand(s.data); !errors.Is(err, app.ErrServeRunning) {
		t.Errorf("the lock: %v", err)
	}
	pid, before := s.cmd.Process.Pid, s.boot()
	form := url.Values{"azione": {"inizia"}, config.TMDBKey: {savedKey}, "DOWNLOAD_DIR": {dir + "/scarica"}, "MOVIES_DIR": {dir + "/film"}, "TV_DIR": {dir + "/serie"}, "TORRENT_UPNP": {"false"}}
	resp, err := fresh.PostForm("http://"+s.addr+"/benvenuto", form)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(b), "data-avvio") || strings.Contains(string(b), savedKey) {
		t.Fatalf("%d\n%s", resp.StatusCode, b)
	}
	s.restarted(before)
	if at, page := s.where("/benvenuto/attesa?da=" + "x"); at != "/" || strings.Contains(page, "Benvenuto in") {
		t.Errorf("the page that waited goes to %s", at)
	}
	if at, _ := s.where("/stato"); at != "/stato" || s.cmd.Process.Pid != pid {
		t.Errorf("after: %s", at)
	}
	log = s.stop()
	if c := configLine(log); !strings.Contains(c, "config.tmdb_read_token=(set) config.downloader=embedded config.download_dir="+dir+"/scarica") || !strings.Contains(c, "config.indexers=embedded") || !strings.Contains(log, "embedded engine ready") || !strings.Contains(log, "download monitor started") {
		t.Errorf("after «Inizia»: %s", log)
	}

	s = newSiteWith(t, dir, tmdbEnv+"="+base)
	if at, _ := s.where("/"); at != "/" {
		t.Errorf("the start after: %s", at)
	}
	log += s.stop()
	if strings.Contains(log, savedKey) {
		t.Error("the key is in the log")
	}

	// The commands read what the page saved.
	t.Setenv("DATA_DIR", s.data)
	os.Unsetenv("QBT_URL")
	defer os.Setenv("QBT_URL", "http://127.0.0.1:1")
	defer func(b string) { tmdbBaseURL = b }(tmdbBaseURL)
	tmdbBaseURL = base
	run := func(f func([]string, io.Writer, io.Writer) error, args ...string) (string, error) {
		var out bytes.Buffer
		err := f(args, &out, &out)
		if strings.Contains(out.String()+fmt.Sprint(err), savedKey) {
			t.Errorf("%q says the key", args)
		}
		return out.String(), err
	}
	if out, err := run(runTMDBSearch, "rosa"); err != nil || !strings.Contains(out, "Il nome della rosa") {
		t.Errorf("tmdb-search: %v\n%s", err, out)
	}
	if out, err := run(runSettings); err != nil || !regexp.MustCompile(`TMDB_READ_TOKEN +impostata +\(database\)`).MatchString(out) || !strings.Contains(out, dir+"/film") {
		t.Errorf("settings: %v\n%s", err, out)
	}
	if _, err := run(runRequest, "list"); err != nil {
		t.Errorf("request list: %v", err)
	}
	for name, f := range map[string]func() (string, error){
		"monitor":        func() (string, error) { return run(runMonitor, "-dry-run") },
		"orphans":        func() (string, error) { return run(runOrphans) },
		"request import": func() (string, error) { return run(runRequest, "import", "1") },
	} {
		if _, err := f(); !errors.Is(err, app.ErrServeOnly) && !(name == "request import" && err != nil) {
			t.Errorf("%s does not see the engine of the database: %v", name, err)
		}
	}
	if _, err := run(runSettings, "set", "MOVIES_DIR", filepath.Join(dir, "niente")); err == nil || !strings.Contains(err.Error(), "non c'è") {
		t.Errorf("a folder that is not there: %v", err)
	}
	stdin = strings.NewReader(savedKey + "x\n")
	defer func() { stdin = os.Stdin }()
	if _, err := run(runSettings, "set", config.TMDBKey, "-"); err == nil || !strings.Contains(err.Error(), "non accetta") {
		t.Errorf("a key refused: %v", err)
	}
	if out, err := run(runSettings, "set", config.TMDBKey, " "+savedKey); err != nil || !strings.Contains(out, "salvata") {
		t.Errorf("the key: %v %s", err, out)
	}
	if out, err := run(runSettings, "unset", config.TMDBKey); err != nil || !strings.Contains(out, "tolta") {
		t.Errorf("unset: %v %s", err, out)
	}
}

// Everything already said by the environment of a new installation: it starts
// at once, with the new defaults, today and at the next start.
func TestAFirstStartThatNeedsNothing(t *testing.T) {
	base, _ := fakeKeyTMDB(t)
	dir := t.TempDir()
	environ := []string{tmdbEnv + "=" + base, config.TMDBKey + "=" + savedKey, "DOWNLOAD_DIR=" + dir + "/scarica", "MOVIES_DIR=" + dir + "/film", "TV_DIR=" + dir + "/serie"}
	for range 2 {
		s := newSiteWith(t, dir, environ...)
		if at, _ := s.where("/stato"); at != "/stato" {
			t.Fatalf("at %s", at)
		}
		if c := configLine(s.stop()); !strings.Contains(c, "config.downloader=embedded") || !strings.Contains(c, "config.indexers=embedded") {
			t.Errorf("%s", c)
		}
	}
}

// The environments of before, with a database there: no page, and the same
// configuration in use that Load and the settings gave.
func TestTheEnvironmentsOfBeforeStartAsBefore(t *testing.T) {
	base, _ := fakeKeyTMDB(t)
	for name, environ := range map[string]map[string]string{
		"the server":    {"DOWNLOADER": "embedded", "INDEXERS": "embedded", "DOWNLOAD_DIR": "@/scarica", "MOVIES_DIR": "@/film", "TV_DIR": "@/serie", config.TMDBKey: savedKey},
		"no key":        {"DOWNLOADER": "embedded", "DOWNLOAD_DIR": "@/scarica"},
		"qBittorrent":   {"DOWNLOADER": "qbittorrent", "QBT_URL": "http://127.0.0.1:1", "MOVIES_DIR": "@/film", config.TMDBKey: savedKey, "PROWLARR_URL": "http://127.0.0.1:1", "PROWLARR_API_KEY": "p"},
		"no DOWNLOADER": {config.TMDBKey: savedKey},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			st, err := store.Open(filepath.Join(dir, "data", store.DBFile))
			if err != nil {
				t.Fatal(err)
			}
			if err := st.SetSetting(t.Context(), "TORRENT_MAX_ACTIVE", "4"); err != nil {
				t.Fatal(err)
			}
			st.Close()
			var list []string
			for k, v := range environ {
				list = append(list, k+"="+strings.Replace(v, "@", dir, 1))
			}
			s := newSiteWith(t, dir, append(list, tmdbEnv+"="+base)...)
			if at, _ := s.where("/stato"); at != "/stato" {
				t.Fatalf("at %s", at)
			}
			log := s.stop()
			before, err := config.Load(func(k string) string {
				i := slices.IndexFunc(s.cmd.Env, func(e string) bool { return strings.HasPrefix(e, k+"=") })
				if i < 0 {
					return ""
				}
				return strings.TrimPrefix(s.cmd.Env[i], k+"=")
			})
			if err != nil {
				t.Fatal(err)
			}
			if before, err = before.WithSettings(map[string]string{"TORRENT_MAX_ACTIVE": "4"}); err != nil {
				t.Fatal(err)
			}
			var want bytes.Buffer
			app.NewLogger(&want, before.LogLevel).Info("starting eminenza", "version", "x", "config", before)
			if got := configLine(log); got == "" || got != configLine(want.String()) {
				t.Errorf("in use\n%s\nbefore\n%s", got, configLine(want.String()))
			}
			if strings.Contains(log, savedKey) || strings.Contains(log, "primo avvio") {
				t.Errorf("%s", log)
			}
		})
	}
}

// The folder of the downloads is nowhere: the page, where before it was an
// error; the commands say it as they did.
func TestNoFolderOfTheDownloads(t *testing.T) {
	dir := t.TempDir()
	s := newSiteWith(t, dir, "DOWNLOADER=embedded")
	if at, _ := s.where("/"); at != "/benvenuto" {
		t.Errorf("at %s", at)
	}
	s.stop()
	t.Setenv("DATA_DIR", s.data)
	t.Setenv("DOWNLOADER", "embedded")
	for name, f := range map[string]func() error{
		"monitor":      func() error { return runMonitor(nil, io.Discard, io.Discard) },
		"schedule":     func() error { return runSchedule(nil, io.Discard, io.Discard) },
		"orphans":      func() error { return runOrphans(nil, io.Discard, io.Discard) },
		"request list": func() error { return runRequest([]string{"list"}, io.Discard, io.Discard) },
	} {
		if err := f(); err == nil || !strings.Contains(err.Error(), "DOWNLOAD_DIR is required with DOWNLOADER=embedded") {
			t.Errorf("%s: %v", name, err)
		}
	}
	// And those that do not need it run.
	if err := runSettings(nil, io.Discard, io.Discard); err != nil {
		t.Errorf("settings: %v", err)
	}
	if err := runIndexer([]string{"list"}, io.Discard, io.Discard); err != nil {
		t.Errorf("indexer list: %v", err)
	}
}

// From the terminal too no value leaves torrents behind.
func TestSettingsLeaveNoTorrentBehind(t *testing.T) {
	dir := migratedDir(t)
	st, err := store.Open(store.DBPath(dir))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	hash := strings.Repeat("a", 40)
	if err := errors.Join(st.AddEngineTorrent(ctx, store.EngineTorrent{Hash: hash, V1: hash, Role: "manual", Magnet: "magnet:?x", ContentPath: filepath.Join(dir, "Film")}),
		st.SetSetting(ctx, config.DownloaderKey, "embedded"), st.SetSetting(ctx, config.DownloadDirKey, dir)); err != nil {
		t.Fatal(err)
	}
	st.Close()
	t.Setenv("DATA_DIR", dir)
	for _, args := range [][]string{{"set", "DOWNLOADER", "qbittorrent"}, {"unset", "DOWNLOADER"}, {"set", "DOWNLOAD_DIR", t.TempDir()}, {"unset", "DOWNLOAD_DIR"}} {
		var left *firstrun.StrandedError
		if err := runSettings(args, io.Discard, io.Discard); !errors.As(err, &left) && (err == nil || !strings.Contains(err.Error(), "c'è un torrent")) {
			t.Errorf("%q: %v", args, err)
		}
	}
	if err := runSettings([]string{"set", "INDEXERS", "both"}, io.Discard, io.Discard); err != nil {
		t.Errorf("INDEXERS: %v", err)
	}
}

// A torrent that came after the folder was changed in the page, and before the
// restart: serve goes on where its files are, writes nothing over it, and says
// it in the log and in the page. With the folders in the environment it starts
// on them, as before.
func TestAStartLeavesNoTorrentBehind(t *testing.T) {
	base, _ := fakeKeyTMDB(t)
	for name, saved := range map[string]bool{"in the database": true, "in the environment": false} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			before, after := filepath.Join(dir, "prima"), filepath.Join(dir, "dopo")
			os.Mkdir(before, 0o755)
			os.Mkdir(after, 0o755)
			data := filepath.Join(before, "Film.mkv")
			if err := os.WriteFile(data, bytes.Repeat([]byte("film"), 20000), 0o644); err != nil {
				t.Fatal(err)
			}
			info := metainfo.Info{PieceLength: 1 << 15}
			if err := info.BuildFromFilePath(data); err != nil {
				t.Fatal(err)
			}
			mi := metainfo.MetaInfo{InfoBytes: bencode.MustMarshal(info)}
			var file bytes.Buffer
			if err := mi.Write(&file); err != nil {
				t.Fatal(err)
			}
			hash := mi.HashInfoBytes().HexString()
			ctx := t.Context()
			path := filepath.Join(dir, "data", store.DBFile)
			st, err := store.Open(path)
			if err != nil {
				t.Fatal(err)
			}
			// Not complete: on the new folder it would start again from nothing.
			if err := st.AddEngineTorrent(ctx, store.EngineTorrent{Hash: hash, V1: hash, Role: "manual", Metainfo: file.Bytes(), ContentPath: data, AddedAt: time.Now(), OwnedAt: time.Now()}); err != nil {
				t.Fatal(err)
			}
			if saved {
				if err := st.SetSetting(ctx, config.DownloadDirKey, after); err != nil {
					t.Fatal(err)
				}
			}
			st.Close()
			environ := []string{tmdbEnv + "=" + base, "DOWNLOADER=embedded", "DOWNLOAD_DIR=" + after}
			s := newSiteWith(t, dir, environ...)
			_, page := s.where("/impostazioni")
			log := s.stop()
			if got := strings.Contains(html.UnescapeString(page), "Eminenza usa ancora «"+before+"»"); got != saved {
				t.Errorf("said in the page: %t", got)
			}
			if got := strings.Contains(log, "leaves files behind"); got != saved {
				t.Errorf("said in the log: %t\n%s", got, log)
			}
			want := after
			if saved {
				want = before
			}
			if c := configLine(log); !strings.Contains(c, "config.download_dir="+want+" ") {
				t.Errorf("in use: %s", c)
			}
			if st, err = store.Open(path); err != nil {
				t.Fatal(err)
			}
			defer st.Close()
			if got, err := st.EngineContents(ctx); err != nil || len(got) != 1 || got[0] != filepath.Join(want, "Film.mkv") {
				t.Errorf("the content: %q, %v", got, err)
			}
			if v, _ := st.Settings(ctx); saved && v[config.DownloadDirKey] != after {
				t.Errorf("written: %v", v)
			}
		})
	}
}

// A value of the database that is not valid stops serve, not the commands that
// only try a service: they say it and use the environment.
func TestTheTriesWithABadSetting(t *testing.T) {
	base, _ := fakeKeyTMDB(t)
	defer func(b string) { tmdbBaseURL = b }(tmdbBaseURL)
	tmdbBaseURL = base
	dir := migratedDir(t)
	st, err := store.Open(store.DBPath(dir))
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetSetting(t.Context(), "SEED_RATIO_MAX", "molto"); err != nil {
		t.Fatal(err)
	}
	st.Close()
	t.Setenv("DATA_DIR", dir)
	t.Setenv(config.TMDBKey, savedKey)
	var out, said bytes.Buffer
	if err := runTMDBSearch([]string{"rosa"}, &out, &said); err != nil || !strings.Contains(out.String(), "Il nome della rosa") || !strings.Contains(said.String(), "vale l'ambiente") {
		t.Errorf("%v\n%s\n%s", err, &out, &said)
	}
	for name, f := range map[string]func([]string, io.Writer, io.Writer) error{"tmdb-detail": runTMDBDetail, "torznab-search": runTorznabSearch} {
		said.Reset()
		if err := f([]string{"192"}, io.Discard, &said); !strings.Contains(said.String(), "vale l'ambiente") || err != nil && strings.Contains(err.Error(), "SEED_RATIO_MAX") {
			t.Errorf("%s: %v\n%s", name, err, &said)
		}
	}
}
