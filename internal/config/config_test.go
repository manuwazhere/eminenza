package config

import (
	"bytes"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"
)

func env(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func TestLoadDefaults(t *testing.T) {
	cfg, err := Load(env(nil))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.QBTURL != "http://127.0.0.1:8080" {
		t.Errorf("QBTURL = %q", cfg.QBTURL)
	}
	if cfg.QBTCategory != "eminenza" {
		t.Errorf("QBTCategory = %q", cfg.QBTCategory)
	}
	if cfg.ListenAddr != ":8787" {
		t.Errorf("ListenAddr = %q", cfg.ListenAddr)
	}
	if cfg.DataDir != "./data" {
		t.Errorf("DataDir = %q", cfg.DataDir)
	}
	if cfg.MinScore != 1 {
		t.Errorf("MinScore = %d", cfg.MinScore)
	}
	if cfg.LogLevel != slog.LevelInfo {
		t.Errorf("LogLevel = %v", cfg.LogLevel)
	}
	if cfg.QBTAuth() {
		t.Error("QBTAuth() = true without credentials")
	}
	if cfg.QBTSavePath != "" {
		t.Errorf("QBTSavePath = %q, want empty", cfg.QBTSavePath)
	}
	if !cfg.AllowSD {
		t.Error("AllowSD = false, want true by default")
	}
	if cfg.AllowNoYear != NoYearExact {
		t.Errorf("AllowNoYear = %q, want exact by default", cfg.AllowNoYear)
	}
	if cfg.AllowRemux || cfg.MaxRemuxGB != 50 {
		t.Errorf("AllowRemux = %v, MaxRemuxGB = %d, want false and 50", cfg.AllowRemux, cfg.MaxRemuxGB)
	}
	if cfg.IndexerTimeout != 60*time.Second || cfg.SearchTimeout != 180*time.Second || cfg.MinSeeders != 0 {
		t.Errorf("IndexerTimeout = %s, SearchTimeout = %s, MinSeeders = %d", cfg.IndexerTimeout, cfg.SearchTimeout, cfg.MinSeeders)
	}
	if cfg.ProwlarrIndexers != nil || cfg.ScoringFile != "" {
		t.Errorf("ProwlarrIndexers = %v, ScoringFile = %q, want all and built-in", cfg.ProwlarrIndexers, cfg.ScoringFile)
	}
	if cfg.StallAfter != 6*time.Hour || cfg.MonitorInterval != 5*time.Minute {
		t.Errorf("StallAfter = %s, MonitorInterval = %s, want 6h and 5m", cfg.StallAfter, cfg.MonitorInterval)
	}
	if cfg.GrabPrefer != GrabMagnet {
		t.Errorf("GrabPrefer = %q, want magnet by default", cfg.GrabPrefer)
	}
	const day = 24 * time.Hour
	if !cfg.Scheduler || cfg.FollowDelay != 12*time.Hour || cfg.RetryFast != 6*time.Hour || cfg.RetryFastFor != 3*day || cfg.RetryDailyFor != 14*day {
		t.Errorf("scheduler = %v, delay %s, fast %s for %s, daily for %s", cfg.Scheduler, cfg.FollowDelay, cfg.RetryFast, cfg.RetryFastFor, cfg.RetryDailyFor)
	}
	if cfg.RetryGiveUp != 90*day || cfg.RetryGiveUpMovie != 180*day {
		t.Errorf("give up = %s (episodes), %s (movies)", cfg.RetryGiveUp, cfg.RetryGiveUpMovie)
	}
	if cfg.SearchRetry != 30*time.Minute {
		t.Errorf("SearchRetry = %s, want 30m", cfg.SearchRetry)
	}
	if cfg.SearchPause != 30*time.Second || cfg.SearchMaxPerTick != 3 || cfg.MetadataRefresh != 24*time.Hour || cfg.RefreshStalledEach != 24*time.Hour || cfg.SendMaxAge != 6*time.Hour {
		t.Errorf("pause %s, per tick %d, metadata %s, refresh stalled %s", cfg.SearchPause, cfg.SearchMaxPerTick, cfg.MetadataRefresh, cfg.RefreshStalledEach)
	}
}

func TestLoadSchedulerValues(t *testing.T) {
	cfg, err := Load(env(map[string]string{
		"SCHEDULER": "false", "FOLLOW_DELAY_HOURS": "0", "RETRY_FAST_HOURS": "2", "RETRY_FAST_DAYS": "1", "RETRY_DAILY_DAYS": "7",
		"RETRY_GIVE_UP_DAYS": "0", "RETRY_GIVE_UP_DAYS_MOVIE": "365", "SEARCH_PAUSE": "0", "SEARCH_RETRY_MINUTES": "10", "SEARCH_MAX_PER_TICK": "10",
		"METADATA_REFRESH_HOURS": "12", "REFRESH_STALLED_HOURS": "48", "RETRY_SEND_MAX_AGE_HOURS": "0",
	}))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	const day = 24 * time.Hour
	if cfg.Scheduler || cfg.FollowDelay != 0 || cfg.RetryFast != 2*time.Hour || cfg.RetryFastFor != day || cfg.RetryDailyFor != 7*day {
		t.Errorf("scheduler = %v, delay %s, fast %s for %s, daily for %s", cfg.Scheduler, cfg.FollowDelay, cfg.RetryFast, cfg.RetryFastFor, cfg.RetryDailyFor)
	}
	if cfg.RetryGiveUp != 0 || cfg.RetryGiveUpMovie != 365*day || cfg.SearchPause != 0 || cfg.SearchMaxPerTick != 10 {
		t.Errorf("give up %s / %s, pause %s, per tick %d (0 = never, 0 = no pause)", cfg.RetryGiveUp, cfg.RetryGiveUpMovie, cfg.SearchPause, cfg.SearchMaxPerTick)
	}
	if cfg.SearchRetry != 10*time.Minute {
		t.Errorf("SearchRetry = %s, want 10m", cfg.SearchRetry)
	}
	if cfg.MetadataRefresh != 12*time.Hour || cfg.RefreshStalledEach != 48*time.Hour || cfg.SendMaxAge != 0 {
		t.Errorf("metadata %s, refresh stalled %s", cfg.MetadataRefresh, cfg.RefreshStalledEach)
	}
}

func TestLoadValues(t *testing.T) {
	cfg, err := Load(env(map[string]string{
		"QBT_URL":           "http://192.168.50.10:8090/",
		"QBT_USER":          "admin",
		"QBT_PASS":          "pa ss",
		"QBT_CATEGORY":      "custom",
		"QBT_SAVE_PATH":     "/downloads/eminenza",
		"PROWLARR_URL":      "https://prowlarr.lan",
		"PROWLARR_INDEXERS": " 3, 12,,7 ",
		"MIN_SCORE":         "-50",
		"MIN_SEEDERS":       "3",
		"ALLOW_SD":          "false",
		"ALLOW_REMUX":       "true",
		"ALLOW_NO_YEAR":     "TRUE",
		"MAX_REMUX_GB":      "80",
		"INDEXER_TIMEOUT":   "90",
		"SEARCH_TIMEOUT":    "300",
		"SCORING_FILE":      "/etc/eminenza/profile.json",
		"LOG_LEVEL":         "DEBUG",
		"STALL_HOURS":       "12",
		"MONITOR_INTERVAL":  "1",
		"GRAB_PREFER":       "Torrent",
	}))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.QBTURL != "http://192.168.50.10:8090" {
		t.Errorf("QBTURL = %q, want trailing slash trimmed", cfg.QBTURL)
	}
	if !cfg.QBTAuth() || cfg.QBTPass != "pa ss" {
		t.Errorf("credentials not loaded correctly")
	}
	if cfg.QBTCategory != "custom" || cfg.QBTSavePath != "/downloads/eminenza" {
		t.Errorf("category = %q, save path = %q", cfg.QBTCategory, cfg.QBTSavePath)
	}
	if cfg.MinScore != -50 {
		t.Errorf("MinScore = %d", cfg.MinScore)
	}
	if fmt.Sprint(cfg.ProwlarrIndexers) != "[3 12 7]" || cfg.ScoringFile != "/etc/eminenza/profile.json" {
		t.Errorf("ProwlarrIndexers = %v, ScoringFile = %q", cfg.ProwlarrIndexers, cfg.ScoringFile)
	}
	if cfg.AllowSD {
		t.Error("AllowSD = true, want false")
	}
	if cfg.AllowNoYear != NoYearTrue {
		t.Errorf("AllowNoYear = %q, want true", cfg.AllowNoYear)
	}
	if !cfg.AllowRemux || cfg.MaxRemuxGB != 80 {
		t.Errorf("AllowRemux = %v, MaxRemuxGB = %d", cfg.AllowRemux, cfg.MaxRemuxGB)
	}
	if cfg.IndexerTimeout != 90*time.Second || cfg.SearchTimeout != 300*time.Second || cfg.MinSeeders != 3 {
		t.Errorf("IndexerTimeout = %s, SearchTimeout = %s, MinSeeders = %d", cfg.IndexerTimeout, cfg.SearchTimeout, cfg.MinSeeders)
	}
	if cfg.LogLevel != slog.LevelDebug {
		t.Errorf("LogLevel = %v", cfg.LogLevel)
	}
	if cfg.StallAfter != 12*time.Hour || cfg.MonitorInterval != time.Minute {
		t.Errorf("StallAfter = %s, MonitorInterval = %s", cfg.StallAfter, cfg.MonitorInterval)
	}
	if cfg.GrabPrefer != GrabTorrent {
		t.Errorf("GrabPrefer = %q, want torrent", cfg.GrabPrefer)
	}
}

// MAGNET_TRACKERS: empty is the default list, "none" no tracker, otherwise
// the addresses in their order.
func TestLoadMagnetTrackers(t *testing.T) {
	old := DefaultMagnetTrackers
	t.Cleanup(func() { DefaultMagnetTrackers = old })
	DefaultMagnetTrackers = []string{"udp://predefinito.example:1337/announce"}
	for in, want := range map[string][]string{
		"":     {"udp://predefinito.example:1337/announce"},
		"none": nil,
		" udp://a.example:6969/announce, ,https://b.example/announce ": {"udp://a.example:6969/announce", "https://b.example/announce"},
	} {
		cfg, err := Load(env(map[string]string{"MAGNET_TRACKERS": in}))
		if err != nil || !slices.Equal(cfg.MagnetTrackers, want) {
			t.Errorf("MAGNET_TRACKERS=%q: %q, %v; want %q", in, cfg.MagnetTrackers, err, want)
		}
	}
	cfg, _ := Load(env(nil))
	cfg.MagnetTrackers[0] = "x"
	if DefaultMagnetTrackers[0] != "udp://predefinito.example:1337/announce" {
		t.Error("the configuration shares the default list")
	}
}

// The default trackers are the 20 of Prowlarr (MagnetLinkBuilder.cs,
// develop, 2026-12-18), in their order: the first, the last and the count
// pin the list read from the source.
func TestDefaultMagnetTrackersAreProwlarrs(t *testing.T) {
	cfg, err := Load(env(nil))
	if err != nil {
		t.Fatal(err)
	}
	trs := cfg.MagnetTrackers
	if len(trs) != 20 || trs[0] != "http://tracker.opentrackr.org:1337/announce" || trs[19] != "udp://movies.zsw.ca:6969/announce" {
		t.Errorf("default trackers = %d %q, want the 20 of Prowlarr", len(trs), trs)
	}
	if again, err := parseTrackers(strings.Join(DefaultMagnetTrackers, ",")); err != nil || !slices.Equal(again, DefaultMagnetTrackers) {
		t.Errorf("the default list does not pass its own check: %v", err)
	}
}

func TestLoadInvalid(t *testing.T) {
	tests := []struct {
		name string
		env  map[string]string
		want string
	}{
		{"bad qbt scheme", map[string]string{"QBT_URL": "ftp://host"}, "QBT_URL"},
		{"qbt missing host", map[string]string{"QBT_URL": "http://"}, "QBT_URL"},
		{"bad prowlarr url", map[string]string{"PROWLARR_URL": "prowlarr:9696"}, "PROWLARR_URL"},
		{"bad flaresolverr url", map[string]string{"FLARESOLVERR_URL": "localhost"}, "FLARESOLVERR_URL"},
		{"user without pass", map[string]string{"QBT_USER": "admin"}, "QBT_USER and QBT_PASS"},
		{"pass without user", map[string]string{"QBT_PASS": "x"}, "QBT_USER and QBT_PASS"},
		{"indexer not int", map[string]string{"PROWLARR_INDEXERS": "1,abc"}, "PROWLARR_INDEXERS"},
		{"indexer not positive", map[string]string{"PROWLARR_INDEXERS": "0"}, "PROWLARR_INDEXERS"},
		{"tracker without host", map[string]string{"MAGNET_TRACKERS": "udp://"}, "MAGNET_TRACKERS"},
		{"tracker bad scheme", map[string]string{"MAGNET_TRACKERS": "udp://a.example:1/announce,ftp://b.example/"}, "MAGNET_TRACKERS"},
		{"indexer timeout zero", map[string]string{"INDEXER_TIMEOUT": "0"}, "INDEXER_TIMEOUT"},
		{"search timeout not int", map[string]string{"SEARCH_TIMEOUT": "3m"}, "SEARCH_TIMEOUT"},
		{"stall hours zero", map[string]string{"STALL_HOURS": "0"}, "STALL_HOURS"},
		{"monitor interval not int", map[string]string{"MONITOR_INTERVAL": "5m"}, "MONITOR_INTERVAL"},
		{"movie format unknown token", map[string]string{"MOVIE_FORMAT": "{title}/{nome}"}, "MOVIE_FORMAT"},
		{"episode format without episode", map[string]string{"EPISODE_FORMAT": "{title}/{season}"}, "EPISODE_FORMAT"},
		{"movies dir relative", map[string]string{"MOVIES_DIR": "movies"}, "MOVIES_DIR"},
		{"allow no year unknown", map[string]string{"ALLOW_NO_YEAR": "maybe"}, "ALLOW_NO_YEAR"},
		{"allow remux not bool", map[string]string{"ALLOW_REMUX": "si"}, "ALLOW_REMUX"},
		{"max remux negative", map[string]string{"MAX_REMUX_GB": "-1"}, "MAX_REMUX_GB"},
		{"allow sd not bool", map[string]string{"ALLOW_SD": "forse"}, "ALLOW_SD"},
		{"min seeders negative", map[string]string{"MIN_SEEDERS": "-1"}, "MIN_SEEDERS"},
		{"min score not int", map[string]string{"MIN_SCORE": "abc"}, "MIN_SCORE"},
		{"grab prefer unknown", map[string]string{"GRAB_PREFER": "both"}, "GRAB_PREFER"},
		{"scheduler not bool", map[string]string{"SCHEDULER": "si"}, "SCHEDULER"},
		{"follow delay negative", map[string]string{"FOLLOW_DELAY_HOURS": "-1"}, "FOLLOW_DELAY_HOURS"},
		{"retry fast zero", map[string]string{"RETRY_FAST_HOURS": "0"}, "RETRY_FAST_HOURS"},
		{"retry fast days zero", map[string]string{"RETRY_FAST_DAYS": "0"}, "RETRY_FAST_DAYS"},
		{"fast days beyond daily days", map[string]string{"RETRY_FAST_DAYS": "30", "RETRY_DAILY_DAYS": "14"}, "RETRY_FAST_DAYS"},
		{"give up before daily days", map[string]string{"RETRY_GIVE_UP_DAYS": "10"}, "RETRY_GIVE_UP_DAYS"},
		{"give up movie before daily days", map[string]string{"RETRY_GIVE_UP_DAYS_MOVIE": "5"}, "RETRY_GIVE_UP_DAYS_MOVIE"},
		{"search pause negative", map[string]string{"SEARCH_PAUSE": "-5"}, "SEARCH_PAUSE"},
		{"search retry zero", map[string]string{"SEARCH_RETRY_MINUTES": "0"}, "SEARCH_RETRY_MINUTES"},
		{"search max zero", map[string]string{"SEARCH_MAX_PER_TICK": "0"}, "SEARCH_MAX_PER_TICK"},
		{"metadata refresh zero", map[string]string{"METADATA_REFRESH_HOURS": "0"}, "METADATA_REFRESH_HOURS"},
		{"send max age not int", map[string]string{"RETRY_SEND_MAX_AGE_HOURS": "6h"}, "RETRY_SEND_MAX_AGE_HOURS"},
		{"refresh stalled not int", map[string]string{"REFRESH_STALLED_HOURS": "1d"}, "REFRESH_STALLED_HOURS"},
		{"bad log level", map[string]string{"LOG_LEVEL": "verbose"}, "LOG_LEVEL"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Load(env(tt.env))
			if err == nil {
				t.Fatal("Load succeeded, want error")
			}
			if !strings.Contains(err.Error(), tt.want) {
				t.Errorf("error %q does not mention %q", err, tt.want)
			}
		})
	}
}

