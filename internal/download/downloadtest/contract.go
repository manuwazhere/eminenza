package downloadtest

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/svcerr"
)

// Harness is a Downloader under test, with the ways to look inside it that
// the contract needs.
type Harness struct {
	D download.Downloader
	// Seed puts a torrent in the client, as the app's (ours) or as one the
	// app must never touch.
	Seed func(t download.Torrent, ours bool, files ...download.File)
	// Deletes returns the removals the client was asked to make, in order.
	Deletes func() []Delete
	// Reject makes the client refuse the torrents it is asked to add.
	Reject func()
	// Down makes the client stop answering, for good.
	Down func()
	// FailDelete makes the client fail every removal; nil: it has no way to.
	FailDelete func()
}

// FakeHarness is the harness of a new Fake.
func FakeHarness(*testing.T) Harness {
	f := &Fake{}
	return Harness{
		D:    f,
		Seed: f.Seed,
		Deletes: func() []Delete {
			f.Lock()
			defer f.Unlock()
			return slices.Clone(f.Deletes)
		},
		Reject: func() {
			f.Lock()
			f.AddErr = download.ErrRejected
			f.Unlock()
		},
		Down: func() {
			f.Lock()
			f.Down = true
			f.Unlock()
		},
		FailDelete: func() {
			f.Lock()
			f.DeleteErr = errors.New("boom")
			f.Unlock()
		},
	}
}

// Hashes used by the contract: a hybrid torrent (v1 and v2), listed under
// its v2 hash cut to 40 digits as some versions of qBittorrent do.
const (
	HybridV1 = "9d6d2ac0dd454a2adc6be664fb262d96f2105150"
	HybridV2 = "39055dfbdc40fbf1eb0e3868321410b97f4c92c7dd80e5443b113eee7aeabf61"
)

var (
	ours   = download.Torrent{Hash: strings.Repeat("a", 40), InfoHashV1: strings.Repeat("a", 40), Name: "Ours", ContentPath: "/dl/Ours", Progress: 0.5, State: download.StateActive}
	other  = download.Torrent{Hash: strings.Repeat("b", 40), InfoHashV1: strings.Repeat("b", 40), Name: "Other"}
	hybrid = download.Torrent{Hash: HybridV2[:40], InfoHashV1: HybridV1, InfoHashV2: HybridV2, Name: "Ibrido", State: download.StateActive}
)

const missing = "cccccccccccccccccccccccccccccccccccccccc"

// torrentFile is a .torrent of one file, film.mkv of 10 bytes.
var torrentFile = []byte("d4:infod6:lengthi10e4:name8:film.mkv12:piece lengthi16384e6:pieces20:01234567890123456789ee")

