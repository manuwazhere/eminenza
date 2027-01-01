package config

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"
)

// FLARESOLVERR_URL as a setting: checked, without spaces nor a slash at the
// end; empty in the database is none, whatever the environment says, and the
// environment is there again once it is removed.
func TestSolverSetting(t *testing.T) {
	const env = "http://192.0.2.4:8191"
	cfg, err := loadEnv(t, map[string]string{SolverKey: " " + env + "/ "})
	if err != nil || cfg.FlareSolverrURL != env || cfg.SolverURL(nil) != env {
		t.Fatalf("from the environment: %q, %v", cfg.FlareSolverrURL, err)
	}
	for v, want := range map[string]string{" https://solver.example/a/ ": "https://solver.example/a", "http://[2001:db8::1]:8191": "http://[2001:db8::1]:8191", "": "", "  ": ""} {
		db := map[string]string{SolverKey: v}
		got, err := cfg.WithSettings(db)
		if err != nil || got.FlareSolverrURL != want || cfg.SolverURL(db) != want || got.SolverURL(db) != want || got.SettingValue(SolverKey) != want {
			t.Errorf("%q: %q, %v", v, got.FlareSolverrURL, err)
		}
		if again, _ := got.WithSettings(db); got.SolverURL(nil) != env || again.EnvSolverURL() != env {
			t.Errorf("%q removed: %q", v, got.SolverURL(nil))
		}
	}
	for _, v := range []string{"localhost:8191", "192.0.2.4", "ftp://192.0.2.4", "http://", "http://:8191", "http://a b", "http://192.0.2.4:0", "http://192.0.2.4:99999",
		"http://192.0.2.4:8191/?k=segreto", "http://192.0.2.4/#segreto", "http://utente:segreto@192.0.2.4:8191", "http://utente:segreto@192.0.2.4:porta"} {
		db := map[string]string{SolverKey: v}
		if _, err := cfg.WithSettings(db); err == nil || !strings.Contains(err.Error(), SolverKey) || strings.Contains(err.Error(), "segreto") {
			t.Errorf("%q: %v", v, err)
		}
		if got := cfg.SolverURL(db); got != "" {
			t.Errorf("%q in force as %q", v, got)
		}
	}
}

// A password in the address of the environment works as before, and is never
// shown.
func TestSolverPasswordOfTheEnvironment(t *testing.T) {
	const env = "http://utente:segreto@192.0.2.4:8191"
	cfg, err := loadEnv(t, map[string]string{SolverKey: env})
	if err != nil || cfg.SolverURL(nil) != env || cfg.SettingValue(SolverKey) != "http://192.0.2.4:8191" {
		t.Fatalf("%q, %q, %v", cfg.SolverURL(nil), cfg.SettingValue(SolverKey), err)
	}
	var b bytes.Buffer
	slog.New(slog.NewTextHandler(&b, nil)).Info("x", "config", cfg)
	if s := b.String(); strings.Contains(s, "segreto") || !strings.Contains(s, "192.0.2.4:8191") {
		t.Errorf("log: %s", s)
	}
}
