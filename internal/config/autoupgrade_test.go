package config

import (
	"fmt"
	"strings"
	"testing"
)

// The three settings of the automatic upgrades: defaults, values and the
// refusals, from the environment and from the database.
func TestAutoUpgradeSettings(t *testing.T) {
	cfg, err := loadEnv(t, nil)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.AutoUpgrade || cfg.AutoUpgradeMinFree != 20 || cfg.AutoUpgradeInterval != 168 {
		t.Errorf("defaults = %v, %d, %d; want off, 20, 168", cfg.AutoUpgrade, cfg.AutoUpgradeMinFree, cfg.AutoUpgradeInterval)
	}
	for k, want := range map[string]string{"AUTO_UPGRADE": "off", "AUTO_UPGRADE_MIN_FREE_GB": "20", "AUTO_UPGRADE_INTERVAL_HOURS": "168"} {
		if SettingDefault(k) != want || cfg.SettingValue(k) != want || !IsSetting(k) {
			t.Errorf("%s: default %q, value %q, setting %v; want %q", k, SettingDefault(k), cfg.SettingValue(k), IsSetting(k), want)
		}
	}
	cfg, err = loadEnv(t, map[string]string{"AUTO_UPGRADE": "ON", "AUTO_UPGRADE_MIN_FREE_GB": "0", "AUTO_UPGRADE_INTERVAL_HOURS": "24"})
	if err != nil || !cfg.AutoUpgrade || cfg.AutoUpgradeMinFree != 0 || cfg.AutoUpgradeInterval != 24 {
		t.Errorf("values = %+v, %v", cfg, err)
	}
	if cfg, err = loadEnv(t, map[string]string{"AUTO_UPGRADE": " off ", "AUTO_UPGRADE_INTERVAL_HOURS": "100000"}); err != nil || cfg.AutoUpgrade || cfg.AutoUpgradeInterval != 100000 {
		t.Errorf("off and no maximum = %+v, %v", cfg, err)
	}
	for name, c := range map[string]struct{ key, value, want string }{
		"true":               {"AUTO_UPGRADE", "true", `AUTO_UPGRADE: "true" is not off or on`},
		"1":                  {"AUTO_UPGRADE", "1", "AUTO_UPGRADE"},
		"yes":                {"AUTO_UPGRADE", "yes", "AUTO_UPGRADE"},
		"gb negative":        {"AUTO_UPGRADE_MIN_FREE_GB", "-1", "AUTO_UPGRADE_MIN_FREE_GB: 0 (no guard)"},
		"gb not a number":    {"AUTO_UPGRADE_MIN_FREE_GB", "tanti", "AUTO_UPGRADE_MIN_FREE_GB"},
		"gb fraction":        {"AUTO_UPGRADE_MIN_FREE_GB", "1.5", "AUTO_UPGRADE_MIN_FREE_GB"},
		"hours under 24":     {"AUTO_UPGRADE_INTERVAL_HOURS", "23", "AUTO_UPGRADE_INTERVAL_HOURS: at least 24 hours"},
		"hours zero":         {"AUTO_UPGRADE_INTERVAL_HOURS", "0", "AUTO_UPGRADE_INTERVAL_HOURS"},
		"hours not a number": {"AUTO_UPGRADE_INTERVAL_HOURS", "spesso", "AUTO_UPGRADE_INTERVAL_HOURS"},
	} {
		if _, err := loadEnv(t, map[string]string{c.key: c.value}); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s from the environment: %v, want %q", name, err, c.want)
		}
		if _, err := (Config{}).WithSettings(map[string]string{c.key: c.value}); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s from the database: %v, want %q", name, err, c.want)
		}
	}
	// From the database over the environment, written back as it is read.
	env, err := loadEnv(t, map[string]string{"AUTO_UPGRADE_INTERVAL_HOURS": "72"})
	if err != nil {
		t.Fatal(err)
	}
	got, err := env.WithSettings(map[string]string{"AUTO_UPGRADE": "on", "AUTO_UPGRADE_MIN_FREE_GB": "50"})
	if err != nil || !got.AutoUpgrade || got.AutoUpgradeMinFree != 50 || got.AutoUpgradeInterval != 72 {
		t.Errorf("with settings = %+v, %v", got, err)
	}
	if got.SettingValue("AUTO_UPGRADE") != "on" || got.SettingValue("AUTO_UPGRADE_MIN_FREE_GB") != "50" || got.SettingValue("AUTO_UPGRADE_INTERVAL_HOURS") != "72" {
		t.Error("SettingValue does not give back what was read")
	}
	if env.AutoUpgrade || env.AutoUpgradeMinFree != 20 {
		t.Error("WithSettings changed the configuration it was called on")
	}
}

// The line of the log with the configuration in use says the three.
func TestAutoUpgradeInTheLog(t *testing.T) {
	cfg, err := loadEnv(t, map[string]string{"AUTO_UPGRADE": "on", "AUTO_UPGRADE_MIN_FREE_GB": "7", "AUTO_UPGRADE_INTERVAL_HOURS": "48"})
	if err != nil {
		t.Fatal(err)
	}
	line := fmt.Sprint(cfg.LogValue())
	for _, want := range []string{"auto_upgrade=true", "auto_upgrade_min_free_gb=7", "auto_upgrade_interval_hours=48"} {
		if !strings.Contains(line, want) {
			t.Errorf("log value lacks %q: %s", want, line)
		}
	}
}
