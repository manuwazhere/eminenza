// Package config loads the application configuration from environment variables.
package config

import (
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net"
	"net/url"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/manuwazhere/eminenza/internal/library"
)

// Config holds the application settings. Secret fields are masked by
// String, GoString and LogValue, so a Config can be printed or logged safely.
type Config struct {
	TMDBReadToken string

	Downloader string // DOWNLOADER: DownloaderQBittorrent or DownloaderEmbedded

	// The embedded engine (DOWNLOADER=embedded), read whatever the
	// downloader. TORRENT_BIND and TORRENT_DNS are settings (settings.go):
	// with the embedded engine a bind needs its DNS (ErrBindNeedsDNS).
	DownloadDir           string // DOWNLOAD_DIR: absolute; required with the embedded engine
	TorrentStateDir       string // TORRENT_STATE_DIR: empty means DATA_DIR/torrent
	TorrentBind           string // TORRENT_BIND, a setting: an IPv4 address or an interface; empty means none
	TorrentDNS            string // TORRENT_DNS, a setting: host:port, or an IP address for port 53
	TorrentPort           int    // TORRENT_PORT: 0 means any
	TorrentUPnP           bool   // TORRENT_UPNP
	TorrentUTP            bool   // TORRENT_UTP
	TorrentEncryption     string // TORRENT_ENCRYPTION: EncryptionPrefer, EncryptionPlainFirst or EncryptionRequire
	TorrentDownloadLimit  int64  // TORRENT_DOWNLOAD_KIB, in bytes per second; 0 means none
	TorrentUploadLimit    int64  // TORRENT_UPLOAD_KIB, in bytes per second; 0 means none
	TorrentMaxConnsPerOne int    // TORRENT_MAX_CONNS_PER_TORRENT: from 1 up
	TorrentSeedConns      int    // TORRENT_SEED_CONNS: per torrent seeding, from 1 up
	TorrentMaxConns       int    // TORRENT_MAX_CONNS: all torrents together, seeds at most half; 0 means no global cap
	TorrentMaxActive      int    // TORRENT_MAX_ACTIVE, a setting: downloads at once, the others queued; 0 means no queue

	// Seeding of the embedded engine (phase 2, session 4), settings.
	SeedRatioMin float64 // SEED_RATIO_MIN: from 1 up
	SeedRatioMax float64 // SEED_RATIO_MAX: 0 means no maximum, otherwise above SeedRatioMin

	// Automatic upgrades of the library items under 1080p (D48), settings.
	AutoUpgrade        bool // AUTO_UPGRADE: off (the default) or on
	AutoUpgradeMinFree int  // AUTO_UPGRADE_MIN_FREE_GB: free space kept after the new release; 0 means no guard
	// MAX_RESOLUTION_MOVIES and MAX_RESOLUTION_TV: 2160 (the default) or 1080,
	// the most taken by itself (message 593). envMaxMovies and envMaxTV are
	// those of the environment, whatever the database has (MaxResolution).
	MaxResolutionMovies, MaxResolutionTV int
	// RELEASE_CHOICE: the person chooses the releases of the new titles.
	// envByHand is the one of the environment (ReleaseByHand).
	ChooseByHand, envByHand bool
	envMaxMovies, envMaxTV  int
	// PLAYER_SPACE_GIB: the disk of the pieces of the player, in GiB.
	PlayerSpace float64
	// MAX_BITRATE (message 644): the size limits of the scoring profile, moved.
	// envBitrate is that of the environment (BitrateWith).
	MaxBitrate, envBitrate Bitrate
	AutoUpgradeInterval    int // AUTO_UPGRADE_INTERVAL_HOURS: from 24 up, hours between the searches of an item

	// Region and language of the showcase (settings): the country of the
	// streaming offers and of the release dates, and the original language
	// of the "Film italiani"/"Serie italiane" rows and of the filter of
	// Esplora (empty: no such rows, no such filter).
	TMDBRegion       string // TMDB_REGION: two letters, IT by default
	DiscoverLanguage string // DISCOVER_LANGUAGE: it by default; empty means no filter

	UITheme string // UI_THEME, setting: one of Themes; in force at once (ThemeWith)

	// The player in the browser, settings: read at the start.
	Player      bool   // PLAYER: on (the default) or off
	FFmpegPath  string // FFMPEG_PATH: the program or its folder; empty means look for it
	FFprobePath string // FFPROBE_PATH: the same

	QBTURL      string
	QBTUser     string
	QBTPass     string
	QBTCategory string
	QBTSavePath string

	// IndexerMode is INDEXERS (INDEXER, its old name, when it is missing):
	// "prowlarr" (default), "embedded" (the indexers of the engine of
	// definitions) or "both" (the two together, M7).
	IndexerMode string
	// Warnings are what Load accepted but serve says at the start, in
	// Italian (an old name of a variable).
	Warnings         []string
	ProwlarrURL      string
	ProwlarrAPIKey   string
	ProwlarrIndexers []int         // empty means every enabled torrent indexer
	IndexerTimeout   time.Duration // each request to an indexer
	SearchTimeout    time.Duration // a whole search on all indexers
	// FlareSolverrURL is FLARESOLVERR_URL, setting: "" is no solver. It is the
	// one of the start; who uses it asks SolverURL, which is in force at once.
	FlareSolverrURL string
	envSolver       string // the one of the environment, once WithSettings replaced it
	envSolverKept   bool
	// IndexerCatalogURL is the source of the catalog of definitions
	// (INDEXER_CATALOG_URL): {url}/11 is the list, {url}/11/package.zip the files.
	IndexerCatalogURL     string
	IndexerCatalogTimeout time.Duration // INDEXER_CATALOG_TIMEOUT: a whole download of the catalog
	MagnetTrackers        []string      // MAGNET_TRACKERS: trackers added to the magnets an indexer definition builds from an info hash

	ListenAddr   string
	AllowedHosts []string // ALLOWED_HOSTS: names (host or host:port) the server answers at, besides its IPs, localhost and the machine name
	DataDir      string
	UIDevDir     string // development: read templates and static files of the web interface from this folder (internal/web)
	MoviesDir    string
	TVDir        string
	BackupDir    string // BACKUP_DIR: the folder of the copies, "" for none
	MinScore     int
	MinSeeders   int
	AllowSD      bool   // SD and unknown resolutions as a last resort
	AllowRemux   bool   // Remux releases, up to MaxRemuxGB
	MaxRemuxGB   int    // 0 = no limit
	AllowNoYear  string // movies without a year in the name: NoYearFalse, NoYearExact or NoYearTrue
	ScoringFile  string // empty means the built-in scoring profile
	LogLevel     slog.Level

	MovieFormat   string // MOVIE_FORMAT; empty means library.DefaultMovieFormat
	EpisodeFormat string // EPISODE_FORMAT; empty means library.DefaultEpisodeFormat

	StallAfter      time.Duration // STALL_HOURS: no progress for this long makes a stalled torrent blocked
	MonitorInterval time.Duration // MONITOR_INTERVAL: how often the downloads are checked
	MonitorActive   time.Duration // MONITOR_ACTIVE_SECONDS: how often while a download is in progress; 0 = as MonitorInterval

	GrabPrefer string // GRAB_PREFER: GrabMagnet or GrabTorrent, the link tried first

	// Scheduler: automatic searches for followed shows and for requests
	// with no release. Durations are counted from the release date of the
	// episode or movie.
	Scheduler          bool          // SCHEDULER: false = no automatic searches
	FollowDelay        time.Duration // FOLLOW_DELAY_HOURS: wait after the release date before the first search
	RetryFast          time.Duration // RETRY_FAST_HOURS: interval between searches in the first days
	RetryFastFor       time.Duration // RETRY_FAST_DAYS: how long the fast interval lasts
	RetryDailyFor      time.Duration // RETRY_DAILY_DAYS: until then once a day, then once a week
	RetryGiveUp        time.Duration // RETRY_GIVE_UP_DAYS: episodes; 0 = never
	RetryGiveUpMovie   time.Duration // RETRY_GIVE_UP_DAYS_MOVIE: movies; 0 = never
	SearchPause        time.Duration // SEARCH_PAUSE: between two automatic searches
	SearchRetry        time.Duration // SEARCH_RETRY_MINUTES: wait after a search that could not be done
	SearchMaxPerTick   int           // SEARCH_MAX_PER_TICK: automatic searches in one round
	MetadataRefresh    time.Duration // METADATA_REFRESH_HOURS: TMDB update of followed shows
	RefreshStalledEach time.Duration // REFRESH_STALLED_HOURS: new search for a blocked download, at most this often
	SendMaxAge         time.Duration // RETRY_SEND_MAX_AGE_HOURS: a send that failed is retried from the saved search while it is younger than this
}

