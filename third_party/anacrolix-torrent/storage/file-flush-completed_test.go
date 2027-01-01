package storage

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	g "github.com/anacrolix/generics"
	"github.com/go-quicktest/qt"

	"github.com/anacrolix/torrent/metainfo"
)

// flushLog is the classic file IO that records each flush of a file, and
// fails the flushes while err is set. The flush of the .part path, which
// promotePartFile makes even with part files off, is not recorded.
type flushLog struct {
	classicFileIo
	flushes []string
	err     error
}

func (me *flushLog) flush(name string, offset, nbytes int64) error {
	if strings.HasSuffix(name, ".part") {
		return me.classicFileIo.flush(name, offset, nbytes)
	}
	me.flushes = append(me.flushes, filepath.Base(name))
	if me.err != nil {
		return me.err
	}
	return me.classicFileIo.flush(name, offset, nbytes)
}

// persistentMap is the map completion taken as persistent, as a bolt or
// SQLite one is: the file storage flushes for it.
type persistentMap struct{ PieceCompletion }

func (persistentMap) Persistent() bool { return true }

// slowSet is a persistent map completion whose Set waits until gets reads
// were made (the check of the other MarkComplete), or until 300 ms passed:
// the record of a piece comes after the other piece's check of the file.
type slowSet struct {
	PieceCompletion
	reads atomic.Int64
	gets  int64
}

func (*slowSet) Persistent() bool { return true }

func (s *slowSet) Get(k metainfo.PieceKey) (Completion, error) {
	s.reads.Add(1)
	return s.PieceCompletion.Get(k)
}

func (s *slowSet) Set(k metainfo.PieceKey, b g.Option[bool]) error {
	deadline := time.Now().Add(300 * time.Millisecond)
	for s.reads.Load() < s.gets && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	return s.PieceCompletion.Set(k, b)
}

// The last two pieces of a file, marked complete at once (two hashers),
// flush the file: their checks of the file and their records are one step
// each. Without it, each one checks the file before the other is recorded,
// sees it incomplete, and leaves the flush to the other: the file is
// complete and never flushed. Here each Set waits for both checks (4 reads
// of the completion of the file's 2 pieces), which without the step makes
// both checks come before both records, every time.
func TestMarkCompleteTwoLastPiecesAtOnce(t *testing.T) {
	io := &flushLog{}
	old := defaultFileIo
	defaultFileIo = func() fileIo { return io }
	t.Cleanup(func() { defaultFileIo = old })

	const pl = 16 << 10
	info := metainfo.Info{Name: "t", PieceLength: pl, Files: []metainfo.FileInfo{{Path: []string{"a"}, Length: 2 * pl}}}
	info.Pieces = make([]byte, 2*20)
	pc := &slowSet{PieceCompletion: NewMapPieceCompletion(), gets: 4}
	s := NewFileOpts(NewFileClientOpts{ClientBaseDir: t.TempDir(), PieceCompletion: pc, UsePartFiles: g.Some(false)})
	tor, err := s.OpenTorrent(context.Background(), &info, metainfo.Hash{2})
	qt.Assert(t, qt.IsNil(err))
	var pieces []PieceImpl
	for i := range 2 {
		p := tor.Piece(info.Piece(i))
		_, err := p.WriteAt(make([]byte, pl), 0)
		qt.Assert(t, qt.IsNil(err))
		pieces = append(pieces, p)
	}
	pc.reads.Store(0)
	var wg sync.WaitGroup
	for _, p := range pieces {
		wg.Add(1)
		go func() {
			defer wg.Done()
			qt.Check(t, qt.IsNil(p.MarkComplete()))
		}()
	}
	wg.Wait()
	qt.Assert(t, qt.DeepEquals(io.flushes, []string{"a"}), qt.Commentf("the file complete with no flush"))
}

// A piece is recorded complete without a flush, unless it completes a file:
// then the whole file is flushed first, and a flush that fails leaves the
// piece not complete.
func TestMarkCompleteFlushesTheFileItCompletes(t *testing.T) {
	io := &flushLog{}
	old := defaultFileIo
	defaultFileIo = func() fileIo { return io }
	t.Cleanup(func() { defaultFileIo = old })

	const pl = 16 << 10
	info := metainfo.Info{Name: "t", PieceLength: pl, Files: []metainfo.FileInfo{
		{Path: []string{"a"}, Length: 2 * pl},
		{Path: []string{"b"}, Length: pl},
	}}
	info.Pieces = make([]byte, 3*20)
	pc := persistentMap{NewMapPieceCompletion()}
	s := NewFileOpts(NewFileClientOpts{ClientBaseDir: t.TempDir(), PieceCompletion: pc, UsePartFiles: g.Some(false)})
	ih := metainfo.Hash{1}
	tor, err := s.OpenTorrent(context.Background(), &info, ih)
	qt.Assert(t, qt.IsNil(err))
	piece := func(i int) PieceImpl {
		p := tor.Piece(info.Piece(i))
		_, err := p.WriteAt(make([]byte, pl), 0)
		qt.Assert(t, qt.IsNil(err))
		return p
	}
	complete := func(i int) bool {
		c, err := pc.Get(metainfo.PieceKey{InfoHash: ih, Index: i})
		qt.Assert(t, qt.IsNil(err))
		return c.Ok && c.Complete
	}

	// The first piece of a: a not complete, no flush.
	qt.Assert(t, qt.IsNil(piece(0).MarkComplete()))
	qt.Assert(t, qt.HasLen(io.flushes, 0))
	qt.Assert(t, qt.IsTrue(complete(0)))

	// The last piece of a: a flushed, then the piece recorded.
	qt.Assert(t, qt.IsNil(piece(1).MarkComplete()))
	qt.Assert(t, qt.DeepEquals(io.flushes, []string{"a"}))
	qt.Assert(t, qt.IsTrue(complete(1)))

	// The only piece of b, with the flush failing: an error, and the piece
	// not recorded complete.
	io.flushes, io.err = nil, errors.New("no space left on device")
	err = piece(2).MarkComplete()
	qt.Assert(t, qt.ErrorIs(err, io.err))
	qt.Assert(t, qt.DeepEquals(io.flushes, []string{"b"}))
	qt.Assert(t, qt.IsFalse(complete(2)))

	// The flush works again: the piece is recorded.
	io.flushes, io.err = nil, nil
	qt.Assert(t, qt.IsNil(piece(2).MarkComplete()))
	qt.Assert(t, qt.DeepEquals(io.flushes, []string{"b"}))
	qt.Assert(t, qt.IsTrue(complete(2)))
}
