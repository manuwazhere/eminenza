package config

import (
	"errors"
	"strings"
	"testing"
)

func loadEnv(t *testing.T, env map[string]string) (Config, error) {
	t.Helper()
	return Load(func(k string) string { return env[k] })
}

// The settings from the environment: defaults, values, and the checks of
// the ratios, alone and together.
func TestSettingsFromTheEnvironment(t *testing.T) {
	cfg, err := loadEnv(t, nil)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.SeedRatioMin != 1 || cfg.SeedRatioMax != 0 || cfg.TorrentEncryption != EncryptionPrefer || cfg.TorrentDownloadLimit != 0 {
		t.Errorf("defaults = min %g, max %g, %s, %d", cfg.SeedRatioMin, cfg.SeedRatioMax, cfg.TorrentEncryption, cfg.TorrentDownloadLimit)
	}
	cfg, err = loadEnv(t, map[string]string{"SEED_RATIO_MIN": "1.5", "SEED_RATIO_MAX": "3", "TORRENT_DOWNLOAD_KIB": "2048"})
	if err != nil || cfg.SeedRatioMin != 1.5 || cfg.SeedRatioMax != 3 || cfg.TorrentDownloadLimit != 2048*1024 {
		t.Errorf("values = %+v, %v", cfg, err)
	}
	for name, c := range map[string]struct {
		env  map[string]string
		want string
	}{
		"min under 1":      {map[string]string{"SEED_RATIO_MIN": "0.5"}, "SEED_RATIO_MIN: a ratio of at least 1"},
		"min not a number": {map[string]string{"SEED_RATIO_MIN": "uno"}, "SEED_RATIO_MIN"},
		"min infinite":     {map[string]string{"SEED_RATIO_MIN": "Inf"}, "SEED_RATIO_MIN"},
		"max negative":     {map[string]string{"SEED_RATIO_MAX": "-1"}, "SEED_RATIO_MAX: 0 (no maximum)"},
		"max equal":        {map[string]string{"SEED_RATIO_MIN": "2", "SEED_RATIO_MAX": "2"}, "SEED_RATIO_MAX (2) must be 0 (no maximum) or above SEED_RATIO_MIN (2)"},
		"max under":        {map[string]string{"SEED_RATIO_MIN": "2", "SEED_RATIO_MAX": "1.5"}, "SEED_RATIO_MAX (1.5)"},
		"max under 1":      {map[string]string{"SEED_RATIO_MAX": "0.5"}, "SEED_RATIO_MAX (0.5)"},
		"encryption":       {map[string]string{"TORRENT_ENCRYPTION": "always"}, "TORRENT_ENCRYPTION"},
		"limit":            {map[string]string{"TORRENT_UPLOAD_KIB": "-1"}, "TORRENT_UPLOAD_KIB"},
		"active negative":  {map[string]string{"TORRENT_MAX_ACTIVE": "-1"}, "TORRENT_MAX_ACTIVE: 0 (no queue)"},
		"active not int":   {map[string]string{"TORRENT_MAX_ACTIVE": "tre"}, "TORRENT_MAX_ACTIVE"},
	} {
		if _, err := loadEnv(t, c.env); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want %q", name, err, c.want)
		}
	}
}

