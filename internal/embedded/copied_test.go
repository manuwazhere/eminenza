package embedded

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/store"
)

// copiedSetup is a torrent "Film" complete and retiring, already over the minimum
// ratio, whose data were copied and restored (store.Adapt) on a folder with
// another name; change is what happened to the files meanwhile, in that folder.
// The data wait still for the person, and no engine is open.
func copiedSetup(t *testing.T, role Role, change func(dir string)) (Config, string, []byte) {
	t.Helper()
	ctx := context.Background()
	cfg := testConfig(t)
	data := makeTorrent(t, cfg.DownloadDir, "Film", 64<<10, map[string]int{"a.mkv": 512 << 10, "b.mkv": 512 << 10})
	hs := mustHashes(t, data)
	e := open(t, cfg)
	if err := e.Add(ctx, download.AddOptions{Files: []download.TorrentFile{{Data: data}}}); err != nil {
		t.Fatal(err)
	}
	wholeNoted(t, e, hs.V1)
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	setRole(t, cfg, hs.V1, role, 4<<20)
	was, now := cfg.DownloadDir, filepath.Join(t.TempDir(), "altrove")
	if err := os.Rename(was, now); err != nil {
		t.Fatal(err)
	}
	if change != nil {
		change(filepath.Join(now, "Film"))
	}
	move := func(p string) (string, error) { return strings.Replace(p, was, now, 1), nil }
	if err := cfg.DB.(*store.Store).Adapt(ctx, move, nil, nil); err != nil {
		t.Fatal(err)
	}
	cfg.DownloadDir, cfg.StateDir = now, t.TempDir() // the restore puts the state aside
	cfg.SeedRatioMin, cfg.SampleEvery = 1, 50*time.Millisecond
	cfg.FromCopy, cfg.Waiting = true, true
	return cfg, hs.V1, data
}

// wholeNoted waits until the sampler has seen the torrent complete: from then its
// row has complete_at.
func wholeNoted(t *testing.T, e *Engine, hash string) {
	t.Helper()
	untilTrue(t, "the torrent complete", func() bool {
		en, err := e.findAny(hash)
		if err != nil {
			t.Fatal(err)
		}
		e.mu.Lock()
		defer e.mu.Unlock()
		return !en.complete.IsZero()
	})
}

// rounds lets the sampler do many more rounds than a removal needs, once the
// torrent is no more checked.
func rounds(t *testing.T, e *Engine, hash string) *entry {
	t.Helper()
	var en *entry
	untilTrue(t, "the check of the start", func() bool {
		var err error
		if en, err = e.findAny(hash); err != nil {
			t.Fatalf("the torrent is gone: %v", err)
		}
		tor := e.torrentOf(en)
		return tor.State != download.StateSettling && !tor.Checking
	})
	time.Sleep(600 * time.Millisecond)
	if _, err := e.findAny(hash); err != nil {
		t.Fatalf("the torrent is gone: %v", err)
	}
	return en
}

func untilTrue(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(20 * time.Second); !ok(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("%s: not in 20 s", what)
		}
	}
}

// Over the minimum since before the copy, a retiring torrent stays as it is until
// the person goes on, through any number of starts; then it goes, with its files.
func TestACopiedRetiringTorrentWaitsForThePerson(t *testing.T) {
	t.Parallel()
	cfg, hash, _ := copiedSetup(t, Retiring, nil)
	film := filepath.Join(cfg.DownloadDir, "Film")
	for range 2 {
		e := open(t, cfg)
		rounds(t, e, hash)
		if err := e.Close(); err != nil {
			t.Fatal(err)
		}
		if r := savedRow(t, cfg, hash); r.Role != string(Retiring) || !r.OwnedAt.Equal(store.OwnedByCopy) || !strings.HasPrefix(r.ContentPath, cfg.DownloadDir) {
			t.Fatalf("row %+v", r)
		}
	}
	cfg.Waiting = false
	e := open(t, cfg)
	waitGone(t, e, hash)
	untilTrue(t, "its files gone", func() bool { return !exists(film) })
}

// What is not whole here stays, stopped, before and after «Riprendi», and takes
// no file away: nor is a file changed here ever written over, with a peer that
// has all the data.
func TestACopiedRetiringTorrentNotWholeStays(t *testing.T) {
	t.Parallel()
	other := make([]byte, 512<<10) // the same size
	for name, c := range map[string]struct {
		change func(dir string) error
		left   []string
	}{
		"a file missing": {func(d string) error { return os.Remove(filepath.Join(d, "a.mkv")) }, []string{"b.mkv"}},
		"all missing":    {func(d string) error { return os.RemoveAll(d) }, nil},
		"changed":        {func(d string) error { return os.WriteFile(filepath.Join(d, "a.mkv"), other, 0o644) }, []string{"a.mkv", "b.mkv"}},
		"shorter":        {func(d string) error { return os.WriteFile(filepath.Join(d, "a.mkv"), other[:9], 0o644) }, []string{"a.mkv", "b.mkv"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			cfg, hash, _ := copiedSetup(t, Retiring, func(d string) {
				if err := c.change(d); err != nil {
					t.Fatal(err)
				}
			})
			for _, waiting := range []bool{true, false, false} {
				cfg.Waiting = waiting
				e := open(t, cfg)
				en := rounds(t, e, hash)
				if tor := e.torrentOf(en); tor.State != download.StateError || tor.Detail != "missing files" || tor.Role != Retiring {
					t.Errorf("waiting %v: %s (%s), %s", waiting, tor.State, tor.Detail, tor.Role)
				}
				if err := e.Close(); err != nil {
					t.Fatal(err)
				}
				for _, f := range c.left {
					b, err := os.ReadFile(filepath.Join(cfg.DownloadDir, "Film", f))
					if err != nil || f == "a.mkv" && strings.Trim(string(b), "\x00") != "" {
						t.Errorf("waiting %v: %s is not as it was: %v", waiting, f, err)
					}
				}
			}
		})
	}
}

