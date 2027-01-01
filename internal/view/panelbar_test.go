package view

import (
	"testing"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/store"
)

// The status says in one line what the line under the bar said, with a
// capital letter (R18g, 30 November): a download or a queue its speed and
// time left when known, a blocked one its percentage, any other status with
// a bar the words of the bar; the downloaded one nothing more.
func TestPanelStatusWithTheBar(t *testing.T) {
	t.Parallel()
	h := func(c string) string {
		s := ""
		for range 40 {
			s += c
		}
		return s
	}
	grab := func(c string, st store.GrabState, p float64) store.Grab {
		return store.Grab{InfoHash: h(c), State: st, Progress: p}
	}
	queued := grab("q", store.GrabDownloading, .42)
	queued.Note = requests.QueuedNote
	movie := store.Request{Kind: "movie"}
	show := store.Request{Kind: "tv"}
	sent := []store.Item{{State: store.StateSent}}
	two := []store.Item{{Season: 1, State: store.StateSent}, {Season: 2, State: store.StateSent}}
	torrent := func(c string, speed, eta int64) download.Torrent {
		return download.Torrent{Hash: h(c), DLSpeed: speed, ETA: eta}
	}
	for _, c := range []struct {
		name  string
		req   store.Request
		items []store.Item
		grabs []store.Grab
		live  Live
		want  string
	}{
		{"speed and time", movie, sent, []store.Grab{grab("a", store.GrabDownloading, .42)},
			Live{OK: true, Torrents: []download.Torrent{torrent("a", 3_100_000, 600)}}, "In download 42%, 3,0 MiB/s, tra 10 min"},
		{"speed only", movie, sent, []store.Grab{grab("a", store.GrabDownloading, .42)},
			Live{OK: true, Torrents: []download.Torrent{torrent("a", 800_000, 0)}}, "In download 42%, 781 KiB/s"},
		{"time only", movie, sent, []store.Grab{grab("a", store.GrabDownloading, .42)},
			Live{OK: true, Torrents: []download.Torrent{torrent("a", 0, 7200)}}, "In download 42%, tra 2 h"},
		{"neither", movie, sent, []store.Grab{grab("a", store.GrabDownloading, .42)},
			Live{OK: true, Torrents: []download.Torrent{torrent("a", 0, 0)}}, "In download 42%"},
		{"queued", movie, sent, []store.Grab{queued}, Live{OK: true}, "In coda 42%"},
		{"partly, downloading", show, two, []store.Grab{grab("a", store.GrabImported, 1), grab("b", store.GrabDownloading, .5)},
			Live{OK: true, Torrents: []download.Torrent{torrent("b", 1_500_000, 3600)}}, "Parziale, in download 50%, 1,4 MiB/s, tra 1 h"},
		{"blocked", movie, sent, []store.Grab{grab("a", store.GrabStalled, .3)}, Live{OK: true}, "Bloccata al 30%"},
		{"partly, blocked", show, two, []store.Grab{grab("a", store.GrabImported, 1), grab("b", store.GrabStalled, .3)},
			Live{OK: true}, "Parziale, bloccata al 30%"},
		{"checking", movie, sent, []store.Grab{grab("a", store.GrabDownloading, .42)},
			Live{OK: true, Torrents: []download.Torrent{{Hash: h("a"), Checking: true}}}, "In controllo, 42%"},
		{"a problem, another downloading", show, two, []store.Grab{grab("a", store.GrabImportFailed, 1), grab("b", store.GrabDownloading, .5)},
			Live{OK: true, Torrents: []download.Torrent{torrent("b", 2_000_000, 0)}}, "Import non riuscito, 50%, 1,9 MiB/s"},
		{"downloaded, at 100%", movie, sent, []store.Grab{grab("a", store.GrabDownloading, 1)},
			Live{OK: true, Torrents: []download.Torrent{torrent("a", 0, 0)}}, "Scaricato, in importazione"},
		{"saved data", movie, sent, []store.Grab{grab("a", store.GrabDownloading, .42)}, Live{}, "In download 42% · motore offline"},
		{"nothing downloading", movie, []store.Item{{State: store.StateRequested}}, nil, Live{OK: true}, "In ricerca"},
	} {
		row := Row{Request: c.req, Items: c.items, Grabs: c.grabs, Concluded: true, Imported: requests.AllImported(c.grabs)}
		row.Bar = BarOf(c.grabs, c.live)
		if got := PanelState(PanelIn{Row: row, Live: c.live, SchedulerOn: true, Offline: "motore"}).Text; got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}
