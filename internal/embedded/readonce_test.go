package embedded

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/metainfo"

	"github.com/manuwazhere/eminenza/internal/download"
)

// firstCheckDisabled reads whether the library skips its first check of a
// torrent (AddTorrentOpts.DisableInitialPieceCheck, kept in a field that
// is not public): only in the tests, as libData. To look at again at
// every update of the library.
func firstCheckDisabled(t *torrent.Torrent) bool {
	return reflect.ValueOf(t).Elem().FieldByName("initialPieceCheckDisabled").Bool()
}

// unknownPieces counts the pieces whose completion the library does not
// know: never asked for (Piece.ignoreForRequests).
func unknownPieces(t *torrent.Torrent) int {
	n := 0
	for i := range t.NumPieces() {
		if !t.PieceState(i).Ok {
			n++
		}
	}
	return n
}

// A .torrent added with its file on the disk: the file is read once, by
// checkForeign (message 063). Before, the library's own first check read
// it too: 1.92 to 1.94 times its size (esito 062).
func TestJudgedFilesAreReadOnce(t *testing.T) {
	t.Parallel()
	cfg := testConfig(t)
	const size = 4 << 20
	data := makeTorrent(t, cfg.DownloadDir, "Y", 64<<10, map[string]int{"film.mkv": size})
	hash := mustHashes(t, data).V1
	e := open(t, cfg)
	if err := e.Add(context.Background(), download.AddOptions{Files: []download.TorrentFile{{Data: data}}}); err != nil {
		t.Fatal(err)
	}
	got := waitFor(t, e, hash, 20*time.Second, func(tor download.Torrent) bool { return !tor.Checking && tor.Progress == 1 })
	if got.State != download.StateActive || got.Detail != "seeding" {
		t.Errorf("judged: %s %q, want seeding", got.State, got.Detail)
	}
	en, err := e.findAny(hash)
	if err != nil {
		t.Fatal(err)
	}
	st := en.t.Stats()
	if n := st.BytesHashed.Int64(); n != size {
		t.Errorf("bytes hashed = %d, want %d: the file read once", n, size)
	}
	if !firstCheckDisabled(en.t) {
		t.Error("the library's first check is on for a torrent to be judged")
	}
}

// The pieces of a file on the disk are judged in the order of the torrent,
// not at random (message 086: from a map, the read-ahead of the kernel read
// 1.39 times the file, measured). The marks follow the checks:
// checkForeign waits for each one.
func TestJudgedPiecesAreReadInOrder(t *testing.T) {
	cfg := testConfig(t)
	const pieces = 64
	data := makeTorrent(t, cfg.DownloadDir, "Y", 64<<10, map[string]int{"film.mkv": pieces * 64 << 10})
	hash := mustHashes(t, data).V1
	var mu sync.Mutex
	var marked []int
	hook := func(pk metainfo.PieceKey, complete bool) {
		if pk.InfoHash.HexString() != hash {
			return
		}
		mu.Lock()
		marked = append(marked, pk.Index)
		mu.Unlock()
	}
	testHookMarkPiece.Store(&hook)
	t.Cleanup(func() { testHookMarkPiece.Store(nil) })
	e := open(t, cfg)
	if err := e.Add(context.Background(), download.AddOptions{Files: []download.TorrentFile{{Data: data}}}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, e, hash, 20*time.Second, func(tor download.Torrent) bool { return !tor.Checking && tor.Progress == 1 })
	mu.Lock()
	defer mu.Unlock()
	if len(marked) != pieces || !slices.IsSorted(marked) {
		t.Errorf("pieces judged in the order %v, want 0 to %d in order", marked, pieces-1)
	}
}

