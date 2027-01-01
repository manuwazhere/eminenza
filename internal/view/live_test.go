package view

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/store"
)

type fakeLister struct {
	calls int
	err   error
}

func (f *fakeLister) List(context.Context) ([]download.Torrent, error) {
	f.calls++
	return []download.Torrent{{Hash: "a"}}, f.err
}

func TestLiveCacheSharesOneReading(t *testing.T) {
	now := time.Date(2026, 10, 29, 12, 0, 0, 0, time.UTC)
	l := &fakeLister{}
	c := &LiveCache{Source: l, TTL: 5 * time.Second, Now: func() time.Time { return now }}

	for i := 0; i < 3; i++ {
		if lv := c.Get(context.Background()); !lv.OK {
			t.Fatal("reading not ok")
		}
	}
	if l.calls != 1 {
		t.Fatalf("calls = %d, want 1 within the ttl", l.calls)
	}
	now = now.Add(6 * time.Second)
	c.Get(context.Background())
	if l.calls != 2 {
		t.Fatalf("calls = %d, want a new reading after the ttl", l.calls)
	}
}

// A qBittorrent that does not answer is not asked again by every page, but
// it is asked again soon.
func TestLiveCacheFailureIsSharedBriefly(t *testing.T) {
	now := time.Date(2026, 10, 29, 12, 0, 0, 0, time.UTC)
	l := &fakeLister{err: errors.New("down")}
	c := &LiveCache{Source: l, TTL: 10 * time.Second, Now: func() time.Time { return now }}

	if lv := c.Get(context.Background()); lv.OK {
		t.Fatal("reading ok with a failing source")
	}
	c.Get(context.Background())
	if l.calls != 1 {
		t.Fatalf("calls = %d, want the failure shared", l.calls)
	}
	now = now.Add(3 * time.Second)
	c.Get(context.Background())
	if l.calls != 2 {
		t.Fatalf("calls = %d, want a retry after 2 s even within the ttl", l.calls)
	}
}