// A file that goes, or changes its size, after the check of the start holds it too.
func TestACopiedRetiringTorrentLosesAFileLater(t *testing.T) {
	t.Parallel()
	cfg, hash, _ := copiedSetup(t, Retiring, nil)
	cfg.Waiting, cfg.SeedRatioMin = false, 100
	e := open(t, cfg)
	rounds(t, e, hash)
	if err := os.Remove(filepath.Join(cfg.DownloadDir, "Film", "a.mkv")); err != nil {
		t.Fatal(err)
	}
	e.mu.Lock()
	e.seedMin = 1
	e.mu.Unlock()
	time.Sleep(600 * time.Millisecond)
	if _, err := e.findAny(hash); err != nil || !exists(filepath.Join(cfg.DownloadDir, "Film", "b.mkv")) {
		t.Errorf("gone without one of its files: %v", err)
	}
}

// Whole and over the minimum, but another torrent of the database has the same
// place: it goes and its files stay.
func TestACopiedRetiringTorrentLeavesTheFilesOfAnother(t *testing.T) {
	t.Parallel()
	cfg, hash, _ := copiedSetup(t, Retiring, nil)
	film := filepath.Join(cfg.DownloadDir, "Film")
	h := strings.Repeat("7", 40)
	keepRow(t, cfg, store.EngineTorrent{Hash: h, V1: h, Role: "manual", Paused: true, Magnet: "magnet:?xt=urn:btih:" + h, ContentPath: film})
	e := open(t, cfg)
	rounds(t, e, hash)
	e.Close()
	cfg.Waiting = false
	e = open(t, cfg)
	waitGone(t, e, hash)
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	if !exists(filepath.Join(film, "a.mkv")) || !exists(filepath.Join(film, "b.mkv")) {
		t.Error("the files of another torrent are gone")
	}
}

// A row that cannot be read waits for the person too, then goes without its files.
func TestACopiedRetiringTorrentUnreadable(t *testing.T) {
	t.Parallel()
	cfg, _, _ := copiedSetup(t, Manual, nil)
	h := strings.Repeat("9", 40)
	keepRow(t, cfg, store.EngineTorrent{Hash: h, V1: h, Role: "retiring", Metainfo: []byte("no"), ContentPath: filepath.Join(cfg.DownloadDir, "Film"),
		CompleteAt: time.Now(), OwnedAt: store.OwnedByCopy})
	open(t, cfg).Close()
	savedRow(t, cfg, h)
	cfg.Waiting = false
	open(t, cfg).Close()
	for _, r := range savedRows(t, cfg) {
		if r.Hash == h {
			t.Error("the row is still there")
		}
	}
	if !exists(filepath.Join(cfg.DownloadDir, "Film", "a.mkv")) {
		t.Error("its files are gone")
	}
}

// A removal cut halfway after «Riprendi» ends at the next start.
func TestACopiedRetiringTorrentCutHalfway(t *testing.T) {
	old := testCrashInRemove
	defer func() { testCrashInRemove = old }()
	for _, at := range []string{"marked", "dropped", "files"} {
		cfg, _, _ := copiedSetup(t, Retiring, nil)
		cfg.Waiting = false
		cut := make(chan struct{}, 1)
		testCrashInRemove = func(stage string) bool {
			if stage == at {
				cut <- struct{}{}
			}
			return stage == at
		}
		e := open(t, cfg)
		select {
		case <-cut:
		case <-time.After(20 * time.Second):
			t.Fatalf("%s: never there", at)
		}
		e.Close()
		testCrashInRemove = old
		open(t, cfg).Close()
		if rows := savedRows(t, cfg); len(rows) != 0 || exists(filepath.Join(cfg.DownloadDir, "Film")) {
			t.Errorf("%s: %d rows, files there %v", at, len(rows), exists(filepath.Join(cfg.DownloadDir, "Film")))
		}
	}
}