// The settings of the database win over the environment, are checked the
// same way (alone and together with the ones not in the database), and a
// key that is not a setting is refused.
func TestWithSettings(t *testing.T) {
	env, err := loadEnv(t, map[string]string{"SEED_RATIO_MIN": "2", "TORRENT_UPLOAD_KIB": "100", "TORRENT_ENCRYPTION": "require"})
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := env.WithSettings(map[string]string{"SEED_RATIO_MAX": "4", "TORRENT_UPLOAD_KIB": "50", "TORRENT_ENCRYPTION": "PLAIN-FIRST", "TORRENT_MAX_ACTIVE": "4"})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.SeedRatioMin != 2 || cfg.SeedRatioMax != 4 || cfg.TorrentUploadLimit != 50*1024 || cfg.TorrentEncryption != EncryptionPlainFirst || cfg.TorrentMaxActive != 4 {
		t.Errorf("with settings = min %g, max %g, upload %d, %s, max active %d", cfg.SeedRatioMin, cfg.SeedRatioMax, cfg.TorrentUploadLimit, cfg.TorrentEncryption, cfg.TorrentMaxActive)
	}
	if env.TorrentMaxActive != 0 {
		t.Errorf("TORRENT_MAX_ACTIVE by default = %d, want 0 (no queue)", env.TorrentMaxActive)
	}
	if env.SeedRatioMax != 0 || env.TorrentUploadLimit != 100*1024 {
		t.Error("WithSettings changed the configuration it was called on")
	}
	if got, err := env.WithSettings(nil); err != nil || got.TorrentUploadLimit != env.TorrentUploadLimit {
		t.Errorf("no settings = %v", err)
	}
	if c, err := env.WithSettings(map[string]string{"SEED_RATIO_MIN": "1,5"}); err != nil || c.SeedRatioMin != 1.5 {
		t.Errorf("a ratio with a comma = %g, %v", c.SeedRatioMin, err)
	}
	for name, c := range map[string]struct {
		values map[string]string
		want   string
	}{
		"max not above the min of the environment": {map[string]string{"SEED_RATIO_MAX": "1.5"}, "SEED_RATIO_MAX (1.5) must be 0 (no maximum) or above SEED_RATIO_MIN (2)"},
		"min under 1":     {map[string]string{"SEED_RATIO_MIN": "0"}, "SEED_RATIO_MIN"},
		"not a setting":   {map[string]string{"DATA_DIR": "/d"}, "DATA_DIR: not a setting"},
		"bad encryption":  {map[string]string{"TORRENT_ENCRYPTION": "x"}, "TORRENT_ENCRYPTION"},
		"bad speed limit": {map[string]string{"TORRENT_DOWNLOAD_KIB": "molto"}, "TORRENT_DOWNLOAD_KIB"},
	} {
		if _, err := env.WithSettings(c.values); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want %q", name, err, c.want)
		}
	}
}

// SettingValue writes each setting as the environment has it, and reads
// back the same.
func TestSettingValue(t *testing.T) {
	cfg, err := loadEnv(t, map[string]string{"SEED_RATIO_MIN": "1.25", "TORRENT_DOWNLOAD_KIB": "300", "TORRENT_ENCRYPTION": "require", "TORRENT_MAX_ACTIVE": "3"})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"RELEASE_CHOICE": "auto", "PLAYER_SPACE_GIB": "4", "SEED_RATIO_MIN": "1.25", "SEED_RATIO_MAX": "0", "TORRENT_DOWNLOAD_KIB": "300", "TORRENT_UPLOAD_KIB": "0", "TORRENT_ENCRYPTION": "require", "TORRENT_PORT": "0", "TORRENT_UPNP": "false", "TORRENT_UTP": "false", "TORRENT_MAX_CONNS": "400", "TORRENT_MAX_CONNS_PER_TORRENT": "80", "TORRENT_SEED_CONNS": "10", "TORRENT_MAX_ACTIVE": "3", "AUTO_UPGRADE": "off", "AUTO_UPGRADE_MIN_FREE_GB": "20", "AUTO_UPGRADE_INTERVAL_HOURS": "168", "MAX_RESOLUTION_MOVIES": "2160p", "MAX_RESOLUTION_TV": "2160p", "TMDB_REGION": "IT", "DISCOVER_LANGUAGE": "it", "PLAYER": "on", "FFMPEG_PATH": "", "FFPROBE_PATH": "", "UI_THEME": "blu-notte", "FLARESOLVERR_URL": ""}
	values := map[string]string{}
	for _, k := range SettingKeys {
		if got := cfg.SettingValue(k); got != want[k] {
			t.Errorf("%s = %q, want %q", k, got, want[k])
		}
		values[k] = cfg.SettingValue(k)
	}
	if again, err := (Config{}).WithSettings(values); err != nil || again.SeedRatioMin != cfg.SeedRatioMin || again.TorrentDownloadLimit != cfg.TorrentDownloadLimit || again.TorrentMaxActive != 3 {
		t.Errorf("read back = %v", err)
	}
	if !IsSetting("SEED_RATIO_MAX") || IsSetting("DOWNLOAD_DIR") {
		t.Error("IsSetting")
	}
}

