package qbt

import (
	"context"
	"io"
	"mime/multipart"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/download/downloadtest"
	"github.com/manuwazhere/eminenza/internal/indexer"
)

// create lists the torrents of an accepted add, in the category of the
// form, as qBittorrent does. It lists nothing and returns false when one of
// them is there already, in any category: qBittorrent 4.x answers "Fails.",
// 5.2.3 409 Conflict (checked on 3 November 2026). Under the fake's lock.
func (f *fakeQBT) create(form map[string]string, files []*multipart.FileHeader) bool {
	state := "metaDL"
	if form["stopped"] == "true" {
		state = "stoppedDL"
	}
	var adds []Torrent
	add := func(h indexer.Hashes, name string) {
		hash := h.V1
		if hash == "" {
			hash = h.V2Short()
		}
		adds = append(adds, Torrent{Hash: hash, InfoHashV1: h.V1, InfoHashV2: h.V2, Name: name, Category: form["category"], State: state, Availability: -1})
	}
	for _, u := range strings.Split(form["urls"], "\n") {
		if h, err := indexer.MagnetHashes(u); err == nil {
			add(h, indexer.MagnetName(u))
		}
	}
	for _, fh := range files {
		fd, err := fh.Open()
		if err != nil {
			f.t.Fatal(err)
		}
		data, _ := io.ReadAll(fd)
		fd.Close()
		if h, err := indexer.TorrentHashes(data); err == nil {
			add(h, fh.Filename)
		}
	}
	for i, a := range adds {
		for _, there := range append(slices.Clone(f.torrents), adds[:i]...) {
			if there.Neutral().Has(a.Neutral().IDs()...) {
				return false
			}
		}
	}
	f.torrents = append(f.torrents, adds...)
	return true
}

// rawState is a qBittorrent state for a neutral one, for seeding the fake.
func rawState(s download.State) string {
	switch s {
	case download.StateMeta:
		return "metaDL"
	case download.StateStalled:
		return "stalledDL"
	case download.StatePaused:
		return "stoppedDL"
	case download.StateSettling:
		return "checkingDL"
	case download.StateError:
		return "error"
	case download.StateQueued:
		return "queuedDL"
	}
	return "downloading"
}

func harness(t *testing.T) downloadtest.Harness { return harnessOf(t, false) }

// harnessV5 is the harness of a fake qBittorrent answering as 5.2.3.
func harnessV5(t *testing.T) downloadtest.Harness { return harnessOf(t, true) }

func harnessOf(t *testing.T, v5 bool) downloadtest.Harness {
	f, srv := newFake(t)
	f.createOnAdd, f.removeOnDelete, f.v5 = true, true, v5
	f.files = map[string][]File{}
	d := NewDownloader(newClient(t, srv, "", "", ""))
	return downloadtest.Harness{
		D: d,
		Seed: func(tor download.Torrent, ours bool, files ...download.File) {
			f.mu.Lock()
			defer f.mu.Unlock()
			cat := "movies"
			if ours {
				cat = "eminenza"
			}
			f.torrents = append(f.torrents, Torrent{
				Hash: tor.Hash, InfoHashV1: tor.InfoHashV1, InfoHashV2: tor.InfoHashV2, Name: tor.Name, Category: cat,
				State: rawState(tor.State), Progress: tor.Progress, ContentPath: tor.ContentPath, Availability: tor.Availability,
			})
			for _, fl := range files {
				prio := 0
				if fl.Wanted {
					prio = 1
				}
				f.files[tor.Hash] = append(f.files[tor.Hash], File{Name: fl.Name, Size: fl.Size, Progress: fl.Progress, Priority: prio})
			}
		},
		Deletes: func() []downloadtest.Delete {
			f.mu.Lock()
			defer f.mu.Unlock()
			var out []downloadtest.Delete
			for _, form := range f.deleteForms {
				out = append(out, downloadtest.Delete{Hash: form["hashes"], Files: form["deleteFiles"] == "true"})
			}
			return out
		},
		Reject: func() {
			f.mu.Lock()
			f.addResponse, f.conflict = "Fails.", true
			f.mu.Unlock()
		},
		Down: srv.Close,
		FailDelete: func() {
			f.mu.Lock()
			f.failDelete = true
			f.mu.Unlock()
		},
	}
}

func TestDownloaderKeepsTheContract(t *testing.T) {
	downloadtest.Run(t, harness)
}

// The same contract against a qBittorrent answering torrents/add as 5.2.3
// does (200 with JSON, 409 Conflict for a torrent already there).
func TestDownloaderKeepsTheContractV5(t *testing.T) {
	downloadtest.Run(t, harnessV5)
}