func TestDownloading(t *testing.T) {
	t.Parallel()
	h := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	pending := []store.Grab{{InfoHash: h, State: store.GrabDownloading}}
	active := []download.Torrent{{Hash: h, State: download.StateActive, Progress: .5}}
	for _, c := range []struct {
		name  string
		live  Live
		grabs []store.Grab
		want  bool
	}{
		{"active", Live{OK: true, Torrents: active}, pending, true},
		{"reading failed", Live{Torrents: active}, pending, false},
		{"imported", Live{OK: true, Torrents: active}, []store.Grab{{InfoHash: h, State: store.GrabImported}}, false},
		{"not in the list", Live{OK: true}, pending, false},
		{"metadata", Live{OK: true, Torrents: []download.Torrent{{Hash: h, State: download.StateMeta}}}, pending, false},
		{"complete", Live{OK: true, Torrents: []download.Torrent{{Hash: h, State: download.StateActive, Progress: 1}}}, pending, false},
		{"queued", Live{OK: true, Torrents: []download.Torrent{{Hash: h, State: download.StateQueued, Progress: .5}}}, pending, false},
	} {
		if got := c.live.Downloading(c.grabs); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}

func TestDataNoteHasNoSeconds(t *testing.T) {
	at := time.Date(2026, 11, 9, 18, 41, 7, 0, time.Local)
	lv := Live{OK: true, At: at, Source: "qBittorrent", Now: func() time.Time { return at.Add(time.Second) }}
	grabs := []store.Grab{{State: store.GrabDownloading}}
	if got := lv.DataNote(grabs); got != "letto da qBittorrent alle 18:41" {
		t.Errorf("DataNote = %q, want the time without the seconds", got)
	}
}

// A download waiting in the queue is shown «in coda» from the reading of
// the downloader, before the monitor saw it; out of the queue the note goes.
// The summary says «in coda» only when every download in progress waits.
func TestQueuedShownInTheQueue(t *testing.T) {
	t.Parallel()
	h, k := strings.Repeat("a", 40), strings.Repeat("b", 40)
	grabs := []store.Grab{{InfoHash: h, State: store.GrabDownloading}, {InfoHash: k, State: store.GrabDownloading, Note: requests.QueuedNote}}
	lv := Live{OK: true, Torrents: []download.Torrent{
		{Hash: h, State: download.StateQueued, Progress: .2},
		{Hash: k, State: download.StateActive, Progress: .4},
	}}
	out := lv.Overlay(grabs)
	if out[0].Note != requests.QueuedNote || out[1].Note != "" {
		t.Errorf("notes = %q, %q; want %q, none", out[0].Note, out[1].Note, requests.QueuedNote)
	}
	if text, _ := DownloadSummary(out); text != "download 30%" {
		t.Errorf("summary with one queued and one downloading = %q", text)
	}
	if text, _ := DownloadSummary(out[:1]); text != "download in coda (20%)" {
		t.Errorf("summary with the queued one only = %q, want «download in coda (20%%)»", text)
	}
}

// A torrent at 100% being checked, paused or queued (the engine after a stop
// that was not clean, or «Ricontrolla»), is not shown «scaricato», even if
// the monitor saw it complete before: whether it is complete is not known
// yet. At the end of the check it is.
func TestOverlayNotCompletedWhileChecked(t *testing.T) {
	t.Parallel()
	h := strings.Repeat("a", 40)
	for _, state := range []download.State{download.StatePaused, download.StateQueued} {
		for _, before := range []store.GrabState{store.GrabDownloading, store.GrabCompleted} {
			grabs := []store.Grab{{InfoHash: h, State: before}}
			lv := Live{OK: true, Torrents: []download.Torrent{{Hash: h, State: state, Progress: 1, Checking: true}}}
			if out := lv.Overlay(grabs); out[0].State != store.GrabDownloading {
				t.Errorf("%s, %s before: state while checked = %v, want downloading", state, before, out[0].State)
			}
			lv.Torrents[0].Checking = false
			if out := lv.Overlay(grabs); out[0].State != store.GrabCompleted {
				t.Errorf("%s, %s before: state after the check = %v, want completed", state, before, out[0].State)
			}
		}
	}
}

// The notes of the live reading name the downloader that was read, with
// qBittorrent and with the integrated engine.
func TestLiveNotesNameTheDownloader(t *testing.T) {
	at := time.Date(2026, 11, 27, 18, 41, 7, 0, time.Local)
	clock := func() time.Time { return at.Add(time.Second) }
	pending := []store.Grab{{State: store.GrabDownloading, CheckedAt: at.Add(-14 * time.Minute)}}
	for _, c := range []struct {
		source                      string
		read, readNote, saved, note string
	}{
		{"qBittorrent", "Download letti da qBittorrent alle 18:41", "letto da qBittorrent alle 18:41",
			"qBittorrent non risponde: i download sono quelli dell'ultimo controllo del monitor.",
			"dato salvato delle 18:27, qBittorrent non risponde"},
		{"il motore integrato", "Download letti dal motore integrato alle 18:41", "letto dal motore integrato alle 18:41",
			"Il motore integrato non risponde: i download sono quelli dell'ultimo controllo del monitor.",
			"dato salvato delle 18:27, il motore integrato non risponde"},
	} {
		ok := Live{OK: true, At: at, Source: c.source, Now: clock}
		if got := ok.ReadSentence(clock()); got != c.read {
			t.Errorf("%s: ReadSentence = %q, want %q", c.source, got, c.read)
		}
		if got := ok.ReadNote(clock()); got != c.readNote {
			t.Errorf("%s: ReadNote = %q, want %q", c.source, got, c.readNote)
		}
		if got := ok.DataNote(pending); got != c.readNote {
			t.Errorf("%s: DataNote = %q, want %q", c.source, got, c.readNote)
		}
		down := Live{Source: c.source, Now: clock}
		if got := down.SavedSentence(); got != c.saved {
			t.Errorf("%s: SavedSentence = %q, want %q", c.source, got, c.saved)
		}
		if got := down.DataNote(pending); got != c.note {
			t.Errorf("%s: DataNote = %q, want %q", c.source, got, c.note)
		}
	}
}

// Read takes the name of the downloader from the one it reads.
func TestReadTakesTheNameOfTheDownloader(t *testing.T) {
	t.Parallel()
	if got := Read(context.Background(), &namedLister{}, time.Now).Source; got != "il motore integrato" {
		t.Errorf("Source = %q", got)
	}
	if got := Read(context.Background(), &namedLister{err: errors.New("down")}, time.Now).Source; got != "il motore integrato" {
		t.Errorf("Source when it does not answer = %q", got)
	}
}

type namedLister struct{ err error }

func (n *namedLister) List(context.Context) ([]download.Torrent, error) { return nil, n.err }
func (n *namedLister) Label() string                                    { return "il motore integrato" }
func (n *namedLister) Kind() string                                     { return "embedded" }
func (n *namedLister) Elsewhere() string                                { return "fra i torrent aggiunti a mano del motore integrato" }

// A held pack (D42) whose torrent is at 100% stays held for the page, and
// so does a partial one: the table of the seasons then counts neither as in
// download (Overlay is what the page of a request feeds it).
func TestOverlayLeavesAHeldAndAPartialPackAlone(t *testing.T) {
	t.Parallel()
	h := strings.Repeat("a", 40)
	for _, state := range []store.GrabState{store.GrabHeld, store.GrabPartial} {
		grabs := []store.Grab{{InfoHash: h, Season: 1, Title: "Show.S01.ITA.1080p", State: state}}
		lv := Live{OK: true, Torrents: []download.Torrent{{Hash: h, State: download.StateActive, Progress: 1}}}
		out := lv.Overlay(grabs)
		if out[0].State != state {
			t.Errorf("%s: state after the overlay = %s", state, out[0].State)
		}
		rows := SeasonRows(episodes(1, 8), []store.Item{{Season: 1, State: store.StateChosen}}, nil, out)
		if len(rows) != 1 || rows[0].Download != 0 || rows[0].PackDownload {
			t.Errorf("%s: rows = %+v, want no episode in download", state, rows)
		}
	}
}
