package config

import (
	"errors"
	"fmt"
	"maps"
	"math"
	"net"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
)

// The settings are the values of the configuration the person may change
// from the app (eminenza settings; later the Settings page): kept in the
// database, they win over the environment, which gives their defaults. The
// server reads them when it starts. They are parsed and checked here, the
// same way from the environment (Load) and from the database (WithSettings).

// SettingKeys are the names of the settings, as in the environment.
var SettingKeys = []string{"TORRENT_DOWNLOAD_KIB", "TORRENT_UPLOAD_KIB", "TORRENT_ENCRYPTION", "TORRENT_BIND", "TORRENT_DNS", "TORRENT_PORT", "TORRENT_UPNP", "TORRENT_UTP", "TORRENT_MAX_CONNS", "TORRENT_MAX_CONNS_PER_TORRENT", "TORRENT_SEED_CONNS", "TORRENT_MAX_ACTIVE", "SEED_RATIO_MIN", "SEED_RATIO_MAX", "MAX_RESOLUTION_MOVIES", "MAX_RESOLUTION_TV", "MAX_BITRATE", ReleaseChoiceKey, "AUTO_UPGRADE", "AUTO_UPGRADE_MIN_FREE_GB", "AUTO_UPGRADE_INTERVAL_HOURS", "TMDB_REGION", "DISCOVER_LANGUAGE", "PLAYER", "PLAYER_SPACE_GIB", "FFMPEG_PATH", "FFPROBE_PATH", "UI_THEME", SolverKey}

// settingDefaults are the values of the settings with nothing in the
// environment nor in the database.
var settingDefaults = map[string]string{
	"TORRENT_DOWNLOAD_KIB": "0",
	"TORRENT_UPLOAD_KIB":   "0",
	"TORRENT_ENCRYPTION":   EncryptionPrefer,
	"TORRENT_BIND":         "",
	"TORRENT_DNS":          "",
	"TORRENT_PORT":         "0",
	"TORRENT_UPNP":         "false",
	"TORRENT_UTP":          "false",
	"TORRENT_MAX_CONNS":    "400",
	"TORRENT_SEED_CONNS":   "10",
	"TORRENT_MAX_ACTIVE":   "0",
	"SEED_RATIO_MIN":       "1",
	"SEED_RATIO_MAX":       "0",

	"TORRENT_MAX_CONNS_PER_TORRENT": "80",

	"AUTO_UPGRADE":                "off",
	"AUTO_UPGRADE_MIN_FREE_GB":    "20",
	"AUTO_UPGRADE_INTERVAL_HOURS": "168",
	"MAX_RESOLUTION_MOVIES":       "2160p",
	"MAX_RESOLUTION_TV":           "2160p",
	ReleaseChoiceKey:              ChoiceAuto,
	"MAX_BITRATE":                 "", // the limits of the scoring profile

	"TMDB_REGION":       "IT",
	"DISCOVER_LANGUAGE": "it",

	"PLAYER":           "on",
	"PLAYER_SPACE_GIB": "4",
	"FFMPEG_PATH":      "",
	"FFPROBE_PATH":     "",

	"UI_THEME": DefaultTheme,
	SolverKey:  "",
}

// SettingDefault is the value of a setting with nothing in the environment
// nor in the database, written as in the environment.
func SettingDefault(key string) string { return settingDefaults[key] }

// IsSetting reports whether key is the name of a setting.
func IsSetting(key string) bool { return slices.Contains(SettingKeys, key) }

// MaxTorrentConns is the most each of the three limits of the connections can
// be: the library makes room for all of them at once, for every torrent, and
// with a number without a limit the process died at every start.
const MaxTorrentConns = 10000

