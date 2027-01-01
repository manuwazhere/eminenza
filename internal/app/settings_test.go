package app

import (
	"context"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/config"
	"github.com/manuwazhere/eminenza/internal/download"
)

// The engine opened as serve opens it (WithSettings, then OpenDownloader)
// has the limits of the database in its limiters, over those of the
// environment.
func TestServeOpensTheEngineWithTheSettings(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	cfg := embeddedConfig(t)
	cfg.TorrentDownloadLimit = 500 * 1024 // from the environment
	st := openStore(t)
	st.SetSetting(ctx, "TORRENT_DOWNLOAD_KIB", "100")
	st.SetSetting(ctx, "TORRENT_UPLOAD_KIB", "40")
	cfg, _, err := WithSettings(ctx, cfg, st)
	if err != nil {
		t.Fatal(err)
	}
	d, closeDL, err := OpenDownloader(cfg, st)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { closeDL() })
	c, ok := d.(download.Controller)
	if !ok {
		t.Fatalf("%T is not a Controller", d)
	}
	if down, up := c.RateLimits(); down != 100*1024 || up != 40*1024 {
		t.Errorf("limits of the engine = %d, %d; want those of the database", down, up)
	}
}

// The server starts with the settings of the database in place of the
// environment; one that is not valid stops it with its name.
func TestWithSettings(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	cfg, err := config.Load(func(k string) string { return map[string]string{"TORRENT_DOWNLOAD_KIB": "500"}[k] })
	if err != nil {
		t.Fatal(err)
	}
	st := openStore(t)
	got, values, err := WithSettings(ctx, cfg, st)
	if err != nil || len(values) != 0 || got.TorrentDownloadLimit != 500*1024 {
		t.Errorf("no settings = %d, %v, %v", got.TorrentDownloadLimit, values, err)
	}
	st.SetSetting(ctx, "TORRENT_DOWNLOAD_KIB", "100")
	st.SetSetting(ctx, "SEED_RATIO_MAX", "3")
	got, values, err = WithSettings(ctx, cfg, st)
	if err != nil || len(values) != 2 || got.TorrentDownloadLimit != 100*1024 || got.SeedRatioMax != 3 {
		t.Errorf("with settings = %d, %g, %v, %v", got.TorrentDownloadLimit, got.SeedRatioMax, values, err)
	}
	st.SetSetting(ctx, "SEED_RATIO_MIN", "0.5")
	if _, _, err := WithSettings(ctx, cfg, st); err == nil || !strings.Contains(err.Error(), "SEED_RATIO_MIN") {
		t.Errorf("a setting not valid: %v", err)
	}
}

// The settings of the automatic upgrades kept in the database win over the
// environment in WithSettings, and one not valid stops the server with its
// name.
func TestWithSettingsOfTheAutoUpgrade(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	cfg, err := config.Load(func(k string) string { return map[string]string{"AUTO_UPGRADE_INTERVAL_HOURS": "72"}[k] })
	if err != nil {
		t.Fatal(err)
	}
	st := openStore(t)
	st.SetSetting(ctx, "AUTO_UPGRADE", "on")
	st.SetSetting(ctx, "AUTO_UPGRADE_MIN_FREE_GB", "0")
	got, values, err := WithSettings(ctx, cfg, st)
	if err != nil || len(values) != 2 || !got.AutoUpgrade || got.AutoUpgradeMinFree != 0 || got.AutoUpgradeInterval != 72 {
		t.Errorf("with settings = %v, %d, %d, %v, %v", got.AutoUpgrade, got.AutoUpgradeMinFree, got.AutoUpgradeInterval, values, err)
	}
	st.SetSetting(ctx, "AUTO_UPGRADE_INTERVAL_HOURS", "12")
	if _, _, err := WithSettings(ctx, cfg, st); err == nil || !strings.Contains(err.Error(), "AUTO_UPGRADE_INTERVAL_HOURS") {
		t.Errorf("an interval under 24 hours: %v", err)
	}
}
