package config

import (
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"unicode"
)

// What a start needs (message 687, 2): the key of TMDB, the folders, who
// downloads and who searches. They were of the environment alone; now they are
// kept in the database too, with the rule of the settings: the database wins,
// the environment gives the default. They are not among SettingKeys because the
// form of the Settings page is not where they are saved: a folder is changed
// only after a look at what is in the old one, and the key is never shown
// (package firstrun).
const (
	TMDBKey        = "TMDB_READ_TOKEN"
	DownloadDirKey = "DOWNLOAD_DIR"
	MoviesDirKey   = "MOVIES_DIR"
	TVDirKey       = "TV_DIR"
	DownloaderKey  = "DOWNLOADER"
	IndexersKey    = "INDEXERS"
	BackupDirKey   = "BACKUP_DIR" // where the copies go (package backup); "": none are made
)

// SetupKeys are their names, as in the environment.
var SetupKeys = []string{TMDBKey, DownloaderKey, IndexersKey, DownloadDirKey, MoviesDirKey, TVDirKey, BackupDirKey}

// NewInstallMark is the row of the table of the settings of an installation
// born with the defaults of a new one, until «Inizia» saves them: a stop
// halfway does not bring back the old ones. It is not a setting: nobody sets
// it, and WithSettings passes over it.
const NewInstallMark = "NEW_INSTALL"

// The other rows of that table that are no setting (package backup): who this
// installation is, for the copies it makes; the folder of the copies where it
// left its sign; and that the data come from a copy, until the person says to
// go on (its value is when that copy was made, RFC 3339).
const (
	BackupIDMark     = "BACKUP_ID"
	BackupFolderMark = "BACKUP_FOLDER"
	RestoredMark     = "RESTORED"
	// These two stay after the restore: the installation that made the copy,
	// whose sign is in the folder of the copies, and when it was done (Unix
	// seconds): the files of before may not be those the database knows.
	BackupOldIDMark = "BACKUP_ID_BEFORE"
	FromCopyMark    = "FROM_COPY"
)

// RefillMark is the row of that table with the lost files of the library that the
// person asked for and that are not back yet (package requests, refill.go).
const RefillMark = "REFILL"

// Marks are the rows of the table of the settings that nobody sets.
var Marks = []string{NewInstallMark, BackupIDMark, BackupFolderMark, RestoredMark, BackupOldIDMark, FromCopyMark, RefillMark}

// IsMark reports whether key is one of them.
func IsMark(key string) bool { return slices.Contains(Marks, key) }

// IsSetup reports whether key is one of SetupKeys.
func IsSetup(key string) bool { return slices.Contains(SetupKeys, key) }

// IsSaved reports whether the database may have key: a setting, one of
// SetupKeys, or a mark.
func IsSaved(key string) bool { return IsSetting(key) || IsSetup(key) || IsMark(key) }

// SavedKeys are the names of all the values a person may save.
func SavedKeys() []string { return slices.Concat(SettingKeys, SetupKeys) }

// SecretSet is what is shown in place of a secret that is there.
const SecretSet = "impostata"

// Shown are the values of the database as they may be written in the log or on
// the terminal: the key of TMDB says only that it is there.
func Shown(values map[string]string) map[string]string {
	out := make(map[string]string, len(values))
	for k, v := range values {
		if k == TMDBKey {
			v = masked(v)
		}
		out[k] = v
	}
	return out
}

func masked(v string) string {
	if v == "" {
		return ""
	}
	return SecretSet
}

// Configured reports whether the environment already says who downloads or who
// searches: with one of these variables an installation is not taken for a new
// one, and its defaults are the old ones.
func Configured(getenv func(string) string) bool {
	return slices.ContainsFunc([]string{DownloaderKey, "QBT_URL", "QBT_USER", "QBT_PASS", "QBT_CATEGORY", "QBT_SAVE_PATH",
		IndexersKey, "INDEXER", "PROWLARR_URL", "PROWLARR_API_KEY", "PROWLARR_INDEXERS"}, func(k string) bool { return strings.TrimSpace(getenv(k)) != "" })
}