// setting parses the value of a setting into cfg, appending an error for
// key to errs when it is not one.
func setting(cfg *Config, key, v string, errs *[]error) {
	switch key {
	case "TORRENT_DOWNLOAD_KIB":
		cfg.TorrentDownloadLimit = kib(v, key, errs)
	case "TORRENT_UPLOAD_KIB":
		cfg.TorrentUploadLimit = kib(v, key, errs)
	case "TORRENT_ENCRYPTION":
		switch v := strings.ToLower(v); v {
		case EncryptionPrefer, EncryptionPlainFirst, EncryptionRequire:
			cfg.TorrentEncryption = v
		default:
			*errs = append(*errs, fmt.Errorf("TORRENT_ENCRYPTION: %q is not prefer, plain-first or require", v))
		}
	case "TORRENT_BIND":
		b := strings.TrimSpace(v)
		if err := checkBind(b); err != nil {
			*errs = append(*errs, err)
			return
		}
		cfg.TorrentBind = b
	case "TORRENT_DNS":
		d := strings.TrimSpace(v)
		if d != "" {
			if _, err := DNSServer(d); err != nil {
				*errs = append(*errs, err)
				return
			}
		}
		cfg.TorrentDNS = d
	case "TORRENT_PORT":
		n, err := strconv.ParseUint(strings.TrimSpace(v), 10, 16)
		if err != nil {
			*errs = append(*errs, fmt.Errorf("TORRENT_PORT: not a port from 0 to 65535: %q", v))
			return
		}
		cfg.TorrentPort = int(n)
	case "TORRENT_UPNP":
		cfg.TorrentUPnP = boolean(strings.TrimSpace(v), key, errs)
	case "TORRENT_UTP":
		cfg.TorrentUTP = boolean(strings.TrimSpace(v), key, errs)
	case "TORRENT_MAX_CONNS":
		n, err := strconv.Atoi(strings.TrimSpace(v))
		if err != nil || n < 0 || n > MaxTorrentConns {
			*errs = append(*errs, fmt.Errorf("TORRENT_MAX_CONNS: not an integer from 0 to %d: %q", MaxTorrentConns, v))
			return
		}
		cfg.TorrentMaxConns = n
	case "TORRENT_MAX_CONNS_PER_TORRENT", "TORRENT_SEED_CONNS":
		n, err := strconv.Atoi(strings.TrimSpace(v))
		if err != nil || n <= 0 || n > MaxTorrentConns {
			*errs = append(*errs, fmt.Errorf("%s: not an integer from 1 to %d: %q", key, MaxTorrentConns, v))
			return
		}
		if key == "TORRENT_SEED_CONNS" {
			cfg.TorrentSeedConns = n
		} else {
			cfg.TorrentMaxConnsPerOne = n
		}
	case "TORRENT_MAX_ACTIVE":
		n, err := strconv.Atoi(strings.TrimSpace(v))
		if err != nil || n < 0 {
			*errs = append(*errs, fmt.Errorf("TORRENT_MAX_ACTIVE: 0 (no queue) or how many downloads at once, not %q", v))
			return
		}
		cfg.TorrentMaxActive = n
	case "SEED_RATIO_MIN":
		r, ok := ratio(v)
		if !ok || r < 1 {
			*errs = append(*errs, fmt.Errorf("SEED_RATIO_MIN: a ratio of at least 1 (every torrent gives back at least what it took), not %q", v))
			return
		}
		cfg.SeedRatioMin = r
	case "SEED_RATIO_MAX":
		r, ok := ratio(v)
		if !ok || r < 0 {
			*errs = append(*errs, fmt.Errorf("SEED_RATIO_MAX: 0 (no maximum) or a ratio above SEED_RATIO_MIN, not %q", v))
			return
		}
		cfg.SeedRatioMax = r
	case "MAX_RESOLUTION_MOVIES", "MAX_RESOLUTION_TV":
		n, ok := maxResolutions[strings.ToLower(strings.TrimSpace(v))]
		if !ok {
			*errs = append(*errs, fmt.Errorf("%s: %q is not 2160p or 1080p", key, v))
			return
		}
		if key == "MAX_RESOLUTION_TV" {
			cfg.MaxResolutionTV = n
		} else {
			cfg.MaxResolutionMovies = n
		}
	case ReleaseChoiceKey:
		byHand, ok := releaseChoices[strings.ToLower(strings.TrimSpace(v))]
		if !ok {
			*errs = append(*errs, fmt.Errorf("%s: %q is not auto or manual", key, v))
			return
		}
		cfg.ChooseByHand = byHand
	case "MAX_BITRATE":
		b, ok := bitrate(v)
		if !ok {
			*errs = append(*errs, fmt.Errorf("MAX_BITRATE: 0 (no limit), a number of Mbit/s from %d to %d, or empty (the limits of the scoring profile), not %q", MinBitrate, MaxBitrate, v))
			return
		}
		cfg.MaxBitrate = b
	case "AUTO_UPGRADE":
		switch strings.ToLower(strings.TrimSpace(v)) {
		case "on":
			cfg.AutoUpgrade = true
		case "off":
			cfg.AutoUpgrade = false
		default:
			*errs = append(*errs, fmt.Errorf("AUTO_UPGRADE: %q is not off or on", v))
		}
	case "AUTO_UPGRADE_MIN_FREE_GB":
		n, err := strconv.Atoi(strings.TrimSpace(v))
		if err != nil || n < 0 {
			*errs = append(*errs, fmt.Errorf("AUTO_UPGRADE_MIN_FREE_GB: 0 (no guard) or how many GiB stay free, not %q", v))
			return
		}
		cfg.AutoUpgradeMinFree = n
	case "AUTO_UPGRADE_INTERVAL_HOURS":
		n, err := strconv.Atoi(strings.TrimSpace(v))
		if err != nil || n < 24 {
			*errs = append(*errs, fmt.Errorf("AUTO_UPGRADE_INTERVAL_HOURS: at least 24 hours between two searches of an item, not %q", v))
			return
		}
		cfg.AutoUpgradeInterval = n
	case "TMDB_REGION":
		r := strings.ToUpper(strings.TrimSpace(v))
		if len(r) != 2 || !letters(r) {
			*errs = append(*errs, fmt.Errorf("TMDB_REGION: a country code of two letters (IT, US), not %q", v))
			return
		}
		cfg.TMDBRegion = r
	case "DISCOVER_LANGUAGE":
		l := strings.ToLower(strings.TrimSpace(v))
		if l != "" && ((len(l) != 2 && len(l) != 3) || !letters(l)) {
			*errs = append(*errs, fmt.Errorf("DISCOVER_LANGUAGE: a language code of two or three letters (it, en), or empty for no filter, not %q", v))
			return
		}
		cfg.DiscoverLanguage = l
	case "PLAYER_SPACE_GIB":
		n, ok := spaceGiB(v)
		if !ok {
			*errs = append(*errs, fmt.Errorf("PLAYER_SPACE_GIB: a number of GiB from %d to %d, with one decimal at most, not %q", MinPlayerSpace, MaxPlayerSpace, v))
			return
		}
		cfg.PlayerSpace = n
	case "PLAYER":
		switch strings.ToLower(strings.TrimSpace(v)) {
		case "on":
			cfg.Player = true
		case "off":
			cfg.Player = false
		default:
			*errs = append(*errs, fmt.Errorf("PLAYER: %q is not off or on", v))
		}
	case "FFMPEG_PATH", "FFPROBE_PATH":
		p := strings.TrimSpace(v)
		if p != "" && (!filepath.IsAbs(p) || strings.ContainsFunc(p, unicode.IsControl)) {
			*errs = append(*errs, fmt.Errorf("%s: an absolute path (of the program or of its folder), or empty to look for it, not %q", key, v))
			return
		}
		if key == "FFMPEG_PATH" {
			cfg.FFmpegPath = p
		} else {
			cfg.FFprobePath = p
		}
	case "UI_THEME":
		t, ok := theme(v)
		if !ok {
			*errs = append(*errs, fmt.Errorf("UI_THEME: %q is not one of %s", v, strings.Join(themeValues(), ", ")))
			return
		}
		cfg.UITheme = t
	case SolverKey:
		u, err := solverURL(v, false)
		if err != nil {
			*errs = append(*errs, err)
			return
		}
		cfg.FlareSolverrURL = u
	case TMDBKey, DownloaderKey, IndexersKey, DownloadDirKey, MoviesDirKey, TVDirKey, BackupDirKey:
		if err := setup(cfg, key, v); err != nil {
			*errs = append(*errs, err)
		}
	default:
		*errs = append(*errs, fmt.Errorf("%s: not a setting", key))
	}
}