// The region and the language of the showcase: defaults, normalisation, and
// the language that may be empty (no filter) from the database but not from
// the environment, where an empty value is the default.
func TestRegionAndLanguageSettings(t *testing.T) {
	cfg, err := loadEnv(t, nil)
	if err != nil || cfg.TMDBRegion != "IT" || cfg.DiscoverLanguage != "it" {
		t.Fatalf("defaults = %q %q %v", cfg.TMDBRegion, cfg.DiscoverLanguage, err)
	}
	cfg, err = loadEnv(t, map[string]string{"TMDB_REGION": " us ", "DISCOVER_LANGUAGE": "EN"})
	if err != nil || cfg.TMDBRegion != "US" || cfg.DiscoverLanguage != "en" {
		t.Fatalf("normalised = %q %q %v", cfg.TMDBRegion, cfg.DiscoverLanguage, err)
	}
	if cfg, err = cfg.WithSettings(map[string]string{"DISCOVER_LANGUAGE": ""}); err != nil || cfg.DiscoverLanguage != "" || cfg.SettingValue("DISCOVER_LANGUAGE") != "" {
		t.Errorf("empty language from the database = %q %v", cfg.DiscoverLanguage, err)
	}
	for k, v := range map[string]string{"TMDB_REGION": "ITA", "TMDB_REGION ": "1T", "DISCOVER_LANGUAGE": "i", "DISCOVER_LANGUAGE ": "it-IT"} {
		if _, err := loadEnv(t, map[string]string{strings.TrimSpace(k): v}); err == nil {
			t.Errorf("%s=%q accepted", strings.TrimSpace(k), v)
		}
	}
}

