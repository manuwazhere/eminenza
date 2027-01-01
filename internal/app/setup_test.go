package app

import (
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/config"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/view"
)

func vars(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

// DATA_DIR when nobody says it: a database is never left behind, and the folder
// of the system counts only when it can be used. Nothing is made.
func TestWhereTheDataAre(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root writes everywhere")
	}
	for name, c := range map[string]struct {
		here, system string // "db", "dir", "locked" or "" (not there)
		wantSystem   bool
	}{
		"nothing, the system not writable": {"", "locked", false},
		"nothing, the system writable":     {"", "dir", true},
		"nothing, the system to be made":   {"", "", true},
		"a folder with no database":        {"dir", "dir", true},
		"the database of before":           {"db", "dir", false},
		"both":                             {"db", "db", false},
		"the database of the system":       {"dir", "db", true},
	} {
		t.Run(name, func(t *testing.T) {
			top := t.TempDir()
			here, system := filepath.Join(top, "data"), filepath.Join(top, "sys")
			for dir, what := range map[string]string{here: c.here, system: c.system} {
				if what != "" {
					os.Mkdir(dir, 0o755)
				}
				if what == "db" {
					os.WriteFile(store.DBPath(dir), nil, 0o644)
				}
				if what == "locked" {
					os.Chmod(dir, 0o555)
				}
			}
			before, _ := filepath.Glob(top + "/*")
			want := here
			if c.wantSystem {
				want = system
			}
			if got := environment(vars(nil), here, system)("DATA_DIR"); got != want {
				t.Errorf("%s, want %s", got, want)
			}
			if got := environment(vars(map[string]string{"DATA_DIR": " /x ", "TV_DIR": "/s"}), here, system); got("DATA_DIR") != "/x" || got("TV_DIR") != "/s" {
				t.Error("the environment does not win")
			}
			if after, _ := filepath.Glob(top + "/*"); !slices.Equal(before, after) {
				t.Errorf("made %q", after)
			}
		})
	}
}

// Whose defaults an installation has: the new ones for a database made now with
// an environment that says nothing, remembered by the mark; the old ones for
// every other, as before.
func TestReadSetup(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), store.DBFile)
	reopen := func(path string) *store.Store {
		t.Helper()
		st, err := store.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { st.Close() })
		return st
	}
	read := func(st *store.Store, environ map[string]string, locked bool) Setup {
		t.Helper()
		s, err := ReadSetup(ctx, vars(environ), st, locked)
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := s.Values[config.NewInstallMark]; ok {
			t.Error("the mark is among the values")
		}
		return s
	}
	is := func(name string, s Setup, fresh bool, downloader, indexers string) {
		t.Helper()
		if s.New != fresh || s.Config.Downloader != downloader || s.Config.IndexerMode != indexers || s.Env.Downloader != downloader && len(s.Values) == 0 {
			t.Errorf("%s: new %t, %s, %s", name, s.New, s.Config.Downloader, s.Config.IndexerMode)
		}
	}
	st := reopen(path)
	is("made now", read(st, nil, true), true, "embedded", "embedded")
	st.Close()
	st = reopen(path)
	is("stopped halfway", read(st, nil, false), true, "embedded", "embedded")
	// Prowlarr added to the environment later does not change who downloads.
	is("configured later", read(st, map[string]string{"PROWLARR_URL": "http://p:1"}, true), true, "embedded", "embedded")
	if err := st.UnsetSetting(ctx, config.NewInstallMark); err != nil {
		t.Fatal(err)
	}
	is("a database of before", read(st, nil, true), false, "qbittorrent", "prowlarr")
	if v, _ := st.Settings(ctx); len(v) != 0 {
		t.Errorf("written: %v", v)
	}
	if err := st.SetSetting(ctx, config.DownloaderKey, "embedded"); err != nil {
		t.Fatal(err)
	}
	is("after «Inizia»", read(st, map[string]string{"DOWNLOADER": "qbittorrent"}, true), false, "embedded", "prowlarr")

	made := reopen(filepath.Join(t.TempDir(), store.DBFile))
	is("made now, configured", read(made, map[string]string{"QBT_URL": "http://q:1"}, true), false, "qbittorrent", "prowlarr")

	moved := reopen(filepath.Join(t.TempDir(), store.DBFile))
	moved.Close()
	moved = reopen(moved.Path())
	if err := moved.AddEngineTorrent(ctx, store.EngineTorrent{Hash: strings.Repeat("a", 40), V1: strings.Repeat("a", 40), Role: "manual", Magnet: "magnet:?x"}); err != nil {
		t.Fatal(err)
	}
	is("torrents in the engine, configured", read(moved, map[string]string{"DOWNLOADER": "qbittorrent"}, true), false, "qbittorrent", "prowlarr")
	is("torrents in the engine, only read", read(moved, nil, false), true, "embedded", "embedded")
	if v, _ := moved.Settings(ctx); len(v) != 0 {
		t.Errorf("written without the lock: %v", v)
	}
	is("torrents in the engine", read(moved, nil, true), true, "embedded", "embedded")
	if v, _ := moved.Settings(ctx); v[config.NewInstallMark] == "" {
		t.Errorf("not remembered: %v", v)
	}
}

