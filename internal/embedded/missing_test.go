package embedded

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/indexer"
)

// checkFilesAlways makes torrentOf look at the disk at every read.
func checkFilesAlways(t *testing.T) {
	old := filesCheckEvery.Load()
	filesCheckEvery.Store(0)
	t.Cleanup(func() { filesCheckEvery.Store(old) })
}

// A complete torrent whose file is deleted by hand is in error, "missing
// files", and stops: nothing is fetched again and the file stays missing.
// The disk is looked at once every filesCheckEvery, not at every read.
func TestMissingFileOfACompleteTorrent(t *testing.T) {
	s, _, hs := seeder(t, "Film", map[string]int{"film.mkv": 2 << 20, "extra/info.nfo": 1000})
	l := newEngine(t, testConfig(t))
	ctx := context.Background()
	if err := l.Add(ctx, download.AddOptions{URLs: []string{magnetTo(hs.V1, "Film", peerAddr(t, s))}}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, l, hs.V1, 30*time.Second, func(tor download.Torrent) bool { return tor.Progress == 1 })
	film := filepath.Join(l.SaveRoot(), "Film", "film.mkv")
	if err := os.Remove(film); err != nil {
		t.Fatal(err)
	}
	if got, _ := l.Get(ctx, hs.V1); got.State != download.StateActive {
		t.Errorf("read within filesCheckEvery of the last look = %v (%s), want what was seen then (active)", got.State, got.Detail)
	}

	checkFilesAlways(t)
	got, err := l.Get(ctx, hs.V1)
	if err != nil || got.State != download.StateError || got.Detail != "missing files" {
		t.Fatalf("Get after the file was deleted = %+v, %v; want error (missing files)", got, err)
	}
	if got.Invalid {
		t.Errorf("a torrent with missing files is not invalid: %+v", got)
	}
	if list, _ := l.List(ctx); len(list) != 1 || list[0].State != download.StateError {
		t.Errorf("List = %+v, want the torrent in error", list)
	}
	en, _ := l.find("test", hs.V1)
	st := en.t.Stats()
	read := st.BytesReadUsefulData.Int64()
	time.Sleep(2 * time.Second)
	if _, err := os.Stat(film); !os.IsNotExist(err) {
		t.Errorf("deleted file: %v, want it still missing", err)
	}
	st = en.t.Stats()
	if now := st.BytesReadUsefulData.Int64(); now != read {
		t.Errorf("read %d bytes of data after the file went missing", now-read)
	}
	// Back on the disk, it stays in error until it is checked again
	// (Recheck, TestRecheckFindsTheFileBack).
	os.WriteFile(film, make([]byte, 2<<20), 0o644)
	if got, _ := l.Get(ctx, hs.V1); got.State != download.StateError {
		t.Errorf("file back = %v, want still in error", got.State)
	}
}

// The flusher looks at the files of every torrent on its own: a file deleted
// from a torrent added by hand (List never shows it) gives the WARN and stops
// the torrent with no List or Get at all.
func TestMissingFileFoundWithoutAnyList(t *testing.T) {
	rec := recordLog(t)
	cfg := testConfig(t)
	data := makeTorrent(t, cfg.DownloadDir, "Film", 64<<10, map[string]int{"film.mkv": 1 << 20})
	hs := mustHashes(t, data)
	e := newEngine(t, cfg)
	if err := e.AddManual(context.Background(), download.AddOptions{Files: []download.TorrentFile{{Data: data}}}); err != nil {
		t.Fatal(err)
	}
	en, err := e.findAny(hs.V1)
	if err != nil {
		t.Fatal(err)
	}
	waitComplete(t, e, en)
	checkFilesAlways(t)
	if err := os.Remove(filepath.Join(cfg.DownloadDir, "Film", "film.mkv")); err != nil {
		t.Fatal(err)
	}
	w := waitWarn(t, rec, "embedded: a file of the torrent is missing on the disk; the torrent is stopped")
	if recAttr(w, "hash") != hs.V1 || recAttr(w, "file") != "Film/film.mkv" {
		t.Errorf("warning = hash %s, file %s", recAttr(w, "hash"), recAttr(w, "file"))
	}
	e.mu.Lock()
	missing := en.missing
	e.mu.Unlock()
	if missing == "" {
		t.Error("the torrent is not stopped for its missing file")
	}
	n := 0
	for _, m := range rec.messages() {
		if m == "embedded: a file of the torrent is missing on the disk; the torrent is stopped" {
			n++
		}
	}
	time.Sleep(1500 * time.Millisecond) // more rounds of the flusher
	for _, m := range rec.messages() {
		if m == "embedded: a file of the torrent is missing on the disk; the torrent is stopped" {
			n--
		}
	}
	if n != 0 {
		t.Errorf("the WARN came again on later rounds")
	}
}

