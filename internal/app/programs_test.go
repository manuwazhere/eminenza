package app

import (
	"context"
	"maps"
	"os"
	"path/filepath"
	"testing"

	"github.com/manuwazhere/eminenza/internal/view"
)

// The paths of ffmpeg and ffprobe in the downloads, in the library or in the
// data are refused by the save, and by the form with a sentence of its own.
func TestProgramsOfOthersAreNotSaved(t *testing.T) {
	t.Parallel()
	st := openStore(t)
	env := embeddedConfig(t)
	env.MoviesDir, env.TVDir, env.DownloadDir, env.DataDir = t.TempDir(), t.TempDir(), t.TempDir(), t.TempDir()
	s := NewSettings(env, st, nil)
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(env.MoviesDir, link); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{env.DownloadDir + "/ffmpeg", env.MoviesDir, env.TVDir + "/x/ffmpeg", env.DataDir + "/ffmpeg", link + "/ffmpeg"} {
		for _, k := range []string{"FFMPEG_PATH", "FFPROBE_PATH"} {
			set := map[string]string{k: path}
			if err := s.SaveSettings(context.Background(), set, nil); err == nil {
				t.Errorf("%s=%s saved", k, path)
			}
			if ch := view.CheckSettingsForm(env, nil, nil, maps.Clone(set), nil); ch.Errors[k] == "" {
				t.Errorf("%s=%s taken by the form", k, path)
			}
		}
	}
	if err := s.SaveSettings(context.Background(), map[string]string{"FFMPEG_PATH": "/usr/bin/ffmpeg"}, nil); err != nil {
		t.Error(err)
	}
}
