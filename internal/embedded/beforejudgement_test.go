package embedded

import (
	"context"
	"crypto/rand"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/download"
)

// Since v1.64 the library's own storage says "known incomplete" for a piece
// of unknown completion whose data are missing (a file absent or too short),
// so that it can be asked for at once. A piece across a file on the disk not
// judged yet and a file that is missing is asked for and written in the file
// on the disk before checkForeign has judged it, when the file is another
// torrent's. No piece may be asked for, and nothing written, before the
// end of the judgement (message 328, decision 1).
func TestNothingAskedNorWrittenBeforeTheJudgement(t *testing.T) {
	// a.mkv ends in the middle of a piece, and the rest of that piece is
	// the start of b.mkv, which is not on the disk.
	s, _, hs := seeder(t, "Y", map[string]int{"a.mkv": 1<<20 + 100000, "b.mkv": 1 << 20})
	cfg := testConfig(t)
	dir := filepath.Join(cfg.DownloadDir, "Y")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	other := make([]byte, 1<<20+100000)
	rand.Read(other) // the size of the torrent's file, other contents
	path := filepath.Join(dir, "a.mkv")
	if err := os.WriteFile(path, other, 0o644); err != nil {
		t.Fatal(err)
	}
	was, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	reached, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	testHookForeignCheck = func() {
		once.Do(func() { close(reached) })
		<-release
	}
	var open1 sync.Once
	letGo := func() { open1.Do(func() { close(release) }) }
	t.Cleanup(func() { letGo(); testHookForeignCheck = func() {} })
	e := open(t, cfg)
	if err := e.Add(context.Background(), download.AddOptions{URLs: []string{magnetTo(hs.V1, "Y", peerAddr(t, s))}}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-reached:
	case <-time.After(20 * time.Second):
		t.Fatal("the files on the disk were not checked")
	}
	// The seeder is there and its pieces would come at once.
	time.Sleep(1500 * time.Millisecond)
	en, err := e.findAny(hs.V1)
	if err != nil {
		t.Fatal(err)
	}
	st := en.t.Stats()
	if n := st.ChunksRead.Int64(); n != 0 {
		t.Errorf("%d chunks of data came in before the end of the judgement, want none", n)
	}
	untouched(t, path, other, was)
	letGo()
	inConflict(t, e, hs.V1)
	untouched(t, path, other, was)
}
