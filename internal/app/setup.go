package app

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/manuwazhere/eminenza/internal/backup"
	"github.com/manuwazhere/eminenza/internal/build"
	"github.com/manuwazhere/eminenza/internal/config"
	"github.com/manuwazhere/eminenza/internal/firstrun"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/view"
)

// systemDataDir is where the data go when nobody says it and it can be written.
const systemDataDir = "/var/lib/eminenza"

// Environment is getenv with DATA_DIR always there. When nobody says it: the
// folder of before (./data) if it has a database, so that nobody's data move;
// then /var/lib/eminenza, if it has one or can be written; then ./data. It
// writes nothing.
func Environment(getenv func(string) string) func(string) string {
	return environment(getenv, config.DefaultDataDir, systemDataDir)
}

func environment(getenv func(string) string, here, system string) func(string) string {
	dir := strings.TrimSpace(getenv("DATA_DIR"))
	if dir == "" {
		dir = here
		if !hasDatabase(here) && (hasDatabase(system) || canWrite(system)) {
			dir = system
		}
	}
	return func(k string) string {
		if k == "DATA_DIR" {
			return dir
		}
		return getenv(k)
	}
}

func hasDatabase(dir string) bool {
	_, err := os.Stat(store.DBPath(dir))
	return err == nil || backup.Pending(dir) // a restore cut halfway has none, for a moment
}

// canWrite reports whether files can be made in dir, or dir itself when it is
// not there.
func canWrite(dir string) bool {
	fi, err := os.Stat(dir)
	if os.IsNotExist(err) {
		dir = filepath.Dir(dir)
		fi, err = os.Stat(dir)
	}
	return err == nil && fi.IsDir() && writable(dir)
}

// Setup is the configuration as the program uses it.
type Setup struct {
	Env      config.Config     // the environment alone, with the defaults of the installation
	Config   config.Config     // with the values of the database over it: the one in use
	Values   map[string]string // of the database, the key of TMDB in clear: config.Shown to write them
	New      bool              // the installation has the defaults of a new one
	Missing  config.Missing    // what a start needs and does not have
	Restored bool              // the data come from a copy, and nothing runs by itself until the person says so (package backup)
	Kept     []firstrun.Kept   // the folders of the database that leave files behind (firstrun.AtStart)
}

// ReadSetup reads the configuration: the environment (getenv, from Environment)
// and over it the database, which wins. An installation is new, and has the
// embedded engine and the embedded indexers as defaults, when its database was
// made just now with an environment that says nothing of who downloads and who
// searches (config.Configured); a mark in the database remembers it. So has a
// database with torrents in the embedded engine that nobody says where to look
// for: data moved here without their environment, which qBittorrent would not
// find. locked: the caller holds the lock of the data folder, and the mark is
// written; the others only read.
//
// A folder of the database that would leave files behind is not used as it is
// (Kept). Config is not checked whole (config.Config.Check): something may be missing.
func ReadSetup(ctx context.Context, getenv func(string) string, st *store.Store, locked bool) (Setup, error) {
	values, err := st.Settings(ctx)
	if err != nil {
		return Setup{}, err
	}
	_, fresh := values[config.NewInstallMark]
	configured := config.Configured(getenv)
	if _, chosen := values[config.DownloaderKey]; !fresh && !configured && !chosen {
		from, to := st.Migrated()
		if fresh = from == 0 && to > 0; !fresh {
			contents, err := st.EngineContents(ctx)
			if err != nil {
				return Setup{}, err
			}
			fresh = len(contents) > 0
		}
		if fresh && locked {
			if err := st.SetSetting(ctx, config.NewInstallMark, "1"); err != nil {
				return Setup{}, err
			}
		}
	}
	env, err := config.LoadEnv(getenv, fresh)
	if err != nil {
		return Setup{}, err
	}
	cfg, err := CheckSettings(env, values)
	if err != nil {
		return Setup{}, err
	}
	restored := values[config.RestoredMark] != ""
	for _, k := range config.Marks {
		delete(values, k)
	}
	cfg, kept, err := firstrun.AtStart(ctx, st, cfg, values)
	if err != nil {
		return Setup{}, err
	}
	return Setup{Env: env, Config: cfg, Values: values, New: fresh, Missing: cfg.Missing(fresh, configured), Kept: kept, Restored: restored}, nil
}

// NewFirstRun is what the page of the first start (drafts) and the Settings page
// ask of the key and of the folders.
func NewFirstRun(s Setup, getenv func(string) string, st *store.Store, log *slog.Logger, drafts bool) *firstrun.Service {
	return &firstrun.Service{Env: s.Env, Getenv: getenv, Store: st, New: s.New, Drafts: drafts, Running: s.Config, Log: log, Backup: NewBackup(s, st, log).Adopt}
}

// NewBackup makes the copies of the data. The folder is read from the database
// at each use, over the environment: a change counts at once.
func NewBackup(s Setup, st *store.Store, log *slog.Logger) *backup.Service {
	if log == nil {
		log = slog.Default()
	}
	return &backup.Service{DataDir: s.Env.DataDir, Store: st, InUse: s.Config, Version: build.Version(), Log: log,
		Folder: func(ctx context.Context) (string, error) {
			values, err := st.Settings(ctx)
			if err != nil {
				return "", err
			}
			v, ok := values[config.BackupDirKey]
			if !ok {
				return s.Env.BackupDir, nil
			}
			return s.Env.SettingAlone(config.BackupDirKey, v)
		}}
}

// NewRestore is the restore from a copy, for the page of the first start.
func NewRestore(s Setup, log *slog.Logger) *backup.Restore {
	return &backup.Restore{DataDir: s.Env.DataDir, StateDir: s.Env.TorrentStateDir, Log: log}
}

// PageAddresses are where a browser of the local network opens the interface
// listening on ln: the address it is on or, on all of them, those of the
// machine; localhost when there is no other.
func PageAddresses(ln net.Addr) []string { return pageAddresses(ln, Interfaces()) }

func pageAddresses(ln net.Addr, list []view.NetInterface) []string {
	a, ok := ln.(*net.TCPAddr)
	if !ok {
		return nil
	}
	url := func(host string) string {
		return fmt.Sprintf("http://%s/", net.JoinHostPort(host, strconv.Itoa(a.Port)))
	}
	if !a.IP.IsUnspecified() {
		return []string{url(a.IP.String())}
	}
	var out []string
	for _, i := range list {
		if i.Up && !i.Loopback {
			out = append(out, url(i.IPv4))
		}
	}
	if len(out) == 0 {
		out = []string{url("localhost")}
	}
	return out
}
