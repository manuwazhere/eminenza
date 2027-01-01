package app

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/config"
	"github.com/manuwazhere/eminenza/internal/download"
)

// The settings saved from the page are checked whole as serve checks them
// at the start: a set serve would refuse (the maximum ratio not above the
// minimum) is never written, nor an unknown name; a good one is written and
// a removed one goes, in one transaction.
func TestSettingsSaveChecksAsServe(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := openStore(t)
	env := embeddedConfig(t)
	env.SeedRatioMin = 1 // as config.Load gives it with nothing in the environment
	s := NewSettings(env, st, nil)
	if err := s.SaveSettings(ctx, map[string]string{"SEED_RATIO_MIN": "2", "SEED_RATIO_MAX": "1.5"}, nil); err == nil {
		t.Fatal("a maximum below the minimum was saved")
	}
	if err := s.SaveSettings(ctx, map[string]string{"QBT_PASS": "x"}, nil); err == nil {
		t.Fatal("a name that is not a setting was saved")
	}
	if v, _ := st.Settings(ctx); len(v) != 0 {
		t.Fatalf("settings after two refusals = %v, want none", v)
	}
	if err := s.SaveSettings(ctx, map[string]string{"SEED_RATIO_MIN": "2", "SEED_RATIO_MAX": "3", "TORRENT_DOWNLOAD_KIB": "300"}, nil); err != nil {
		t.Fatal(err)
	}
	// Removing the minimum leaves 1 (the environment) below the maximum: fine.
	if err := s.SaveSettings(ctx, nil, []string{"SEED_RATIO_MIN"}); err != nil {
		t.Fatal(err)
	}
	// Setting the maximum to the minimum of the environment is refused, and
	// the removal sent with it does not happen either.
	if err := s.SaveSettings(ctx, map[string]string{"SEED_RATIO_MAX": "1"}, []string{"TORRENT_DOWNLOAD_KIB"}); err == nil {
		t.Fatal("a maximum equal to the minimum was saved")
	}
	v, _ := st.Settings(ctx)
	if len(v) != 2 || v["SEED_RATIO_MAX"] != "3" || v["TORRENT_DOWNLOAD_KIB"] != "300" {
		t.Errorf("settings = %v, want the maximum 3 and the limit 300", v)
	}
}

// The settings in force applied to the engine at once: limits, ratios and
// the queue; the encryption waits for the next start. Without the engine
// (qBittorrent) nothing is applied and nothing fails.
func TestSettingsApplyToTheEngine(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	env := embeddedConfig(t)
	st := openStore(t)
	d, closeDL, err := OpenDownloader(env, st)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { closeDL() })
	s := NewSettings(env, st, d)
	values := map[string]string{"TORRENT_DOWNLOAD_KIB": "300", "TORRENT_UPLOAD_KIB": "40", "SEED_RATIO_MIN": "1.5", "SEED_RATIO_MAX": "4",
		"TORRENT_MAX_ACTIVE": "2", "TORRENT_ENCRYPTION": config.EncryptionRequire}
	if err := s.SaveSettings(ctx, values, nil); err != nil {
		t.Fatal(err)
	}
	cfg, err := CheckSettings(env, values)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.ApplySettings(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	c := d.(download.Controller)
	if down, up := c.RateLimits(); down != 300*1024 || up != 40*1024 {
		t.Errorf("limits = %d, %d", down, up)
	}
	if lo, hi := c.SeedRatios(); lo != 1.5 || hi != 4 {
		t.Errorf("ratios = %g, %g", lo, hi)
	}
	if n := c.MaxActive(); n != 2 {
		t.Errorf("downloads at once = %d", n)
	}

	bare := NewSettings(env, st, nil)
	if err := bare.ApplySettings(ctx, cfg); err != nil {
		t.Errorf("without the engine: %v", err)
	}
	if bare.Environment().TorrentEncryption != env.TorrentEncryption {
		t.Error("Environment is not the environment")
	}
}

// refusingEngine is an engine that takes none of the settings.
type refusingEngine struct{ download.Controller }

var errRefused = errors.New("engine closed")

func (refusingEngine) SetRateLimits(context.Context, int64, int64) error     { return errRefused }
func (refusingEngine) SetSeedRatios(context.Context, float64, float64) error { return errRefused }
func (refusingEngine) SetMaxActive(context.Context, int) error               { return errRefused }

// An engine that does not take them: the error tells each part, and the
// values stay saved for the next start.
func TestSettingsApplyRefused(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := openStore(t)
	s := &Settings{Env: embeddedConfig(t), Store: st, Engine: refusingEngine{}}
	if err := s.SaveSettings(ctx, map[string]string{"TORRENT_MAX_ACTIVE": "3"}, nil); err != nil {
		t.Fatal(err)
	}
	err := s.ApplySettings(ctx, s.Env)
	if !errors.Is(err, errRefused) {
		t.Fatalf("apply = %v, want the refusal", err)
	}
	for _, part := range []string{"speed limits", "seeding ratios", "downloads at once"} {
		if !containsText(err.Error(), part) {
			t.Errorf("error %q does not tell %s", err, part)
		}
	}
	if v, _ := st.Settings(ctx); v["TORRENT_MAX_ACTIVE"] != "3" {
		t.Errorf("settings after a refused apply = %v, want the value kept", v)
	}
}

func containsText(s, sub string) bool { return strings.Contains(s, sub) }
