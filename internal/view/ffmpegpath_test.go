package view

import (
	"testing"

	"github.com/manuwazhere/eminenza/internal/config"
)

// The paths of ffmpeg are in «Configurazione in uso» only when they are set:
// the box of the player says the versions alone.
func TestTheFFmpegPathsAreToldOnlyWhenSet(t *testing.T) {
	paths := func(c config.Config) map[string]string {
		got := map[string]string{}
		for _, g := range ConfigGroups(c) {
			for _, r := range g.Rows {
				if r.Name == "FFMPEG_PATH" || r.Name == "FFPROBE_PATH" {
					got[r.Name] = r.Value
				}
			}
		}
		return got
	}
	if got := paths(config.Config{}); len(got) != 0 {
		t.Errorf("not set, but told: %v", got)
	}
	got := paths(config.Config{FFmpegPath: "/opt/x/ffmpeg", FFprobePath: "/opt/x/ffprobe"})
	if got["FFMPEG_PATH"] != "/opt/x/ffmpeg" || got["FFPROBE_PATH"] != "/opt/x/ffprobe" {
		t.Errorf("paths: %v", got)
	}
}