func TestLoadReportsAllErrors(t *testing.T) {
	_, err := Load(env(map[string]string{"MIN_SCORE": "x", "LOG_LEVEL": "y"}))
	if err == nil {
		t.Fatal("want error")
	}
	for _, want := range []string{"MIN_SCORE", "LOG_LEVEL"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not mention %q", err, want)
		}
	}
}

// TestSecretsNeverPrinted checks every way a Config is likely to be printed or logged.
func TestSecretsNeverPrinted(t *testing.T) {
	const (
		token  = "tmdb-secret-token-123"
		pass   = "qbt-secret-pass-456"
		apiKey = "prowlarr-secret-key-789"
	)
	cfg, err := Load(env(map[string]string{
		"TMDB_READ_TOKEN":  token,
		"QBT_USER":         "admin",
		"QBT_PASS":         pass,
		"PROWLARR_URL":     "http://prowlarr:9696",
		"PROWLARR_API_KEY": apiKey,
	}))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	var logText, logJSON bytes.Buffer
	slog.New(slog.NewTextHandler(&logText, nil)).Info("config", "cfg", cfg)
	slog.New(slog.NewJSONHandler(&logJSON, nil)).Info("config", "cfg", cfg)

	outputs := map[string]string{
		"String": cfg.String(),
		"%v":     fmt.Sprintf("%v", cfg),
		"%+v":    fmt.Sprintf("%+v", cfg),
		"%#v":    fmt.Sprintf("%#v", cfg),
		"%s":     fmt.Sprintf("%s", cfg),
		"slog":   logText.String(),
		"json":   logJSON.String(),
	}
	for name, out := range outputs {
		for _, s := range []string{token, pass, apiKey} {
			if strings.Contains(out, s) {
				t.Errorf("%s output leaks a secret: %s", name, out)
			}
		}
		if !strings.Contains(out, "(set)") {
			t.Errorf("%s output does not show masked secrets: %s", name, out)
		}
	}
}