// Every qBittorrent state the monitor decided on before the Downloader
// interface maps to the neutral state that keeps its decisions, and the
// qBittorrent word stays in Detail.
func TestNeutralState(t *testing.T) {
	for raw, want := range map[string]download.State{
		"stalledDL":          download.StateStalled,
		"metaDL":             download.StateMeta,
		"forcedMetaDL":       download.StateMeta,
		"stoppedDL":          download.StatePaused,
		"pausedDL":           download.StatePaused,
		"stoppedUP":          download.StatePaused,
		"pausedUP":           download.StatePaused,
		"moving":             download.StateSettling,
		"checkingUP":         download.StateSettling,
		"checkingDL":         download.StateSettling,
		"checkingResumeData": download.StateSettling,
		"queuedForChecking":  download.StateSettling,
		"allocating":         download.StateSettling,
		"error":              download.StateError,
		"missingFiles":       download.StateError,
		"downloading":        download.StateActive,
		"forcedDL":           download.StateActive,
		"queuedDL":           download.StateQueued,
		"uploading":          download.StateActive,
		"stalledUP":          download.StateActive,
		"forcedUP":           download.StateActive,
		"queuedUP":           download.StateActive,
		"unknown":            download.StateActive,
		"":                   download.StateActive,
	} {
		got := Torrent{State: raw}.Neutral()
		if got.State != want || got.Detail != raw {
			t.Errorf("%q: state %v, detail %q; want %v", raw, got.State, got.Detail, want)
		}
	}
}

func TestNeutralTorrent(t *testing.T) {
	in := Torrent{
		Hash: "h", InfoHashV1: "v1", InfoHashV2: "v2", Name: "n", Category: "eminenza", State: "downloading",
		Progress: 0.25, Size: 100, DLSpeed: 7, ETA: 60, SavePath: "/downloads", ContentPath: "/downloads/n",
		LastActivity: 1700000000, Availability: 0.5, NumSeeds: 3, AddedOn: 1699990000, CompletionOn: 1699999000,
	}
	want := download.Torrent{
		Hash: "h", InfoHashV1: "v1", InfoHashV2: "v2", Name: "n", State: download.StateActive, Detail: "downloading",
		Progress: 0.25, Size: 100, DLSpeed: 7, ETA: 60, SavePath: "/downloads", ContentPath: "/downloads/n",
		LastActivity: 1700000000, Availability: 0.5, NumSeeds: 3, AddedAt: time.Unix(1699990000, 0), CompletedAt: time.Unix(1699999000, 0),
	}
	if got := in.Neutral(); got != want {
		t.Errorf("Neutral = %+v\nwant      %+v", got, want)
	}
	// Not complete yet: qBittorrent says -1 (or 0 in old versions); no date
	// is zero.
	for _, on := range []int64{-1, 0} {
		if got := (Torrent{AddedOn: on, CompletionOn: on}).Neutral(); !got.AddedAt.IsZero() || !got.CompletedAt.IsZero() {
			t.Errorf("added_on and completion_on %d -> %v, %v; want zero", on, got.AddedAt, got.CompletedAt)
		}
	}
	// qBittorrent says 8640000 when it cannot tell the time left.
	for eta, want := range map[int64]int64{noETA: 0, noETA + 1: 0, noETA - 1: noETA - 1, 0: 0, -1: -1} {
		if got := (Torrent{ETA: eta}).Neutral().ETA; got != want {
			t.Errorf("ETA %d -> %d, want %d", eta, got, want)
		}
	}
}

func TestDownloaderPrepareAndFiles(t *testing.T) {
	f, srv := newFake(t)
	d := NewDownloader(newClient(t, srv, "", "", "/downloads"))
	ctx := context.Background()
	if err := d.Prepare(ctx); err != nil {
		t.Fatal(err)
	}
	if c, ok := f.categories["eminenza"]; !ok || c.SavePath != "/downloads" {
		t.Errorf("categories after Prepare = %+v", f.categories)
	}
	hash := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	f.torrents = []Torrent{{Hash: hash, Category: "eminenza"}}
	f.files = map[string][]File{hash: {{Name: "a/x.mkv", Size: 5, Progress: 1, Priority: 1}, {Name: "a/s.mkv", Size: 1, Priority: 0}, {Name: "a/h.mkv", Size: 2, Priority: 7}}}
	got, err := d.Files(ctx, hash)
	want := []download.File{{Name: "a/x.mkv", Size: 5, Progress: 1, Wanted: true}, {Name: "a/s.mkv", Size: 1}, {Name: "a/h.mkv", Size: 2, Wanted: true}}
	if err != nil || !slices.Equal(got, want) {
		t.Errorf("Files = %+v, %v; want %+v", got, err, want)
	}
	if d.Client() == nil || d.Client().Category() != "eminenza" {
		t.Error("Client() does not give the client")
	}
	if d.SaveRoot() != "/downloads" {
		t.Errorf("SaveRoot = %q, want QBT_SAVE_PATH", d.SaveRoot())
	}
	if r := NewDownloader(newClient(t, srv, "", "", "")).SaveRoot(); r != "" {
		t.Errorf("SaveRoot without QBT_SAVE_PATH = %q, want empty", r)
	}
}

// The downloader of qBittorrent says what it is for the texts and the logs.
func TestDownloaderSaysWhatItIs(t *testing.T) {
	d := NewDownloader(nil)
	if got := download.Label(d); got != "qBittorrent" {
		t.Errorf("Label = %q", got)
	}
	if got := download.Kind(d); got != "qbittorrent" {
		t.Errorf("Kind = %q", got)
	}
	if got := download.Elsewhere(d); got != "in un'altra categoria di qBittorrent" {
		t.Errorf("Elsewhere = %q", got)
	}
}