// letters reports whether s is made of ASCII letters only.
func letters(s string) bool {
	for _, r := range s {
		if (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') {
			return false
		}
	}
	return true
}

// ratio parses a ratio: a number, with a point or a comma.
func ratio(v string) (float64, bool) {
	r, err := strconv.ParseFloat(strings.Replace(strings.TrimSpace(v), ",", ".", 1), 64)
	if err != nil || math.IsNaN(r) || math.IsInf(r, 0) {
		return 0, false
	}
	return r, true
}

// ErrBindNeedsDNS: with the embedded engine, a bind (TORRENT_BIND) needs
// the DNS server reachable from it (TORRENT_DNS): the engine resolves names
// only from the bind address.
var ErrBindNeedsDNS = errors.New("TORRENT_BIND needs TORRENT_DNS with DOWNLOADER=embedded: the engine resolves names only from the bind address (set TORRENT_DNS first)")

// maxInterfaceName is the longest name of a network interface (Linux
// IFNAMSIZ, its NUL excluded).
const maxInterfaceName = 15

// checkBind checks the form of a bind: empty (none), an IPv4 address or the
// name of an interface. Never whether it is there: a bind that is not there
// keeps the engine down (it waits for it), which is what it is for.
func checkBind(b string) error {
	if b == "" {
		return nil
	}
	if ip := net.ParseIP(b); ip != nil {
		if ip.To4() == nil {
			return fmt.Errorf("TORRENT_BIND: only IPv4 is supported, not %q", b)
		}
		return nil
	}
	if len(b) > maxInterfaceName || b == "." || b == ".." || strings.ContainsAny(b, "/ \t\n\r\v\f") {
		return fmt.Errorf("TORRENT_BIND: an IPv4 address or the name of a network interface, not %q", b)
	}
	return nil
}

