package config

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

// What is missing for a start: a new installation says everything; one whose
// environment is configured starts as it did, the key of TMDB missing or not;
// with nothing configured the key alone brings the page.
func TestMissing(t *testing.T) {
	const e, q = DownloaderEmbedded, DownloaderQBittorrent
	all := Config{Downloader: e, TMDBReadToken: "k", DownloadDir: "/d", MoviesDir: "/m", TVDir: "/s"}
	with := func(f func(*Config)) Config { c := all; f(&c); return c }
	for name, c := range map[string]struct {
		cfg               Config
		fresh, configured bool
		want              Missing
	}{
		"new, nothing":                     {Config{Downloader: e}, true, false, Missing{true, true, true, true}},
		"new, everything in the env":       {all, true, false, Missing{}},
		"new, one library folder missing":  {with(func(c *Config) { c.TVDir = "" }), true, false, Missing{TVDir: true}},
		"new, only the key missing":        {with(func(c *Config) { c.TMDBReadToken = "" }), true, false, Missing{TMDB: true}},
		"the server":                       {all, false, true, Missing{}},
		"configured, no key":               {with(func(c *Config) { c.TMDBReadToken = "" }), false, true, Missing{}},
		"configured, no library":           {Config{Downloader: e, TMDBReadToken: "k", DownloadDir: "/d"}, false, true, Missing{}},
		"configured, no downloads":         {Config{Downloader: e, TMDBReadToken: "k"}, false, true, Missing{DownloadDir: true}},
		"configured, no downloads, no key": {Config{Downloader: e}, false, true, Missing{TMDB: true, DownloadDir: true}},
		"qBittorrent":                      {Config{Downloader: q, TMDBReadToken: "k"}, false, true, Missing{}},
		"old database, nothing configured": {Config{Downloader: q, TMDBReadToken: "k"}, false, false, Missing{}},
		"old database, not even the key":   {Config{Downloader: q}, false, false, Missing{TMDB: true}},
	} {
		if got := c.cfg.Missing(c.fresh, c.configured); got != c.want || got.Any() != (c.want != Missing{}) {
			t.Errorf("%s: %+v, want %+v", name, got, c.want)
		}
	}
}

func TestConfigured(t *testing.T) {
	for _, k := range []string{"DOWNLOADER", "QBT_URL", "QBT_USER", "QBT_PASS", "QBT_CATEGORY", "QBT_SAVE_PATH", "INDEXERS", "INDEXER", "PROWLARR_URL", "PROWLARR_API_KEY", "PROWLARR_INDEXERS"} {
		if !Configured(env(map[string]string{k: "x"})) {
			t.Errorf("%s alone does not count", k)
		}
	}
	if Configured(env(map[string]string{"TMDB_READ_TOKEN": "x", "DOWNLOAD_DIR": "/d", "MOVIES_DIR": "/m", "DATA_DIR": "/x", "QBT_URL": " "})) {
		t.Error("the key and the folders count")
	}
}

// LoadEnv: the defaults of a new installation, and what the database may have
// is not asked for; Check asks, with the words of Load.
func TestLoadEnv(t *testing.T) {
	c, err := LoadEnv(env(nil), true)
	if err != nil || c.Downloader != DownloaderEmbedded || c.IndexerMode != "embedded" {
		t.Fatalf("new: %s %s %v", c.Downloader, c.IndexerMode, err)
	}
	if err := c.Check(); err == nil || !strings.Contains(err.Error(), "DOWNLOAD_DIR is required with DOWNLOADER=embedded") {
		t.Errorf("Check with no folder: %v", err)
	}
	if c, err = LoadEnv(env(nil), false); err != nil || c.Downloader != DownloaderQBittorrent || c.IndexerMode != "prowlarr" || c.Check() != nil {
		t.Errorf("old: %s %s %v", c.Downloader, c.IndexerMode, err)
	}
	if c, err = LoadEnv(env(map[string]string{"DOWNLOADER": "qbittorrent", "INDEXER": "both"}), true); err != nil || c.Downloader != DownloaderQBittorrent || c.IndexerMode != "both" {
		t.Errorf("new, said by the environment: %s %s %v", c.Downloader, c.IndexerMode, err)
	}
	// Every two seconds is of the embedded engine, which the database may say.
	two := env(map[string]string{"MONITOR_ACTIVE_SECONDS": "2"})
	if c, err = LoadEnv(two, false); err != nil || c.Check() == nil {
		t.Errorf("2 s, qBittorrent: %v, %v", err, c.Check())
	}
	if c, err = c.WithSettings(map[string]string{"DOWNLOADER": "embedded", "DOWNLOAD_DIR": "/d"}); err != nil || c.Check() != nil {
		t.Errorf("2 s, the engine of the database: %v, %v", err, c.Check())
	}
	if _, err = c.WithSettings(map[string]string{"DOWNLOADER": "qbittorrent"}); err == nil {
		t.Error("2 s, qBittorrent of the database: accepted")
	}
	if _, err := LoadEnv(env(map[string]string{"MONITOR_ACTIVE_SECONDS": "2", "DOWNLOADER": "qbittorrent"}), false); err == nil {
		t.Error("2 s, qBittorrent of the environment: accepted")
	}
}