func TestMonitorActiveSeconds(t *testing.T) {
	load := func(v string) (Config, error) {
		return Load(func(k string) string {
			if k == "MONITOR_ACTIVE_SECONDS" {
				return v
			}
			return ""
		})
	}
	if cfg, err := load(""); err != nil || cfg.MonitorActive != 15*time.Second {
		t.Errorf("default = %v, %v, want 15 s", cfg.MonitorActive, err)
	}
	if cfg, err := load("0"); err != nil || cfg.MonitorActive != 0 {
		t.Errorf("0 = %v, %v: it switches the fast checks off", cfg.MonitorActive, err)
	}
	if cfg, err := load("5"); err != nil || cfg.MonitorActive != 5*time.Second {
		t.Errorf("5 = %v, %v", cfg.MonitorActive, err)
	}
	for _, bad := range []string{"4", "1", "-1", "15s", "x"} {
		if _, err := load(bad); err == nil || !strings.Contains(err.Error(), "MONITOR_ACTIVE_SECONDS") {
			t.Errorf("%q: err = %v", bad, err)
		}
	}
	// The error says which least holds, and why.
	if _, err := load("4"); err == nil || !strings.Contains(err.Error(), "at least 5 with DOWNLOADER=qbittorrent (qBittorrent is asked over the network every time)") {
		t.Errorf("4 with qBittorrent: err = %v", err)
	}

	// With the embedded engine, read in the process, down to 1 second.
	embedded := func(v string) (Config, error) {
		return Load(func(k string) string {
			switch k {
			case "MONITOR_ACTIVE_SECONDS":
				return v
			case "DOWNLOADER":
				return "embedded"
			case "DOWNLOAD_DIR":
				return "/downloads/eminenza"
			}
			return ""
		})
	}
	for v, want := range map[string]time.Duration{"1": time.Second, "4": 4 * time.Second, "0": 0, "": 15 * time.Second} {
		if cfg, err := embedded(v); err != nil || cfg.MonitorActive != want {
			t.Errorf("%q with the embedded engine = %v, %v; want %v", v, cfg.MonitorActive, err, want)
		}
	}
	if _, err := embedded("-1"); err == nil || !strings.Contains(err.Error(), "MONITOR_ACTIVE_SECONDS") {
		t.Errorf("-1 with the embedded engine: err = %v", err)
	}
}