// A file shorter than its length, in a complete torrent, is missing too.
func TestShortFileOfACompleteTorrent(t *testing.T) {
	s, _, hs := seeder(t, "Film", map[string]int{"film.mkv": 1 << 20, "extra/info.nfo": 1000})
	checkFilesAlways(t)
	if err := os.Truncate(filepath.Join(s.SaveRoot(), "Film", "extra", "info.nfo"), 10); err != nil {
		t.Fatal(err)
	}
	got, err := s.Get(context.Background(), hs.V1)
	if err != nil || got.State != download.StateError {
		t.Errorf("Get with a short file = %+v, %v; want error", got, err)
	}
}

// classicChild is set in the process that TestMissingFileWhileDownloading
// starts again with the classic file storage.
const classicChild = "EMINENZA_TEST_CLASSIC_CHILD"

// While a torrent downloads, its files may be short or not there yet
// (classic writes a file only when its pieces come): that is not "missing
// files". Deleting a file with checked pieces in it is. The test runs with
// the file storage of the engine (classic: DisableMmap, engine.go), and
// again in a child process, as it did when the tests ran with mmap and only
// the child had classic; it must see a file short or not there during the
// download.
func TestMissingFileWhileDownloading(t *testing.T) {
	classic := os.Getenv(classicChild) != ""
	if !classic {
		t.Run("classic", func(t *testing.T) {
			cmd := exec.Command(os.Args[0], "-test.run=^TestMissingFileWhileDownloading$", "-test.count=1", "-test.v")
			cmd.Env = append(os.Environ(), classicChild+"=1")
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("child with classic: %v\n%s", err, out)
			}
			t.Logf("child with classic:\n%s", out)
		})
	}
	checkFilesAlways(t)
	cfg := testConfig(t)
	data := makeTorrent(t, cfg.DownloadDir, "Film", 256<<10, map[string]int{"a.mkv": 3 << 20, "b.mkv": 3 << 20})
	hs, err := indexer.TorrentHashes(data)
	if err != nil {
		t.Fatal(err)
	}
	cfg.UploadLimit = 1 << 20
	s := newEngine(t, cfg)
	ctx := context.Background()
	if err := s.Add(ctx, download.AddOptions{Files: []download.TorrentFile{{Data: data}}}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, s, hs.V1, 20*time.Second, func(tor download.Torrent) bool { return tor.Progress == 1 })

	l := newEngine(t, testConfig(t))
	if err := l.Add(ctx, download.AddOptions{URLs: []string{magnetTo(hs.V1, "Film", peerAddr(t, s))}}); err != nil {
		t.Fatal(err)
	}
	samples, partial := 0, 0
	var got download.Torrent
	deadline := time.Now().Add(60 * time.Second)
	for time.Now().Before(deadline) {
		if got, err = l.Get(ctx, hs.V1); err != nil {
			t.Fatal(err)
		}
		if got.State == download.StateError {
			t.Fatalf("in error while downloading at %.0f%%: %+v", got.Progress*100, got)
		}
		if got.Size > 0 {
			samples++
			for _, f := range []string{"a.mkv", "b.mkv"} {
				if st, err := os.Stat(filepath.Join(l.SaveRoot(), "Film", f)); err != nil || st.Size() < 3<<20 {
					partial++
					break
				}
			}
		}
		if got.Progress >= 0.4 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if got.Progress < 0.4 || got.Progress == 1 {
		t.Fatalf("progress %.2f after %d samples: want between 40%% and 100%% to delete a file halfway", got.Progress, samples)
	}
	t.Logf("classic %v: %d samples, %d with a file short or not there", classic, samples, partial)
	if classic && partial == 0 {
		t.Fatal("with classic no file was ever short or missing during the download: the test proves nothing")
	}

	files, err := l.Files(ctx, hs.V1)
	if err != nil {
		t.Fatal(err)
	}
	var started string
	for _, f := range files {
		if f.Progress > 0 {
			started = f.Name
			break
		}
	}
	if started == "" {
		t.Fatalf("no file with a checked piece at %.0f%%: %+v", got.Progress*100, files)
	}
	if err := os.Remove(filepath.Join(l.SaveRoot(), filepath.FromSlash(started))); err != nil {
		t.Fatal(err)
	}
	if got, err := l.Get(ctx, hs.V1); err != nil || got.State != download.StateError {
		t.Errorf("Get after deleting %s halfway = %+v, %v; want error", started, got, err)
	}
}