// The database wins on the environment for the values of a start too.
func TestSetupValuesOfTheDatabase(t *testing.T) {
	c, err := LoadEnv(env(map[string]string{"TMDB_READ_TOKEN": "env", "MOVIES_DIR": "/env/m", "TV_DIR": "/env/s", "DOWNLOADER": "qbittorrent"}), false)
	if err != nil {
		t.Fatal(err)
	}
	c, err = c.WithSettings(map[string]string{"TMDB_READ_TOKEN": "db", "MOVIES_DIR": "/db/m/", "DOWNLOADER": "embedded", "DOWNLOAD_DIR": "/db/d", "INDEXERS": "both", NewInstallMark: "1"})
	if err != nil || c.TMDBReadToken != "db" || c.MoviesDir != "/db/m" || c.TVDir != "/env/s" || c.DownloadDir != "/db/d" || c.Downloader != "embedded" || c.IndexerMode != "both" {
		t.Errorf("%v, %v", c, err)
	}
	for k, v := range map[string]string{"DOWNLOADER": "x", "INDEXERS": "x", "MOVIES_DIR": "film", "TV_DIR": "/a\nb", "DOWNLOAD_DIR": "."} {
		if _, err := c.WithSettings(map[string]string{k: v}); err == nil || !strings.Contains(err.Error(), k) {
			t.Errorf("%s=%q: %v", k, v, err)
		}
	}
	for _, k := range SetupKeys {
		if IsSetting(k) || !IsSetup(k) || !IsSaved(k) || !slices.Contains(SavedKeys(), k) {
			t.Errorf("%s", k)
		}
	}
	if IsSetup(NewInstallMark) || !IsSaved(NewInstallMark) || slices.Contains(SavedKeys(), NewInstallMark) {
		t.Error("the mark is no setting")
	}
}

// The key of TMDB of the database is in no text: values, errors, the
// configuration printed.
func TestTheSavedKeyIsNeverShown(t *testing.T) {
	const key = "chiave-segreta-123"
	c, err := Config{}.WithSettings(map[string]string{TMDBKey: key})
	if err != nil || c.SavedValue(TMDBKey) != key {
		t.Fatalf("%q, %v", c.SavedValue(TMDBKey), err)
	}
	shown := fmt.Sprint(Shown(map[string]string{TMDBKey: key, "TV_DIR": "/s"}))
	if !strings.Contains(shown, SecretSet) || !strings.Contains(shown, "/s") {
		t.Error(shown)
	}
	for _, bad := range []string{key + " x", key + "\n1", key + "è", key + strings.Repeat("x", maxToken)} {
		if _, err := c.WithSettings(map[string]string{TMDBKey: bad}); err == nil {
			t.Error("a bad key accepted")
		} else {
			shown += err.Error()
		}
	}
	shown += c.SettingValue(TMDBKey) + fmt.Sprintf("%v %+v %#v", c, c, c)
	if strings.Contains(shown, key) {
		t.Errorf("the key is shown: %s", shown)
	}
}
