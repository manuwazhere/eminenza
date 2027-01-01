//go:build spikeprobe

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
	"golang.org/x/time/rate"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/indexer"
)

// diskModel stands for the SATA disk of the server under the page cache: the data
// written are dirty until the disk writes them back, continuously, at disk
// bytes per second (54.7 MB/s sustained, measured); a write waits while the
// dirty data are over limit (the kernel throttles the writers); an fsync
// costs base (about 9 ms, 108 syncs/s measured) and waits for every dirty
// byte to be on the disk, one fsync at a time.
type diskModel struct {
	inner storage.ClientImpl
	base  time.Duration
	disk  float64 // bytes per second
	limit int64   // dirty bytes over which a write waits

	// perPiece: the fsync in every MarkComplete (the library before the
	// patch flush-completed-file); otherwise only in the MarkComplete of the
	// last piece (pieces in all), and in the engine's flushes in the
	// background (fsyncFile).
	perPiece bool
	pieces   int64

	// read, when set, is the speed of the reads (the checks of the pieces)
	// for memprobe; nil: as fast as the storage under it.
	// Only the pieces written: the check of the pieces at the add, with no
	// file yet, is not held back.
	read    *rate.Limiter
	written sync.Map // piece index → struct{}

	mu     sync.Mutex // one fsync at a time
	dirty  atomic.Int64
	spent  atomic.Int64 // nanoseconds in the fsyncs that a check waited for
	marked atomic.Int64
	stop   chan struct{}
}

// drain is the disk writing back the dirty data, 10 ms at a time.
func (m *diskModel) drain() {
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	step := int64(m.disk / 100)
	for {
		select {
		case <-m.stop:
			return
		case <-tick.C:
		}
		for {
			d := m.dirty.Load()
			if d == 0 || m.dirty.CompareAndSwap(d, max(d-step, 0)) {
				break
			}
		}
	}
}

// fsync waits for the dirty data to be on the disk, plus base.
func (m *diskModel) fsync() time.Duration {
	start := time.Now()
	m.mu.Lock()
	time.Sleep(m.base)
	for m.dirty.Load() > 0 {
		time.Sleep(5 * time.Millisecond)
	}
	m.mu.Unlock()
	return time.Since(start)
}

func (m *diskModel) OpenTorrent(ctx context.Context, info *metainfo.Info, ih metainfo.Hash) (storage.TorrentImpl, error) {
	t, err := m.inner.OpenTorrent(ctx, info, ih)
	if err != nil {
		return t, err
	}
	if piece := t.Piece; piece != nil {
		t.Piece = func(p metainfo.Piece) storage.PieceImpl { return &diskPiece{piece(p), m, p.Index()} }
	}
	if piece := t.PieceWithHash; piece != nil {
		t.PieceWithHash = func(p metainfo.Piece, h g.Option[[]byte]) storage.PieceImpl {
			return &diskPiece{piece(p, h), m, p.Index()}
		}
	}
	return t, nil
}

type diskPiece struct {
	storage.PieceImpl
	m *diskModel
	i int
}

func (p *diskPiece) WriteAt(b []byte, off int64) (int, error) {
	for p.m.dirty.Load() > p.m.limit {
		time.Sleep(5 * time.Millisecond)
	}
	n, err := p.PieceImpl.WriteAt(b, off)
	p.m.dirty.Add(int64(n))
	p.m.written.Store(p.i, struct{}{})
	return n, err
}

func (p *diskPiece) ReadAt(b []byte, off int64) (int, error) {
	p.wait(len(b))
	return p.PieceImpl.ReadAt(b, off)
}

// wait takes n bytes from the speed of the reads.
func (p *diskPiece) wait(n int) {
	if p.m.read == nil {
		return
	}
	if _, ok := p.m.written.Load(p.i); !ok {
		return
	}
	for n > 0 {
		k := min(n, p.m.read.Burst())
		p.m.read.WaitN(context.Background(), k)
		n -= k
	}
}

func (p *diskPiece) WriteTo(w io.Writer) (int64, error) {
	if p.m.read != nil {
		return io.Copy(w, io.NewSectionReader(p, 0, 1<<62))
	}
	if wt, ok := p.PieceImpl.(io.WriterTo); ok {
		return wt.WriteTo(w)
	}
	return io.Copy(w, io.NewSectionReader(p.PieceImpl, 0, 1<<62))
}

