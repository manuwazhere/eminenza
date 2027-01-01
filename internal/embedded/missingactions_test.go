package embedded

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/indexer"
)

// inClassic runs the test again in a child process with the classic file
// storage, the one of the app, and reports whether this is the child: the
// parent stops there. With mmap (the tests' default) a file moved away
// stays mapped and is read as if it were there, so a check again would
// find its data.
func inClassic(t *testing.T) bool {
	t.Helper()
	if os.Getenv(classicChild) != "" {
		return true
	}
	cmd := exec.Command(os.Args[0], "-test.run=^"+t.Name()+"$", "-test.count=1", "-test.v")
	cmd.Env = append(os.Environ(), classicChild+"=1")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("child with classic: %v\n%s", err, out)
	}
	if !strings.Contains(string(out), "--- PASS: "+t.Name()) {
		t.Fatalf("child with classic did not pass:\n%s", out)
	}
	return false
}

// missingSetup is a leecher that downloaded a torrent of two files from a
// seeder on loopback, and then lost a.mkv on its disk (moved to aside): in
// error, stopped.
func missingSetup(t *testing.T) (s, l *Engine, hs indexer.Hashes, lcfg Config, aside string) {
	t.Helper()
	checkFilesAlways(t)
	s, _, hs = seeder(t, "Film", map[string]int{"a.mkv": 1 << 20, "b.mkv": 1 << 20})
	lcfg = testConfig(t)
	l = newEngine(t, lcfg)
	ctx := context.Background()
	if err := l.Add(ctx, download.AddOptions{URLs: []string{magnetTo(hs.V1, "Film", peerAddr(t, s))}}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, l, hs.V1, 30*time.Second, func(tor download.Torrent) bool { return tor.Progress == 1 })
	aside = filepath.Join(t.TempDir(), "a.mkv")
	if err := os.Rename(filepath.Join(lcfg.DownloadDir, "Film", "a.mkv"), aside); err != nil {
		t.Fatal(err)
	}
	waitFor(t, l, hs.V1, 5*time.Second, func(tor download.Torrent) bool { return tor.State == download.StateError })
	return s, l, hs, lcfg, aside
}

// Recheck with the file still missing: the check finds less, the torrent
// goes back in error and nothing is fetched.
func TestRecheckWithTheFileStillMissing(t *testing.T) {
	if !inClassic(t) {
		return
	}
	_, l, hs, _, _ := missingSetup(t)
	ctx := context.Background()
	en, _ := l.find("test", hs.V1)
	st := en.t.Stats()
	read := st.BytesReadUsefulData.Int64()
	if err := l.Recheck(ctx, hs.V1); err != nil {
		t.Fatal(err)
	}
	got := waitFor(t, l, hs.V1, 10*time.Second, func(tor download.Torrent) bool { return tor.State == download.StateError })
	if got.Progress != 0.5 || got.Detail != "missing files" {
		t.Errorf("after the check = %+v; want in error at 50%%", got)
	}
	time.Sleep(1500 * time.Millisecond)
	st = en.t.Stats()
	if n := st.BytesReadUsefulData.Int64() - read; n != 0 {
		t.Errorf("%d bytes fetched after a check with the file missing", n)
	}
	if err := l.Resume(ctx, hs.V1); err == nil {
		t.Error("Resume of a torrent with a file missing went through")
	}
}

// The file put back: Recheck finds all the data, and the torrent is out of
// its error and seeds again.
func TestRecheckFindsTheFileBack(t *testing.T) {
	if !inClassic(t) {
		return
	}
	_, l, hs, lcfg, aside := missingSetup(t)
	ctx := context.Background()
	if err := os.Rename(aside, filepath.Join(lcfg.DownloadDir, "Film", "a.mkv")); err != nil {
		t.Fatal(err)
	}
	if got, _ := l.Get(ctx, hs.V1); got.State != download.StateError {
		t.Fatalf("file back, before the check = %v, want still in error", got.State)
	}
	if err := l.Recheck(ctx, hs.V1); err != nil {
		t.Fatal(err)
	}
	got := waitFor(t, l, hs.V1, 10*time.Second, func(tor download.Torrent) bool {
		return tor.State == download.StateActive && tor.Progress == 1
	})
	if got.Detail != "seeding" {
		t.Errorf("after the check = %+v, want seeding", got)
	}
}

// Redownload: out of the error, the pieces of the file missing come again
// from the seeder, and the file is the seeder's.
func TestRedownloadFetchesTheFileAgain(t *testing.T) {
	if !inClassic(t) {
		return
	}
	s, l, hs, lcfg, _ := missingSetup(t)
	ctx := context.Background()
	if err := l.Redownload(ctx, hs.V1); err != nil {
		t.Fatal(err)
	}
	waitWithPeer(t, l, hs.V1, peerAddr(t, s), 30*time.Second, func(tor download.Torrent) bool {
		return tor.State == download.StateActive && tor.Progress == 1
	})
	sameFile(t, filepath.Join(s.SaveRoot(), "Film", "a.mkv"), filepath.Join(lcfg.DownloadDir, "Film", "a.mkv"))
	if err := l.Redownload(ctx, hs.V1); err == nil {
		t.Error("Redownload of a torrent with no file missing went through")
	}
}

// Remove takes away a torrent of any role, with its files or without.
func TestRemoveAnyRole(t *testing.T) {
	t.Parallel()
	cfg := testConfig(t)
	ctx := context.Background()
	kept := makeTorrent(t, cfg.DownloadDir, "Resta", 64<<10, map[string]int{"": 64 << 10})
	gone := makeTorrent(t, cfg.DownloadDir, "Via", 64<<10, map[string]int{"x/a.mkv": 64 << 10})
	e := newEngine(t, cfg)
	for _, d := range [][]byte{kept, gone} {
		if err := e.AddManual(ctx, download.AddOptions{Files: []download.TorrentFile{{Data: d}}}); err != nil {
			t.Fatal(err)
		}
	}
	// Their files are on the disk: the first check of their pieces runs,
	// and Remove refuses a torrent being checked (ErrChecking).
	// Added by hand, they are not Get's: ListAll shows them.
	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		all, err := e.ListAll(ctx)
		checking := err != nil || len(all) != 2
		for _, tor := range all {
			checking = checking || tor.Checking
		}
		if !checking {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("still checked after 20s: %+v, %v", all, err)
		}
	}
	if err := e.Delete(ctx, mustHashes(t, gone).V1, true); err == nil {
		t.Error("Delete of a torrent added by hand went through")
	}
	if err := e.Remove(ctx, mustHashes(t, kept).V1, false); err != nil {
		t.Fatal(err)
	}
	if err := e.Remove(ctx, mustHashes(t, gone).V1, true); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(cfg.DownloadDir, "Resta")); err != nil {
		t.Errorf("files kept: %v", err)
	}
	if _, err := os.Stat(filepath.Join(cfg.DownloadDir, "Via")); !os.IsNotExist(err) {
		t.Errorf("files removed: %v, want gone", err)
	}
	if all, _ := e.ListAll(ctx); len(all) != 0 {
		t.Errorf("torrents left = %+v", all)
	}
}