// DNSServer is the address of a DNS server written as in TORRENT_DNS:
// host:port, or an IP address alone for port 53.
func DNSServer(s string) (string, error) {
	if h, p, err := net.SplitHostPort(s); err == nil {
		if n, err := strconv.ParseUint(p, 10, 16); h != "" && err == nil && n >= 1 {
			return s, nil
		}
	} else if net.ParseIP(s) != nil {
		return net.JoinHostPort(s, "53"), nil
	}
	return "", fmt.Errorf("TORRENT_DNS: host:port or an IP address, not %q", s)
}

// WebPort is the port of LISTEN_ADDR, a number or the name of a service; 0
// when it has none (the system chooses it) or it cannot be read (the web
// server says so when it listens).
func (c Config) WebPort() int {
	_, p, err := net.SplitHostPort(c.ListenAddr)
	if err != nil || p == "" {
		return 0
	}
	n, err := net.LookupPort("tcp", p)
	if err != nil {
		return 0
	}
	return n
}

// WebHost is the host of LISTEN_ADDR, empty for every address.
func (c Config) WebHost() string {
	h, _, err := net.SplitHostPort(c.ListenAddr)
	if err != nil {
		return ""
	}
	return h
}

// webIP is the one address of the host of LISTEN_ADDR; nil for every address,
// and for a name, which is not asked to a DNS: it may be any.
func webIP(host string) net.IP {
	if host == "localhost" {
		return net.IPv4(127, 0, 0, 1)
	}
	if ip := net.ParseIP(host); ip != nil && !ip.IsUnspecified() {
		return ip
	}
	return nil
}

// WebMeets reports whether, on the same port, a listener on ip (nil: on every
// address) and the web interface on host would want the same address.
func WebMeets(host string, ip net.IP) bool {
	web := webIP(host)
	return web == nil || ip == nil || ip.IsUnspecified() || web.Equal(ip)
}

// ErrPortIsWeb: TORRENT_PORT is the port of the web interface.
var ErrPortIsWeb = errors.New("TORRENT_PORT is the port of the web interface (LISTEN_ADDR)")