// Values of DOWNLOADER.
const (
	DownloaderQBittorrent = "qbittorrent"
	DownloaderEmbedded    = "embedded"
)

// Values of TORRENT_ENCRYPTION: how the embedded engine talks to the peers.
const (
	EncryptionPrefer     = "prefer"      // the library's default: obfuscated first, plain accepted
	EncryptionPlainFirst = "plain-first" // plain first, obfuscated accepted
	EncryptionRequire    = "require"     // obfuscated only, the data in RC4
)

// Values of GRAB_PREFER.
const (
	GrabMagnet  = "magnet"
	GrabTorrent = "torrent"
)

// Values of ALLOW_NO_YEAR: what to do with a movie release whose name has
// no year.
const (
	NoYearFalse = "false" // reject it
	NoYearExact = "exact" // accept it only with an exact title, no episode tags and a plausible size
	NoYearTrue  = "true"  // accept it
)

const day = 24 * time.Hour

const (
	defaultQBTURL = "http://127.0.0.1:8080"
	// defaultQBTCategory is the name the app had before it was Eminenza. It is
	// a name inside qBittorrent, where the torrents already sent are: changing it
	// would detach them, so it stays (see NOTES.md, M8).
	defaultQBTCategory = "eminenza"
	defaultListenAddr  = ":8787"
	// DefaultDataDir is DATA_DIR of Load; the program looks for the folder first
	// (app.Environment).
	DefaultDataDir = "./data"
)

