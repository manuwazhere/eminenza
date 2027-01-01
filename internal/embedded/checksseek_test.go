package embedded

import (
	"context"
	"expvar"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/download"
)

// libSeekDataWhileWriting is how many times the library's file storage
// sought the next data (lseek(SEEK_DATA)) through the handle it writes a
// file with, that is, to check a piece of a file still receiving data.
func libSeekDataWhileWriting() int64 {
	m, _ := expvar.Get("torrentStorage").(*expvar.Map)
	if m == nil {
		return 0
	}
	v, _ := m.Get("seekDataWhileWriting").(*expvar.Int)
	if v == nil {
		return 0
	}
	return v.Value()
}

// The checks of the pieces downloaded do not seek the data of the file
// being written (SkipSeekDataWhileWriting, patch 8 of the library): on ZFS
// each SEEK_DATA on such a file waits for a txg, and the checks fell behind
// the data arriving (outcome 355). Not parallel: the count is the
// library's, for the whole process.
func TestChecksDoNotSeekData(t *testing.T) {
	s, _, hs := seeder(t, "Film", map[string]int{"film.mkv": 3<<20 + 123, "extra/info.nfo": 1000})
	l := newEngine(t, testConfig(t))
	before := libSeekDataWhileWriting()
	if err := l.Add(context.Background(), download.AddOptions{URLs: []string{magnetTo(hs.V1, "Film", peerAddr(t, s))}}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, l, hs.V1, 30*time.Second, func(tor download.Torrent) bool { return tor.Progress == 1 })
	if n := libSeekDataWhileWriting() - before; n != 0 {
		t.Errorf("the checks of the download sought the data of the file being written %d times, want 0", n)
	}
}