// CheckTorrentPort is ErrPortIsWeb when TORRENT_PORT is the port of
// LISTEN_ADDR and the two addresses meet. With the name of an interface and a
// web interface on one address it is nil: which address the interface has is
// known when the engine starts. Only for a value about to be saved, never part of WithSettings:
// LISTEN_ADDR may change after the port was saved, and serve must start all
// the same (the engine then stays down and says why).
func (c Config) CheckTorrentPort() error {
	if c.TorrentPort == 0 || c.TorrentPort != c.WebPort() {
		return nil
	}
	ip := net.ParseIP(c.TorrentBind)
	if c.TorrentBind != "" && ip == nil && webIP(c.WebHost()) != nil {
		return nil
	}
	if WebMeets(c.WebHost(), ip) {
		return fmt.Errorf("%w: %d", ErrPortIsWeb, c.TorrentPort)
	}
	return nil
}

// MovesTorrentPort reports whether a change of the setting key can bring the
// conflict of CheckTorrentPort: the port, or the bind taken away.
func MovesTorrentPort(key string) bool { return key == "TORRENT_PORT" || key == "TORRENT_BIND" }

// checkSettings checks the settings together.
func checkSettings(cfg Config, errs *[]error) {
	if cfg.Downloader == DownloaderEmbedded && cfg.TorrentBind != "" && cfg.TorrentDNS == "" {
		*errs = append(*errs, ErrBindNeedsDNS)
	}
	if cfg.SeedRatioMax != 0 && cfg.SeedRatioMax <= cfg.SeedRatioMin {
		*errs = append(*errs, ratioOrderError{max: cfg.SeedRatioMax, min: cfg.SeedRatioMin})
	}
}

// ErrRatioOrder: SEED_RATIO_MAX is neither 0 nor above SEED_RATIO_MIN (the
// error is a ratioOrderError, with the two values).
var ErrRatioOrder = errors.New("SEED_RATIO_MAX must be 0 or above SEED_RATIO_MIN")

type ratioOrderError struct{ max, min float64 }

func (e ratioOrderError) Error() string {
	return fmt.Sprintf("SEED_RATIO_MAX (%s) must be 0 (no maximum) or above SEED_RATIO_MIN (%s)", formatRatio(e.max), formatRatio(e.min))
}

func (ratioOrderError) Is(target error) bool { return target == ErrRatioOrder }

// WithSettings returns the configuration with the settings of values (from
// the database) in place of those of the environment, checked as Load
// checks them. A key that is not a setting is an error. The one value never
// refused is a theme this version does not know (UI_THEME): it is the default
// one, since a look must not keep the server down; who saves a value checks
// it with SettingAlone.
func (c Config) WithSettings(values map[string]string) (Config, error) {
	var errs []error
	for _, k := range slices.Sorted(maps.Keys(values)) {
		if k == "UI_THEME" {
			c.UITheme = c.ThemeWith(values)
			continue
		}
		if IsMark(k) {
			continue
		}
		if k == SolverKey && !c.envSolverKept {
			c.envSolver, c.envSolverKept = c.FlareSolverrURL, true
		}
		setting(&c, k, values[k], &errs)
	}
	if len(errs) == 0 {
		checkSettings(c, &errs)
		if _, ok := values[DownloaderKey]; ok {
			if err := c.checkMonitorActive(); err != nil {
				errs = append(errs, err)
			}
		}
	}
	if err := errors.Join(errs...); err != nil {
		return Config{}, fmt.Errorf("invalid settings: %w", err)
	}
	return c, nil
}

// SettingAlone checks the value of one setting alone, without the checks of
// the settings together (checkSettings), and returns it written as in the
// environment.
func (c Config) SettingAlone(key, v string) (string, error) {
	var errs []error
	setting(&c, key, v, &errs)
	if err := errors.Join(errs...); err != nil {
		return "", err
	}
	return c.SettingValue(key), nil
}

