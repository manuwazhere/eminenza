package requests

import (
	"testing"

	"github.com/manuwazhere/eminenza/internal/store"
)

// diskAway is a downloader whose disk of the downloads is away while gone is
// true, as the embedded engine says it (Engine.DiskGone).
type diskAway struct {
	Torrents
	gone *bool
}

func (d diskAway) DiskGone() bool { return *d.gone }

// With the disk of the downloads away, a replaced torrent still to go is not
// removed: its files would stay on the disk with no torrent (outcome 530, not
// looked at). It goes once the disk is back.
func TestAReplacedTorrentWaitsForTheDisk(t *testing.T) {
	t.Parallel()
	l := newLargerEnv(t, 2)
	o := l.there(t, 1, 1, "720p", "torrent")
	g := l.grabOf(t, 1, 2, "1080p", "torrent")
	l.done(t, g, each(1, 2)...)
	gone := true
	l.svc.Torrents = diskAway{l.svc.Torrents, &gone}
	for range 3 {
		l.check(t)
	}
	if got := l.grabNow(t, o.ID); got.State != store.GrabReplaced || !got.RemovePending || !l.has(o.InfoHash) || len(l.qbt.deletes) != 0 {
		t.Errorf("with the disk away: %s, pending %v, in the client %v, deletes %v", got.State, got.RemovePending, l.has(o.InfoHash), l.qbt.deletes)
	}
	gone = false
	l.check(t)
	if got := l.grabNow(t, o.ID); got.RemovePending || l.has(o.InfoHash) {
		t.Errorf("with the disk back: pending %v, in the client %v", got.RemovePending, l.has(o.InfoHash))
	}
}
