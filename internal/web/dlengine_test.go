package web

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/anacrolix/torrent/bencode"
	"github.com/anacrolix/torrent/metainfo"

	"github.com/manuwazhere/eminenza/internal/app"
	"github.com/manuwazhere/eminenza/internal/config"
	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/embedded"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/store/storetest"
	"github.com/manuwazhere/eminenza/internal/view"
)

// engineConfig is the embedded engine on loopback: the bind on 127.0.0.1
// and a DNS where nothing answers, so nothing leaves the machine.
func engineConfig(t *testing.T) config.Config {
	t.Helper()
	return config.Config{
		Downloader: config.DownloaderEmbedded, DownloadDir: t.TempDir(), TorrentStateDir: filepath.Join(t.TempDir(), "state"),
		TorrentBind: "127.0.0.1", TorrentDNS: "127.0.0.1:1", TorrentEncryption: config.EncryptionPrefer, TorrentMaxConnsPerOne: 50,
		SeedRatioMin: 1,
	}
}

func openEngine(t *testing.T, cfg config.Config) (*embedded.Engine, *store.Store) {
	t.Helper()
	st := storetest.Open(t)
	d, closeDL, err := app.OpenDownloader(cfg, st)
	if err != nil {
		st.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		closeDL()
		st.Close()
	})
	return d.(*embedded.Engine), st
}

// seedFile writes a file of random data in the folder of the engine and
// adds its .torrent by hand; it returns the info hash, once the seed has
// checked its data.
func seedFile(t *testing.T, e *embedded.Engine, dir, name string, size int) string {
	t.Helper()
	data := make([]byte, size)
	rand.Read(data)
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	return addTorrentOf(t, e, path, 256<<10)
}