// Load reads the configuration through getenv (usually os.Getenv), applies
// defaults and validates the result. All validation errors are reported together.
// It is the environment alone: the program reads the values of the database
// over it (LoadEnv, then WithSettings and Check).
func Load(getenv func(string) string) (Config, error) { return load(getenv, false, true) }

// LoadEnv is Load without what Check checks: for who then reads the values of
// the database (WithSettings), which may have the folder of the downloads or
// another downloader. fresh gives the defaults of a new installation: the
// embedded engine and the embedded indexers.
func LoadEnv(getenv func(string) string, fresh bool) (Config, error) {
	return load(getenv, fresh, false)
}

func load(getenv func(string) string, fresh, whole bool) (Config, error) {
	downloader, indexers := DownloaderQBittorrent, "prowlarr"
	if fresh {
		downloader, indexers = DownloaderEmbedded, "embedded"
	}
	get := func(key, def string) string {
		if v := strings.TrimSpace(getenv(key)); v != "" {
			return v
		}
		return def
	}

	cfg := Config{
		TMDBReadToken:     get("TMDB_READ_TOKEN", ""),
		QBTURL:            strings.TrimRight(get("QBT_URL", defaultQBTURL), "/"),
		QBTUser:           get("QBT_USER", ""),
		QBTPass:           getenv("QBT_PASS"), // passwords may legitimately contain spaces
		QBTCategory:       get("QBT_CATEGORY", defaultQBTCategory),
		QBTSavePath:       get("QBT_SAVE_PATH", ""),
		ProwlarrURL:       strings.TrimRight(get("PROWLARR_URL", ""), "/"),
		ProwlarrAPIKey:    get("PROWLARR_API_KEY", ""),
		IndexerCatalogURL: strings.TrimRight(get("INDEXER_CATALOG_URL", DefaultIndexerCatalogURL), "/"),
		ListenAddr:        get("LISTEN_ADDR", defaultListenAddr),
		DataDir:           get("DATA_DIR", DefaultDataDir),
		UIDevDir:          get("UI_DEV_DIR", ""),
		MoviesDir:         get("MOVIES_DIR", ""),
		TVDir:             get("TV_DIR", ""),
		BackupDir:         get("BACKUP_DIR", ""),
		ScoringFile:       get("SCORING_FILE", ""),
		MovieFormat:       get("MOVIE_FORMAT", ""),
		EpisodeFormat:     get("EPISODE_FORMAT", ""),
		DownloadDir:       get("DOWNLOAD_DIR", ""),
	}
	cfg.TorrentStateDir = get("TORRENT_STATE_DIR", filepath.Join(cfg.DataDir, "torrent"))

	var errs []error

	if err := checkURL(cfg.QBTURL); err != nil {
		errs = append(errs, fmt.Errorf("QBT_URL: %w", err))
	}
	if cfg.ProwlarrURL != "" {
		if err := checkURL(cfg.ProwlarrURL); err != nil {
			errs = append(errs, fmt.Errorf("PROWLARR_URL: %w", err))
		}
	}
	// INDEXERS, or INDEXER (its old name) when it is missing.
	mode, old := strings.ToLower(get("INDEXERS", "")), strings.ToLower(get("INDEXER", ""))
	switch {
	case mode != "" && old != "" && mode != old:
		errs = append(errs, fmt.Errorf("INDEXERS %q and INDEXER %q: INDEXER is the old name of INDEXERS, keep only INDEXERS", mode, old))
	case mode == "" && old != "":
		mode = old
		cfg.Warnings = append(cfg.Warnings, "INDEXER è il nome vecchio: usa INDEXERS")
	case mode == "":
		mode = indexers
	}
	cfg.IndexerMode = mode
	switch cfg.IndexerMode {
	case "prowlarr", "embedded", "both":
	default:
		errs = append(errs, fmt.Errorf("INDEXERS: %q, want prowlarr, embedded or both", cfg.IndexerMode))
	}
	if err := checkURL(cfg.IndexerCatalogURL); err != nil {
		errs = append(errs, fmt.Errorf("INDEXER_CATALOG_URL: %w", err))
	}
	if (cfg.QBTUser == "") != (cfg.QBTPass == "") {
		errs = append(errs, errors.New("QBT_USER and QBT_PASS must be both set or both empty"))
	}

	if hosts, err := parseHosts(get("ALLOWED_HOSTS", "")); err != nil {
		errs = append(errs, fmt.Errorf("ALLOWED_HOSTS: %w", err))
	} else {
		cfg.AllowedHosts = hosts
	}

	if ids, err := parseIDs(get("PROWLARR_INDEXERS", "")); err != nil {
		errs = append(errs, fmt.Errorf("PROWLARR_INDEXERS: %w", err))
	} else {
		cfg.ProwlarrIndexers = ids
	}

	if trs, err := parseTrackers(get("MAGNET_TRACKERS", "")); err != nil {
		errs = append(errs, fmt.Errorf("MAGNET_TRACKERS: %w", err))
	} else {
		cfg.MagnetTrackers = trs
	}

	cfg.IndexerTimeout = positive(get("INDEXER_TIMEOUT", "60"), "INDEXER_TIMEOUT", time.Second, "seconds", &errs)
	cfg.IndexerCatalogTimeout = positive(get("INDEXER_CATALOG_TIMEOUT", "120"), "INDEXER_CATALOG_TIMEOUT", time.Second, "seconds", &errs)
	cfg.SearchTimeout = positive(get("SEARCH_TIMEOUT", "180"), "SEARCH_TIMEOUT", time.Second, "seconds", &errs)
	cfg.StallAfter = positive(get("STALL_HOURS", "6"), "STALL_HOURS", time.Hour, "hours", &errs)
	cfg.MonitorInterval = positive(get("MONITOR_INTERVAL", "5"), "MONITOR_INTERVAL", time.Minute, "minutes", &errs)
	cfg.MonitorActive = nonNegative(get("MONITOR_ACTIVE_SECONDS", "15"), "MONITOR_ACTIVE_SECONDS", time.Second, "seconds", &errs)
	cfg.Scheduler = boolean(get("SCHEDULER", "true"), "SCHEDULER", &errs)
	cfg.FollowDelay = nonNegative(get("FOLLOW_DELAY_HOURS", "12"), "FOLLOW_DELAY_HOURS", time.Hour, "hours", &errs)
	cfg.RetryFast = positive(get("RETRY_FAST_HOURS", "6"), "RETRY_FAST_HOURS", time.Hour, "hours", &errs)
	cfg.RetryFastFor = positive(get("RETRY_FAST_DAYS", "3"), "RETRY_FAST_DAYS", day, "days", &errs)
	cfg.RetryDailyFor = positive(get("RETRY_DAILY_DAYS", "14"), "RETRY_DAILY_DAYS", day, "days", &errs)
	cfg.RetryGiveUp = nonNegative(get("RETRY_GIVE_UP_DAYS", "90"), "RETRY_GIVE_UP_DAYS", day, "days", &errs)
	cfg.RetryGiveUpMovie = nonNegative(get("RETRY_GIVE_UP_DAYS_MOVIE", "180"), "RETRY_GIVE_UP_DAYS_MOVIE", day, "days", &errs)
	cfg.SearchPause = nonNegative(get("SEARCH_PAUSE", "30"), "SEARCH_PAUSE", time.Second, "seconds", &errs)
	cfg.SearchRetry = positive(get("SEARCH_RETRY_MINUTES", "30"), "SEARCH_RETRY_MINUTES", time.Minute, "minutes", &errs)
	cfg.MetadataRefresh = positive(get("METADATA_REFRESH_HOURS", "24"), "METADATA_REFRESH_HOURS", time.Hour, "hours", &errs)
	cfg.RefreshStalledEach = positive(get("REFRESH_STALLED_HOURS", "24"), "REFRESH_STALLED_HOURS", time.Hour, "hours", &errs)
	cfg.SendMaxAge = nonNegative(get("RETRY_SEND_MAX_AGE_HOURS", "6"), "RETRY_SEND_MAX_AGE_HOURS", time.Hour, "hours", &errs)
	perTick := get("SEARCH_MAX_PER_TICK", "3")
	if n, err := strconv.Atoi(perTick); err != nil || n <= 0 {
		errs = append(errs, fmt.Errorf("SEARCH_MAX_PER_TICK: not a positive integer: %q", perTick))
	} else {
		cfg.SearchMaxPerTick = n
	}
	if cfg.RetryFastFor > cfg.RetryDailyFor {
		errs = append(errs, fmt.Errorf("RETRY_FAST_DAYS (%d) must not exceed RETRY_DAILY_DAYS (%d)", cfg.RetryFastFor/day, cfg.RetryDailyFor/day))
	}
	for key, giveUp := range map[string]time.Duration{"RETRY_GIVE_UP_DAYS": cfg.RetryGiveUp, "RETRY_GIVE_UP_DAYS_MOVIE": cfg.RetryGiveUpMovie} {
		if giveUp != 0 && giveUp < cfg.RetryDailyFor {
			errs = append(errs, fmt.Errorf("%s (%d) must be 0 or at least RETRY_DAILY_DAYS (%d)", key, giveUp/day, cfg.RetryDailyFor/day))
		}
	}
	minSeeders := get("MIN_SEEDERS", "0")
	if n, err := strconv.Atoi(minSeeders); err != nil || n < 0 {
		errs = append(errs, fmt.Errorf("MIN_SEEDERS: not a non-negative integer: %q", minSeeders))
	} else {
		cfg.MinSeeders = n
	}
	cfg.AllowSD = boolean(get("ALLOW_SD", "true"), "ALLOW_SD", &errs)
	cfg.AllowRemux = boolean(get("ALLOW_REMUX", "false"), "ALLOW_REMUX", &errs)
	switch v := strings.ToLower(get("ALLOW_NO_YEAR", NoYearExact)); v {
	case NoYearFalse, NoYearExact, NoYearTrue:
		cfg.AllowNoYear = v
	default:
		errs = append(errs, fmt.Errorf("ALLOW_NO_YEAR: %q is not false, exact or true", v))
	}
	switch v := strings.ToLower(get("DOWNLOADER", downloader)); v {
	case DownloaderQBittorrent, DownloaderEmbedded:
		cfg.Downloader = v
	default:
		errs = append(errs, fmt.Errorf("DOWNLOADER: %q is not qbittorrent or embedded", v))
	}
	if whole && cfg.Downloader == DownloaderEmbedded && cfg.DownloadDir == "" {
		errs = append(errs, errNoDownloadDir)
	}
	if whole || get("DOWNLOADER", "") != "" { // otherwise the database may say another one
		if err := cfg.checkMonitorActive(); err != nil {
			errs = append(errs, err)
		}
	}
	if cfg.DownloadDir != "" && !filepath.IsAbs(cfg.DownloadDir) {
		errs = append(errs, fmt.Errorf("DOWNLOAD_DIR: not an absolute path: %q", cfg.DownloadDir))
	}
	settingErrs := len(errs)
	for _, k := range SettingKeys {
		if k == SolverKey {
			// A user and a password have always been taken from the environment.
			u, err := solverURL(get(k, ""), true)
			if err != nil {
				errs = append(errs, err)
			}
			cfg.FlareSolverrURL = u
			continue
		}
		setting(&cfg, k, get(k, settingDefaults[k]), &errs)
	}
	cfg.envByHand = cfg.ChooseByHand
	cfg.envMaxMovies, cfg.envMaxTV = cfg.MaxResolutionMovies, cfg.MaxResolutionTV
	cfg.envBitrate = cfg.MaxBitrate
	if len(errs) == settingErrs {
		checkSettings(cfg, &errs)
	}
	switch v := strings.ToLower(get("GRAB_PREFER", GrabMagnet)); v {
	case GrabMagnet, GrabTorrent:
		cfg.GrabPrefer = v
	default:
		errs = append(errs, fmt.Errorf("GRAB_PREFER: %q is not magnet or torrent", v))
	}
	maxRemux := get("MAX_REMUX_GB", "50")
	if n, err := strconv.Atoi(maxRemux); err != nil || n < 0 {
		errs = append(errs, fmt.Errorf("MAX_REMUX_GB: not a non-negative integer: %q", maxRemux))
	} else {
		cfg.MaxRemuxGB = n
	}

	minScore := get("MIN_SCORE", "1")
	if n, err := strconv.Atoi(minScore); err != nil {
		errs = append(errs, fmt.Errorf("MIN_SCORE: not an integer: %q", minScore))
	} else {
		cfg.MinScore = n
	}

	if _, err := library.ParseNaming(cfg.MovieFormat, cfg.EpisodeFormat); err != nil {
		errs = append(errs, err)
	}
	for key, dir := range map[string]string{"MOVIES_DIR": cfg.MoviesDir, "TV_DIR": cfg.TVDir, "BACKUP_DIR": cfg.BackupDir} {
		if dir != "" && !filepath.IsAbs(dir) {
			errs = append(errs, fmt.Errorf("%s: not an absolute path: %q", key, dir))
		}
	}

	level, err := parseLevel(get("LOG_LEVEL", "info"))
	if err != nil {
		errs = append(errs, fmt.Errorf("LOG_LEVEL: %w", err))
	}
	cfg.LogLevel = level

	if err := errors.Join(errs...); err != nil {
		return Config{}, fmt.Errorf("invalid configuration: %w", err)
	}
	return cfg, nil
}

func checkURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("parse %q: %w", raw, err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return fmt.Errorf("%q: scheme must be http or https", raw)
	}
	if u.Host == "" {
		return fmt.Errorf("%q: missing host", raw)
	}
	return nil
}

// boolean parses a boolean, appending an error for key to errs when it is not one.
func boolean(v, key string, errs *[]error) bool {
	b, err := strconv.ParseBool(v)
	if err != nil {
		*errs = append(*errs, fmt.Errorf("%s: not a boolean: %q", key, v))
	}
	return b
}

// positive parses a positive whole number of units, appending an error for
// key to errs when it is not one.
// minMonitorActive is the shortest MONITOR_ACTIVE_SECONDS: 5 seconds with
// qBittorrent, asked over the network at every check; 1 with the embedded
// engine, read in the process.
func minMonitorActive(downloader string) time.Duration {
	if downloader == DownloaderEmbedded {
		return time.Second
	}
	return 5 * time.Second
}

func positive(v, key string, unit time.Duration, units string, errs *[]error) time.Duration {
	n, err := strconv.Atoi(v)
	if err != nil || n <= 0 {
		*errs = append(*errs, fmt.Errorf("%s: not a positive number of %s: %q", key, units, v))
		return 0
	}
	return time.Duration(n) * unit
}