func TestMinMonitorActive(t *testing.T) {
	if got := minMonitorActive(DownloaderQBittorrent); got != 5*time.Second {
		t.Errorf("qbittorrent: %v, want 5 s", got)
	}
	if got := minMonitorActive(DownloaderEmbedded); got != time.Second {
		t.Errorf("embedded: %v, want 1 s", got)
	}
}

func TestAllowedHosts(t *testing.T) {
	cfg, err := Load(func(k string) string {
		if k == "ALLOWED_HOSTS" {
			return " Eminenza.Example.org , media.lan:8787,, 10.0.0.9 , [fd00::1]:443 "
		}
		return ""
	})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"eminenza.example.org", "media.lan:8787", "10.0.0.9", "[fd00::1]:443"}
	if !slices.Equal(cfg.AllowedHosts, want) {
		t.Errorf("AllowedHosts = %q, want %q", cfg.AllowedHosts, want)
	}
	if def, _ := Load(func(string) string { return "" }); len(def.AllowedHosts) != 0 {
		t.Errorf("default AllowedHosts = %q, want none", def.AllowedHosts)
	}
	for _, bad := range []string{"http://a.lan", "a.lan/x", "a.lan:0", "a.lan:99999", "a.lan:x", "a lan", "*", "*.lan", ":8787"} {
		if _, err := Load(func(k string) string {
			if k == "ALLOWED_HOSTS" {
				return bad
			}
			return ""
		}); err == nil || !strings.Contains(err.Error(), "ALLOWED_HOSTS") {
			t.Errorf("ALLOWED_HOSTS=%q: err %v, want an ALLOWED_HOSTS error", bad, err)
		}
	}
}