// Run checks the contract of a Downloader. newHarness gives a fresh, empty
// client for every subtest.
//
// A torrent added paused gets no data of its files. A paused magnet may
// still fetch its metadata: the embedded engine does, qBittorrent stopped
// does not.
func Run(t *testing.T, newHarness func(t *testing.T) Harness) {
	ctx := context.Background()

	t.Run("ListOnlyOurs", func(t *testing.T) {
		h := newHarness(t)
		h.Seed(ours, true)
		h.Seed(other, false)
		h.Seed(hybrid, true)
		got, err := h.D.List(ctx)
		if err != nil {
			t.Fatal(err)
		}
		var names []string
		for _, tor := range got {
			names = append(names, tor.Name)
		}
		slices.Sort(names)
		if !slices.Equal(names, []string{"Ibrido", "Ours"}) {
			t.Fatalf("List = %v, want Ibrido and Ours", names)
		}
		for _, tor := range got {
			if tor.Name == "Ibrido" && (tor.InfoHashV1 != HybridV1 || tor.InfoHashV2 != HybridV2) {
				t.Errorf("hybrid listed as %+v, want both hashes", tor)
			}
		}
	})

	t.Run("GetByEveryHash", func(t *testing.T) {
		h := newHarness(t)
		h.Seed(hybrid, true)
		h.Seed(ours, true)
		for name, id := range map[string]string{"v1": HybridV1, "v2": HybridV2, "v2 cut": HybridV2[:40], "upper case": strings.ToUpper(HybridV1)} {
			got, err := h.D.Get(ctx, id)
			if err != nil || got.Name != "Ibrido" || !got.Has(HybridV1, HybridV2) {
				t.Errorf("Get(%s) = %+v, %v", name, got, err)
			}
		}
		got, err := h.D.Get(ctx, ours.Hash)
		if err != nil || got.Name != "Ours" || got.ContentPath != "/dl/Ours" || got.Progress != 0.5 {
			t.Errorf("Get(ours) = %+v, %v", got, err)
		}
	})

	t.Run("OthersAndMissingRefused", func(t *testing.T) {
		h := newHarness(t)
		h.Seed(ours, true)
		h.Seed(other, false)
		if _, err := h.D.Get(ctx, other.Hash); !errors.Is(err, download.ErrNotOurs) {
			t.Errorf("Get(other) err = %v, want ErrNotOurs", err)
		}
		if _, err := h.D.Files(ctx, other.Hash); !errors.Is(err, download.ErrNotOurs) {
			t.Errorf("Files(other) err = %v, want ErrNotOurs", err)
		}
		if err := h.D.Delete(ctx, other.Hash, true); !errors.Is(err, download.ErrNotOurs) {
			t.Errorf("Delete(other) err = %v, want ErrNotOurs", err)
		}
		if _, err := h.D.Get(ctx, missing); !errors.Is(err, download.ErrNoTorrent) {
			t.Errorf("Get(missing) err = %v, want ErrNoTorrent", err)
		}
		if _, err := h.D.Files(ctx, missing); !errors.Is(err, download.ErrNoTorrent) {
			t.Errorf("Files(missing) err = %v, want ErrNoTorrent", err)
		}
		if err := h.D.Delete(ctx, missing, true); !errors.Is(err, download.ErrNoTorrent) {
			t.Errorf("Delete(missing) err = %v, want ErrNoTorrent", err)
		}
		for _, bad := range []string{"all", ours.Hash + "|" + other.Hash, "", "zz", strings.Repeat("z", 40)} {
			if err := h.D.Delete(ctx, bad, false); err == nil {
				t.Errorf("Delete(%q) succeeded, want an error", bad)
			}
			if _, err := h.D.Get(ctx, bad); err == nil {
				t.Errorf("Get(%q) succeeded, want an error", bad)
			}
		}
		if d := h.Deletes(); len(d) != 0 {
			t.Errorf("removals made for refused torrents: %v", d)
		}
		if got, err := h.D.Get(ctx, ours.Hash); err != nil || got.Name != "Ours" {
			t.Errorf("Get(ours) after the refusals = %+v, %v", got, err)
		}
	})

	t.Run("Delete", func(t *testing.T) {
		h := newHarness(t)
		h.Seed(ours, true)
		h.Seed(hybrid, true)
		if err := h.D.Delete(ctx, ours.Hash, true); err != nil {
			t.Fatal(err)
		}
		// By its v1 hash: removed under the hash it is listed by.
		if err := h.D.Delete(ctx, HybridV1, false); err != nil {
			t.Fatal(err)
		}
		want := []Delete{{Hash: ours.Hash, Files: true}, {Hash: HybridV2[:40], Files: false}}
		if got := h.Deletes(); !slices.Equal(got, want) {
			t.Errorf("removals = %v, want %v", got, want)
		}
		if _, err := h.D.Get(ctx, ours.Hash); !errors.Is(err, download.ErrNoTorrent) {
			t.Errorf("Get after Delete err = %v, want ErrNoTorrent", err)
		}
	})

	// A removal that fails is an error, not a torrent gone: it is there as
	// before, and nothing says it was removed.
	t.Run("DeleteFails", func(t *testing.T) {
		h := newHarness(t)
		if h.FailDelete == nil {
			t.Skip("this client has no way to fail a removal")
		}
		h.Seed(ours, true)
		h.FailDelete()
		err := h.D.Delete(ctx, ours.Hash, true)
		if err == nil || errors.Is(err, download.ErrNoTorrent) || errors.Is(err, download.ErrNotOurs) {
			t.Errorf("Delete err = %v, want a failure of the client", err)
		}
		if d := h.Deletes(); len(d) != 0 {
			t.Errorf("removals = %v, want none", d)
		}
		if got, err := h.D.Get(ctx, ours.Hash); err != nil || got.Name != "Ours" {
			t.Errorf("Get after the failure = %+v, %v; want the torrent as it was", got, err)
		}
	})

	t.Run("Files", func(t *testing.T) {
		h := newHarness(t)
		h.Seed(ours, true,
			download.File{Name: "Ours/ours.mkv", Size: 10, Progress: 1, Wanted: true},
			download.File{Name: "Ours/sample.mkv", Size: 2, Progress: 0, Wanted: false})
		got, err := h.D.Files(ctx, ours.Hash)
		if err != nil {
			t.Fatal(err)
		}
		want := []download.File{
			{Name: "Ours/ours.mkv", Size: 10, Progress: 1, Wanted: true},
			{Name: "Ours/sample.mkv", Size: 2, Progress: 0, Wanted: false},
		}
		if !slices.Equal(got, want) {
			t.Errorf("Files = %+v, want %+v", got, want)
		}
	})

	t.Run("AddMagnet", func(t *testing.T) {
		h := newHarness(t)
		magnet := "magnet:?xt=urn:btih:" + strings.Repeat("d", 40) + "&dn=Magnet"
		if err := h.D.Add(ctx, download.AddOptions{URLs: []string{magnet}}); err != nil {
			t.Fatal(err)
		}
		got, err := h.D.Get(ctx, strings.Repeat("d", 40))
		if err != nil || !got.Has(strings.Repeat("d", 40)) {
			t.Fatalf("Get(added magnet) = %+v, %v", got, err)
		}
		list, err := h.D.List(ctx)
		if err != nil || len(list) != 1 || !list[0].Has(strings.Repeat("d", 40)) {
			t.Errorf("List after Add = %+v, %v", list, err)
		}
	})

	t.Run("AddTorrentFilePaused", func(t *testing.T) {
		h := newHarness(t)
		hs, err := indexer.TorrentHashes(torrentFile)
		if err != nil {
			t.Fatal(err)
		}
		if err := h.D.Add(ctx, download.AddOptions{Files: []download.TorrentFile{{Name: "film.torrent", Data: torrentFile}}, Paused: true}); err != nil {
			t.Fatal(err)
		}
		got, err := h.D.Get(ctx, hs.V1)
		if err != nil || !got.Has(hs.V1) {
			t.Fatalf("Get(added file) = %+v, %v", got, err)
		}
		if got.State != download.StatePaused {
			t.Errorf("added paused, state = %v (%s)", got.State, got.Detail)
		}
	})

	t.Run("AddInvalid", func(t *testing.T) {
		h := newHarness(t)
		for name, opts := range map[string]download.AddOptions{
			"nothing":      {},
			"newline":      {URLs: []string{"magnet:?xt=urn:btih:" + strings.Repeat("d", 40) + "\nx"}},
			"blank url":    {URLs: []string{"  "}},
			"empty file":   {Files: []download.TorrentFile{{Name: "x.torrent"}}},
			"bad with ok":  {URLs: []string{"magnet:?xt=urn:btih:" + strings.Repeat("e", 40), "\r"}},
			"empty in two": {Files: []download.TorrentFile{{Name: "a", Data: torrentFile}, {Name: "b"}}},
		} {
			if err := h.D.Add(ctx, opts); err == nil {
				t.Errorf("Add(%s) succeeded, want an error", name)
			}
		}
		if list, err := h.D.List(ctx); err != nil || len(list) != 0 {
			t.Errorf("List after refused adds = %+v, %v", list, err)
		}
	})

	t.Run("AddRejected", func(t *testing.T) {
		h := newHarness(t)
		h.Reject()
		err := h.D.Add(ctx, download.AddOptions{URLs: []string{"magnet:?xt=urn:btih:" + strings.Repeat("d", 40)}})
		if !errors.Is(err, download.ErrRejected) {
			t.Errorf("Add err = %v, want ErrRejected", err)
		}
	})

	// (a) Right after an add without pause a torrent is active, stalled or
	// still fetching its metadata: never paused, failed or being checked.
	// Meta is allowed for a .torrent too: qBittorrent shows metaDL for a
	// moment even when it has the metadata.
	t.Run("AddStateNotPaused", func(t *testing.T) {
		h := newHarness(t)
		hs, err := indexer.TorrentHashes(torrentFile)
		if err != nil {
			t.Fatal(err)
		}
		magnet := "magnet:?xt=urn:btih:" + strings.Repeat("d", 40) + "&dn=Magnet"
		if err := h.D.Add(ctx, download.AddOptions{URLs: []string{magnet}, Files: []download.TorrentFile{{Name: "film.torrent", Data: torrentFile}}}); err != nil {
			t.Fatal(err)
		}
		for _, id := range []string{strings.Repeat("d", 40), hs.V1} {
			got, err := h.D.Get(ctx, id)
			if err != nil {
				t.Fatalf("Get(%s): %v", id, err)
			}
			switch got.State {
			case download.StateActive, download.StateStalled, download.StateMeta:
			default:
				t.Errorf("Get(%s) right after Add: state %v (%s), want active, stalled or meta", id, got.State, got.Detail)
			}
		}
	})

	// (b) A torrent that is there already is refused with ErrRejected; the
	// torrent there is left as it was, the app's or not. qBittorrent 4.x
	// answers "Fails." with 200, 5.2.3 409 Conflict (checked on 3 November
	// 2026): the adapter is tested against a fake of each.
	t.Run("AddDuplicateRejected", func(t *testing.T) {
		h := newHarness(t)
		hs, err := indexer.TorrentHashes(torrentFile)
		if err != nil {
			t.Fatal(err)
		}
		mine := download.Torrent{Hash: hs.V1, InfoHashV1: hs.V1, Name: "film.mkv", ContentPath: "/dl/film.mkv", Progress: 0.5, State: download.StateStalled}
		h.Seed(mine, true, download.File{Name: "film.mkv", Size: 10, Progress: 0.5, Wanted: true})
		notMine := strings.Repeat("e", 40)
		h.Seed(download.Torrent{Hash: notMine, InfoHashV1: notMine, Name: "Other"}, false)
		before, err := h.D.Get(ctx, hs.V1)
		if err != nil {
			t.Fatal(err)
		}
		if err := h.D.Add(ctx, download.AddOptions{Files: []download.TorrentFile{{Name: "film.torrent", Data: torrentFile}}, Paused: true}); !errors.Is(err, download.ErrRejected) {
			t.Errorf("Add(duplicate .torrent) err = %v, want ErrRejected", err)
		}
		if err := h.D.Add(ctx, download.AddOptions{URLs: []string{"magnet:?xt=urn:btih:" + notMine}}); !errors.Is(err, download.ErrRejected) {
			t.Errorf("Add(magnet of a torrent not ours) err = %v, want ErrRejected", err)
		}
		after, err := h.D.Get(ctx, hs.V1)
		if err != nil || after != before {
			t.Errorf("after the duplicate: %+v, %v; want %+v", after, err, before)
		}
		if files, err := h.D.Files(ctx, hs.V1); err != nil || len(files) != 1 || files[0].Progress != 0.5 {
			t.Errorf("files after the duplicate = %+v, %v", files, err)
		}
		if list, err := h.D.List(ctx); err != nil || len(list) != 1 {
			t.Errorf("List after the duplicates = %+v, %v; want only the first", list, err)
		}
		if _, err := h.D.Get(ctx, notMine); !errors.Is(err, download.ErrNotOurs) {
			t.Errorf("Get(not ours) after the duplicate err = %v, want ErrNotOurs", err)
		}
	})

	// (c) A downloader that does not answer says so with a service error
	// (svcerr, Unreachable), never with ErrNoTorrent or ErrNotOurs: the
	// monitor must not take it for a torrent gone, nor the scheduler for a
	// search made.
	t.Run("DownIsUnreachable", func(t *testing.T) {
		h := newHarness(t)
		h.Seed(ours, true)
		h.Down()
		check := func(op string, err error) {
			t.Helper()
			var se *svcerr.Error
			if !errors.As(err, &se) || se.Kind != svcerr.Unreachable {
				t.Errorf("%s with the downloader down: err = %v, want an Unreachable service error", op, err)
			}
			if errors.Is(err, download.ErrNoTorrent) || errors.Is(err, download.ErrNotOurs) {
				t.Errorf("%s with the downloader down: err = %v, must not say the torrent is missing or not ours", op, err)
			}
		}
		check("Add", h.D.Add(ctx, download.AddOptions{URLs: []string{"magnet:?xt=urn:btih:" + strings.Repeat("d", 40)}}))
		_, err := h.D.List(ctx)
		check("List", err)
		_, err = h.D.Get(ctx, ours.Hash)
		check("Get", err)
		_, err = h.D.Files(ctx, ours.Hash)
		check("Files", err)
		check("Delete", h.D.Delete(ctx, ours.Hash, true))
		if d := h.Deletes(); len(d) != 0 {
			t.Errorf("removals made with the downloader down: %v", d)
		}
	})

	// A read whose context is over is an error that says so, never an empty
	// answer nor a torrent gone.
	t.Run("ReadsKeepToTheContext", func(t *testing.T) {
		h := newHarness(t)
		h.Seed(ours, true)
		ctx, cancel := context.WithCancel(ctx)
		cancel()
		check := func(op string, err error) {
			t.Helper()
			if !errors.Is(err, context.Canceled) || errors.Is(err, download.ErrNoTorrent) || errors.Is(err, download.ErrNotOurs) {
				t.Errorf("%s with its context over: err = %v, want context.Canceled", op, err)
			}
		}
		_, err := h.D.List(ctx)
		check("List", err)
		_, err = h.D.Get(ctx, ours.Hash)
		check("Get", err)
		_, err = h.D.Files(ctx, ours.Hash)
		check("Files", err)
	})

	// (d) A hybrid torrent added from its .torrent is found by its v1 hash,
	// its v2 hash and the v2 hash cut to 40 digits; the hash it is listed
	// under is the downloader's choice, and Delete removes it under that one.
	t.Run("AddHybrid", func(t *testing.T) {
		h := newHarness(t)
		data, err := HybridTorrent("ibrido.mkv", []byte("contenuto di prova"))
		if err != nil {
			t.Fatal(err)
		}
		hs, err := indexer.TorrentHashes(data)
		if err != nil || hs.V1 == "" || len(hs.V2) != 64 {
			t.Fatalf("hybrid torrent hashes = %+v, %v", hs, err)
		}
		if err := h.D.Add(ctx, download.AddOptions{Files: []download.TorrentFile{{Name: "ibrido.torrent", Data: data}}, Paused: true}); err != nil {
			t.Fatal(err)
		}
		for name, id := range map[string]string{"v1": hs.V1, "v2": hs.V2, "v2 cut": hs.V2Short()} {
			got, err := h.D.Get(ctx, id)
			if err != nil || !got.Has(hs.V1) || !got.Has(hs.V2) {
				t.Errorf("Get(%s) = %+v, %v; want the hybrid with both hashes", name, got, err)
			}
		}
		list, err := h.D.List(ctx)
		if err != nil || len(list) != 1 {
			t.Fatalf("List = %+v, %v", list, err)
		}
		if err := h.D.Delete(ctx, hs.V1, false); err != nil {
			t.Fatal(err)
		}
		if got, want := h.Deletes(), []Delete{{Hash: list[0].Hash}}; !slices.Equal(got, want) {
			t.Errorf("removals = %v, want %v (the hash it is listed under)", got, want)
		}
		if _, err := h.D.Get(ctx, hs.V2); !errors.Is(err, download.ErrNoTorrent) {
			t.Errorf("Get(v2) after Delete err = %v, want ErrNoTorrent", err)
		}
	})

	// Settling only with data to check or move: a torrent whose data are
	// nowhere (nothing completed, no file) is not settling, even while the
	// downloader queues its first check. Settling at 100% stops the import.
	t.Run("SettlingOnlyWithData", func(t *testing.T) {
		h := newHarness(t)
		if err := h.D.Add(ctx, download.AddOptions{Files: []download.TorrentFile{{Name: "film.torrent", Data: torrentFile}}}); err != nil {
			t.Fatal(err)
		}
		hs, err := indexer.TorrentHashes(torrentFile)
		if err != nil {
			t.Fatal(err)
		}
		for range 10 {
			got, err := h.D.Get(ctx, hs.V1)
			if err != nil {
				t.Fatal(err)
			}
			if got.State == download.StateSettling && got.Progress == 0 {
				t.Fatalf("nothing on the disk, state %v (%s), want not settling", got.State, got.Detail)
			}
		}
	})
}
