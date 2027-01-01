package embedded

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/store"
)

// The engine started on the data of a copy (store.Adapt) removes no file by
// itself: what has the names of its torrents may be of others by now. A torrent
// that was to go at the minimum ratio with a file that is another one, one that
// cannot be read, a removal cut halfway, and one whose replacement was done; here
// after the person went on (copied_test.go has the wait).
func TestNothingIsRemovedAfterARestore(t *testing.T) {
	ctx := context.Background()
	cfg := testConfig(t)
	names := []string{"Ritirato", "Sostituito", "Tolto"}
	hash := map[string]string{}
	e := open(t, cfg)
	for _, n := range names {
		data := makeTorrent(t, cfg.DownloadDir, n, 64<<10, map[string]int{"a.mkv": 128 << 10, "b.mkv": 128 << 10})
		hash[n] = mustHashes(t, data).V1
		if err := e.Add(ctx, download.AddOptions{Files: []download.TorrentFile{{Data: data}}}); err != nil {
			t.Fatal(err)
		}
		wholeNoted(t, e, hash[n])
	}
	e.Close()
	setRole(t, cfg, hash["Ritirato"], Retiring, 1<<20)
	bad := strings.Repeat("9", 40)
	makeTorrent(t, cfg.DownloadDir, "Illeggibile", 64<<10, map[string]int{"a.mkv": 64 << 10})
	keepRow(t, cfg, store.EngineTorrent{Hash: bad, V1: bad, Role: "retiring", Metainfo: []byte("no"), ContentPath: filepath.Join(cfg.DownloadDir, "Illeggibile"),
		CompleteAt: time.Now(), OwnedAt: time.Now()})
	st := cfg.DB.(*store.Store)
	if err := st.MarkEngineTorrentRemoving(ctx, hash["Tolto"], 2); err != nil {
		t.Fatal(err)
	}
	req, _, err := st.AddRequest(ctx, store.Request{Kind: "movie", TMDBID: 1, Title: "Uno"}, []store.Item{{}})
	if err != nil {
		t.Fatal(err)
	}
	g, err := st.AddGrab(ctx, store.Grab{RequestID: req.ID, ReleaseID: "x", InfoHash: strings.ToUpper(hash["Sostituito"]), State: store.GrabReplaced})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetRemovePending(ctx, g.ID, true); err != nil {
		t.Fatal(err)
	}

	// On the disk of now a file of the first is another one.
	other := filepath.Join(cfg.DownloadDir, "Ritirato", "a.mkv")
	if err := os.WriteFile(other, make([]byte, 128<<10), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := st.Adapt(ctx, nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	cfg.SeedRatioMin, cfg.FromCopy = 1, true
	cfg.StateDir = t.TempDir() // the restore puts the state aside
	e = open(t, cfg)
	// What the monitor would do of the replaced one.
	if err := e.Delete(ctx, hash["Sostituito"], true); !errors.Is(err, download.ErrNotOurs) && !errors.Is(err, download.ErrRoleChanged) {
		t.Errorf("the replaced one: %v", err)
	}
	if _, err := e.Get(ctx, hash["Sostituito"]); !errors.Is(err, download.ErrNotOurs) && !errors.Is(err, download.ErrNoTorrent) {
		t.Errorf("the replaced one is still of the requests: %v", err)
	}
	time.Sleep(4 * time.Second) // retireRounds of the sampler, and more
	for _, n := range append(names, "Illeggibile") {
		if !exists(filepath.Join(cfg.DownloadDir, n, "a.mkv")) {
			t.Errorf("%s: its files are gone", n)
		}
	}
	for _, r := range savedRows(t, cfg) {
		if r.Hash == hash["Ritirato"] && r.Role != string(Retiring) || r.Hash == hash["Sostituito"] && r.Role != string(Manual) {
			t.Errorf("%s is %s", r.Hash, r.Role)
		}
	}
}
