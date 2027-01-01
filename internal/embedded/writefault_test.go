package embedded

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	g "github.com/anacrolix/generics"
	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/metainfo"
	"github.com/anacrolix/torrent/storage"

	"github.com/manuwazhere/eminenza/internal/download"
)

// markFailStorage wraps the file storage of an engine: while fail is set, the
// MarkComplete of one piece fails every time, as a file whose flush always
// fails; each call is counted.
type markFailStorage struct {
	inner storage.ClientImpl
	piece int
	fail  atomic.Bool
	tries atomic.Int64
}

func (s *markFailStorage) OpenTorrent(ctx context.Context, info *metainfo.Info, ih metainfo.Hash) (storage.TorrentImpl, error) {
	t, err := s.inner.OpenTorrent(ctx, info, ih)
	if err != nil {
		return t, err
	}
	if piece := t.Piece; piece != nil {
		t.Piece = func(p metainfo.Piece) storage.PieceImpl { return &markFailPiece{piece(p), s, p.Index()} }
	}
	if piece := t.PieceWithHash; piece != nil {
		t.PieceWithHash = func(p metainfo.Piece, h g.Option[[]byte]) storage.PieceImpl {
			return &markFailPiece{piece(p, h), s, p.Index()}
		}
	}
	return t, nil
}

type markFailPiece struct {
	storage.PieceImpl
	s     *markFailStorage
	index int
}

// WriteTo keeps the file storage's way of reading a piece for its check.
func (p *markFailPiece) WriteTo(w io.Writer) (int64, error) {
	if wt, ok := p.PieceImpl.(io.WriterTo); ok {
		return wt.WriteTo(w)
	}
	return io.Copy(w, io.NewSectionReader(p.PieceImpl, 0, 1<<62))
}

func (p *markFailPiece) MarkComplete() error {
	if p.index == p.s.piece && p.s.fail.Load() {
		p.s.tries.Add(1)
		return errors.New("flush failed")
	}
	return p.PieceImpl.MarkComplete()
}

// A storage that keeps failing to keep the same piece (patch 6 fetches it
// again after every failure) stops the torrent after markFailLimit
// failures of that piece, while the other pieces are kept: in error, «write
// failed», nothing fetched any more. Downloaded again once the disk is
// fixed, it completes.
func TestWriteFaultStopsTheTorrent(t *testing.T) {
	s, _, hs := seeder(t, "Film", map[string]int{"": 8 << 20})
	fs := &markFailStorage{piece: 5}
	fs.fail.Store(true)
	rec := recordLog(t)
	l, err := newEngineWith(testConfig(t), time.Now, func(tc *torrent.ClientConfig) {
		testLibConfig(tc)
		fs.inner = tc.DefaultStorage
		tc.DefaultStorage = fs
	})
	if err != nil {
		t.Fatal(err)
	}
	track(t, l)
	t.Cleanup(func() { l.Close() })
	ctx := context.Background()
	if err := l.Add(ctx, download.AddOptions{URLs: []string{magnetTo(hs.V1, "Film", peerAddr(t, s))}}); err != nil {
		t.Fatal(err)
	}
	got := waitFor(t, l, hs.V1, 30*time.Second, func(tor download.Torrent) bool { return tor.State == download.StateError })
	if got.Detail != "write failed" || got.Progress >= 1 {
		t.Fatalf("torrent = %+v, want in error for the writes", got)
	}
	if n := fs.tries.Load(); n < markFailLimit {
		t.Errorf("stopped after %d failures, want at least %d", n, markFailLimit)
	}
	// Stopped: the piece is not fetched and failed again and again.
	tries := fs.tries.Load()
	time.Sleep(2 * time.Second)
	if n := fs.tries.Load(); n > tries+1 {
		t.Errorf("%d more failures after the stop: the piece is still fetched", n-tries)
	}
	if err := l.Resume(ctx, hs.V1); err == nil || !strings.Contains(err.Error(), "failing to keep") {
		t.Errorf("Resume = %v, want a refusal that tells the disk", err)
	}
	told := false
	for _, m := range rec.messages() {
		told = told || strings.Contains(m, "the disk keeps failing to keep a piece")
	}
	if !told {
		t.Error("the stop is not in the log")
	}

	fs.fail.Store(false) // the disk fixed
	if err := l.Redownload(ctx, hs.V1); err != nil {
		t.Fatal(err)
	}
	waitFor(t, l, hs.V1, 30*time.Second, func(tor download.Torrent) bool {
		return tor.Progress == 1 && tor.State != download.StateError && tor.State != download.StateSettling
	})
}

// writeFailStorage wraps the file storage of an engine: while fail is set,
// every write of a block fails as on a full disk (a *fs.PathError on the
// file of the torrent), and is counted.
type writeFailStorage struct {
	inner storage.ClientImpl
	path  string // the file named by the error
	fail  atomic.Bool
	tries atomic.Int64
}

