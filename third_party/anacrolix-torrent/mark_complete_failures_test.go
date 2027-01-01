package torrent

import (
	"context"
	"errors"
	"testing"

	"github.com/go-quicktest/qt"

	"github.com/anacrolix/torrent/bencode"
	"github.com/anacrolix/torrent/metainfo"
	"github.com/anacrolix/torrent/storage"
)

// failOneStorage keeps every piece but one, whose MarkComplete always
// fails, as a file that cannot be flushed.
type failOneStorage struct {
	failing int
	// The storage has the failing piece complete although its MarkComplete fails.
	keeps bool
	// The storage does not know whether it has the failing piece (Completion not Ok).
	unknown bool
}

func (s failOneStorage) OpenTorrent(context.Context, *metainfo.Info, metainfo.Hash) (storage.TorrentImpl, error) {
	return storage.TorrentImpl{Piece: func(p metainfo.Piece) storage.PieceImpl {
		return failOnePiece{fail: p.Index() == s.failing, keeps: s.keeps, unknown: p.Index() == s.failing && s.unknown}
	}}, nil
}

type failOnePiece struct{ fail, keeps, unknown bool }

func (p failOnePiece) ReadAt(b []byte, off int64) (int, error)  { return len(b), nil }
func (p failOnePiece) WriteAt(b []byte, off int64) (int, error) { return len(b), nil }
func (p failOnePiece) MarkNotComplete() error                   { return nil }
func (p failOnePiece) Completion() storage.Completion {
	return storage.Completion{Ok: !p.unknown, Complete: p.fail && p.keeps}
}
func (p failOnePiece) MarkComplete() error {
	if p.fail {
		return errors.New("flush failed")
	}
	return nil
}

// The failures of MarkComplete are counted for each piece: the pieces kept
// in between do not start the count of the one that keeps failing again;
// only that piece being kept, or ForgetMarkCompleteFailures, does.
func TestMarkCompleteFailuresPerPiece(t *testing.T) {
	info := metainfo.Info{Name: "f", PieceLength: 16 << 10, Length: 4 * 16 << 10, Pieces: make([]byte, 4*20)}
	infoBytes, err := bencode.Marshal(info)
	qt.Assert(t, qt.IsNil(err))
	cl := newTestingClient(t)
	tt := cl.newTorrent(metainfo.HashBytes(infoBytes), failOneStorage{failing: 2})
	cl.lock()
	qt.Assert(t, qt.IsNil(tt.setInfoBytesLocked(infoBytes, nil)))
	cl.unlock()

	hashedRight := func(piece int) {
		tt.lockDomain()
		tt.pieceHashed(piece, true, nil)
		tt.unlockDomain()
	}
	for round := 1; round <= 3; round++ {
		hashedRight(0)
		hashedRight(2)
		hashedRight(1)
		piece, n := tt.MarkCompleteFailures()
		qt.Check(t, qt.Equals(piece, 2))
		qt.Check(t, qt.Equals(n, round))
	}
	tt.rLockDomain()
	complete := tt.pieceComplete(2)
	tt.rUnlockDomain()
	qt.Check(t, qt.IsFalse(complete))

	tt.ForgetMarkCompleteFailures()
	piece, n := tt.MarkCompleteFailures()
	qt.Check(t, qt.Equals(piece, -1))
	qt.Check(t, qt.Equals(n, 0))
	hashedRight(2)
	_, n = tt.MarkCompleteFailures()
	qt.Check(t, qt.Equals(n, 1))
}

// A piece whose MarkComplete fails but that the storage has complete is not
// fetched again, so it is not a failure to count: nothing loops.
func TestMarkCompleteFailureKeptByTheStorageIsNotCounted(t *testing.T) {
	info := metainfo.Info{Name: "f", PieceLength: 16 << 10, Length: 4 * 16 << 10, Pieces: make([]byte, 4*20)}
	infoBytes, err := bencode.Marshal(info)
	qt.Assert(t, qt.IsNil(err))
	cl := newTestingClient(t)
	tt := cl.newTorrent(metainfo.HashBytes(infoBytes), failOneStorage{failing: 2, keeps: true})
	cl.lock()
	qt.Assert(t, qt.IsNil(tt.setInfoBytesLocked(infoBytes, nil)))
	cl.unlock()
	tt.lockDomain()
	tt.pieceHashed(2, true, nil)
	tt.unlockDomain()
	piece, n := tt.MarkCompleteFailures()
	qt.Check(t, qt.Equals(piece, -1))
	qt.Check(t, qt.Equals(n, 0))
	tt.rLockDomain()
	complete := tt.pieceComplete(2)
	tt.rUnlockDomain()
	qt.Check(t, qt.IsTrue(complete))
}

// A piece whose MarkComplete fails and that the storage does not know either
// (its completion is not Ok) is made known not complete, as a piece whose
// hash is wrong: a piece of unknown completion is never asked for when the
// initial check is off, so the torrent would stay at the last piece with no
// error.
func TestMarkCompleteFailureOfAPieceUnknownToTheStorageMakesItIncomplete(t *testing.T) {
	info := metainfo.Info{Name: "f", PieceLength: 16 << 10, Length: 4 * 16 << 10, Pieces: make([]byte, 4*20)}
	infoBytes, err := bencode.Marshal(info)
	qt.Assert(t, qt.IsNil(err))
	cl := newTestingClient(t)
	tt := cl.newTorrent(metainfo.HashBytes(infoBytes), failOneStorage{failing: 2, unknown: true})
	cl.lock()
	qt.Assert(t, qt.IsNil(tt.setInfoBytesLocked(infoBytes, nil)))
	cl.unlock()
	tt.lockDomain()
	tt.pieceHashed(2, true, nil)
	tt.unlockDomain()
	tt.rLockDomain()
	cmpl := tt.piece(2).completion()
	tt.rUnlockDomain()
	qt.Check(t, qt.IsTrue(cmpl.Ok))
	qt.Check(t, qt.IsFalse(cmpl.Complete))
	piece, n := tt.MarkCompleteFailures()
	qt.Check(t, qt.Equals(piece, 2))
	qt.Check(t, qt.Equals(n, 1))
}