// addTorrentOf adds by hand a .torrent of a file or folder already in the
// folder of the engine, with the pieces of the length given, and waits
// until the engine has checked its data.
func addTorrentOf(t *testing.T, e *embedded.Engine, path string, pieceLength int64) string {
	t.Helper()
	info := metainfo.Info{PieceLength: pieceLength}
	if err := info.BuildFromFilePath(path); err != nil {
		t.Fatal(err)
	}
	mi := metainfo.MetaInfo{}
	var err error
	if mi.InfoBytes, err = bencode.Marshal(info); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if err := mi.Write(&buf); err != nil {
		t.Fatal(err)
	}
	if err := e.AddManual(context.Background(), download.AddOptions{Files: []download.TorrentFile{{Name: info.Name + ".torrent", Data: buf.Bytes()}}}); err != nil {
		t.Fatal(err)
	}
	hash := mi.HashInfoBytes().HexString()
	deadline := time.Now().Add(30 * time.Second)
	for {
		ts, _ := e.ListAll(context.Background())
		for _, tor := range ts {
			if tor.Has(hash) && tor.Progress == 1 && tor.State == download.StateActive {
				return hash
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("the engine did not check the data of %s: %+v", path, ts)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// countingDownloads counts the readings of the engine made by the pages.
type countingDownloads struct {
	*app.Downloads
	items, details, stats atomic.Int64
}

func (c *countingDownloads) Items(ctx context.Context) ([]view.DownloadItem, error) {
	c.items.Add(1)
	return c.Downloads.Items(ctx)
}

func (c *countingDownloads) Detail(ctx context.Context, hash string) (view.DownloadDetailInput, error) {
	c.details.Add(1)
	return c.Downloads.Detail(ctx, hash)
}

func (c *countingDownloads) Stats(ctx context.Context) (*view.EngineStats, error) {
	c.stats.Add(1)
	return c.Downloads.Stats(ctx)
}

// The pages do not starve a download (the hunger of the library's locks):
// while a torrent downloads, at a limit that keeps it going for several
// seconds, clients ask for the JSON of the list every second and for the
// panel of the torrent every four, as open tabs do. The download never
// stands still for long and ends in its time, and the readings of the
// engine stay shared: about one a second whatever the clients.
func TestPollingDoesNotStarveADownload(t *testing.T) {
	if testing.Short() {
		t.Skip("a download of several seconds")
	}
	const size = 24 << 20
	const limit = 2 << 20 // bytes per second: about 12 s
	scfg := engineConfig(t)
	seed, _ := openEngine(t, scfg)
	hash := seedFile(t, seed, scfg.DownloadDir, "film.mkv", size)

	lcfg := engineConfig(t)
	lcfg.TorrentDownloadLimit = limit
	leech, lst := openEngine(t, lcfg)
	dls, ok := app.NewDownloads(leech, lst, slog.New(slog.DiscardHandler))
	if !ok {
		t.Fatal("the engine is not a client of the Download section")
	}
	client := &countingDownloads{Downloads: dls}
	e := newEnvWith(t, func(o *Options) {
		o.Config.Downloader = config.DownloaderEmbedded
		o.Downloads = client
	})
	magnet := fmt.Sprintf("magnet:?xt=urn:btih:%s&dn=film.mkv&x.pe=%s", hash, seed.ListenAddrs()[0])
	if err := leech.AddManual(context.Background(), download.AddOptions{URLs: []string{magnet}}); err != nil {
		t.Fatal(err)
	}

	start := time.Now()
	stop := make(chan struct{})
	var wg sync.WaitGroup
	var failures atomic.Int64
	poll := func(every time.Duration, target string, header map[string]string, check func(*http.Response, []byte) bool) {
		defer wg.Done()
		tick := time.NewTicker(every)
		defer tick.Stop()
		for {
			w := e.do(http.MethodGet, target, nil, header)
			if !check(w.Result(), w.Body.Bytes()) {
				failures.Add(1)
			}
			select {
			case <-stop:
				return
			case <-tick.C:
			}
		}
	}
	for range 4 {
		wg.Add(1)
		go poll(time.Second, "/download/dati", nil, func(r *http.Response, b []byte) bool {
			var p view.DownloadsPage
			return r.StatusCode == http.StatusOK && json.Unmarshal(b, &p) == nil && len(p.Rows) == 1
		})
	}
	for range 2 {
		wg.Add(1)
		go poll(4*time.Second, "/download/t/"+hash, map[string]string{"HX-Request": "true"}, func(r *http.Response, _ []byte) bool {
			return r.StatusCode == http.StatusOK
		})
	}

	// The download, read straight from the engine every half second.
	var last float64
	lastMove := time.Now()
	longest := time.Duration(0)
	deadline := start.Add(size/limit*time.Second*3 + 30*time.Second)
	for {
		ts, err := leech.ListAll(context.Background())
		if err != nil || len(ts) != 1 {
			t.Fatalf("the download: %+v, %v", ts, err)
		}
		p := ts[0].Progress
		now := time.Now()
		if p > last {
			if last > 0 {
				longest = max(longest, now.Sub(lastMove))
			}
			last, lastMove = p, now
		}
		if p >= 1 {
			break
		}
		if last > 0 && now.Sub(lastMove) > 5*time.Second {
			close(stop)
			wg.Wait()
			t.Fatalf("the download stood still for %v at %.1f%% while the pages asked", now.Sub(lastMove), p*100)
		}
		if now.After(deadline) {
			close(stop)
			wg.Wait()
			t.Fatalf("the download not complete in %v: %.1f%%", now.Sub(start), p*100)
		}
		time.Sleep(500 * time.Millisecond)
	}
	took := time.Since(start)
	close(stop)
	wg.Wait()
	t.Logf("download of %d MiB at %d MiB/s in %v, longest still %v; readings: %d of the list, %d of the totals, %d of the panel",
		size>>20, limit>>20, took.Round(100*time.Millisecond), longest.Round(100*time.Millisecond), client.items.Load(), client.stats.Load(), client.details.Load())
	if n := failures.Load(); n > 0 {
		t.Errorf("%d answers of the pages not OK while downloading", n)
	}
	secs := int64(took/time.Second) + 3
	if n := client.items.Load(); n > secs {
		t.Errorf("%d readings of the list in %v with 4 clients every second, want at most %d: shared", n, took, secs)
	}
	if n := client.stats.Load(); n > secs {
		t.Errorf("%d readings of the totals in %v, want at most %d: shared", n, took, secs)
	}
}

// With the real engine: two torrents added by hand with the same files
// (the same folder, pieces of another length). Since the check of the
// places (17 November) the engine refuses the second (ErrFilesTaken): two
// torrents never share files, so removing the first with its files takes
// them. It is below the minimum ratio (nothing uploaded): the yes is given.
// (The plan of shared files, "li usa anche", stays for a qBittorrent of
// other categories and is tested with fakes in internal/requests.)
func TestRemoveWithTheEngineSameFolderRefused(t *testing.T) {
	cfg := engineConfig(t)
	eng, st := openEngine(t, cfg)
	dir := filepath.Join(cfg.DownloadDir, "Film")
	data := make([]byte, 1<<20)
	rand.Read(data)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "film.mkv"), data, 0o644); err != nil {
		t.Fatal(err)
	}
	first := addTorrentOf(t, eng, dir, 256<<10)
	info := metainfo.Info{PieceLength: 512 << 10}
	if err := info.BuildFromFilePath(dir); err != nil {
		t.Fatal(err)
	}
	ib, err := bencode.Marshal(info)
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if err := (&metainfo.MetaInfo{InfoBytes: ib}).Write(&buf); err != nil {
		t.Fatal(err)
	}
	err = eng.AddManual(context.Background(), download.AddOptions{Files: []download.TorrentFile{{Name: "Film.torrent", Data: buf.Bytes()}}})
	if !errors.Is(err, download.ErrFilesTaken) {
		t.Fatalf("second in the same folder = %v, want ErrFilesTaken", err)
	}
	dls, _ := app.NewDownloads(eng, st, slog.New(slog.DiscardHandler))
	e := newEnvWith(t, func(o *Options) {
		o.Config.Downloader = config.DownloaderEmbedded
		o.Downloads = dls
	})
	film := filepath.Join(dir, "film.mkv")

	page, plan := planOf(t, e, first)
	if strings.Contains(page, "li usa anche") {
		t.Fatalf("plan of files no other torrent has:\n%s", page)
	}
	mustStatus(t, confirmRemoval(e, plan, true, true, first), http.StatusOK)
	if _, err := os.Stat(film); !os.IsNotExist(err) {
		t.Errorf("the file of the last torrent: %v, want it removed", err)
	}
	if ts, _ := eng.ListAll(context.Background()); len(ts) != 0 {
		t.Errorf("torrents left: %+v", ts)
	}
}
