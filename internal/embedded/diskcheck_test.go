package embedded

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/store"
)

// The files of the complete torrents at a start (diskcheck.go; messages 510
// §4 and 512 §2, outcome 509 finding 1). Every test has a seeder on loopback
// that has all the data and dials in as long as it looks: a torrent that asks
// for what it lacks gets it, and the bytes received tell.

// diskFilm is a torrent the seeder has and the engine under test had whole.
type diskFilm struct {
	data []byte
	hash string
	name string
	addr string // the seeder's
	size int64
}

const filmPiece = 64 << 10

// diskWorld is an engine that has whole the torrents named, closed, and a
// seeder for each of them.
func diskWorld(t *testing.T, names ...string) (Config, []diskFilm) {
	t.Helper()
	cfg := testConfig(t)
	e := open(t, cfg)
	var out []diskFilm
	for _, name := range names {
		f := diskFilmOf(t, name)
		copyTree(t, filepath.Join(f.dir, name), filepath.Join(cfg.DownloadDir, name))
		if err := e.Add(context.Background(), download.AddOptions{Files: []download.TorrentFile{{Data: f.data}}}); err != nil {
			t.Fatal(err)
		}
		settled(t, e, f.hash, 1)
		waitCompleteAt(t, e, f.hash)
		out = append(out, f.diskFilm)
	}
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	return cfg, out
}

type seededFilm struct {
	diskFilm
	dir string
}

// diskFilmOf is a torrent of two files and its seeder.
func diskFilmOf(t *testing.T, name string) seededFilm {
	t.Helper()
	cfg := testConfig(t)
	data := makeTorrent(t, cfg.DownloadDir, name, filmPiece, map[string]int{"a.mkv": 4 * filmPiece, "b.mkv": 4 * filmPiece})
	s := newEngine(t, cfg)
	if err := s.Add(context.Background(), download.AddOptions{Files: []download.TorrentFile{{Data: data}}}); err != nil {
		t.Fatal(err)
	}
	h := mustHashes(t, data).V1
	settled(t, s, h, 1)
	return seededFilm{diskFilm{data: data, hash: h, name: name, addr: peerAddr(t, s), size: 8 * filmPiece}, cfg.DownloadDir}
}

func copyTree(t *testing.T, from, to string) {
	t.Helper()
	if err := os.CopyFS(to, os.DirFS(from)); err != nil {
		t.Fatal(err)
	}
}

// waitCompleteAt waits for the sampler to note the torrent complete.
func waitCompleteAt(t *testing.T, e *Engine, hash string) {
	t.Helper()
	waitFor(t, e, hash, 10*time.Second, func(tor download.Torrent) bool { return !tor.CompletedAt.IsZero() })
}

// received dials the seeder of each torrent for a while and returns the
// bytes of data each received in this run.
func received(t *testing.T, e *Engine, films ...diskFilm) []int64 {
	t.Helper()
	for range 8 {
		for _, f := range films {
			if en, err := e.findAny(f.hash); err == nil {
				en.t.AddPeers(directPeers([]string{f.addr}))
			}
		}
		time.Sleep(200 * time.Millisecond)
	}
	out := make([]int64, len(films))
	for i, f := range films {
		if en, err := e.findAny(f.hash); err == nil {
			st := en.t.Stats()
			out[i] = st.BytesReadData.Int64()
		}
	}
	return out
}

// quiet checks that none of the torrents receives a byte.
func quiet(t *testing.T, e *Engine, films ...diskFilm) {
	t.Helper()
	for i, n := range received(t, e, films...) {
		if n != 0 {
			t.Errorf("%s received %d bytes, want none", films[i].name, n)
		}
	}
}

func inError(t *testing.T, e *Engine, hash, detail string) {
	t.Helper()
	en, err := e.findAny(hash)
	if err != nil {
		t.Fatal(err)
	}
	if got := e.torrentOf(en); got.State != download.StateError || got.Detail != detail {
		t.Errorf("%s = %v (%s), want error (%s)", got.Name, got.State, got.Detail, detail)
	}
}