func (p *diskPiece) MarkComplete() error {
	last := p.m.marked.Add(1) == p.m.pieces
	if p.m.perPiece || last {
		p.m.spent.Add(int64(p.m.fsync()))
	}
	return p.PieceImpl.MarkComplete()
}

// How fast do a download and its checks go, with the fsync in every
// MarkComplete (before) and with the fsync only on the last piece of a file
// plus the flushes in the background (now)? The same model of the SATA disk for
// both: Flush 9 ms, writeback at 54.7 MB/s, writers throttled over 256 MiB
// dirty. 512 MiB from a seeder at 90 MB/s, pieces of 256 KiB.
func TestFlushLagProbe(t *testing.T) {
	for _, perPiece := range []bool{true, false} {
		name := map[bool]string{true: "fsync in every MarkComplete (before)", false: "fsync on the last piece and in the background (now)"}[perPiece]
		t.Run(name, func(t *testing.T) { flushLag(t, perPiece) })
	}
}

func flushLag(t *testing.T, perPiece bool) {
	const piece = 256 << 10
	const size = 2048 * piece // 512 MiB
	scfg := testConfig(t)
	data := makeTorrent(t, scfg.DownloadDir, "Film", piece, map[string]int{"": size})
	hs, err := indexer.TorrentHashes(data)
	if err != nil {
		t.Fatal(err)
	}
	scfg.UploadLimit = 90_000_000
	s := newEngine(t, scfg)
	ctx := context.Background()
	if err := s.Add(ctx, download.AddOptions{Files: []download.TorrentFile{{Data: data}}}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, s, hs.V1, 120*time.Second, func(tor download.Torrent) bool { return tor.Progress == 1 })

	m := &diskModel{base: 9 * time.Millisecond, disk: 54_700_000, limit: 256 << 20, perPiece: perPiece, pieces: size / piece, stop: make(chan struct{})}
	go m.drain()
	defer close(m.stop)
	oldFsync := fsyncFile
	fsyncFile = func(string) error { m.fsync(); return nil } // the engine's flushes in the background
	defer func() { fsyncFile = oldFsync }()

	l, err := newEngineWith(testConfig(t), time.Now, func(tc *torrent.ClientConfig) {
		testLibConfig(tc)
		m.inner = tc.DefaultStorage
		tc.DefaultStorage = m
	})
	if err != nil {
		t.Fatal(err)
	}
	track(t, l)
	t.Cleanup(func() { l.Close() })
	start := time.Now()
	if err := l.Add(ctx, download.AddOptions{URLs: []string{magnetTo(hs.V1, "Film", peerAddr(t, s))}}); err != nil {
		t.Fatal(err)
	}
	var allData time.Duration
	var lastIn, lastVerified int64
	var lastAt time.Duration
	for time.Since(start) < 300*time.Second {
		got, err := l.Get(ctx, hs.V1)
		if err != nil {
			t.Fatal(err)
		}
		en, _ := l.findAny(hs.V1)
		st := en.t.Stats()
		in := st.BytesReadUsefulData.Int64()
		verified := int64(got.Progress * size)
		el := time.Since(start)
		if in >= size && allData == 0 {
			allData = el
		}
		if el-lastAt >= 2*time.Second || got.Progress == 1 {
			dt := (el - lastAt).Seconds()
			t.Logf("%5.1fs arrived %6.1f MiB (%5.1f MB/s), verified %6.1f MiB (%5.1f MB/s), dirty %5.1f MiB",
				el.Seconds(), float64(in)/(1<<20), float64(in-lastIn)/dt/1e6, float64(verified)/(1<<20), float64(verified-lastVerified)/dt/1e6, float64(m.dirty.Load())/(1<<20))
			lastIn, lastVerified, lastAt = in, verified, el
		}
		if got.Progress == 1 {
			break
		}
		time.Sleep(250 * time.Millisecond)
	}
	done := time.Since(start)
	t.Logf("SUMMARY: download %.1f MB/s (all data in at %v), 100%% at %v (%.1f MB/s verified on average); checks waited %v in fsyncs; the network allows 90, the disk 54.7",
		float64(size)/allData.Seconds()/1e6, allData.Round(100*time.Millisecond), done.Round(100*time.Millisecond), float64(size)/done.Seconds()/1e6,
		time.Duration(m.spent.Load()).Round(100*time.Millisecond))
}
