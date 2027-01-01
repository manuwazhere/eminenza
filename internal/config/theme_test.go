package config

import (
	"strings"
	"testing"
)

// UI_THEME: refused from the environment as the other variables, checked
// alone when it is saved, and never a reason not to start when it is in the
// database.
func TestTheme(t *testing.T) {
	cfg, err := loadEnv(t, nil)
	if err != nil || cfg.UITheme != DefaultTheme || cfg.ThemeWith(nil) != DefaultTheme {
		t.Fatalf("default %q %v", cfg.UITheme, err)
	}
	if _, err := loadEnv(t, map[string]string{"UI_THEME": "fucsia"}); err == nil || !strings.Contains(err.Error(), "UI_THEME") {
		t.Errorf("a theme that is not there, from the environment: %v", err)
	}
	if cfg, err = loadEnv(t, map[string]string{"UI_THEME": " Petrolio "}); err != nil || cfg.UITheme != "petrolio" {
		t.Fatalf("%q %v", cfg.UITheme, err)
	}
	for v, want := range map[string]string{"prugna": "prugna", "fucsia": DefaultTheme, "": DefaultTheme} {
		db := map[string]string{"UI_THEME": v, "TORRENT_MAX_ACTIVE": "3"}
		got, err := cfg.WithSettings(db)
		if err != nil || got.UITheme != want || got.TorrentMaxActive != 3 || cfg.ThemeWith(db) != want {
			t.Errorf("%q in the database: %q %v", v, got.UITheme, err)
		}
	}
	if cfg.ThemeWith(map[string]string{}) != "petrolio" {
		t.Error("the environment is not what is left without the database")
	}
	if _, err := cfg.SettingAlone("UI_THEME", "fucsia"); err == nil {
		t.Error("a theme that is not there can be saved")
	}
}