func rowOf(t *testing.T, cfg Config, hash string) (store.EngineTorrent, bool) {
	t.Helper()
	for _, r := range savedRows(t, cfg) {
		if r.Hash == hash {
			return r, true
		}
	}
	return store.EngineTorrent{}, false
}

func unlink(t *testing.T, elem ...string) {
	t.Helper()
	if err := os.Remove(filepath.Join(elem...)); err != nil {
		t.Fatal(err)
	}
}

// A file of a complete torrent taken away, while the service runs, while it
// is stopped, or before a stop that was not clean: at the start the torrent
// is in «missing files», nothing is fetched and the file does not come back.
// So at the start after, too. A second torrent, whole, seeds.
func TestMissingFileStaysMissingAfterARestart(t *testing.T) {
	t.Parallel()
	for _, when := range []string{"running", "stopped", "short", "not clean"} {
		t.Run(when, func(t *testing.T) {
			t.Parallel()
			cfg, films := diskWorld(t, "Film", "Intero")
			film := filepath.Join(cfg.DownloadDir, "Film", "a.mkv")
			switch when {
			case "running":
				e := open(t, cfg)
				settled(t, e, films[0].hash, 1)
				unlink(t, film)
				if err := e.Close(); err != nil {
					t.Fatal(err)
				}
			case "stopped":
				unlink(t, film)
			case "short":
				if err := os.Truncate(film, filmPiece+10); err != nil {
					t.Fatal(err)
				}
			case "not clean":
				unlink(t, film)
				writeMark(t, cfg, shutdownMark{Clean: false})
			}
			for range 2 {
				e := open(t, cfg)
				inError(t, e, films[0].hash, "missing files")
				quiet(t, e, films...)
				inError(t, e, films[0].hash, "missing files")
				settled(t, e, films[1].hash, 1)
				if when != "short" && exists(film) {
					t.Error("the file taken away is back")
				}
				if e.DiskGone() {
					t.Error("the disk is taken as away with one torrent whole")
				}
				if err := e.Close(); err != nil {
					t.Fatal(err)
				}
			}
			if r, _ := rowOf(t, cfg, films[0].hash); r.CompleteAt.IsZero() || r.Refetch {
				t.Errorf("row = complete %v refetch %v, want complete and not asked again", r.CompleteAt, r.Refetch)
			}
		})
	}
}

// Recheck after a restart compares with all the bytes of the torrent: with
// the file still missing it stays stopped, with the file back it seeds.
// Only Redownload fetches.
func TestRecheckAfterARestart(t *testing.T) {
	t.Parallel()
	cfg, films := diskWorld(t, "Film", "Intero")
	f, ctx := films[0], context.Background()
	film, aside := filepath.Join(cfg.DownloadDir, "Film", "a.mkv"), filepath.Join(t.TempDir(), "a.mkv")
	if err := os.Rename(film, aside); err != nil {
		t.Fatal(err)
	}
	e := open(t, cfg)
	check := func() {
		t.Helper()
		if err := e.Recheck(ctx, f.hash); err != nil {
			t.Fatal(err)
		}
		waitFor(t, e, f.hash, 10*time.Second, func(tor download.Torrent) bool { return tor.State != download.StateSettling })
	}
	for range 2 {
		check()
		quiet(t, e, f)
		inError(t, e, f.hash, "missing files")
	}
	if err := os.Rename(aside, film); err != nil {
		t.Fatal(err)
	}
	check()
	settled(t, e, f.hash, 1)
	quiet(t, e, f)
}