// TORRENT_BIND and TORRENT_DNS are settings: only their form is checked
// (never whether the interface is there: a bind not there keeps the engine
// down, the kill switch), and with the embedded engine a bind needs its
// DNS, from the environment or the database alike; with qBittorrent it does
// not.
func TestBindAndDNSSettings(t *testing.T) {
	emb := map[string]string{"DOWNLOADER": DownloaderEmbedded, "DOWNLOAD_DIR": "/dl"}
	with := func(more map[string]string) map[string]string {
		m := map[string]string{}
		for k, v := range emb {
			m[k] = v
		}
		for k, v := range more {
			m[k] = v
		}
		return m
	}
	for name, c := range map[string]struct {
		env      map[string]string
		bind     string
		dns      string
		wantErr  string
		needsDNS bool
	}{
		"none":                      {env: emb},
		"interface absent and dns":  {env: with(map[string]string{"TORRENT_BIND": "nessuna-iface0", "TORRENT_DNS": "10.128.0.1"}), bind: "nessuna-iface0", dns: "10.128.0.1"},
		"ipv4 and dns with port":    {env: with(map[string]string{"TORRENT_BIND": " 10.2.0.5 ", "TORRENT_DNS": "10.2.0.1:5353"}), bind: "10.2.0.5", dns: "10.2.0.1:5353"},
		"dns alone":                 {env: with(map[string]string{"TORRENT_DNS": "10.2.0.1"}), dns: "10.2.0.1"},
		"bind no dns, embedded":     {env: with(map[string]string{"TORRENT_BIND": "wg0"}), wantErr: "TORRENT_BIND needs TORRENT_DNS", needsDNS: true},
		"bind no dns, qbittorrent":  {env: map[string]string{"TORRENT_BIND": "wg0"}, bind: "wg0"},
		"ipv6 bind":                 {env: with(map[string]string{"TORRENT_BIND": "fd00::5", "TORRENT_DNS": "10.2.0.1"}), wantErr: "TORRENT_BIND: only IPv4"},
		"name with a space":         {env: with(map[string]string{"TORRENT_BIND": "wg 0", "TORRENT_DNS": "10.2.0.1"}), wantErr: "TORRENT_BIND: an IPv4 address or the name"},
		"name of 16 characters":     {env: with(map[string]string{"TORRENT_BIND": "abcdefghijklmnop", "TORRENT_DNS": "10.2.0.1"}), wantErr: "TORRENT_BIND: an IPv4 address or the name"},
		"name with a slash":         {env: with(map[string]string{"TORRENT_BIND": "wg/0", "TORRENT_DNS": "10.2.0.1"}), wantErr: "TORRENT_BIND"},
		"name of 15 characters":     {env: with(map[string]string{"TORRENT_BIND": "abcdefghijklmno", "TORRENT_DNS": "10.2.0.1"}), bind: "abcdefghijklmno", dns: "10.2.0.1"},
		"dns name without its port": {env: with(map[string]string{"TORRENT_DNS": "dns.example"}), wantErr: "TORRENT_DNS: host:port"},
		"dns name with its port":    {env: with(map[string]string{"TORRENT_BIND": "wg0", "TORRENT_DNS": "dns.example:53"}), bind: "wg0", dns: "dns.example:53"},
	} {
		cfg, err := loadEnv(t, c.env)
		if c.wantErr != "" {
			if err == nil || !strings.Contains(err.Error(), c.wantErr) || errors.Is(err, ErrBindNeedsDNS) != c.needsDNS {
				t.Errorf("%s: %v, want %q (needs DNS: %v)", name, err, c.wantErr, c.needsDNS)
			}
			continue
		}
		if err != nil || cfg.TorrentBind != c.bind || cfg.TorrentDNS != c.dns || cfg.SettingValue("TORRENT_BIND") != c.bind || cfg.SettingValue("TORRENT_DNS") != c.dns {
			t.Errorf("%s: bind %q, dns %q, %v; want %q, %q", name, cfg.TorrentBind, cfg.TorrentDNS, err, c.bind, c.dns)
		}
	}

	// From the database: "no bind" saved over the bind of the environment,
	// and the check of the two together with the ones of the environment.
	env, err := loadEnv(t, with(map[string]string{"TORRENT_BIND": "eth0", "TORRENT_DNS": "192.168.50.106"}))
	if err != nil {
		t.Fatal(err)
	}
	if cfg, err := env.WithSettings(map[string]string{"TORRENT_BIND": ""}); err != nil || cfg.TorrentBind != "" || cfg.TorrentDNS != "192.168.50.106" {
		t.Errorf("no bind over eth0 = %q, %q, %v", cfg.TorrentBind, cfg.TorrentDNS, err)
	}
	if cfg, err := env.WithSettings(map[string]string{"TORRENT_BIND": "wg0"}); err != nil || cfg.TorrentBind != "wg0" || cfg.TorrentDNS != "192.168.50.106" {
		t.Errorf("wg0 with the DNS of the environment = %q, %q, %v", cfg.TorrentBind, cfg.TorrentDNS, err)
	}
	if _, err := env.WithSettings(map[string]string{"TORRENT_DNS": ""}); !errors.Is(err, ErrBindNeedsDNS) {
		t.Errorf("DNS emptied under the bind of the environment = %v, want ErrBindNeedsDNS", err)
	}
	if cfg, err := env.WithSettings(map[string]string{"TORRENT_BIND": "", "TORRENT_DNS": ""}); err != nil || cfg.TorrentBind != "" || cfg.TorrentDNS != "" {
		t.Errorf("both emptied = %q, %q, %v", cfg.TorrentBind, cfg.TorrentDNS, err)
	}
}

