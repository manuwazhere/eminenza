package view

import (
	"slices"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/download"
)

// The tabs of the panel of a torrent, in words.
func TestDownloadDetailTabs(t *testing.T) {
	rome := inRome(t)
	now := time.Date(2026, 11, 15, 18, 30, 0, 0, rome)
	in := DownloadDetailInput{
		Item: DownloadItem{T: download.Torrent{Hash: "aa", InfoHashV2: "bb", Name: "Film", Size: 4e9, Downloaded: 4e9, Uploaded: 1_700_000_000, Ratio: .425,
			Progress: .5, State: download.StateActive, Availability: 1.234, Role: download.RoleManaged, ContentPath: "/dl/Film",
			AddedAt: now.Add(-time.Hour)}, RequestID: 7, RequestTitle: "Il nome della rosa (1986)"},
		Files:     []download.File{{Name: "Film/film.mkv", Size: 3_990_000_000, Progress: .4999, Wanted: true}, {Name: "Film/extra.nfo", Size: 900, Progress: 0}},
		Peers:     []PeerInput{{Addr: "192.0.2.1:6881", Source: "Tr"}, {Addr: "192.0.2.2:6881", Source: "I"}, {Addr: "192.0.2.3:6881", Source: "Z"}},
		BadPieces: 1, Banned: 2, FromPeers: 3e9, FromWebSrc: 1e9,
		Trackers: []download.Tracker{{URL: "udp://a:1", State: download.TrackerUnresolved}, {URL: "http://b/announce"}},
		Pieces:   []PieceRun{{State: PieceDone, Length: 2}, {State: PieceMissing, Length: 2}},
		MinRatio: 1, MaxRatio: 3, Now: now,
	}
	d := BuildDownloadDetail(in)
	want := []KV{{"Stato", "in download"}, {"Ruolo", "di una richiesta"}, {"Richiesta", "Il nome della rosa (1986)"}, {"Dimensione", "3,72 GiB"},
		{"Scaricati", "3,72 GiB"}, {"Caricati", "1,58 GiB"}, {"Rapporto", "0,42 (minimo 1, massimo 3)"}, {"Disponibilità", "1,23"},
		{"Aggiunto", "oggi 17:30"}, {"Percorso", "/dl/Film"}, {"Hash", "aa"}, {"Hash v2", "bb"}}
	if !slices.Equal(d.General, want) {
		t.Errorf("general:\n got %v\nwant %v", d.General, want)
	}
	if len(d.Files) != 2 || d.Files[0] != (DetailFile{Name: "Film/film.mkv", Size: "3,71 GiB", Pct: 49, Progress: "49,9%", Done: "1,85 GiB", Left: "1,85 GiB"}) || !d.Files[1].Skipped {
		t.Errorf("files = %+v", d.Files)
	}
	if got := []string{d.Peers[0].Source, d.Peers[1].Source, d.Peers[2].Source}; !slices.Equal(got, []string{"tracker", "connessione in entrata", "Z"}) {
		t.Errorf("sources of the peers = %v", got)
	}
	if want := []string{"1 pezzo con dati sbagliati, scaricati di nuovo", "2 indirizzi bloccati per dati sbagliati (per tutti i torrent)",
		"dai peer 2,79 GiB, dai web seed (HTTP) 953 MiB"}; !slices.Equal(d.PeerNote, want) {
		t.Errorf("notes of the peers = %v", d.PeerNote)
	}
	if !slices.Equal(d.Trackers, []DetailTracker{{URL: "udp://a:1", State: "nome non risolto, riprovo"}, {URL: "http://b/announce"}}) || len(d.Pieces) == 0 || d.RequestID != 7 || d.Manual || d.Retiring {
		t.Errorf("detail = %+v", d)
	}

	// Complete, added by hand, no maximum, completed: the words that change.
	in.Item = DownloadItem{T: download.Torrent{Hash: "cc", Name: "Debian", Size: 1e9, Progress: 1, State: download.StateActive, Role: download.RoleManual,
		AddedAt: now.Add(-48 * time.Hour), CompletedAt: now.Add(-25 * time.Hour)}}
	in.MaxRatio, in.Peers, in.BadPieces, in.Banned, in.FromWebSrc = 0, nil, 0, 0, 0
	d = BuildDownloadDetail(in)
	got := map[string]string{}
	for _, kv := range d.General {
		got[kv.Key] = kv.Value
	}
	if got["Ruolo"] != "aggiunto a mano" || got["Rapporto"] != "0 (minimo 1, massimo nessuno)" || got["Disponibilità"] != "completo da noi" ||
		got["Completato"] != "ieri 17:30" || got["Percorso"] != "-" || got["Richiesta"] != "" || got["Hash v2"] != "" {
		t.Errorf("general of a torrent by hand = %v", got)
	}
	if !d.Manual || len(d.PeerNote) != 0 {
		t.Errorf("manual %v, notes %v", d.Manual, d.PeerNote)
	}
}

