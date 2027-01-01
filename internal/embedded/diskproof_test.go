package embedded

import (
	"os"
	"path/filepath"
	"testing"
)

// The files of the complete torrents were deleted by hand, all of them: the
// file of a download not complete says that the disk is there (outcome 530,
// 4). The complete ones are in «missing files», the download goes on.
func TestADownloadProvesTheDisk(t *testing.T) {
	for _, tc := range []struct {
		name string
		file bool // the download has a file
	}{{"with a file", true}, {"with none", false}} {
		t.Run(tc.name, func(t *testing.T) {
			cfg, films := diskWorld(t, "Uno", "Due")
			half := halfOf(t, cfg)
			gone := []string{"Uno", "Due"}
			if !tc.file {
				gone = append(gone, "Mezzo")
			}
			for _, name := range gone {
				if err := os.RemoveAll(filepath.Join(cfg.DownloadDir, name)); err != nil {
					t.Fatal(err)
				}
			}
			e := open(t, cfg)
			for _, f := range films {
				inError(t, e, f.hash, "missing files")
			}
			if e.DiskGone() == tc.file {
				t.Errorf("DiskGone = %v", e.DiskGone())
			}
			if tc.file {
				received(t, e, half.diskFilm)
				settled(t, e, half.hash, 1)
			} else {
				inError(t, e, half.hash, "disk missing")
			}
			quiet(t, e, films...)
			if err := e.Close(); err != nil {
				t.Fatal(err)
			}
		})
	}
}
