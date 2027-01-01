package embedded

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	g "github.com/anacrolix/generics"
	"github.com/anacrolix/torrent/metainfo"
	"github.com/anacrolix/torrent/storage"

	"github.com/manuwazhere/eminenza/internal/download"
)

func pk(ih metainfo.Hash, i int) metainfo.PieceKey { return metainfo.PieceKey{InfoHash: ih, Index: i} }

var (
	ihA = metainfo.NewHashFromHex(strings.Repeat("a", 40))
	ihB = metainfo.NewHashFromHex(strings.Repeat("b", 40))
)

func openCompletion(t *testing.T, dir string) *completion {
	t.Helper()
	c, err := newCompletion(dir)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// Get, Set and GetRange: a piece not recorded is not Ok; recorded, it says
// complete or not; a range reads the same as Get piece by piece.
func TestCompletionGetSetRange(t *testing.T) {
	t.Parallel()
	c := openCompletion(t, t.TempDir())
	defer c.Close()
	if got, err := c.Get(pk(ihA, 3)); err != nil || got.Ok {
		t.Fatalf("not recorded = %+v, %v", got, err)
	}
	for i, v := range map[int]bool{0: true, 1: false, 2: true, 130: true} {
		if err := c.Set(pk(ihA, i), g.Some(v)); err != nil {
			t.Fatal(err)
		}
	}
	want := map[int]storage.Completion{0: {Ok: true, Complete: true}, 1: {Ok: true}, 2: {Ok: true, Complete: true}, 130: {Ok: true, Complete: true}}
	i := 0
	for got := range c.GetRange(ihA, 0, 140) {
		if got != want[i] {
			t.Errorf("GetRange piece %d = %+v, want %+v", i, got, want[i])
		}
		if g, _ := c.Get(pk(ihA, i)); g != got {
			t.Errorf("piece %d: Get %+v, GetRange %+v", i, g, got)
		}
		i++
	}
	if i != 140 {
		t.Errorf("GetRange gave %d, want 140", i)
	}
	if got, _ := c.Get(pk(ihB, 0)); got.Ok {
		t.Errorf("another torrent sees the records: %+v", got)
	}
	if !c.Persistent() {
		t.Error("not persistent: the file storage would not trust it after a restart")
	}
}

// The records outlive the process, in the layout of the library's bolt: a
// database written by it reads the same, and the other way round.
func TestCompletionKeptAndCompatible(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	lib, err := storage.NewBoltPieceCompletion(dir)
	if err != nil {
		t.Fatal(err)
	}
	lib.Set(pk(ihA, 5), g.Some(true))
	lib.Set(pk(ihA, 6), g.Some(false))
	lib.Close()

	c := openCompletion(t, dir)
	if got, _ := c.Get(pk(ihA, 5)); !got.Ok || !got.Complete {
		t.Errorf("piece 5 written by the library = %+v", got)
	}
	if got, _ := c.Get(pk(ihA, 6)); !got.Ok || got.Complete {
		t.Errorf("piece 6 written by the library = %+v", got)
	}
	c.Set(pk(ihA, 7), g.Some(true))
	c.Close()

	lib, err = storage.NewBoltPieceCompletion(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer lib.Close()
	if got, _ := lib.Get(pk(ihA, 7)); !got.Ok || !got.Complete {
		t.Errorf("piece 7 written by us, read by the library = %+v", got)
	}
}

// Unknown (None, what the file storage sets for a piece recorded complete
// whose file has not its length) removes the record, in memory and in the
// database, as the library's bolt completion does: the piece is not known,
// after a reopen too, and a piece not recorded stays so without a write. The
// other pieces keep their state.
func TestCompletionUnknownRemovesTheRecord(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	c := openCompletion(t, dir)
	for _, i := range []int{1, 2} {
		if err := c.Set(pk(ihA, i), g.Some(true)); err != nil {
			t.Fatal(err)
		}
	}
	if err := c.Set(pk(ihA, 1), g.None[bool]()); err != nil {
		t.Fatal(err)
	}
	if got, err := c.Get(pk(ihA, 1)); err != nil || got.Ok {
		t.Errorf("piece 1 after unknown = %+v, %v; want not recorded", got, err)
	}
	before := c.db.Stats().TxStats.Write
	if err := c.Set(pk(ihA, 3), g.None[bool]()); err != nil {
		t.Fatal(err)
	}
	if after := c.db.Stats().TxStats.Write; after != before {
		t.Errorf("unknown for a piece not recorded wrote %d times", after-before)
	}
	c.Close()

	c = openCompletion(t, dir)
	defer c.Close()
	if got, err := c.Get(pk(ihA, 1)); err != nil || got.Ok {
		t.Errorf("piece 1 after a reopen = %+v, %v; want not recorded", got, err)
	}
	if got, err := c.Get(pk(ihA, 2)); err != nil || !got.Ok || !got.Complete {
		t.Errorf("piece 2 after a reopen = %+v, %v; want complete", got, err)
	}
}

// The database is written only when a state changes, and the memory only
// once the database has it: a write that fails leaves the memory as it was.
func TestCompletionWritesOnChangeOnly(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	c := openCompletion(t, dir)
	if err := c.Set(pk(ihA, 1), g.Some(true)); err != nil {
		t.Fatal(err)
	}
	before := c.db.Stats().TxStats.Write
	for range 10 {
		if err := c.Set(pk(ihA, 1), g.Some(true)); err != nil {
			t.Fatal(err)
		}
	}
	if after := c.db.Stats().TxStats.Write; after != before {
		t.Errorf("the same state set again wrote %d times", after-before)
	}
	c.Close()
	// Closed: the write is dropped (no error since the commit 11 of session
	// 4: a hasher late after the close), the memory keeps what it had.
	if err := c.Set(pk(ihA, 1), g.Some(false)); err != nil {
		t.Fatalf("Set on a closed database: %v, want it dropped", err)
	}
	if n := c.dropped.Load(); n != 1 {
		t.Errorf("dropped = %d, want 1", n)
	}
	if got, _ := c.Get(pk(ihA, 1)); !got.Ok || !got.Complete {
		t.Errorf("after a dropped write = %+v, want complete as before", got)
	}
}

// Forget removes the records of one torrent, from the database too.
func TestCompletionForget(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	c := openCompletion(t, dir)
	c.Set(pk(ihA, 0), g.Some(true))
	c.Set(pk(ihB, 0), g.Some(true))
	if err := c.Forget(ihA); err != nil {
		t.Fatal(err)
	}
	if err := c.Forget(ihA); err != nil {
		t.Errorf("Forget twice: %v", err)
	}
	if got, _ := c.Get(pk(ihA, 0)); got.Ok {
		t.Errorf("forgotten, in memory = %+v", got)
	}
	c.Close()
	c = openCompletion(t, dir)
	defer c.Close()
	if got, _ := c.Get(pk(ihA, 0)); got.Ok {
		t.Errorf("forgotten, in the database = %+v", got)
	}
	if got, _ := c.Get(pk(ihB, 0)); !got.Ok || !got.Complete {
		t.Errorf("the other torrent lost its record: %+v", got)
	}
}

// Many goroutines setting and reading at once (for go test -race).
func TestCompletionConcurrent(t *testing.T) {
	t.Parallel()
	c := openCompletion(t, t.TempDir())
	defer c.Close()
	var wg sync.WaitGroup
	for w := range 4 {
		wg.Add(2)
		go func() {
			defer wg.Done()
			for i := range 200 {
				c.Set(pk(ihA, w*200+i), g.Some(i%2 == 0))
			}
		}()
		go func() {
			defer wg.Done()
			for range 50 {
				for cn := range c.GetRange(ihA, 0, 800) {
					_ = cn
				}
				c.Get(pk(ihA, w))
			}
		}()
	}
	wg.Wait()
	for i := range 800 {
		if got, _ := c.Get(pk(ihA, i)); !got.Ok || got.Complete != (i%200%2 == 0) {
			t.Fatalf("piece %d = %+v", i, got)
		}
	}
}

// Delete forgets the completed pieces of the torrent: none is left in the
// database of the state.
func TestDeleteForgetsCompletion(t *testing.T) {
	t.Parallel()
	cfg := testConfig(t)
	data := makeTorrent(t, cfg.DownloadDir, "Film", 64<<10, map[string]int{"": 2 << 20})
	hs := mustHashes(t, data)
	e, err := newTest(cfg)
	if e != nil {
		track(t, e) // seen by the diagnosis of a wait that times out
	}
	if err != nil {
		t.Fatal(err)
	}
	e.Add(context.Background(), download.AddOptions{Files: []download.TorrentFile{{Data: data}}})
	waitFor(t, e, hs.V1, 20*time.Second, func(tor download.Torrent) bool { return tor.Progress == 1 && tor.State != download.StateSettling })
	en, _ := e.find("test", hs.V1)
	ih, n := en.t.InfoHash(), en.t.NumPieces()
	if err := e.Delete(context.Background(), hs.V1, false); err != nil {
		t.Fatal(err)
	}
	e.Close()
	c := openCompletion(t, cfg.StateDir)
	defer c.Close()
	for i := range n {
		if got, _ := c.Get(pk(ih, i)); got.Ok {
			t.Fatalf("piece %d still recorded after Delete: %+v", i, got)
		}
	}
}