// A torrent to be judged with one file on the disk and one not: the pieces
// of the file not there are made known as not complete (knowRest), without
// reading them and without a conflict, so they are asked for; the file
// there is read once and complete.
func TestPiecesOfFilesNotThereAreKnown(t *testing.T) {
	t.Parallel()
	cfg := testConfig(t)
	made := t.TempDir()
	data := makeTorrent(t, made, "Y", 64<<10, map[string]int{"a.mkv": 1 << 20, "b.mkv": 1 << 20})
	hash := mustHashes(t, data).V1
	if err := os.MkdirAll(filepath.Join(cfg.DownloadDir, "Y"), 0o755); err != nil {
		t.Fatal(err)
	}
	a, err := os.ReadFile(filepath.Join(made, "Y", "a.mkv"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cfg.DownloadDir, "Y", "a.mkv"), a, 0o644); err != nil {
		t.Fatal(err)
	}
	e := open(t, cfg)
	if err := e.Add(context.Background(), download.AddOptions{Files: []download.TorrentFile{{Data: data}}}); err != nil {
		t.Fatal(err)
	}
	got := waitFor(t, e, hash, 20*time.Second, func(tor download.Torrent) bool { return !tor.Checking && tor.Progress == 0.5 })
	if got.Conflict || got.State == download.StateError {
		t.Errorf("judged: %s %q, conflict %v; want downloading, half done", got.State, got.Detail, got.Conflict)
	}
	en, err := e.findAny(hash)
	if err != nil {
		t.Fatal(err)
	}
	if n := unknownPieces(en.t); n != 0 {
		t.Errorf("%d pieces of unknown completion after the judgement, want none", n)
	}
	st := en.t.Stats()
	if n := st.BytesHashed.Int64(); n != 1<<20 {
		t.Errorf("bytes hashed = %d, want %d: the file there read once, the other not read", n, 1<<20)
	}
	if rows := savedRows(t, cfg); len(rows) != 1 || rows[0].OwnedAt.IsZero() {
		t.Errorf("rows = %+v, want it judged", rows)
	}
}

// A judgement that leaves pieces of unknown completion stops the torrent
// in error ("check failed"), not judged, nothing asked for, Resume refused
// (message 063). Recheck judges it again as at its add: marked judged and
// every piece asked for; a magnet from a seeder downloads to 100%.
func TestCheckFailedIsTakenOutByRecheck(t *testing.T) {
	s, _, hs := seeder(t, "Film", map[string]int{"film.mkv": 1 << 20})
	cfg := testConfig(t)
	ctx := context.Background()
	var skip atomic.Bool
	skip.Store(true)
	testHookKnowRestSkip = func(i int) bool { return skip.Load() && i == 0 }
	t.Cleanup(func() { testHookKnowRestSkip = func(int) bool { return false } })
	e := open(t, cfg)
	if err := e.Add(ctx, download.AddOptions{URLs: []string{magnetTo(hs.V1, "Film", peerAddr(t, s))}}); err != nil {
		t.Fatal(err)
	}
	got := waitFor(t, e, hs.V1, 20*time.Second, func(tor download.Torrent) bool { return tor.State == download.StateError })
	if got.Detail != "check failed" || got.Checking || got.Progress != 0 {
		t.Fatalf("after the judgement: %s %q, checking %v, progress %v; want error, check failed", got.State, got.Detail, got.Checking, got.Progress)
	}
	if rows := savedRows(t, cfg); len(rows) != 1 || !rows[0].OwnedAt.IsZero() {
		t.Errorf("rows = %+v, want it not judged", rows)
	}
	if err := e.Resume(ctx, hs.V1); err == nil {
		t.Error("Resume of a torrent whose check failed = nil, want refused")
	}
	time.Sleep(300 * time.Millisecond)
	if got, _ := e.Get(ctx, hs.V1); got.Progress != 0 || got.Downloaded != 0 {
		t.Errorf("stopped: progress %v, downloaded %d; want nothing fetched", got.Progress, got.Downloaded)
	}
	skip.Store(false)
	if err := e.Recheck(ctx, hs.V1); err != nil {
		t.Fatal(err)
	}
	settled(t, e, hs.V1, 1)
	if rows := savedRows(t, cfg); len(rows) != 1 || rows[0].OwnedAt.IsZero() || rows[0].Metainfo == nil {
		t.Errorf("rows = %+v, want it judged, its metadata kept", rows)
	}
}

// A torrent judged in an earlier run (trusted) keeps the library's first
// check, as the check after a stop that was not clean needs; one to be
// judged has it off.
func TestTrustedKeepsTheFirstCheckOfTheLibrary(t *testing.T) {
	t.Parallel()
	cfg := testConfig(t)
	ctx := context.Background()
	data := makeTorrent(t, cfg.DownloadDir, "Y", 64<<10, map[string]int{"film.mkv": 1 << 20})
	hash := mustHashes(t, data).V1
	e := open(t, cfg)
	if err := e.Add(ctx, download.AddOptions{Files: []download.TorrentFile{{Data: data}}}); err != nil {
		t.Fatal(err)
	}
	settled(t, e, hash, 1)
	en, err := e.findAny(hash)
	if err != nil {
		t.Fatal(err)
	}
	if !firstCheckDisabled(en.t) {
		t.Error("added: the library's first check is on, want off")
	}
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	e = open(t, cfg)
	en, err = e.findAny(hash)
	if err != nil {
		t.Fatal(err)
	}
	if firstCheckDisabled(en.t) {
		t.Error("trusted at the start: the library's first check is off, want on")
	}
	settled(t, e, hash, 1)
}