// An environment that is configured gives the same configuration as before the
// database could have these values, whole.
func TestAConfiguredEnvironmentIsReadAsBefore(t *testing.T) {
	for name, environ := range map[string]map[string]string{
		"the server":      {"DOWNLOADER": "embedded", "INDEXERS": "embedded", "DOWNLOAD_DIR": "/d", "MOVIES_DIR": "/m", "TV_DIR": "/s", "TMDB_READ_TOKEN": "x", "DATA_DIR": "/data", "MONITOR_ACTIVE_SECONDS": "2", "TORRENT_UPNP": "true"},
		"qBittorrent":     {"DOWNLOADER": "qbittorrent", "QBT_URL": "http://q:1", "QBT_SAVE_PATH": "/downloads", "MOVIES_DIR": "/m", "TV_DIR": "/s", "TMDB_READ_TOKEN": "x", "PROWLARR_URL": "http://p:1", "PROWLARR_API_KEY": "y", "DATA_DIR": "/data"},
		"no DOWNLOADER":   {"QBT_URL": "http://q:1", "INDEXER": "both", "TMDB_READ_TOKEN": "x", "DATA_DIR": "/data"},
		"nothing but key": {"TMDB_READ_TOKEN": "x", "DATA_DIR": "/data"},
	} {
		st, err := store.Open(filepath.Join(t.TempDir(), store.DBFile))
		if err != nil {
			t.Fatal(err)
		}
		st.Close()
		if st, err = store.Open(st.Path()); err != nil {
			t.Fatal(err)
		}
		if err := st.SetSetting(t.Context(), "TORRENT_MAX_ACTIVE", "3"); err != nil {
			t.Fatal(err)
		}
		before, err := config.Load(vars(environ))
		if err != nil {
			t.Fatal(err)
		}
		if before, err = before.WithSettings(map[string]string{"TORRENT_MAX_ACTIVE": "3"}); err != nil {
			t.Fatal(err)
		}
		s, err := ReadSetup(t.Context(), Environment(vars(environ)), st, true)
		if err != nil || s.Config.String() != before.String() || s.Missing.Any() || s.New || s.Config.Check() != nil {
			t.Errorf("%s: %v, missing %+v, new %t\n%s\n%s", name, err, s.Missing, s.New, s.Config, before)
		}
		if v, _ := st.Settings(t.Context()); len(v) != 1 {
			t.Errorf("%s: written %v", name, v)
		}
		st.Close()
	}
}

func TestPageAddresses(t *testing.T) {
	list := []view.NetInterface{{Name: "lo", IPv4: "127.0.0.1", Up: true, Loopback: true}, {Name: "eth0", IPv4: "192.168.50.50", Up: true}, {Name: "eth1", IPv4: "10.0.0.2"}}
	for _, c := range []struct {
		ip   string
		list []view.NetInterface
		want string
	}{
		{"::", list, "http://192.168.50.50:8787/"},
		{"0.0.0.0", list[:1], "http://localhost:8787/"},
		{"127.0.0.1", list, "http://127.0.0.1:8787/"},
		{"fd00::1", list, "http://[fd00::1]:8787/"},
	} {
		if got := pageAddresses(&net.TCPAddr{IP: net.ParseIP(c.ip), Port: 8787}, c.list); strings.Join(got, " ") != c.want {
			t.Errorf("%s: %q, want %s", c.ip, got, c.want)
		}
	}
}