// A file changed here, with the same size, is not written over by any torrent of
// a copy, with a peer that has the data: before «Riprendi», after it, and after a
// start that was killed.
func TestAFileChangedSinceTheCopyIsNotFetchedOver(t *testing.T) {
	t.Parallel()
	for _, role := range []Role{Managed, Retiring, Manual} {
		t.Run(string(role), func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			scfg := testConfig(t)
			var changed string
			cfg, hash, data := copiedSetup(t, role, func(dir string) {
				changed = filepath.Join(dir, "a.mkv")
				if err := os.CopyFS(filepath.Join(scfg.DownloadDir, "Film"), os.DirFS(dir)); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(changed, make([]byte, 512<<10), 0o644); err != nil {
					t.Fatal(err)
				}
			})
			s := newEngine(t, scfg)
			if err := s.Add(ctx, download.AddOptions{Files: []download.TorrentFile{{Data: data}}}); err != nil {
				t.Fatal(err)
			}
			settled(t, s, hash, 1)
			for i, waiting := range []bool{true, false, false} {
				cfg.Waiting = waiting
				if i == 2 { // as after a kill at the first start
					if err := os.RemoveAll(cfg.StateDir); err != nil {
						t.Fatal(err)
					}
				}
				e := open(t, cfg)
				en, err := e.findAny(hash)
				if err != nil {
					t.Fatal(err)
				}
				en.t.AddPeers(directPeers([]string{peerAddr(t, s)}))
				rounds(t, e, hash)
				time.Sleep(time.Second)
				if err := e.Close(); err != nil && !errors.Is(err, context.Canceled) {
					t.Fatal(err)
				}
				b, err := os.ReadFile(changed)
				if err != nil || strings.Trim(string(b), "\x00") != "" {
					t.Fatalf("start %d: the file changed here was written over (%v)", i, err)
				}
			}
		})
	}
}

// A file of the library changed here after the start that read it, with the same
// size, and then a stop that was not clean: it is read again with the data
// stopped, and not fetched over.
func TestAFileChangedBeforeAnUncleanStopIsNotFetchedOver(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	scfg := testConfig(t)
	cfg, hash, data := copiedSetup(t, Managed, func(dir string) {
		if err := os.CopyFS(filepath.Join(scfg.DownloadDir, "Film"), os.DirFS(dir)); err != nil {
			t.Fatal(err)
		}
	})
	s := newEngine(t, scfg)
	if err := s.Add(ctx, download.AddOptions{Files: []download.TorrentFile{{Data: data}}}); err != nil {
		t.Fatal(err)
	}
	settled(t, s, hash, 1)
	e := open(t, cfg)
	rounds(t, e, hash)
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	library := filepath.Join(t.TempDir(), "a.mkv")
	if err := os.Link(filepath.Join(cfg.DownloadDir, "Film", "a.mkv"), library); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(library, make([]byte, 512<<10), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(cfg.StateDir, shutdownFile)); err != nil { // as after a power cut
		t.Fatal(err)
	}
	e = open(t, cfg)
	en, err := e.findAny(hash)
	if err != nil {
		t.Fatal(err)
	}
	en.t.AddPeers(directPeers([]string{peerAddr(t, s)}))
	rounds(t, e, hash)
	time.Sleep(time.Second)
	if b, err := os.ReadFile(library); err != nil || strings.Trim(string(b), "\x00") != "" {
		t.Fatalf("the file of the library was written over (%v)", err)
	}
	if tor := e.torrentOf(en); tor.Detail != "missing files" {
		t.Errorf("the torrent: %s %s", tor.State, tor.Detail)
	}
}

// A retiring torrent of a copy removed by hand: with its files when they are all
// its own, without them when one is another.
func TestACopiedRetiringTorrentRemovedByHand(t *testing.T) {
	t.Parallel()
	for _, own := range []bool{true, false} {
		t.Run(fmt.Sprint(own), func(t *testing.T) {
			t.Parallel()
			cfg, hash, _ := copiedSetup(t, Retiring, func(dir string) {
				if !own {
					if err := os.WriteFile(filepath.Join(dir, "a.mkv"), []byte("another"), 0o644); err != nil {
						t.Fatal(err)
					}
				}
			})
			e := open(t, cfg)
			rounds(t, e, hash)
			err := e.RemoveAs(context.Background(), hash, Retiring, true, false)
			if own != (err == nil) || !own && (!errors.Is(err, download.ErrFilesKept) || !errors.Is(err, download.ErrFilesNotOwn)) {
				t.Errorf("removed: %v", err)
			}
			if there := exists(filepath.Join(cfg.DownloadDir, "Film", "a.mkv")); there == own {
				t.Errorf("the file there: %v", there)
			}
			if _, err := e.findAny(hash); err == nil {
				t.Error("the torrent is still there")
			}
		})
	}
}

// Before the person goes on no row goes at a start, of those made retiring
// meanwhile either.
func TestNoRetiringTorrentGoesWhileWaiting(t *testing.T) {
	t.Parallel()
	cfg, hash, _ := copiedSetup(t, Managed, nil)
	e := open(t, cfg)
	rounds(t, e, hash)
	if err := e.Retire(context.Background(), hash); err != nil {
		t.Fatal(err)
	}
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Join(cfg.DownloadDir, "Film")); err != nil {
		t.Fatal(err)
	}
	e = open(t, cfg)
	rounds(t, e, hash)
}