// nonNegative is like positive but accepts 0.
func nonNegative(v, key string, unit time.Duration, units string, errs *[]error) time.Duration {
	n, err := strconv.Atoi(v)
	if err != nil || n < 0 {
		*errs = append(*errs, fmt.Errorf("%s: not a non-negative number of %s: %q", key, units, v))
		return 0
	}
	return time.Duration(n) * unit
}

// kib parses a non-negative number of KiB per second into bytes per second,
// appending an error for key to errs when it is not one.
func kib(v, key string, errs *[]error) int64 {
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil || n < 0 || n > 1<<40 {
		*errs = append(*errs, fmt.Errorf("%s: not a non-negative number of KiB/s: %q", key, v))
		return 0
	}
	return n * 1024
}

// parseIDs parses a comma-separated list of positive integers.
func parseIDs(s string) ([]int, error) {
	var ids []int
	for _, f := range strings.Split(s, ",") {
		if f = strings.TrimSpace(f); f == "" {
			continue
		}
		n, err := strconv.Atoi(f)
		if err != nil || n <= 0 {
			return nil, fmt.Errorf("not a positive integer: %q", f)
		}
		ids = append(ids, n)
	}
	return ids, nil
}

// DefaultIndexerCatalogURL is the source of the catalog of definitions,
// the one of Prowlarr (catalog.DefaultURL).
const DefaultIndexerCatalogURL = "https://indexers.prowlarr.com/master"