// OthersFolders are the folders whose files are chosen by others (downloads,
// library) or are the data of the app: no program is run from there.
func (c Config) OthersFolders() []string {
	return []string{c.DownloadDir, c.QBTSavePath, c.MoviesDir, c.TVDir, c.DataDir, c.TorrentStateDir, c.BackupDir}
}

// SettingValue is the value of a setting in the configuration, written as
// in the environment, to be shown: the key of TMDB is only said to be there
// (SavedValue has it).
func (c Config) SettingValue(key string) string {
	switch key {
	case "TORRENT_DOWNLOAD_KIB":
		return strconv.FormatInt(c.TorrentDownloadLimit/1024, 10)
	case "TORRENT_UPLOAD_KIB":
		return strconv.FormatInt(c.TorrentUploadLimit/1024, 10)
	case "TORRENT_ENCRYPTION":
		return c.TorrentEncryption
	case "TORRENT_BIND":
		return c.TorrentBind
	case "TORRENT_DNS":
		return c.TorrentDNS
	case "TORRENT_PORT":
		return strconv.Itoa(c.TorrentPort)
	case "TORRENT_UPNP":
		return strconv.FormatBool(c.TorrentUPnP)
	case "TORRENT_UTP":
		return strconv.FormatBool(c.TorrentUTP)
	case "TORRENT_MAX_CONNS":
		return strconv.Itoa(c.TorrentMaxConns)
	case "TORRENT_MAX_CONNS_PER_TORRENT":
		return strconv.Itoa(c.TorrentMaxConnsPerOne)
	case "TORRENT_SEED_CONNS":
		return strconv.Itoa(c.TorrentSeedConns)
	case "TORRENT_MAX_ACTIVE":
		return strconv.Itoa(c.TorrentMaxActive)
	case "SEED_RATIO_MIN":
		return formatRatio(c.SeedRatioMin)
	case "SEED_RATIO_MAX":
		return formatRatio(c.SeedRatioMax)
	case "MAX_RESOLUTION_MOVIES":
		return fmt.Sprintf("%dp", c.MaxResolutionMovies)
	case "MAX_RESOLUTION_TV":
		return fmt.Sprintf("%dp", c.MaxResolutionTV)
	case ReleaseChoiceKey:
		if c.ChooseByHand {
			return ChoiceManual
		}
		return ChoiceAuto
	case "MAX_BITRATE":
		return c.MaxBitrate.String()
	case "AUTO_UPGRADE":
		if c.AutoUpgrade {
			return "on"
		}
		return "off"
	case "AUTO_UPGRADE_MIN_FREE_GB":
		return strconv.Itoa(c.AutoUpgradeMinFree)
	case "AUTO_UPGRADE_INTERVAL_HOURS":
		return strconv.Itoa(c.AutoUpgradeInterval)
	case "TMDB_REGION":
		return c.TMDBRegion
	case "DISCOVER_LANGUAGE":
		return c.DiscoverLanguage
	case "PLAYER_SPACE_GIB":
		return strconv.FormatFloat(c.PlayerSpace, 'f', -1, 64)
	case "PLAYER":
		if c.Player {
			return "on"
		}
		return "off"
	case "FFMPEG_PATH":
		return c.FFmpegPath
	case "FFPROBE_PATH":
		return c.FFprobePath
	case "UI_THEME":
		return c.ThemeWith(nil)
	case SolverKey:
		return withoutUser(c.FlareSolverrURL) // it is shown
	case TMDBKey:
		return masked(c.TMDBReadToken)
	case DownloaderKey:
		return c.Downloader
	case IndexersKey:
		return c.IndexerMode
	case DownloadDirKey:
		return c.DownloadDir
	case MoviesDirKey:
		return c.MoviesDir
	case TVDirKey:
		return c.TVDir
	case BackupDirKey:
		return c.BackupDir
	}
	return ""
}

func formatRatio(r float64) string { return strconv.FormatFloat(r, 'g', -1, 64) }

// maxResolutions are the values of MAX_RESOLUTION_MOVIES and MAX_RESOLUTION_TV.
var maxResolutions = map[string]int{"2160p": 2160, "1080p": 1080}

