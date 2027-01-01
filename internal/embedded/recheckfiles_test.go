package embedded

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/download"
)

// «Ricontrolla» reads the files as they are on the disk at that moment,
// whatever the library read of them before. These pass with the classic
// file storage of the library, the only one of the engine (DisableMmap,
// engine.go); with mmap they do not: it keeps a mapping of every file
// it has read, with the length and the file it had then (NOTES, 21
// November). Against a return to mmap, and for the update of the library.

// recheckFilesSetup is a torrent of one file of 16 pieces added with nothing
// on the disk, its first check over; src are the contents of its file and
// path where it goes.
func recheckFilesSetup(t *testing.T) (e *Engine, hash, path string, src []byte) {
	t.Helper()
	cfg := testConfig(t)
	made := t.TempDir()
	data := makeTorrent(t, made, "Film", 64<<10, map[string]int{"": 16 << 16})
	src, err := os.ReadFile(filepath.Join(made, "Film"))
	if err != nil {
		t.Fatal(err)
	}
	e = newEngine(t, cfg)
	if err := e.Add(context.Background(), download.AddOptions{Files: []download.TorrentFile{{Data: data}}}); err != nil {
		t.Fatal(err)
	}
	hash = mustHashes(t, data).V1
	en, err := e.findAny(hash)
	if err != nil {
		t.Fatal(err)
	}
	firstCheckOver(t, e, hash, en.t)
	return e, hash, filepath.Join(cfg.DownloadDir, "Film"), src
}

// recheckTo checks the torrent again and wants the progress it ends at.
func recheckTo(t *testing.T, e *Engine, hash, what string, want float64) {
	t.Helper()
	if err := e.Recheck(context.Background(), hash); err != nil {
		t.Fatalf("%s: %v", what, err)
	}
	got := waitFor(t, e, hash, 10*time.Second, func(tor download.Torrent) bool { return !tor.Checking })
	if got.Progress != want {
		t.Errorf("%s: after «Ricontrolla» = %+v, want progress %.4f", what, got, want)
	}
}

// damaged is src with 100 bytes of its sixth piece changed.
func damaged(src []byte) []byte {
	bad := append([]byte(nil), src...)
	for i := 5 << 16; i < 5<<16+100; i++ {
		bad[i] = ^bad[i]
	}
	return bad
}

// replace puts contents at path as mv or rsync do: written aside, then
// renamed over it (another file, not the same one written again).
func replace(t *testing.T, path string, contents []byte) {
	t.Helper()
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, contents, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(tmp, path); err != nil {
		t.Fatal(err)
	}
}

// A check while the file is copied finds what is there; one after the copy
// finds it all.
func TestRecheckWhileTheFileIsCopied(t *testing.T) {
	t.Parallel()
	e, hash, path, src := recheckFilesSetup(t)
	if err := os.WriteFile(path, src[:len(src)/4], 0o644); err != nil {
		t.Fatal(err)
	}
	recheckTo(t, e, hash, "a quarter copied", 0.25)
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Write(src[len(src)/4:]); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	recheckTo(t, e, hash, "copy finished", 1)
}

// A file replaced by another (a rename over it) is read as the new one:
// damaged, then whole again.
func TestRecheckAfterTheFileIsReplaced(t *testing.T) {
	t.Parallel()
	e, hash, path, src := recheckFilesSetup(t)
	if err := os.WriteFile(path, src, 0o644); err != nil {
		t.Fatal(err)
	}
	recheckTo(t, e, hash, "copied", 1)
	replace(t, path, damaged(src))
	recheckTo(t, e, hash, "replaced by a damaged copy", 15.0/16)
	replace(t, path, src)
	recheckTo(t, e, hash, "replaced by the good copy", 1)
}

// A file deleted is not there for the check, and one put back in its place
// is read as it is: damaged.
func TestRecheckAfterTheFileIsDeletedAndPutBack(t *testing.T) {
	t.Parallel()
	e, hash, path, src := recheckFilesSetup(t)
	if err := os.WriteFile(path, src, 0o644); err != nil {
		t.Fatal(err)
	}
	recheckTo(t, e, hash, "copied", 1)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	recheckTo(t, e, hash, "deleted", 0)
	if err := os.WriteFile(path, damaged(src), 0o644); err != nil {
		t.Fatal(err)
	}
	recheckTo(t, e, hash, "a damaged copy put back", 15.0/16)
}

// The engine opens its files with the classic file storage whatever
// TORRENT_STORAGE_DEFAULT_FILE_IO says: mmap, empty, or a value the library
// does not know. With mmap a file replaced under a torrent would not be
// seen by «Ricontrolla» (the mapping of the old file stays). It replaces
// the refusal of OpenDownloader without classic, and the start of the
// binary again with it, from before v1.63.0, whose library read the
// variable in an init (and panicked on a value it did not know).
func TestRecheckSeesAReplacedFileWhateverTheVariable(t *testing.T) {
	for _, v := range []string{"mmap", "", "MMAP"} {
		t.Run(fmt.Sprintf("%q", v), func(t *testing.T) {
			if v == "mmap" && probeAllowsMmap {
				t.Skip("the probes open the storage with mmap when it is asked for")
			}
			t.Setenv("TORRENT_STORAGE_DEFAULT_FILE_IO", v)
			e, hash, path, src := recheckFilesSetup(t)
			if err := os.WriteFile(path, src, 0o644); err != nil {
				t.Fatal(err)
			}
			recheckTo(t, e, hash, "copied", 1)
			replace(t, path, damaged(src))
			recheckTo(t, e, hash, "replaced by a damaged copy", 15.0/16)
		})
	}
}