// Missing is what a start needs and does not have: with any of it serve shows
// the page of the first start instead of starting.
type Missing struct{ TMDB, DownloadDir, MoviesDir, TVDir bool }

// Any reports whether something is missing.
func (m Missing) Any() bool { return m != Missing{} }

// Missing is what the configuration in use lacks. fresh is an installation with
// the defaults of a new one, which has to say everything; configured is
// Configured of its environment. An environment that started before the page
// existed starts as it did: without the key of TMDB it only warned, so the key
// alone brings the page only where nothing else is configured.
func (c Config) Missing(fresh, configured bool) Missing {
	m := Missing{DownloadDir: c.Downloader == DownloaderEmbedded && c.DownloadDir == ""}
	if fresh {
		m.MoviesDir, m.TVDir = c.MoviesDir == "", c.TVDir == ""
	}
	m.TMDB = c.TMDBReadToken == "" && (fresh || !configured || m.Any())
	return m
}

// Check is what Load checks and LoadEnv leaves out, since the database may have
// the values: the folder of the embedded engine, and how often it may be asked.
func (c Config) Check() error {
	var errs []error
	if c.Downloader == DownloaderEmbedded && c.DownloadDir == "" {
		errs = append(errs, errNoDownloadDir)
	}
	if err := c.checkMonitorActive(); err != nil {
		errs = append(errs, err)
	}
	if err := errors.Join(errs...); err != nil {
		return fmt.Errorf("invalid configuration: %w", err)
	}
	return nil
}

var errNoDownloadDir = errors.New("DOWNLOAD_DIR is required with DOWNLOADER=embedded")

func (c Config) checkMonitorActive() error {
	least := minMonitorActive(c.Downloader)
	if c.MonitorActive == 0 || c.MonitorActive >= least {
		return nil
	}
	why := "qBittorrent is asked over the network every time"
	if c.Downloader == DownloaderEmbedded {
		why = "the embedded engine is read in the process"
	}
	return fmt.Errorf("MONITOR_ACTIVE_SECONDS: at least %d with DOWNLOADER=%s (%s), or 0 to check as often as MONITOR_INTERVAL", int(least.Seconds()), c.Downloader, why)
}

// SavedValue is the value of a key of SavedKeys as the database keeps it. The
// key of TMDB is in clear: never for a page, a log or a terminal (SettingValue).
func (c Config) SavedValue(key string) string {
	if key == TMDBKey {
		return c.TMDBReadToken
	}
	return c.SettingValue(key)
}

// maxToken is more than any key of TMDB: they are some 200 characters.
const maxToken = 4096

// setup parses a value of SetupKeys of the database into cfg. No error has the
// key in it.
func setup(cfg *Config, key, v string) error {
	v = strings.TrimSpace(v)
	switch key {
	case TMDBKey:
		if v == "" || len(v) > maxToken || strings.ContainsFunc(v, func(r rune) bool { return r <= ' ' || r > '~' }) {
			return errors.New("TMDB_READ_TOKEN: empty, or with characters a key does not have")
		}
		cfg.TMDBReadToken = v
	case DownloaderKey:
		switch v := strings.ToLower(v); v {
		case DownloaderQBittorrent, DownloaderEmbedded:
			cfg.Downloader = v
		default:
			return fmt.Errorf("DOWNLOADER: %q is not qbittorrent or embedded", v)
		}
	case IndexersKey:
		switch v := strings.ToLower(v); v {
		case "prowlarr", "embedded", "both":
			cfg.IndexerMode = v
		default:
			return fmt.Errorf("INDEXERS: %q, want prowlarr, embedded or both", v)
		}
	case DownloadDirKey, MoviesDirKey, TVDirKey, BackupDirKey:
		if v != "" {
			if !filepath.IsAbs(v) || strings.ContainsFunc(v, unicode.IsControl) {
				return fmt.Errorf("%s: not an absolute path: %q", key, v)
			}
			v = filepath.Clean(v)
		}
		switch key {
		case DownloadDirKey:
			cfg.DownloadDir = v
		case MoviesDirKey:
			cfg.MoviesDir = v
		case BackupDirKey:
			cfg.BackupDir = v
		default:
			cfg.TVDir = v
		}
	}
	return nil
}
