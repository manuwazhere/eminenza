package embedded

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	g "github.com/anacrolix/generics"
	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/metainfo"
	"github.com/anacrolix/torrent/storage"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/indexer"
)

// slowStorage wraps the file storage of an engine: the read of a piece for
// its check (WriteTo) waits delay first, so that the checks stay queued long
// enough to be seen.
type slowStorage struct {
	inner storage.ClientImpl
	delay time.Duration
}

func (s *slowStorage) OpenTorrent(ctx context.Context, info *metainfo.Info, ih metainfo.Hash) (storage.TorrentImpl, error) {
	t, err := s.inner.OpenTorrent(ctx, info, ih)
	if err != nil {
		return t, err
	}
	if piece := t.Piece; piece != nil {
		t.Piece = func(p metainfo.Piece) storage.PieceImpl { return &slowPiece{piece(p), s.delay} }
	}
	if piece := t.PieceWithHash; piece != nil {
		t.PieceWithHash = func(p metainfo.Piece, h g.Option[[]byte]) storage.PieceImpl {
			return &slowPiece{piece(p, h), s.delay}
		}
	}
	return t, nil
}

type slowPiece struct {
	storage.PieceImpl
	delay time.Duration
}

func (p *slowPiece) WriteTo(w io.Writer) (int64, error) {
	time.Sleep(p.delay)
	if wt, ok := p.PieceImpl.(io.WriterTo); ok {
		return wt.WriteTo(w)
	}
	return io.Copy(w, io.NewSectionReader(p.PieceImpl, 0, 1<<62))
}

// slowChecks is an engine on the folders of cfg whose checks of pieces each
// wait delay.
func slowChecks(t *testing.T, cfg Config, delay time.Duration) *Engine {
	t.Helper()
	e, err := newEngineWith(cfg, time.Now, func(tc *torrent.ClientConfig) {
		testLibConfig(tc)
		tc.DefaultStorage = &slowStorage{inner: tc.DefaultStorage, delay: delay}
	})
	if err != nil {
		t.Fatal(err)
	}
	track(t, e)
	t.Cleanup(func() { e.Close() })
	return e
}

const settlingChild = "EMINENZA_TEST_SETTLING_CHILD"