// DefaultMagnetTrackers are the trackers of MAGNET_TRACKERS when it is
// empty: the list Prowlarr adds to the magnets it builds from an info hash,
// in its order. Read on 2026-12-18 from the field Trackers of
// src/NzbDrone.Core/Indexers/MagnetLinkBuilder.cs, branch develop of
// Prowlarr/Prowlarr. They are public servers that put peers in touch, not sites
// where anything is searched for; MAGNET_TRACKERS changes them or turns them off.
var DefaultMagnetTrackers = []string{
	"http://tracker.opentrackr.org:1337/announce",
	"udp://tracker.auctor.tv:6969/announce",
	"udp://opentracker.i2p.rocks:6969/announce",
	"https://opentracker.i2p.rocks:443/announce",
	"udp://open.demonii.com:1337/announce",
	"udp://tracker.openbittorrent.com:6969/announce",
	"http://tracker.openbittorrent.com:80/announce",
	"udp://open.stealth.si:80/announce",
	"udp://tracker.torrent.eu.org:451/announce",
	"udp://tracker.moeking.me:6969/announce",
	"udp://explodie.org:6969/announce",
	"udp://exodus.desync.com:6969/announce",
	"udp://uploads.gamecoast.net:6969/announce",
	"udp://tracker1.bt.moack.co.kr:80/announce",
	"udp://tracker.tiny-vps.com:6969/announce",
	"udp://tracker.theoks.net:6969/announce",
	"udp://tracker.skyts.net:6969/announce",
	"udp://tracker-udp.gbitt.info:80/announce",
	"udp://open.tracker.ink:6969/announce",
	"udp://movies.zsw.ca:6969/announce",
}

