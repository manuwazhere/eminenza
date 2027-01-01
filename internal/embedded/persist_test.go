package embedded

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/metainfo"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/store"
)

// testDBFault is the database of the app with writes that fail on demand,
// as a database busy or a disk full would.
type testDBFault struct {
	*store.Store
	mu                            sync.Mutex
	failAdd, failSave, failDelete bool
	failImport                    bool
	failRole                      bool
	saves                         int           // the saves that went through
	block                         chan struct{} // set: a save waits for it to close
	entered                       chan struct{} // a blocked save is waiting
	onAdd                         func(store.EngineTorrent)
}

var errDBFault = errors.New("database is locked")

func (f *testDBFault) AddEngineTorrent(ctx context.Context, t store.EngineTorrent) error {
	f.mu.Lock()
	fail, onAdd := f.failAdd, f.onAdd
	f.mu.Unlock()
	if onAdd != nil {
		onAdd(t)
	}
	if fail {
		return errDBFault
	}
	return f.Store.AddEngineTorrent(ctx, t)
}

func (f *testDBFault) SaveEngineTorrents(ctx context.Context, ts []store.EngineTorrent, moved store.EngineMoved) error {
	f.mu.Lock()
	fail, block, entered := f.failSave, f.block, f.entered
	f.mu.Unlock()
	if block != nil {
		close(entered)
		<-block
	}
	if fail {
		return errDBFault
	}
	if err := f.Store.SaveEngineTorrents(ctx, ts, moved); err != nil {
		return err
	}
	f.mu.Lock()
	f.saves++
	f.mu.Unlock()
	return nil
}

func (f *testDBFault) SetEngineTorrentRole(ctx context.Context, hash, role string) error {
	f.mu.Lock()
	fail := f.failRole
	f.mu.Unlock()
	if fail {
		return errDBFault
	}
	return f.Store.SetEngineTorrentRole(ctx, hash, role)
}

func (f *testDBFault) DeleteEngineTorrent(ctx context.Context, hash string, moved store.EngineMoved) error {
	f.mu.Lock()
	fail := f.failDelete
	f.mu.Unlock()
	if fail {
		return errDBFault
	}
	return f.Store.DeleteEngineTorrent(ctx, hash, moved)
}

func (f *testDBFault) ImportEngineTorrents(ctx context.Context, ts []store.EngineTorrent) error {
	f.mu.Lock()
	fail := f.failImport
	f.mu.Unlock()
	if fail {
		return errDBFault
	}
	return f.Store.ImportEngineTorrents(ctx, ts)
}

func (f *testDBFault) set(fn func(*testDBFault)) {
	f.mu.Lock()
	fn(f)
	f.mu.Unlock()
}

func faultConfig(t *testing.T) (Config, *testDBFault) {
	cfg := testConfig(t)
	f := &testDBFault{Store: cfg.DB.(*store.Store)}
	cfg.DB = f
	return cfg, f
}

// A torrent added gets its row in the database before the library has it:
// a stop in between leaves a row and no torrent, never a torrent of the
// requests without its row (which a restart would take as added by hand).
// After a restart it is still managed.
func TestRowBeforeTheLibrary(t *testing.T) {
	t.Parallel()
	cfg, f := faultConfig(t)
	data := makeTorrent(t, cfg.DownloadDir, "Film", 64<<10, map[string]int{"": 1 << 20})
	hs := mustHashes(t, data)
	e := open(t, cfg)
	inLibrary := true
	f.set(func(f *testDBFault) {
		f.onAdd = func(store.EngineTorrent) {
			_, inLibrary = e.cl.Torrent(metainfo.NewHashFromHex(hs.V1))
		}
	})
	if err := e.Add(context.Background(), download.AddOptions{Files: []download.TorrentFile{{Data: data}}}); err != nil {
		t.Fatal(err)
	}
	if inLibrary {
		t.Error("the library had the torrent when its row was written")
	}
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	e = open(t, cfg)
	if _, err := e.Get(context.Background(), hs.V1); err != nil {
		t.Errorf("after the restart: %v; want the torrent of the requests", err)
	}
}

// A torrent whose row cannot be written is not added: an error, nothing in
// the engine nor in the library.
func TestRowNotWrittenNotAdded(t *testing.T) {
	t.Parallel()
	cfg, f := faultConfig(t)
	data := makeTorrent(t, cfg.DownloadDir, "Film", 64<<10, map[string]int{"": 1 << 20})
	hs := mustHashes(t, data)
	e := open(t, cfg)
	f.set(func(f *testDBFault) { f.failAdd = true })
	err := e.Add(context.Background(), download.AddOptions{Files: []download.TorrentFile{{Data: data}}})
	if !errors.Is(err, errDBFault) {
		t.Errorf("Add with the database failing: %v; want its error", err)
	}
	if list, _ := e.List(context.Background()); len(list) != 0 {
		t.Errorf("torrents = %+v, want none", list)
	}
	if _, ok := e.cl.Torrent(metainfo.NewHashFromHex(hs.V1)); ok {
		t.Error("the library has the torrent")
	}
	f.set(func(f *testDBFault) { f.failAdd = false })
	if err := e.Add(context.Background(), download.AddOptions{Files: []download.TorrentFile{{Data: data}}}); err != nil {
		t.Errorf("Add again with the database working: %v", err)
	}
}

