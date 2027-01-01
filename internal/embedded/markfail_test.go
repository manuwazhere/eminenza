package embedded

import (
	"context"
	"errors"
	"io"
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

// failOnce wraps the file storage of an engine: the first MarkComplete of
// piece 0 fails, as when the flush of the file it completes fails, without
// recording anything.
type failOnce struct {
	inner storage.ClientImpl
	calls atomic.Int64 // MarkComplete of piece 0
}

func (s *failOnce) OpenTorrent(ctx context.Context, info *metainfo.Info, ih metainfo.Hash) (storage.TorrentImpl, error) {
	t, err := s.inner.OpenTorrent(ctx, info, ih)
	if err != nil {
		return t, err
	}
	if piece := t.Piece; piece != nil {
		t.Piece = func(p metainfo.Piece) storage.PieceImpl { return &failPiece{piece(p), s, p.Index()} }
	}
	if piece := t.PieceWithHash; piece != nil {
		t.PieceWithHash = func(p metainfo.Piece, h g.Option[[]byte]) storage.PieceImpl {
			return &failPiece{piece(p, h), s, p.Index()}
		}
	}
	return t, nil
}

type failPiece struct {
	storage.PieceImpl
	s     *failOnce
	index int
}

func (p *failPiece) WriteTo(w io.Writer) (int64, error) {
	if wt, ok := p.PieceImpl.(io.WriterTo); ok {
		return wt.WriteTo(w)
	}
	return io.Copy(w, io.NewSectionReader(p.PieceImpl, 0, 1<<62))
}

func (p *failPiece) MarkComplete() error {
	if p.index == 0 && p.s.calls.Add(1) == 1 {
		return errors.New("flushing completed file: no space left on device")
	}
	return p.PieceImpl.MarkComplete()
}

// A piece whose MarkComplete fails is not complete, whatever its hash said
// (the patch mark-complete-error of the library): it is fetched and checked
// again, and MarkComplete is asked again. The torrent reaches 100% only
// after the second MarkComplete of the piece; before the patch the library
// counted it complete after the failure, and never asked again.
func TestMarkCompleteErrorLeavesThePieceIncomplete(t *testing.T) {
	t.Parallel()
	const piece = 256 << 10
	cfg := testConfig(t)
	data := makeTorrent(t, cfg.DownloadDir, "Film", piece, map[string]int{"": 4 * piece})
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

	fail := &failOnce{}
	l, err := newEngineWith(testConfig(t), time.Now, func(tc *torrent.ClientConfig) {
		testLibConfig(tc)
		fail.inner = tc.DefaultStorage
		tc.DefaultStorage = fail
	})
	if err != nil {
		t.Fatal(err)
	}
	track(t, l)
	t.Cleanup(func() { l.Close() })
	if err := l.Add(ctx, download.AddOptions{URLs: []string{magnetTo(hs.V1, "Film", peerAddr(t, s))}}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, l, hs.V1, 30*time.Second, func(tor download.Torrent) bool { return tor.Progress == 1 })
	if n := fail.calls.Load(); n < 2 {
		t.Errorf("MarkComplete of piece 0 asked %d times before 100%%, want again after the failure", n)
	}
	en, _ := l.find("test", hs.V1)
	if c, _ := l.pc.Get(metainfo.PieceKey{InfoHash: en.t.InfoHash(), Index: 0}); !c.Ok || !c.Complete {
		t.Errorf("piece 0 in our completion = %+v, want complete after the second MarkComplete", c)
	}
}