// DOWNLOADER is qbittorrent by default, or embedded, which needs
// DOWNLOAD_DIR; anything else is refused.
func TestDownloader(t *testing.T) {
	for v, want := range map[string]string{"": DownloaderQBittorrent, "qbittorrent": DownloaderQBittorrent, "QBittorrent": DownloaderQBittorrent, "Embedded": DownloaderEmbedded} {
		cfg, err := Load(env(map[string]string{"DOWNLOADER": v, "DOWNLOAD_DIR": "/dl"}))
		if err != nil || cfg.Downloader != want {
			t.Errorf("DOWNLOADER=%q: %q, %v; want %q", v, cfg.Downloader, err, want)
		}
	}
	for _, c := range []struct{ downloader, dir, want string }{
		{"embedded", "", "DOWNLOAD_DIR is required with DOWNLOADER=embedded"},
		{"transmission", "/dl", `DOWNLOADER: "transmission" is not qbittorrent or embedded`},
	} {
		_, err := Load(env(map[string]string{"DOWNLOADER": c.downloader, "DOWNLOAD_DIR": c.dir}))
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("DOWNLOADER=%q, DOWNLOAD_DIR=%q: err = %v, want one with %q", c.downloader, c.dir, err, c.want)
		}
	}
}

// The variables of the embedded engine: defaults, values and errors.
func TestEngineVariables(t *testing.T) {
	cfg, err := Load(env(map[string]string{"DATA_DIR": "/var/lib/eminenza"}))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.DownloadDir != "" || cfg.TorrentStateDir != "/var/lib/eminenza/torrent" || cfg.TorrentBind != "" || cfg.TorrentDNS != "" ||
		cfg.TorrentPort != 0 || cfg.TorrentUPnP || cfg.TorrentUTP || cfg.TorrentEncryption != EncryptionPrefer ||
		cfg.TorrentDownloadLimit != 0 || cfg.TorrentUploadLimit != 0 || cfg.TorrentMaxConnsPerOne != 80 || cfg.TorrentSeedConns != 10 || cfg.TorrentMaxConns != 400 {
		t.Errorf("defaults: %+v", cfg)
	}

	cfg, err = Load(env(map[string]string{
		"DOWNLOADER": "embedded", "DOWNLOAD_DIR": "/srv/media/downloads/eminenza", "TORRENT_STATE_DIR": "/state",
		"TORRENT_BIND": "wg0", "TORRENT_DNS": "10.2.0.1", "TORRENT_PORT": "51413", "TORRENT_UPNP": "true", "TORRENT_UTP": "true",
		"TORRENT_ENCRYPTION": "Require", "TORRENT_DOWNLOAD_KIB": "1000", "TORRENT_UPLOAD_KIB": "200",
		"TORRENT_MAX_CONNS_PER_TORRENT": "40", "TORRENT_MAX_CONNS": "120", "TORRENT_SEED_CONNS": "4",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.DownloadDir != "/srv/media/downloads/eminenza" || cfg.TorrentStateDir != "/state" || cfg.TorrentBind != "wg0" || cfg.TorrentDNS != "10.2.0.1" ||
		cfg.TorrentPort != 51413 || !cfg.TorrentUPnP || !cfg.TorrentUTP || cfg.TorrentEncryption != EncryptionRequire ||
		cfg.TorrentDownloadLimit != 1000*1024 || cfg.TorrentUploadLimit != 200*1024 || cfg.TorrentMaxConnsPerOne != 40 || cfg.TorrentMaxConns != 120 || cfg.TorrentSeedConns != 4 {
		t.Errorf("values: %+v", cfg)
	}

	for _, c := range []struct{ key, bad string }{
		{"DOWNLOAD_DIR", "downloads"},
		{"TORRENT_PORT", "70000"}, {"TORRENT_PORT", "65536"}, {"TORRENT_PORT", "-1"}, {"TORRENT_PORT", "+53"},
		{"TORRENT_UPNP", "si"}, {"TORRENT_UTP", "si"}, {"TORRENT_ENCRYPTION", "always"},
		{"TORRENT_DOWNLOAD_KIB", "-1"}, {"TORRENT_UPLOAD_KIB", "molto"},
		{"TORRENT_MAX_CONNS_PER_TORRENT", "0"}, {"TORRENT_MAX_CONNS", "-1"}, {"TORRENT_SEED_CONNS", "0"},
	} {
		if _, err := Load(env(map[string]string{c.key: c.bad})); err == nil || !strings.Contains(err.Error(), c.key) {
			t.Errorf("%s=%q: err = %v, want one about it", c.key, c.bad, err)
		}
	}
}

// INDEXERS is the name; INDEXER, the old one, still works alone with a
// warning, and the two with different values are an error (message 463).
func TestIndexersAndItsOldName(t *testing.T) {
	for _, c := range []struct {
		name    string
		vars    map[string]string
		mode    string
		warning bool
		err     bool
	}{
		{"neither", map[string]string{}, "prowlarr", false, false},
		{"new", map[string]string{"INDEXERS": "both"}, "both", false, false},
		{"old alone", map[string]string{"INDEXER": "Embedded"}, "embedded", true, false},
		{"same value", map[string]string{"INDEXERS": "both", "INDEXER": "both"}, "both", false, false},
		{"different", map[string]string{"INDEXERS": "both", "INDEXER": "prowlarr"}, "", false, true},
		{"bad value", map[string]string{"INDEXERS": "jackett"}, "", false, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			cfg, err := Load(env(c.vars))
			if c.err {
				if err == nil || !strings.Contains(err.Error(), "INDEXERS") {
					t.Fatalf("err = %v, want one about INDEXERS", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if cfg.IndexerMode != c.mode {
				t.Errorf("mode %q, want %q", cfg.IndexerMode, c.mode)
			}
			want := []string(nil)
			if c.warning {
				want = []string{"INDEXER è il nome vecchio: usa INDEXERS"}
			}
			if !slices.Equal(cfg.Warnings, want) {
				t.Errorf("warnings %q, want %q", cfg.Warnings, want)
			}
		})
	}
}
