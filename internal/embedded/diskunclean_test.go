package embedded

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/download"
)

// halfOf leaves in the state of cfg a torrent with its first file only, half
// of it.
func halfOf(t *testing.T, cfg Config) seededFilm {
	t.Helper()
	half := diskFilmOf(t, "Mezzo")
	copyTree(t, filepath.Join(half.dir, "Mezzo"), filepath.Join(cfg.DownloadDir, "Mezzo"))
	unlink(t, cfg.DownloadDir, "Mezzo", "b.mkv")
	e := open(t, cfg)
	if err := e.Add(context.Background(), download.AddOptions{Files: []download.TorrentFile{{Data: half.data}}}); err != nil {
		t.Fatal(err)
	}
	settled(t, e, half.hash, 0.5)
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	return half
}

// A stop that was not clean lost a piece of a download, and the starts after
// it do not find the disk (outcome 530, 1): the check waits for the start that
// finds it, and the download ends equal to the original.
func TestUncleanStopThenDiskAway(t *testing.T) {
	for _, starts := range []int{1, 2} {
		t.Run(map[int]string{1: "one start", 2: "two starts"}[starts], func(t *testing.T) {
			cfg, films := diskWorld(t, "Uno", "Due")
			half := halfOf(t, cfg)

			// The power goes: a piece marked complete is not on the disk.
			spoiled := filepath.Join(cfg.DownloadDir, "Mezzo", "a.mkv")
			f, err := os.OpenFile(spoiled, os.O_WRONLY, 0)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := f.WriteAt(make([]byte, filmPiece), filmPiece); err != nil {
				t.Fatal(err)
			}
			if err := f.Close(); err != nil {
				t.Fatal(err)
			}
			unclean := readMark(t, cfg)
			unclean.Clean = false
			writeMark(t, cfg, unclean)

			away := cfg.DownloadDir + "-altrove"
			if err := os.Rename(cfg.DownloadDir, away); err != nil {
				t.Fatal(err)
			}
			for range starts {
				e := open(t, cfg)
				inError(t, e, half.hash, "disk missing")
				if err := e.Close(); err != nil {
					t.Fatal(err)
				}
				if m := readMark(t, cfg); m.Clean || !m.Closed.Equal(unclean.Closed) {
					t.Errorf("mark after a start with the disk away = %+v, want %+v", m, unclean)
				}
			}
			if err := os.Rename(away, cfg.DownloadDir); err != nil {
				t.Fatal(err)
			}

			e := open(t, cfg)
			settled(t, e, films[0].hash, 1)
			waitFor(t, e, half.hash, 10*time.Second, func(tor download.Torrent) bool { return !tor.Checking })
			received(t, e, half.diskFilm)
			settled(t, e, half.hash, 1)
			if err := e.Close(); err != nil {
				t.Fatal(err)
			}
			for _, name := range []string{"a.mkv", "b.mkv"} {
				got, err := os.ReadFile(filepath.Join(cfg.DownloadDir, "Mezzo", name))
				if err != nil {
					t.Fatal(err)
				}
				want, err := os.ReadFile(filepath.Join(half.dir, "Mezzo", name))
				if err != nil {
					t.Fatal(err)
				}
				if !bytes.Equal(got, want) {
					t.Errorf("%s differs from the original", name)
				}
			}
			if m := readMark(t, cfg); !m.Clean {
				t.Error("mark after the start that found the disk: not clean")
			}
		})
	}
}