// A new download is active for all of it: the pieces just downloaded and
// queued for their check are not «checking». Read every 50 ms, no read
// shows settling before 100%. With the classic file storage (the app's,
// in a child process) the queue of checks is seldom empty while pieces
// come; the test runs with mmap too.
func TestDownloadNeverSettling(t *testing.T) {
	t.Parallel()
	classic := os.Getenv(settlingChild) != ""
	if !classic {
		t.Run("classic", func(t *testing.T) {
			cmd := exec.Command(os.Args[0], "-test.run=^TestDownloadNeverSettling$", "-test.count=1", "-test.v")
			cmd.Env = append(os.Environ(), settlingChild+"=1")
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("child with classic: %v\n%s", err, out)
			}
			t.Logf("child with classic:\n%s", out)
		})
	}
	const piece = 256 << 10
	cfg := testConfig(t)
	data := makeTorrent(t, cfg.DownloadDir, "Film", piece, map[string]int{"": 256 * piece})
	hs, err := indexer.TorrentHashes(data)
	if err != nil {
		t.Fatal(err)
	}
	cfg.UploadLimit = 20 << 20 // about 3 s for the 64 MiB
	s := newEngine(t, cfg)
	ctx := context.Background()
	if err := s.Add(ctx, download.AddOptions{Files: []download.TorrentFile{{Data: data}}}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, s, hs.V1, 30*time.Second, func(tor download.Torrent) bool { return tor.Progress == 1 })

	l := newEngine(t, testConfig(t))
	if err := l.Add(ctx, download.AddOptions{URLs: []string{magnetTo(hs.V1, "Film", peerAddr(t, s))}}); err != nil {
		t.Fatal(err)
	}
	reads, settling := 0, 0
	deadline := time.Now().Add(60 * time.Second)
	for time.Now().Before(deadline) {
		got, err := l.Get(ctx, hs.V1)
		if err != nil {
			t.Fatal(err)
		}
		if got.Progress == 1 {
			break
		}
		if got.Size > 0 {
			reads++
			if got.State == download.StateSettling {
				settling++
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	if reads < 10 {
		t.Fatalf("%d reads during the download: too fast to tell", reads)
	}
	if settling != 0 {
		t.Errorf("classic %v: %d of %d reads during a new download said settling, want none", classic, settling, reads)
	}
	t.Logf("classic %v: %d reads during the download, %d settling", classic, reads, settling)
}

const resumeChild = "EMINENZA_TEST_RESUME_CHILD"

// A download taken up again after a clean restart (Close, then a new engine
// on the same state and folder) is active for the rest of it: once no piece
// of the first check is left in the queue, no read says settling before
// 100%. Its files were there (dataBefore), but the pieces just downloaded
// and queued are known to the completion (checked once, complete or not,
// before the restart): they are not a check of data that were there. With
// the classic file storage in a child process, and with mmap.
func TestResumeAfterCleanRestartNeverSettling(t *testing.T) {
	t.Parallel()
	classic := os.Getenv(resumeChild) != ""
	if !classic {
		t.Run("classic", func(t *testing.T) {
			cmd := exec.Command(os.Args[0], "-test.run=^TestResumeAfterCleanRestartNeverSettling$", "-test.count=1", "-test.v")
			cmd.Env = append(os.Environ(), resumeChild+"=1")
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("child with classic: %v\n%s", err, out)
			}
			t.Logf("child with classic:\n%s", out)
		})
	}
	const piece = 256 << 10
	scfg := testConfig(t)
	data := makeTorrent(t, scfg.DownloadDir, "Film", piece, map[string]int{"": 256 * piece})
	hs, err := indexer.TorrentHashes(data)
	if err != nil {
		t.Fatal(err)
	}
	scfg.UploadLimit = 20 << 20 // about 3 s for the 64 MiB
	s := newEngine(t, scfg)
	ctx := context.Background()
	if err := s.Add(ctx, download.AddOptions{Files: []download.TorrentFile{{Data: data}}}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, s, hs.V1, 30*time.Second, func(tor download.Torrent) bool { return tor.Progress == 1 })

	// Half of it, then a clean close.
	cfg := testConfig(t)
	l := open(t, cfg)
	if err := l.Add(ctx, download.AddOptions{URLs: []string{magnetTo(hs.V1, "Film", peerAddr(t, s))}}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, l, hs.V1, 30*time.Second, func(tor download.Torrent) bool { return tor.Progress >= 0.5 })
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	if m := readMark(t, cfg); !m.Clean {
		t.Fatalf("mark after Close = %+v, want clean", m)
	}

	// The same state and folder: the torrent comes back from its kept
	// .torrent, without the magnet's peer, which is given again.
	l = open(t, cfg)
	en, err := l.find("test", hs.V1)
	if err != nil {
		t.Fatal(err)
	}
	l.mu.Lock()
	before := en.dataBefore
	l.mu.Unlock()
	if !before {
		t.Fatal("after the restart the files were there, yet dataBefore is off: the test proves nothing")
	}
	en.t.AddPeers([]torrent.PeerInfo{{Addr: torrent.StringAddr(peerAddr(t, s)), Source: torrent.PeerSourceTracker}})
	firstCheckLeft := func() bool { // a piece of the first check, its completion not known, still queued
		for _, r := range en.t.PieceStateRuns() {
			if (r.QueuedForHash || r.Hashing || r.Marking) && !r.Ok {
				return true
			}
		}
		return false
	}
	reads, settling, firstCheckOver := 0, 0, false
	var start float64
	deadline := time.Now().Add(60 * time.Second)
	for time.Now().Before(deadline) {
		over := !firstCheckLeft()
		got, err := l.Get(ctx, hs.V1)
		if err != nil {
			t.Fatal(err)
		}
		if got.Progress == 1 {
			break
		}
		if over && !firstCheckOver {
			firstCheckOver, start = true, got.Progress
		}
		if firstCheckOver {
			reads++
			if got.State == download.StateSettling {
				settling++
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	if got, _ := l.Get(ctx, hs.V1); got.Progress != 1 {
		t.Fatalf("not complete in time: %+v", got)
	}
	if reads < 10 {
		t.Fatalf("%d reads after the restart: too fast to tell", reads)
	}
	if settling != 0 {
		t.Errorf("classic %v: %d of %d reads after the restart said settling, want none", classic, settling, reads)
	}
	t.Logf("classic %v: restart at %.0f%%, %d reads to 100%%, %d settling", classic, start*100, reads, settling)
}

// After a stop that was not clean, the torrents checked again from the
// disk are settling while they are checked, never active below 100%.
func TestUncleanStopShowsSettling(t *testing.T) {
	t.Parallel()
	const piece = 256 << 10
	cfg := testConfig(t)
	data := makeTorrent(t, cfg.DownloadDir, "Film", piece, map[string]int{"": 32 * piece})
	hs, err := indexer.TorrentHashes(data)
	if err != nil {
		t.Fatal(err)
	}
	e := open(t, cfg)
	if err := e.Add(context.Background(), download.AddOptions{Files: []download.TorrentFile{{Data: data}}}); err != nil {
		t.Fatal(err)
	}
	settled(t, e, hs.V1, 1)
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	writeMark(t, cfg, shutdownMark{Clean: false})

	e = slowChecks(t, cfg, 10*time.Millisecond) // 32 checks, 2 at a time: about 160 ms
	reads, settling, active := 0, 0, 0
	var seen []string
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		got, err := e.Get(context.Background(), hs.V1)
		if err != nil {
			t.Fatal(err)
		}
		if got.Progress == 1 && got.State == download.StateActive {
			break
		}
		reads++
		seen = append(seen, fmt.Sprintf("%s %.0f%%", got.Detail, got.Progress*100))
		switch got.State {
		case download.StateSettling:
			settling++
		case download.StateActive:
			active++
		}
		time.Sleep(2 * time.Millisecond)
	}
	if settling == 0 || active != 0 {
		t.Errorf("check again after a stop not clean: %d reads, %d settling, %d active below 100%%; want settling, never active\n%v", reads, settling, active, seen)
	}
	settled(t, e, hs.V1, 1)
}

// A complete torrent with pieces queued for a check is settling until the
// queue is empty: the import never starts before the checks are over.
func TestCheckAt100IsSettling(t *testing.T) {
	t.Parallel()
	const piece = 256 << 10
	cfg := testConfig(t)
	data := makeTorrent(t, cfg.DownloadDir, "Film", piece, map[string]int{"": 8 * piece})
	hs, err := indexer.TorrentHashes(data)
	if err != nil {
		t.Fatal(err)
	}
	e := slowChecks(t, cfg, 30*time.Millisecond)
	ctx := context.Background()
	if err := e.Add(ctx, download.AddOptions{Files: []download.TorrentFile{{Data: data}}}); err != nil {
		t.Fatal(err)
	}
	settled(t, e, hs.V1, 1)

	en, err := e.find("test", hs.V1)
	if err != nil {
		t.Fatal(err)
	}
	var pending atomic.Int64
	var wg sync.WaitGroup
	for i := range en.t.NumPieces() {
		pending.Add(1)
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer pending.Add(-1)
			en.t.Piece(i).VerifyDataContext(ctx)
		}()
	}
	// checksQueued says whether the library has a piece of the torrent
	// queued for its check or being checked.
	checksQueued := func() bool {
		for _, r := range en.t.PieceStateRuns() {
			if r.QueuedForHash || r.Hashing {
				return true
			}
		}
		return false
	}
	reads := 0
	for pending.Load() > 0 {
		before := checksQueued()
		got, err := e.Get(ctx, hs.V1)
		if err != nil {
			t.Fatal(err)
		}
		if before && checksQueued() { // checks queued all through the read
			reads++
			if got.State != download.StateSettling {
				t.Fatalf("complete torrent with checks queued = %v (%s) at %.0f%%, want settling", got.State, got.Detail, got.Progress*100)
			}
		}
		time.Sleep(5 * time.Millisecond)
	}
	wg.Wait()
	if reads == 0 {
		t.Fatal("no read while the checks ran: the test proves nothing")
	}
	settled(t, e, hs.V1, 1)
	if got, _ := e.Get(ctx, hs.V1); got.State != download.StateActive || got.Detail != "seeding" {
		t.Errorf("after the checks = %v (%s), want seeding", got.State, got.Detail)
	}
}
