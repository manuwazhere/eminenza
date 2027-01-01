package torrent

import (
	"bytes"
	"net"
	"os"
	"path/filepath"
	"testing"

	"github.com/go-quicktest/qt"

	"github.com/anacrolix/torrent/bencode"
	"github.com/anacrolix/torrent/metainfo"
)

// A piece filled by one peer whose hash fails bans that peer only when the
// data it gave are on the disk and wrong: a file missing or cut short is a
// fault of the storage (the user removed it, the disk lost it), and the
// peer is not to blame.
func TestPieceHashedOnStorageFaultBansNoOne(t *testing.T) {
	for _, tc := range []struct {
		name    string
		onDisk  func(data []byte) []byte // nil: no file
		wantBan bool
	}{
		{"file missing", func([]byte) []byte { return nil }, false},
		{"file cut short", func(d []byte) []byte { return d[:len(d)/4] }, false},
		{"wrong data", func(d []byte) []byte { return bytes.Repeat([]byte{0xff}, len(d)) }, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src := filepath.Join(t.TempDir(), "film.bin")
			data := bytes.Repeat([]byte("eminenza"), 64<<10/8)
			qt.Assert(t, qt.IsNil(os.WriteFile(src, data, 0o644)))
			info := metainfo.Info{PieceLength: 32 << 10}
			qt.Assert(t, qt.IsNil(info.BuildFromFilePath(src)))
			infoBytes, err := bencode.Marshal(info)
			qt.Assert(t, qt.IsNil(err))

			cl := newTestingClient(t)
			tt, _ := cl.AddTorrentOpt(AddTorrentOpts{
				InfoHash:                 metainfo.HashBytes(infoBytes),
				InfoBytes:                infoBytes,
				DisableInitialPieceCheck: true,
			})
			if b := tc.onDisk(data); b != nil {
				qt.Assert(t, qt.IsNil(os.WriteFile(filepath.Join(cl.config.DataDir, "film.bin"), b, 0o644)))
			}

			cl.lock()
			pc := cl.newConnection(nil, newConnectionOpts{
				network:    "test",
				remoteAddr: &net.TCPAddr{IP: net.IPv4(10, 0, 0, 1).To4(), Port: 6881},
			})
			pc.setTorrent(tt)
			tt.dirtyChunks.AddRange(uint64(tt.pieceRequestIndexBegin(0)), uint64(tt.pieceRequestIndexBegin(1)))
			tt.onDirtiedPiece(pc, 0)
			qt.Assert(t, qt.IsTrue(tt.pieceAllDirty(0)))
			cl.unlock()

			correct, _, _, hashErr := tt.hashPiece(0)
			qt.Assert(t, qt.IsFalse(correct))

			// As finishHash does: in the domain of the Torrent, with the bans
			// run in exclusive mode once it is released.
			tt.lockDomain()
			tt.pieceHashed(0, correct, hashErr)
			tt.unlockDomain()
			cl.lock()
			banned := len(cl.badPeerIPs) != 0
			cl.unlock()
			qt.Check(t, qt.Equals(banned, tc.wantBan), qt.Commentf("hash error: %v", hashErr))
		})
	}
}