// ReleaseChoiceKey is the setting of who chooses the releases of the new titles
// (message 684): the program (ChoiceAuto) or the person (ChoiceManual).
const (
	ReleaseChoiceKey = "RELEASE_CHOICE"
	ChoiceAuto       = "auto"
	ChoiceManual     = "manual"
)

var releaseChoices = map[string]bool{ChoiceAuto: false, ChoiceManual: true}

// ReleaseByHand reports whether the person chooses the releases of a new title,
// with the settings values of the database, as MaxResolution.
func (c Config) ReleaseByHand(values map[string]string) bool {
	if byHand, ok := releaseChoices[strings.ToLower(strings.TrimSpace(values[ReleaseChoiceKey]))]; ok {
		return byHand
	}
	return c.envByHand
}

// MaxResolution is the most resolution (1080 or 2160) taken by itself for a
// movie or for a show, with the settings values of the database: the value of
// the environment when they have none, also after the database had one.
func (c Config) MaxResolution(values map[string]string, tv bool) int {
	key, n := "MAX_RESOLUTION_MOVIES", c.envMaxMovies
	if tv {
		key, n = "MAX_RESOLUTION_TV", c.envMaxTV
	}
	if v, ok := maxResolutions[strings.ToLower(strings.TrimSpace(values[key]))]; ok {
		return v
	}
	return n
}

// Bitrate is a value of MAX_BITRATE: the limit of a 1080p in H.264 in Mbit/s,
// 0 for no limit. Not Set (the setting empty) is the limits of the scoring
// profile as they are, which is not 0.
type Bitrate struct {
	Set  bool
	Mbit float64
}

// The least and the most of MAX_BITRATE, besides 0: under it nothing would be
// within the limit, above it nothing over.
const (
	MinBitrate = 1
	MaxBitrate = 200
)

// String is the value as in the environment.
func (b Bitrate) String() string {
	if !b.Set {
		return ""
	}
	return strconv.FormatFloat(b.Mbit, 'f', -1, 64)
}

// Three digits after the point are the thousands of an Italian number («1.000»),
// not a decimal part: refused, instead of being 1.
var bitrateRe = regexp.MustCompile(`^[0-9]+([.,]([0-9]{1,2}|[0-9]{4,}))?$`)

func bitrate(v string) (Bitrate, bool) {
	v = strings.TrimSpace(v)
	if v == "" {
		return Bitrate{}, true
	}
	if !bitrateRe.MatchString(v) {
		return Bitrate{}, false
	}
	n, err := strconv.ParseFloat(strings.Replace(v, ",", ".", 1), 64)
	if err != nil || n != 0 && (n < MinBitrate || n > MaxBitrate) {
		return Bitrate{}, false
	}
	return Bitrate{Set: true, Mbit: n}, true
}

// BitrateWith is MAX_BITRATE with the settings values of the database: the
// value of the environment when they have none, also after the database had one.
func (c Config) BitrateWith(values map[string]string) Bitrate {
	if v, inDB := values["MAX_BITRATE"]; inDB {
		if b, ok := bitrate(v); ok {
			return b
		}
	}
	return c.envBitrate
}

// The least and the most of PLAYER_SPACE_GIB (message 662).
const (
	MinPlayerSpace = 1
	MaxPlayerSpace = 50
)

func spaceGiB(v string) (float64, bool) {
	n, err := strconv.ParseFloat(strings.Replace(strings.TrimSpace(v), ",", ".", 1), 64)
	ok := err == nil && n >= MinPlayerSpace && n <= MaxPlayerSpace && math.Abs(n*10-math.Round(n*10)) < 1e-6
	return n, ok
}

// PlayerSpaceWith is PLAYER_SPACE_GIB with the settings values of the
// database, in bytes: it counts from the film opened next, with no restart.
func (c Config) PlayerSpaceWith(values map[string]string) int64 {
	n := c.PlayerSpace
	if v, inDB := values["PLAYER_SPACE_GIB"]; inDB {
		if m, ok := spaceGiB(v); ok {
			n = m
		}
	}
	return int64(n * (1 << 30))
}
