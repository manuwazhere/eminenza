package config

import "testing"

func TestPlayerSettings(t *testing.T) {
	cfg, err := loadEnv(t, nil)
	if err != nil || !cfg.Player || cfg.FFmpegPath != "" || cfg.FFprobePath != "" {
		t.Fatalf("by default: %v %q %q, %v", cfg.Player, cfg.FFmpegPath, cfg.FFprobePath, err)
	}
	cfg, err = cfg.WithSettings(map[string]string{"PLAYER": "off", "FFMPEG_PATH": " /opt/ffmpeg ", "FFPROBE_PATH": "/opt/ffprobe"})
	if err != nil || cfg.Player || cfg.FFmpegPath != "/opt/ffmpeg" || cfg.SettingValue("FFPROBE_PATH") != "/opt/ffprobe" || cfg.SettingValue("PLAYER") != "off" {
		t.Errorf("from the database: %v %q %q, %v", cfg.Player, cfg.FFmpegPath, cfg.FFprobePath, err)
	}
	for k, v := range map[string]string{"PLAYER": "sì", "FFMPEG_PATH": "ffmpeg", "FFPROBE_PATH": "/opt/\nffprobe"} {
		if _, err := cfg.WithSettings(map[string]string{k: v}); err == nil {
			t.Errorf("%s=%q is taken", k, v)
		}
	}
}

// PLAYER_SPACE_GIB: one decimal, with the comma too, from 1 to 50; the value of
// the database is the one of the next film (message 662).
func TestPlayerSpace(t *testing.T) {
	var cfg Config
	for v, want := range map[string]int64{"1": 1 << 30, "2,5": 5 << 29, " 50 ": 50 << 30} {
		if c, err := cfg.WithSettings(map[string]string{"PLAYER_SPACE_GIB": v}); err != nil || c.PlayerSpaceWith(nil) != want || cfg.PlayerSpaceWith(map[string]string{"PLAYER_SPACE_GIB": v}) != want {
			t.Errorf("%q: %v, %v", v, c.PlayerSpace, err)
		}
	}
	for _, v := range []string{"0", "0.9", "51", "2.55", "", "NaN", "tanto"} {
		if _, err := cfg.WithSettings(map[string]string{"PLAYER_SPACE_GIB": v}); err == nil {
			t.Errorf("%q is taken", v)
		}
	}
}