func (s *writeFailStorage) OpenTorrent(ctx context.Context, info *metainfo.Info, ih metainfo.Hash) (storage.TorrentImpl, error) {
	t, err := s.inner.OpenTorrent(ctx, info, ih)
	if err != nil {
		return t, err
	}
	if piece := t.Piece; piece != nil {
		t.Piece = func(p metainfo.Piece) storage.PieceImpl { return &writeFailPiece{piece(p), s} }
	}
	if piece := t.PieceWithHash; piece != nil {
		t.PieceWithHash = func(p metainfo.Piece, h g.Option[[]byte]) storage.PieceImpl {
			return &writeFailPiece{piece(p, h), s}
		}
	}
	return t, nil
}

type writeFailPiece struct {
	storage.PieceImpl
	s *writeFailStorage
}

// WriteTo keeps the file storage's way of reading a piece for its check.
func (p *writeFailPiece) WriteTo(w io.Writer) (int64, error) {
	if wt, ok := p.PieceImpl.(io.WriterTo); ok {
		return wt.WriteTo(w)
	}
	return io.Copy(w, io.NewSectionReader(p.PieceImpl, 0, 1<<62))
}

func (p *writeFailPiece) WriteAt(b []byte, off int64) (int, error) {
	if p.s.fail.Load() {
		p.s.tries.Add(1)
		return 0, &fs.PathError{Op: "write", Path: p.s.path, Err: syscall.ENOSPC}
	}
	return p.PieceImpl.WriteAt(b, off)
}

// A block the disk fails to write (a full disk) stops the torrent at the
// first failure, as a piece the storage keeps failing to keep: in error,
// «write failed», with the file named by the error, one line in the log
// however many blocks fail. Without the engine's handler the library
// would stop the download on its own and the torrent would look as
// downloading. Checked again once the disk is fixed, it starts again and
// completes.
func TestWriteErrorStopsTheTorrent(t *testing.T) {
	s, _, hs := seeder(t, "Film", map[string]int{"": 8 << 20})
	cfg := testConfig(t)
	ws := &writeFailStorage{path: filepath.Join(cfg.DownloadDir, "Film")}
	ws.fail.Store(true)
	rec := recordLog(t)
	l, err := newEngineWith(cfg, time.Now, func(tc *torrent.ClientConfig) {
		testLibConfig(tc)
		ws.inner = tc.DefaultStorage
		tc.DefaultStorage = ws
	})
	if err != nil {
		t.Fatal(err)
	}
	track(t, l)
	t.Cleanup(func() { l.Close() })
	ctx := context.Background()
	if err := l.Add(ctx, download.AddOptions{URLs: []string{magnetTo(hs.V1, "Film", peerAddr(t, s))}}); err != nil {
		t.Fatal(err)
	}
	got := waitFor(t, l, hs.V1, 30*time.Second, func(tor download.Torrent) bool { return tor.State == download.StateError })
	if got.Detail != "write failed" || got.Progress >= 1 {
		t.Fatalf("torrent = %+v, want in error for the writes", got)
	}
	const stopped = "embedded: the disk failed to write a block of the torrent; the torrent is stopped"
	if r := waitWarn(t, rec, stopped); recAttr(r, "file") != "Film" {
		t.Errorf("file told = %q, want Film", recAttr(r, "file"))
	}
	// Many more failures, as with a full disk and many blocks on the way:
	// nothing more.
	en, err := l.findAny(hs.V1)
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for range 200 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			l.writeFailed(en, &fs.PathError{Op: "write", Path: ws.path, Err: syscall.ENOSPC})
		}()
	}
	wg.Wait()
	time.Sleep(200 * time.Millisecond) // the library's own calls, in their goroutines
	n := 0
	rec.mu.Lock()
	for _, r := range rec.recs {
		if r.Message == stopped {
			n++
		}
	}
	rec.mu.Unlock()
	if n != 1 {
		t.Errorf("%d lines for the stop, want 1", n)
	}
	if err := l.Resume(ctx, hs.V1); err == nil || !strings.Contains(err.Error(), "failing to keep") {
		t.Errorf("Resume = %v, want a refusal that tells the disk", err)
	}

	ws.fail.Store(false) // the disk fixed
	if err := l.Recheck(ctx, hs.V1); err != nil {
		t.Fatal(err)
	}
	waitFor(t, l, hs.V1, 30*time.Second, func(tor download.Torrent) bool {
		return tor.Progress == 1 && tor.State != download.StateError && tor.State != download.StateSettling
	})
}

// The file of a write that failed is the one the error names, as the
// torrent names it; never one made up.
func TestFaultFile(t *testing.T) {
	t.Parallel()
	root := filepath.Join(t.TempDir(), "downloads")
	for _, c := range []struct {
		err  error
		want string
	}{
		{&fs.PathError{Op: "write", Path: filepath.Join(root, "Film"), Err: syscall.ENOSPC}, "Film"},
		{fmt.Errorf("writing: %w", &fs.PathError{Op: "write", Path: filepath.Join(root, "Serie", "e01.mkv"), Err: syscall.EIO}), "Serie/e01.mkv"},
		{&fs.PathError{Op: "write", Path: filepath.Join(filepath.Dir(root), "other", "x"), Err: syscall.EIO}, unknownFile},
		{&fs.PathError{Op: "write", Path: root, Err: syscall.EIO}, unknownFile},
		{io.ErrShortWrite, unknownFile},
	} {
		if got := faultFile(root, c.err); got != c.want {
			t.Errorf("faultFile(%v) = %q, want %q", c.err, got, c.want)
		}
	}
}