// Redownload cut by a stop, before any byte came: the next start goes on
// with it, though the file is missing. Whole again, the mark is gone and the
// first time it was complete is kept; then a file taken away stays missing.
func TestRedownloadCutByAStopGoesOn(t *testing.T) {
	t.Parallel()
	cfg, films := diskWorld(t, "Film", "Intero")
	f, ctx := films[0], context.Background()
	was, _ := rowOf(t, cfg, f.hash)
	film := filepath.Join(cfg.DownloadDir, "Film", "a.mkv")
	unlink(t, film)
	e := open(t, cfg)
	if err := e.Redownload(ctx, f.hash); err != nil {
		t.Fatal(err)
	}
	if r, _ := rowOf(t, cfg, f.hash); !r.Refetch {
		t.Error("the mark is not in the database as soon as the data are asked again")
	}
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	if exists(film) {
		t.Fatal("the file came before the stop: the test proves nothing")
	}

	e = open(t, cfg)
	waitWithPeer(t, e, f.hash, f.addr, 20*time.Second, func(tor download.Torrent) bool {
		return tor.Progress == 1 && tor.State == download.StateActive
	})
	deadline := time.Now().Add(10 * time.Second)
	for {
		r, _ := rowOf(t, cfg, f.hash)
		if !r.Refetch {
			if !r.CompleteAt.Equal(was.CompleteAt) {
				t.Errorf("complete at %v, want the first time, %v", r.CompleteAt, was.CompleteAt)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the mark stays with the torrent whole")
		}
		time.Sleep(100 * time.Millisecond)
	}
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	unlink(t, film)
	e = open(t, cfg)
	quiet(t, e, f)
	inError(t, e, f.hash, "missing files")
}

// The folder of the downloads empty, or not there (the disk not mounted):
// nothing is fetched, the folder is not made, no row goes (the torrents
// seeding to the minimum too), the download not complete stands still, and
// one line of the log tells. The disk back, the next start has them all as
// before, with no byte received.
func TestDiskNotThere(t *testing.T) {
	for _, tc := range []struct {
		name, folder string
		films        []string
	}{
		{"empty folder", "empty", []string{"Uno", "Due"}},
		{"no folder", "none", []string{"Uno", "Due"}},
		{"no folder and one torrent", "none", []string{"Uno"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := recordLog(t)
			ctx := context.Background()
			cfg, films := diskWorld(t, tc.films...)
			retiring := films[len(films)-1]
			setRole(t, cfg, retiring.hash, Retiring, 0)

			// Half of a download, and a magnet.
			half := diskFilmOf(t, "Mezzo")
			copyTree(t, filepath.Join(half.dir, "Mezzo"), filepath.Join(cfg.DownloadDir, "Mezzo"))
			unlink(t, cfg.DownloadDir, "Mezzo", "b.mkv")
			e := open(t, cfg)
			if err := e.Add(ctx, download.AddOptions{Files: []download.TorrentFile{{Data: half.data}}}); err != nil {
				t.Fatal(err)
			}
			settled(t, e, half.hash, 0.5)
			magnet := diskFilmOf(t, "Magnete")
			if err := e.Add(ctx, download.AddOptions{URLs: []string{"magnet:?xt=urn:btih:" + magnet.hash}}); err != nil {
				t.Fatal(err)
			}
			if err := e.Close(); err != nil {
				t.Fatal(err)
			}

			// The disk goes.
			away := cfg.DownloadDir + "-altrove"
			if err := os.Rename(cfg.DownloadDir, away); err != nil {
				t.Fatal(err)
			}
			if tc.folder == "empty" {
				if err := os.Mkdir(cfg.DownloadDir, 0o755); err != nil {
					t.Fatal(err)
				}
			}
			rec.mu.Lock()
			rec.recs = nil
			rec.mu.Unlock()
			all := append([]diskFilm{half.diskFilm, magnet.diskFilm}, films...)
			for range 2 {
				e = open(t, cfg)
				quiet(t, e, all...)
				for _, f := range films {
					inError(t, e, f.hash, "missing files")
				}
				inError(t, e, half.hash, "disk missing")
				inError(t, e, magnet.hash, "disk missing")
				if !e.DiskGone() {
					t.Error("DiskGone = false")
				}
				if err := e.Recheck(ctx, half.hash); !errors.Is(err, download.ErrDiskGone) {
					t.Errorf("Recheck of the download held: %v, want %v", err, download.ErrDiskGone)
				}
				if err := e.Recheck(ctx, films[0].hash); len(films) > 1 && err != nil {
					t.Error(err)
				}
				if tc.folder == "none" {
					other := makeTorrent(t, t.TempDir(), "Nuovo", filmPiece, map[string]int{"": filmPiece})
					if err := e.Add(ctx, download.AddOptions{Files: []download.TorrentFile{{Data: other}}}); !errors.Is(err, download.ErrDiskGone) || !errors.Is(err, download.ErrBusy) {
						t.Errorf("Add with no folder: %v, want it refused for now", err)
					}
				}
				time.Sleep(300 * time.Millisecond)
				if err := e.Close(); err != nil {
					t.Fatal(err)
				}
				if n := len(savedRows(t, cfg)); n != len(all) {
					t.Errorf("%d rows, want %d: none goes", n, len(all))
				}
				if left, err := os.ReadDir(cfg.DownloadDir); tc.folder == "none" && !os.IsNotExist(err) || len(left) > 0 {
					t.Errorf("folder of the downloads = %v, %v; want it as it was", left, err)
				}
			}
			n := 0
			for _, m := range rec.messages() {
				if m == "embedded: the disk of the downloads is not there: no torrent moves any data and none is removed until a start finds it" {
					n++
				}
			}
			if n != 2 {
				t.Errorf("told %d times in two starts, want once each", n)
			}

			// The disk is back.
			os.Remove(cfg.DownloadDir)
			if err := os.Rename(away, cfg.DownloadDir); err != nil {
				t.Fatal(err)
			}
			e = open(t, cfg)
			quiet(t, e, films...)
			for _, f := range films {
				en, err := e.findAny(f.hash)
				if err != nil {
					t.Fatal(err)
				}
				waitComplete(t, e, en)
			}
			if e.DiskGone() {
				t.Error("DiskGone with the disk back")
			}
			// The half goes on from where it was: only its other half comes.
			waitWithPeer(t, e, half.hash, half.addr, 20*time.Second, func(tor download.Torrent) bool { return tor.Progress == 1 })
			en, _ := e.findAny(half.hash)
			st := en.t.Stats()
			if got := st.BytesReadUsefulData.Int64(); got != half.size/2 {
				t.Errorf("the half received %d bytes, want its missing %d", got, half.size/2)
			}
		})
	}
}

// The files back on the disk after a start without them are checked before
// anything is asked for: whole, the torrent seeds and no byte comes; with a
// piece spoiled meanwhile it stops, and only Redownload fetches that piece.
func TestFilesBackAreCheckedFirst(t *testing.T) {
	t.Parallel()
	for _, spoiled := range []bool{false, true} {
		t.Run(map[bool]string{false: "whole", true: "a piece spoiled"}[spoiled], func(t *testing.T) {
			t.Parallel()
			cfg, films := diskWorld(t, "Film", "Intero")
			f := films[0]
			dir, aside := filepath.Join(cfg.DownloadDir, "Film"), filepath.Join(t.TempDir(), "Film")
			if err := os.Rename(dir, aside); err != nil {
				t.Fatal(err)
			}
			e := open(t, cfg)
			inError(t, e, f.hash, "missing files")
			if err := e.Close(); err != nil {
				t.Fatal(err)
			}
			if err := os.Rename(aside, dir); err != nil {
				t.Fatal(err)
			}
			if spoiled {
				w, err := os.OpenFile(filepath.Join(dir, "b.mkv"), os.O_WRONLY, 0)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := w.WriteAt([]byte("rovinato"), filmPiece+5); err != nil {
					t.Fatal(err)
				}
				w.Close()
			}
			e = open(t, cfg)
			quiet(t, e, f)
			waitFor(t, e, f.hash, 10*time.Second, func(tor download.Torrent) bool { return tor.State != download.StateSettling })
			if !spoiled {
				settled(t, e, f.hash, 1)
				quiet(t, e, f)
				return
			}
			inError(t, e, f.hash, "missing files")
			quiet(t, e, f)
			en, _ := e.findAny(f.hash)
			e.mu.Lock()
			file := en.missing
			e.mu.Unlock()
			if file != "Film/b.mkv" {
				t.Errorf("file told = %q, want the one with the piece spoiled", file)
			}
			if err := e.Redownload(context.Background(), f.hash); err != nil {
				t.Fatal(err)
			}
			waitWithPeer(t, e, f.hash, f.addr, 20*time.Second, func(tor download.Torrent) bool {
				return tor.Progress == 1 && tor.State == download.StateActive
			})
			st := en.t.Stats()
			// The chunk spoiled at least, and no other piece. The check that
			// Redownload starts can find the piece whole before its last chunk
			// comes: only one chunk was spoiled, the others are good on the disk.
			const chunk = 16 << 10
			if got := st.BytesReadUsefulData.Int64(); got < chunk || got > filmPiece {
				t.Errorf("received %d bytes, want from %d to the piece spoiled, %d (chunks useful %d, wasted %d, read %d)", got, chunk, filmPiece,
					st.ChunksReadUseful.Int64(), st.ChunksReadWasted.Int64(), st.ChunksRead.Int64())
			}
		})
	}
}

// A complete torrent whose files the person took away on purpose goes with
// Remove after a restart, with the files asked or not: no error, no row, no
// folder left.
func TestRemoveAfterARestartWithoutFiles(t *testing.T) {
	t.Parallel()
	for _, withFiles := range []bool{false, true} {
		cfg, films := diskWorld(t, "Film", "Intero")
		if err := os.RemoveAll(filepath.Join(cfg.DownloadDir, "Film")); err != nil {
			t.Fatal(err)
		}
		e := open(t, cfg)
		inError(t, e, films[0].hash, "missing files")
		if err := e.Remove(context.Background(), films[0].hash, withFiles); err != nil {
			t.Errorf("Remove with files %v: %v", withFiles, err)
		}
		if _, there := rowOf(t, cfg, films[0].hash); there {
			t.Error("the row is still there")
		}
		if exists(filepath.Join(cfg.DownloadDir, "Film")) {
			t.Error("the folder of the torrent is back")
		}
		settled(t, e, films[1].hash, 1)
	}
}

// With no complete torrent in the database the folder is made, as always.
func TestFolderMadeWithoutCompleteTorrents(t *testing.T) {
	t.Parallel()
	cfg := testConfig(t)
	cfg.DownloadDir = filepath.Join(cfg.DownloadDir, "nuova")
	e := open(t, cfg)
	if !exists(cfg.DownloadDir) || e.DiskGone() {
		t.Errorf("folder made = %v, DiskGone = %v; want it made", exists(cfg.DownloadDir), e.DiskGone())
	}
}

// How long a start looks at many files.
func TestSurveyOfManyFiles(t *testing.T) {
	t.Parallel()
	cfg := testConfig(t)
	files := map[string]int{}
	for i := range 2000 {
		files[filepath.Join("d", string(rune('a'+i%26)), time.Duration(i).String())] = 100
	}
	data := makeTorrent(t, cfg.DownloadDir, "Molti", filmPiece, files)
	h := mustHashes(t, data).V1
	now := time.Now()
	keepRow(t, cfg, store.EngineTorrent{Hash: h, V1: h, Role: "managed", Metainfo: data, AddedAt: now, CompleteAt: now, OwnedAt: now})
	e := &Engine{cfg: cfg}
	began := time.Now()
	s, err := e.surveyDisk(context.Background())
	took := time.Since(began)
	if err != nil || s.looks[h].missing != "" || !s.looks[h].any {
		t.Fatalf("survey = %+v, %v", s.looks[h], err)
	}
	t.Logf("%d files looked at in %v", len(files), took)
	if took > 2*time.Second {
		t.Errorf("the survey took %v", took)
	}
}