// parseTrackers parses MAGNET_TRACKERS: tracker addresses separated by
// commas (udp, http, https, ws or wss, with a host); empty gives
// DefaultMagnetTrackers, "none" no tracker.
func parseTrackers(s string) ([]string, error) {
	switch strings.TrimSpace(s) {
	case "":
		return slices.Clone(DefaultMagnetTrackers), nil
	case "none":
		return nil, nil
	}
	var out []string
	for _, f := range strings.Split(s, ",") {
		if f = strings.TrimSpace(f); f == "" {
			continue
		}
		u, err := url.Parse(f)
		if err != nil || u.Host == "" || !slices.Contains([]string{"udp", "http", "https", "ws", "wss"}, u.Scheme) {
			return nil, fmt.Errorf("not a tracker address: %q", f)
		}
		out = append(out, f)
	}
	return out, nil
}

// parseHosts parses a comma-separated list of host names or addresses, each
// with an optional port, lowercased. A scheme, a path or a wildcard is an
// error: these are the names the server answers at, compared as they are.
func parseHosts(s string) ([]string, error) {
	var hosts []string
	for _, f := range strings.Split(s, ",") {
		if f = strings.ToLower(strings.TrimSpace(f)); f == "" {
			continue
		}
		host, port := f, ""
		if h, p, err := net.SplitHostPort(f); err == nil {
			host, port = h, p
		} else if strings.HasPrefix(f, "[") || strings.Count(f, ":") == 1 {
			return nil, fmt.Errorf("not a host or host:port: %q", f)
		}
		if port != "" {
			if n, err := strconv.Atoi(port); err != nil || n < 1 || n > 65535 {
				return nil, fmt.Errorf("not a port: %q", f)
			}
		}
		if net.ParseIP(host) == nil && !validName(host) {
			return nil, fmt.Errorf("not a host name or address: %q", f)
		}
		hosts = append(hosts, f)
	}
	return hosts, nil
}

// validName reports whether s is a host name: letters, digits, hyphens and
// dots, no empty label.
func validName(s string) bool {
	s = strings.TrimSuffix(s, ".")
	if s == "" {
		return false
	}
	for _, label := range strings.Split(s, ".") {
		if label == "" {
			return false
		}
		for _, c := range label {
			if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
				return false
			}
		}
	}
	return true
}

func parseLevel(s string) (slog.Level, error) {
	switch strings.ToLower(s) {
	case "debug":
		return slog.LevelDebug, nil
	case "info":
		return slog.LevelInfo, nil
	case "warn", "warning":
		return slog.LevelWarn, nil
	case "error":
		return slog.LevelError, nil
	}
	return slog.LevelInfo, fmt.Errorf("unknown level %q (use debug, info, warn or error)", s)
}

// QBTAuth reports whether qBittorrent credentials are configured.
func (c Config) QBTAuth() bool { return c.QBTUser != "" }

// secret describes a secret value without revealing it.
func secret(v string) string {
	if v == "" {
		return "(unset)"
	}
	return "(set)"
}