// verifyRuns counts the checks of verify that reach their end
// (testHookVerifySettled, once each): none must start while whenInfo is on.
func verifyRuns(t *testing.T) *atomic.Int32 {
	t.Helper()
	var n atomic.Int32
	h := func(afterRead bool) {
		if !afterRead {
			n.Add(1)
		}
	}
	testHookVerifySettled.Store(&h)
	t.Cleanup(func() { testHookVerifySettled.Store(nil) })
	return &n
}

// inWhenInfo reads the flag of the entry under the engine's lock.
func inWhenInfo(t *testing.T, e *Engine, hash string) (on, verifying bool) {
	t.Helper()
	en, err := e.findAny(hash)
	if err != nil {
		t.Fatal(err)
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	return en.inWhenInfo, en.verifying
}

// Window 1 (message 066): a Recheck while checkForeign has found the files
// on the disk and not yet set verifying reads nothing meanwhile: no check of
// verify starts during the judgement. It is kept and starts at its end
// (D46): the files read once by the judgement and once by that check. A
// Recheck after checks the torrent again as always.
func TestRecheckDuringTheJudgementWaitsForItsEnd(t *testing.T) {
	cfg := testConfig(t)
	ctx := context.Background()
	const size = 1 << 20
	data := makeTorrent(t, cfg.DownloadDir, "Y", 64<<10, map[string]int{"film.mkv": size})
	hash := mustHashes(t, data).V1
	runs := verifyRuns(t)
	reached, release := holdJudgement(t)
	e := open(t, cfg)
	if err := e.Add(ctx, download.AddOptions{Files: []download.TorrentFile{{Data: data}}}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-reached:
	case <-time.After(20 * time.Second):
		t.Fatal("checkForeign did not find the files")
	}
	if err := e.Recheck(ctx, hash); err != nil {
		t.Fatalf("Recheck during the judgement = %v, want nil", err)
	}
	if on, verifying := inWhenInfo(t, e, hash); !on || verifying {
		t.Errorf("after Recheck: inWhenInfo %v, verifying %v; want on, not verifying", on, verifying)
	}
	en, err := e.findAny(hash)
	if err != nil {
		t.Fatal(err)
	}
	if st := en.t.Stats(); st.BytesHashed.Int64() != 0 {
		t.Errorf("bytes hashed = %d before the judgement, want 0", st.BytesHashed.Int64())
	}
	if n := runs.Load(); n != 0 {
		t.Errorf("%d checks of verify during the judgement, want none", n)
	}
	release()
	checksDone(t, e, hash, runs, 1)
	settled(t, e, hash, 1)
	if st := en.t.Stats(); st.BytesHashed.Int64() != 2*size {
		t.Errorf("bytes hashed = %d after the judgement, want %d: read by it and by the check kept for its end", st.BytesHashed.Int64(), 2*size)
	}
	if err := e.Recheck(ctx, hash); err != nil {
		t.Fatal(err)
	}
	checksDone(t, e, hash, runs, 2)
	settled(t, e, hash, 1)
	if st := en.t.Stats(); st.BytesHashed.Int64() != 3*size {
		t.Errorf("bytes hashed = %d after a Recheck, want %d: read again", st.BytesHashed.Int64(), 3*size)
	}
}

// checksDone waits until n checks of verify have run (runs) and none is
// on: not verifying, and whenInfo over.
func checksDone(t *testing.T, e *Engine, hash string, runs *atomic.Int32, n int32) {
	t.Helper()
	waitFor(t, e, hash, 20*time.Second, func(download.Torrent) bool {
		on, verifying := inWhenInfo(t, e, hash)
		return runs.Load() >= n && !on && !verifying
	})
	if got := runs.Load(); got != n {
		t.Errorf("%d checks of verify, want %d", got, n)
	}
}

// Window 2 (message 066, new with (B)): a torrent with no file on the disk,
// knowRest held at its first piece; a Recheck meanwhile reads nothing then,
// and the judgement ends by itself: judged, its pieces known. The Recheck
// starts at its end (D46), finds nothing on the disk, and the torrent is
// downloading.
func TestRecheckWhileTheRestIsMadeKnownWaitsForItsEnd(t *testing.T) {
	cfg := testConfig(t)
	ctx := context.Background()
	data := makeTorrent(t, t.TempDir(), "Y", 64<<10, map[string]int{"film.mkv": 1 << 20})
	hash := mustHashes(t, data).V1
	runs := verifyRuns(t)
	at, gate := make(chan struct{}), make(chan struct{})
	var once, open1 sync.Once
	testHookKnowRestSkip = func(int) bool {
		once.Do(func() { close(at) })
		<-gate
		return false
	}
	release := func() { open1.Do(func() { close(gate) }) }
	t.Cleanup(func() { release(); testHookKnowRestSkip = func(int) bool { return false } })
	e := open(t, cfg)
	if err := e.Add(ctx, download.AddOptions{Files: []download.TorrentFile{{Data: data}}}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-at:
	case <-time.After(20 * time.Second):
		t.Fatal("knowRest did not start: no piece of unknown completion")
	}
	if err := e.Recheck(ctx, hash); err != nil {
		t.Fatalf("Recheck while knowRest runs = %v, want nil", err)
	}
	if on, verifying := inWhenInfo(t, e, hash); !on || verifying {
		t.Errorf("after Recheck: inWhenInfo %v, verifying %v; want on, not verifying", on, verifying)
	}
	if n := runs.Load(); n != 0 {
		t.Errorf("%d checks of verify during the judgement, want none", n)
	}
	release()
	// Shown as downloading already (judging counts only with data on the
	// disk): the end of whenInfo and of the check kept for it are waited
	// for.
	checksDone(t, e, hash, runs, 1)
	got, err := e.Get(ctx, hash)
	if err != nil {
		t.Fatal(err)
	}
	if got.Detail != "downloading" || got.Conflict || got.Progress != 0 {
		t.Errorf("judged and checked: %s %q, conflict %v, progress %v; want downloading from 0", got.State, got.Detail, got.Conflict, got.Progress)
	}
	en, err := e.findAny(hash)
	if err != nil {
		t.Fatal(err)
	}
	if n := unknownPieces(en.t); n != 0 {
		t.Errorf("%d pieces of unknown completion after the judgement, want none", n)
	}
	if rows := savedRows(t, cfg); len(rows) != 1 || rows[0].OwnedAt.IsZero() {
		t.Errorf("rows = %+v, want it judged", rows)
	}
}

// An invalid torrent (files outside its folder): Recheck is still refused
// with ErrUnsafePaths, when refused at its metadata and when marked invalid
// at a restart, where no whenInfo starts (message 068): inWhenInfo stays
// off, or nothing would turn it off.
func TestRecheckOfAnInvalidTorrentIsRefused(t *testing.T) {
	t.Parallel()
	info := v1Files("Film", []string{"X", "..", "Y", "f"}, []string{"ok.nfo"})
	addr, hash, stop := stoppableLibrarySeeder(t, info)
	cfg := testConfig(t)
	ctx := context.Background()
	e := open(t, cfg)
	if err := e.Add(ctx, download.AddOptions{URLs: []string{magnetTo(hash, "Film", addr)}}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, e, hash, 20*time.Second, func(tor download.Torrent) bool { return tor.Invalid })
	if err := e.Recheck(ctx, hash); !errors.Is(err, download.ErrUnsafePaths) {
		t.Errorf("Recheck at its refusal = %v, want ErrUnsafePaths", err)
	}
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	stop()

	e = open(t, cfg)
	if got, err := e.Get(ctx, hash); err != nil || !got.Invalid {
		t.Fatalf("after the restart: %+v, %v; want invalid", got, err)
	}
	if on, _ := inWhenInfo(t, e, hash); on {
		t.Error("inWhenInfo on for an invalid torrent at a restart, with no whenInfo to turn it off")
	}
	if err := e.Recheck(ctx, hash); !errors.Is(err, download.ErrUnsafePaths) {
		t.Errorf("Recheck after the restart = %v, want ErrUnsafePaths", err)
	}
}