// What is on the disk and what is still to come of every file: the size by
// the progress; a file not to be downloaded has nothing to come («—»), an
// empty one or one at the start has nothing on the disk.
func TestDownloadDetailFilesDoneAndLeft(t *testing.T) {
	d := BuildDownloadDetail(DownloadDetailInput{Item: DownloadItem{T: download.Torrent{Hash: "aa", Name: "Serie"}},
		Files: []download.File{
			{Name: "a.mkv", Size: 4 << 30, Progress: .25, Wanted: true},
			{Name: "b.mkv", Size: 2 << 30, Progress: .5},
			{Name: "c.mkv", Size: 1 << 30, Progress: 0, Wanted: true},
			{Name: "d.nfo", Size: 0, Progress: 0, Wanted: true},
			{Name: "e.mkv", Size: 1 << 20, Progress: 1, Wanted: true},
		}, Now: time.Now()})
	want := [][2]string{{"1,00 GiB", "3,00 GiB"}, {"1,00 GiB", "—"}, {"0 B", "1,00 GiB"}, {"0 B", "0 B"}, {"1,0 MiB", "0 B"}}
	for i, f := range d.Files {
		if got := [2]string{f.Done, f.Left}; got != want[i] {
			t.Errorf("%s: scaricato, restante = %v, want %v", f.Name, got, want[i])
		}
	}
}

// The peers of the panel: the name of the client from the handshake, else
// from the peer ID, else «—»; the bar of the pieces it has; the speeds of
// now; the ones that give the most first, then the ones that have the most.
func TestDownloadDetailPeers(t *testing.T) {
	id := func(s string) (b [20]byte) { copy(b[:], s); return b }
	d := BuildDownloadDetail(DownloadDetailInput{Item: DownloadItem{T: download.Torrent{Hash: "aa", Name: "Ubuntu"}}, Now: time.Now(),
		Peers: []PeerInput{
			{Addr: "192.0.2.1:1", Source: "Tr", PeerID: id("-qB4630-abcdefghijkl"), Network: "tcp4", Progress: .5},
			{Addr: "192.0.2.2:2", Source: "X", Client: "Transmission 4.0.6", Network: "utp", Progress: .82, Down: 3.1 * (1 << 20), Up: 0, Received: 5 << 20, Sent: 1 << 10},
			{Addr: "192.0.2.3:3", Source: "I", PeerID: id("M7-2-3--abcdefghijkl"), Progress: 1},
			{Addr: "192.0.2.4:4", Source: "Hg", PeerID: id("-TR4060-abcdefghijkl"), Progress: .5},
			{Addr: "192.0.2.5:5", Source: "Hg", PeerID: id("-DEab10-abcdefghijkl"), Down: 2048},
		}})
	want := []DetailPeer{
		{Addr: "192.0.2.2:2", Source: "PEX", Client: "Transmission 4.0.6", Pct: 82, Progress: "82,0%", Down: "3,1 MiB/s", Up: "0 B/s", Network: "uTP", Received: "5,0 MiB", Sent: "1 KiB"},
		{Addr: "192.0.2.5:5", Source: "DHT", Client: "Deluge", Pct: 0, Progress: "0%", Down: "2 KiB/s", Up: "0 B/s", Network: "—", Received: "0 B", Sent: "0 B"},
		{Addr: "192.0.2.3:3", Source: "connessione in entrata", Client: "—", Pct: 100, Progress: "100%", Down: "0 B/s", Up: "0 B/s", Network: "—", Received: "0 B", Sent: "0 B"},
		{Addr: "192.0.2.1:1", Source: "tracker", Client: "qBittorrent 4.6.3", Pct: 50, Progress: "50,0%", Down: "0 B/s", Up: "0 B/s", Network: "TCP", Received: "0 B", Sent: "0 B"},
		{Addr: "192.0.2.4:4", Source: "DHT", Client: "Transmission 4.0.6", Pct: 50, Progress: "50,0%", Down: "0 B/s", Up: "0 B/s", Network: "—", Received: "0 B", Sent: "0 B"},
	}
	if !slices.Equal(d.Peers, want) {
		t.Errorf("peers:\n got %+v\nwant %+v", d.Peers, want)
	}
	for _, c := range []struct {
		client, id, want string
	}{
		{" ", "-qB5010-abcdefghijkl", "qBittorrent 5.0.1"},
		{"", "-UT355S-abcdefghijkl", "µTorrent"},
		{"", "-XX1000-abcdefghijkl", "—"},
		{"", "", "—"},
		{"BiglyBT 3.5", "-qB4630-abcdefghijkl", "BiglyBT 3.5"},
	} {
		if got := PeerClient(c.client, id(c.id)); got != c.want {
			t.Errorf("PeerClient(%q, %q) = %q, want %q", c.client, c.id, got, c.want)
		}
	}
}

// The network of a peer reads the same however the library writes it: a
// connection over UDP is uTP (the library gives "udp" and "udp4" for uTP).
func TestNetworkTextIsUniform(t *testing.T) {
	for in, want := range map[string]string{
		"tcp": "TCP", "tcp4": "TCP", "tcp6": "TCP", "TCP": "TCP",
		"udp": "uTP", "udp4": "uTP", "udp6": "uTP", "utp": "uTP", "utp4": "uTP",
		"": "—",
	} {
		if got := networkText(in); got != want {
			t.Errorf("networkText(%q) = %q, want %q", in, got, want)
		}
	}
}
