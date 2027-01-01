package embedded

import (
	"context"
	"io"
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

// holdStorage wraps the file storage of an engine: each MarkComplete of a
// piece (the flush of a file it completes, then the completion recorded)
// waits hold before it returns, counting the pieces marked and the ones
// returned, and keeping which ones returned.
type holdStorage struct {
	inner    storage.ClientImpl
	hold     time.Duration
	marked   atomic.Int64 // MarkComplete of the file storage done: the piece is complete in our completion
	returned atomic.Int64 // MarkComplete returned to the library

	mu   sync.Mutex
	back map[int]bool // the pieces whose MarkComplete returned
}

func (s *holdStorage) OpenTorrent(ctx context.Context, info *metainfo.Info, ih metainfo.Hash) (storage.TorrentImpl, error) {
	t, err := s.inner.OpenTorrent(ctx, info, ih)
	if err != nil {
		return t, err
	}
	if piece := t.Piece; piece != nil {
		t.Piece = func(p metainfo.Piece) storage.PieceImpl { return &holdPiece{piece(p), s, p.Index()} }
	}
	if piece := t.PieceWithHash; piece != nil {
		t.PieceWithHash = func(p metainfo.Piece, h g.Option[[]byte]) storage.PieceImpl {
			return &holdPiece{piece(p, h), s, p.Index()}
		}
	}
	return t, nil
}

// returnedAll reports whether the MarkComplete of each piece from begin to
// end (excluded) returned.
func (s *holdStorage) returnedAll(begin, end int) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := begin; i < end; i++ {
		if !s.back[i] {
			return false
		}
	}
	return true
}

type holdPiece struct {
	storage.PieceImpl
	s     *holdStorage
	index int
}

// WriteTo keeps the file storage's way of reading a piece for its check.
func (p *holdPiece) WriteTo(w io.Writer) (int64, error) {
	if wt, ok := p.PieceImpl.(io.WriterTo); ok {
		return wt.WriteTo(w)
	}
	return io.Copy(w, io.NewSectionReader(p.PieceImpl, 0, 1<<62))
}

func (p *holdPiece) MarkComplete() error {
	err := p.PieceImpl.MarkComplete()
	p.s.marked.Add(1)
	time.Sleep(p.s.hold)
	p.s.mu.Lock()
	if p.s.back == nil {
		p.s.back = map[int]bool{}
	}
	p.s.back[p.index] = true
	p.s.mu.Unlock()
	p.s.returned.Add(1)
	return err
}

// The guarantee is for each file: MarkComplete of the piece that completes a
// file flushes the whole file before recording the piece (the patch
// flush-completed-file, proved by the library's test
// TestMarkCompleteFlushesTheFileItCompletes), and the progress counts a
// piece only once its MarkComplete returned. So a file shows complete, and
// the torrent 100%, only after the flush of that file: the import never
// reads data still to be written. The pieces in between count once their
// MarkComplete returned, with their data maybe not on the disk yet.
//
// Each MarkComplete is held 300 ms after the completion is recorded; read
// meanwhile, the progress never counts more pieces than the ones whose
// MarkComplete returned, a file is never complete before the MarkComplete
// of each of its pieces returned, and 100% comes after all of them.
func TestProgressAfterTheFlush(t *testing.T) {
	t.Parallel()
	const piece = 256 << 10
	cfg := testConfig(t)
	// a.mkv is pieces 0 to 3, b.mkv pieces 4 and 5.
	data := makeTorrent(t, cfg.DownloadDir, "Film", piece, map[string]int{"a.mkv": 4 * piece, "b.mkv": 2 * piece})
	hs, err := indexer.TorrentHashes(data)
	if err != nil {
		t.Fatal(err)
	}
	s := newEngine(t, cfg)
	ctx := context.Background()
	if err := s.Add(ctx, download.AddOptions{Files: []download.TorrentFile{{Data: data}}}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, s, hs.V1, 20*time.Second, func(tor download.Torrent) bool { return tor.Progress == 1 })

	hold := &holdStorage{hold: 300 * time.Millisecond}
	l, err := newEngineWith(testConfig(t), time.Now, func(tc *torrent.ClientConfig) {
		testLibConfig(tc)
		hold.inner = tc.DefaultStorage
		tc.DefaultStorage = hold
	})
	if err != nil {
		t.Fatal(err)
	}
	track(t, l)
	t.Cleanup(func() { l.Close() })
	if err := l.Add(ctx, download.AddOptions{URLs: []string{magnetTo(hs.V1, "Film", peerAddr(t, s))}}); err != nil {
		t.Fatal(err)
	}

	pieces := map[string][2]int{"Film/a.mkv": {0, 4}, "Film/b.mkv": {4, 6}}
	samples, holding, filesDone := 0, 0, 0
	deadline := time.Now().Add(60 * time.Second)
	for time.Now().Before(deadline) {
		returned := hold.returned.Load()
		got, err := l.Get(ctx, hs.V1)
		if err != nil {
			t.Fatal(err)
		}
		files, err := l.Files(ctx, hs.V1)
		if err != nil {
			t.Fatal(err)
		}
		marked := hold.marked.Load()
		done := int64(got.Progress*float64(6*piece) + 0.5)
		samples++
		if marked > returned {
			holding++
		}
		if latest := hold.returned.Load(); done > latest*piece {
			t.Fatalf("progress %d bytes with %d pieces returned from MarkComplete: a piece counted before its MarkComplete returned", done, latest)
		}
		for _, f := range files {
			r := pieces[f.Name]
			if f.Progress == 1 && !hold.returnedAll(r[0], r[1]) {
				t.Fatalf("%s complete before the MarkComplete of each of its pieces (%d to %d) returned: before its flush", f.Name, r[0], r[1]-1)
			}
			if f.Progress == 1 {
				filesDone++
			}
		}
		if got.Progress == 1 {
			if !hold.returnedAll(0, 6) {
				t.Fatal("100% before every MarkComplete returned")
			}
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if got, _ := l.Get(ctx, hs.V1); got.Progress != 1 {
		t.Fatalf("not complete in time: %+v", got)
	}
	if holding == 0 {
		t.Fatalf("no read while a MarkComplete was held, in %d samples: the test proves nothing", samples)
	}
	t.Logf("%d samples, %d of them while a MarkComplete was held, %d reads of a file complete", samples, holding, filesDone)
}