// A torrent the library refuses loses its row: an error, and after a restart
// it is not there. Added again once the library takes it, it goes in.
func TestLibraryRefusesRowGoes(t *testing.T) {
	cfg := testConfig(t)
	data := makeTorrent(t, cfg.DownloadDir, "Film", 64<<10, map[string]int{"": 1 << 20})
	hs := mustHashes(t, data)
	e := open(t, cfg)
	addToLibrary = func(*torrent.Client, *torrent.TorrentSpec) (*torrent.Torrent, bool, error) {
		return nil, false, errors.New("refused")
	}
	t.Cleanup(func() { addToLibrary = (*torrent.Client).AddTorrentSpec })
	err := e.Add(context.Background(), download.AddOptions{Files: []download.TorrentFile{{Data: data}}})
	if !errors.Is(err, download.ErrRejected) {
		t.Errorf("Add refused by the library: %v; want ErrRejected", err)
	}
	if rows := savedRows(t, cfg); len(rows) != 0 {
		t.Errorf("rows after the refusal = %+v, want none", rows)
	}
	addToLibrary = (*torrent.Client).AddTorrentSpec
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	e = open(t, cfg)
	if _, err := e.Get(context.Background(), hs.V1); !errors.Is(err, download.ErrNoTorrent) {
		t.Errorf("after the restart: %v; want no torrent", err)
	}
	if err := e.Add(context.Background(), download.AddOptions{Files: []download.TorrentFile{{Data: data}}}); err != nil {
		t.Errorf("Add again: %v", err)
	}
}

// Writes to the database that fail never stop the engine: each is a WARN
// with the count of failures, the engine answers meanwhile (no lock held
// while the database writes), and the next save tries again: the bytes
// moved, and a removal that failed.
func TestDatabaseWritesFail(t *testing.T) {
	rec := recordLog(t)
	cfg, f := faultConfig(t)
	cfg.SampleEvery = fastSample
	c := &clock{now: time.Date(2026, 11, 10, 10, 0, 0, 0, time.UTC)}
	rounds := samplerRounds(t, cfg)
	e, err := newWithClock(cfg, c.Now)
	if err != nil {
		t.Fatal(err)
	}
	track(t, e)
	t.Cleanup(func() { e.Close() })
	ctx := context.Background()
	keep, gone := strings.Repeat("a", 40), strings.Repeat("b", 40)
	for _, h := range []string{keep, gone} {
		if err := e.Add(ctx, download.AddOptions{URLs: []string{"magnet:?xt=urn:btih:" + h}}); err != nil {
			t.Fatal(err)
		}
	}

	// A save that fails, from the sampler at saveEvery: a WARN with the
	// count; then, the database back, again saveRetry later.
	f.set(func(f *testDBFault) { f.failSave, f.failDelete = true, true })
	// The sampler reads its first lastSave when its goroutine starts: under
	// load that can come after the clock moved, and no save would be due.
	// A turn of it begun (hooks.sample runs after that read) first.
	rounds(1)
	c.Add(saveEvery)
	w := waitWarn(t, rec, "embedded: saving the torrents in the database; tried again later")
	if got := recAttr(w, "failures"); got != "1" {
		t.Errorf("failures = %s, want 1", got)
	}
	if _, err := e.List(ctx); err != nil {
		t.Errorf("List with the database failing: %v", err)
	}
	// A removal that fails: the torrent goes from the engine, its row stays
	// until a save goes through.
	if err := e.Delete(ctx, gone, false); err != nil {
		t.Errorf("Delete with the database failing: %v", err)
	}
	w = waitWarn(t, rec, "embedded: removing a torrent from the database; tried again later")
	if got := recAttr(w, "failures"); got != "2" {
		t.Errorf("failures = %s, want 2", got)
	}
	if len(savedRows(t, cfg)) != 2 {
		t.Errorf("rows = %+v, want both still there", savedRows(t, cfg))
	}
	f.set(func(f *testDBFault) { f.failSave, f.failDelete = false, false })
	c.Add(saveRetry)
	deadline := time.Now().Add(5 * time.Second)
	for {
		f.mu.Lock()
		saves := f.saves
		f.mu.Unlock()
		if saves > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("no save saveRetry after the failure")
		}
		time.Sleep(50 * time.Millisecond)
	}
	if rows := savedRows(t, cfg); len(rows) != 1 || rows[0].Hash != keep {
		t.Errorf("rows after the retry = %+v, want only %s", rows, keep)
	}

	// A save that hangs on the database: the engine answers meanwhile.
	block, entered := make(chan struct{}), make(chan struct{})
	f.set(func(f *testDBFault) { f.block, f.entered = block, entered })
	done := make(chan error, 1)
	go func() { done <- e.save() }()
	<-entered
	answered := make(chan struct{})
	go func() {
		e.List(ctx)
		e.Get(ctx, keep)
		close(answered)
	}()
	select {
	case <-answered:
	case <-time.After(2 * time.Second):
		t.Error("List and Get waited for a save on the database")
	}
	f.set(func(f *testDBFault) { f.block = nil })
	close(block)
	if err := <-done; err != nil {
		t.Errorf("save: %v", err)
	}
}