// LogValue implements slog.LogValuer with secrets masked.
func (c Config) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("tmdb_read_token", secret(c.TMDBReadToken)),
		slog.String("downloader", c.Downloader),
		slog.String("download_dir", c.DownloadDir),
		slog.String("torrent_state_dir", c.TorrentStateDir),
		slog.String("torrent_bind", c.TorrentBind),
		slog.String("torrent_dns", c.TorrentDNS),
		slog.Int("torrent_port", c.TorrentPort),
		slog.Bool("torrent_upnp", c.TorrentUPnP),
		slog.Bool("torrent_utp", c.TorrentUTP),
		slog.String("torrent_encryption", c.TorrentEncryption),
		slog.Int64("torrent_download_limit", c.TorrentDownloadLimit),
		slog.Int64("torrent_upload_limit", c.TorrentUploadLimit),
		slog.Int("torrent_max_conns_per_torrent", c.TorrentMaxConnsPerOne),
		slog.Int("torrent_seed_conns", c.TorrentSeedConns),
		slog.Int("torrent_max_conns", c.TorrentMaxConns),
		slog.Int("torrent_max_active", c.TorrentMaxActive),
		slog.Float64("seed_ratio_min", c.SeedRatioMin),
		slog.Float64("seed_ratio_max", c.SeedRatioMax),
		slog.Bool("auto_upgrade", c.AutoUpgrade),
		slog.Int("auto_upgrade_min_free_gb", c.AutoUpgradeMinFree),
		slog.Int("auto_upgrade_interval_hours", c.AutoUpgradeInterval),
		slog.String("tmdb_region", c.TMDBRegion),
		slog.String("discover_language", c.DiscoverLanguage),
		slog.String("ui_theme", c.UITheme),
		slog.Bool("player", c.Player),
		slog.String("ffmpeg_path", c.FFmpegPath),
		slog.String("ffprobe_path", c.FFprobePath),
		slog.String("qbt_url", c.QBTURL),
		slog.String("qbt_user", c.QBTUser),
		slog.String("qbt_pass", secret(c.QBTPass)),
		slog.String("qbt_category", c.QBTCategory),
		slog.String("qbt_save_path", c.QBTSavePath),
		slog.String("indexers", c.IndexerMode),
		slog.String("prowlarr_url", c.ProwlarrURL),
		slog.String("prowlarr_api_key", secret(c.ProwlarrAPIKey)),
		slog.Any("prowlarr_indexers", indexersValue(c.ProwlarrIndexers)),
		slog.Duration("indexer_timeout", c.IndexerTimeout),
		slog.Duration("search_timeout", c.SearchTimeout),
		slog.String("flaresolverr_url", withoutUser(c.FlareSolverrURL)),
		slog.String("indexer_catalog_url", c.IndexerCatalogURL),
		slog.Duration("indexer_catalog_timeout", c.IndexerCatalogTimeout),
		slog.String("listen_addr", c.ListenAddr),
		slog.String("allowed_hosts", strings.Join(c.AllowedHosts, ",")),
		slog.String("data_dir", c.DataDir),
		slog.String("ui_dev_dir", c.UIDevDir),
		slog.String("movies_dir", c.MoviesDir),
		slog.String("tv_dir", c.TVDir),
		slog.String("backup_dir", c.BackupDir),
		slog.Int("min_score", c.MinScore),
		slog.Int("min_seeders", c.MinSeeders),
		slog.Bool("allow_sd", c.AllowSD),
		slog.Bool("allow_remux", c.AllowRemux),
		slog.Int("max_remux_gb", c.MaxRemuxGB),
		slog.String("allow_no_year", c.AllowNoYear),
		slog.String("scoring_file", orDefault(c.ScoringFile, "(built-in)")),
		slog.String("log_level", c.LogLevel.String()),
		slog.String("movie_format", orDefault(c.MovieFormat, "(default)")),
		slog.String("episode_format", orDefault(c.EpisodeFormat, "(default)")),
		slog.Duration("stall_after", c.StallAfter),
		slog.Duration("monitor_interval", c.MonitorInterval),
		slog.Duration("monitor_active", c.MonitorActive),
		slog.String("grab_prefer", c.GrabPrefer),
		slog.Bool("scheduler", c.Scheduler),
		slog.Duration("follow_delay", c.FollowDelay),
		slog.Duration("retry_fast", c.RetryFast),
		slog.Duration("retry_fast_for", c.RetryFastFor),
		slog.Duration("retry_daily_for", c.RetryDailyFor),
		slog.Duration("retry_give_up", c.RetryGiveUp),
		slog.Duration("retry_give_up_movie", c.RetryGiveUpMovie),
		slog.Duration("search_pause", c.SearchPause),
		slog.Duration("search_retry", c.SearchRetry),
		slog.Int("search_max_per_tick", c.SearchMaxPerTick),
		slog.Duration("metadata_refresh", c.MetadataRefresh),
		slog.Duration("refresh_stalled_each", c.RefreshStalledEach),
		slog.Duration("send_max_age", c.SendMaxAge),
	)
}

func indexersValue(ids []int) string {
	if len(ids) == 0 {
		return "all"
	}
	parts := make([]string, len(ids))
	for i, id := range ids {
		parts[i] = strconv.Itoa(id)
	}
	return strings.Join(parts, ",")
}

func orDefault(v, def string) string {
	if v == "" {
		return def
	}
	return v
}

// String implements fmt.Stringer with secrets masked.
func (c Config) String() string {
	var b strings.Builder
	b.WriteString("Config{")
	for i, a := range c.LogValue().Group() {
		if i > 0 {
			b.WriteString(" ")
		}
		fmt.Fprintf(&b, "%s=%s", a.Key, a.Value)
	}
	b.WriteString("}")
	return b.String()
}

// GoString implements fmt.GoStringer so that %#v does not leak secrets either.
func (c Config) GoString() string { return c.String() }

// Keys are the names of the environment variables of the configuration: the
// ones Load reads, so the list cannot fall behind it.
func Keys() []string {
	seen := map[string]bool{}
	Load(func(k string) string {
		seen[k] = true
		return ""
	})
	return slices.Sorted(maps.Keys(seen))
}