// TORRENT_DNS may be an IP address alone, for port 53; a name needs its port.
func TestDNSServerForm(t *testing.T) {
	for in, want := range map[string]string{
		"10.0.0.1:53": "10.0.0.1:53", "10.0.0.1": "10.0.0.1:53", "dns.example:53": "dns.example:53", "fd00::1": "[fd00::1]:53",
		"dns.example": "", "10.0.0.1:": "", ":53": "", "10.0.0.1:0": "", "10.0.0.1:65536": "",
	} {
		got, err := DNSServer(in)
		if (want == "") != (err != nil) || got != want {
			t.Errorf("DNSServer(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
}

// The maximum resolution in force is of the database, else of the environment:
// also of a configuration that had taken the one of the database.
func TestMaxResolutionGoesBackToTheEnvironment(t *testing.T) {
	env, err := loadEnv(t, map[string]string{"MAX_RESOLUTION_TV": "1080p"})
	if err != nil {
		t.Fatal(err)
	}
	merged, err := env.WithSettings(map[string]string{"MAX_RESOLUTION_TV": "2160p", "MAX_RESOLUTION_MOVIES": "1080p"})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		db        map[string]string
		movie, tv int
	}{{nil, 2160, 1080}, {map[string]string{"MAX_RESOLUTION_TV": "2160p", "MAX_RESOLUTION_MOVIES": "1080P"}, 1080, 2160}} {
		if m, s := merged.MaxResolution(c.db, false), merged.MaxResolution(c.db, true); m != c.movie || s != c.tv {
			t.Errorf("with %v: %d and %d, want %d and %d", c.db, m, s, c.movie, c.tv)
		}
	}
	if _, err := env.WithSettings(map[string]string{"MAX_RESOLUTION_TV": "720p"}); err == nil {
		t.Error("720p accepted")
	}
}

// MAX_BITRATE: empty is the limits of the profile, which is not 0; the database
// wins over the environment, an empty value of it too, and without a row of it
// the environment is back.
func TestMaxBitrate(t *testing.T) {
	env, err := loadEnv(t, map[string]string{"MAX_BITRATE": "15"})
	if err != nil {
		t.Fatal(err)
	}
	merged, err := env.WithSettings(map[string]string{"MAX_BITRATE": "12,5"})
	if err != nil || merged.SettingValue("MAX_BITRATE") != "12.5" {
		t.Fatalf("%q, %v", merged.SettingValue("MAX_BITRATE"), err)
	}
	for _, c := range []struct {
		db   map[string]string
		want Bitrate
	}{
		{nil, Bitrate{true, 15}}, {map[string]string{"MAX_BITRATE": "12,5"}, Bitrate{true, 12.5}},
		{map[string]string{"MAX_BITRATE": "0"}, Bitrate{true, 0}}, {map[string]string{"MAX_BITRATE": ""}, Bitrate{}},
	} {
		if got := merged.BitrateWith(c.db); got != c.want {
			t.Errorf("%v = %+v, want %+v", c.db, got, c.want)
		}
	}
	plain, err := loadEnv(t, nil)
	if err != nil || plain.MaxBitrate.Set || plain.BitrateWith(nil).Set || plain.SettingValue("MAX_BITRATE") != "" {
		t.Errorf("nothing set = %+v, %v", plain.MaxBitrate, err)
	}
	for _, bad := range []string{"-1", "0,5", "201", "1e9", "NaN", "0x10", "12 Mbit", "1,2,3", ",", "1.000", "1,000"} {
		if _, err := env.WithSettings(map[string]string{"MAX_BITRATE": bad}); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}
