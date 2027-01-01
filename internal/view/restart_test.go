package view

import (
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/config"
	"github.com/manuwazhere/eminenza/internal/download"
)

// What waits is the difference between what is saved and what is in use: a
// value put back waits no more, those read at each use never wait, those of
// the engine only with the engine.
func TestSettingsWaiting(t *testing.T) {
	start, err := config.Config{Downloader: config.DownloaderEmbedded}.WithSettings(map[string]string{"SEED_RATIO_MIN": "1"})
	if err != nil {
		t.Fatal(err)
	}
	saved := func(m map[string]string) config.Config {
		t.Helper()
		c, err := start.WithSettings(m)
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	changed := saved(map[string]string{"TORRENT_PORT": "36001", "TORRENT_DNS": "10.0.0.1", "UI_THEME": "terminale", "PLAYER_SPACE_GIB": "7", "TMDB_REGION": "US", "TORRENT_DOWNLOAD_KIB": "300"})
	if got, want := SettingsWaiting(changed, start), []string{"TORRENT_DOWNLOAD_KIB", "TORRENT_DNS", "TORRENT_PORT", "TMDB_REGION"}; !slices.Equal(got, want) {
		t.Errorf("waiting %q, want %q", got, want)
	}
	if got := SettingsWaiting(saved(map[string]string{"TORRENT_PORT": "0", "TORRENT_DNS": ""}), start); len(got) != 0 {
		t.Errorf("put back, and still waiting: %q", got)
	}
	changed.Downloader = config.DownloaderQBittorrent
	qbt := start
	qbt.Downloader = config.DownloaderQBittorrent
	if got := SettingsWaiting(changed, qbt); !slices.Equal(got, []string{"TMDB_REGION"}) {
		t.Errorf("with qBittorrent: %q", got)
	}
	if got := SettingNames([]string{"TORRENT_PORT", "TORRENT_DNS"}); got != "porta dei peer, server DNS" {
		t.Error(got)
	}
	set := map[string]string{"TORRENT_PORT": "", "UI_THEME": "", "TORRENT_DNS": ""}
	if got, want := SettingsSaved(set, false, map[string]bool{"TORRENT_DNS": true, "UI_THEME": true}), "Salvato; applicato subito: tema; già in uso: server DNS; dal prossimo avvio: porta dei peer."; got != want {
		t.Errorf("%q, want %q", got, want)
	}
}

func TestRestartLines(t *testing.T) {
	torrents := func(down, seed int) (out []DownloadItem) {
		for i := range down + seed {
			tr := download.Torrent{State: download.StateActive, Progress: 1}
			if i < down {
				tr.Progress = .5
			}
			out = append(out, DownloadItem{T: tr})
		}
		return append(out, DownloadItem{T: download.Torrent{State: download.StatePaused, Progress: 1}})
	}
	watching := func(paused ...time.Time) *PlayerStatus { return &PlayerStatus{On: true, Watching: paused} }
	const idle = "Nessuna ricerca e nessun import in corso."
	for _, c := range []struct {
		name string
		in   RestartInput
		want []string
	}{
		{"the picture", RestartInput{Waiting: []string{"TORRENT_PORT", "TORRENT_DNS"}, Embedded: true, Counted: true, Torrents: torrents(0, 36), Player: watching()},
			[]string{"Entrano in uso: porta dei peer, server DNS.", "36 torrent in semina si fermano per qualche secondo e poi riprendono.", "Nessuno sta guardando un film.", idle}},
		{"one of each", RestartInput{Waiting: []string{"TORRENT_DNS"}, Embedded: true, Counted: true, Torrents: torrents(1, 0), Player: watching(time.Time{}), Searches: 1},
			[]string{"Entra in uso: server DNS.", "1 torrent in download si ferma per qualche secondo e poi riprende.", "Qualcuno sta guardando un film: si ferma, e dopo il riavvio si preme «Riprova».", "C'è una ricerca in corso: si interrompe. Quelle automatiche riprendono dopo il riavvio, una fatta a mano va rifatta."}},
		{"nothing read", RestartInput{Unread: true, Embedded: true, Imports: 1},
			[]string{"Non si riesce a leggere quali impostazioni aspettano il riavvio.", "Non si riesce a leggere quanti torrent sono al lavoro: si fermano per qualche secondo e poi riprendono.", "C'è un import in corso: si interrompe e riprende dopo il riavvio."}},
		{"qBittorrent", RestartInput{Player: watching(time.Now(), time.Time{}, time.Time{})},
			[]string{"Nessuna impostazione aspetta il riavvio.", "I torrent sono in qBittorrent, che resta acceso.", "Ci sono 2 persone che guardano un film: si fermano, e dopo il riavvio si preme «Riprova».", idle}},
		{"the engine down", RestartInput{Refused: true, Embedded: true, EngineDown: "x"},
			[]string{"Attenzione: le impostazioni salvate non vanno bene insieme, e con queste Eminenza non riparte. Correggile prima di riavviare.", "Il motore dei torrent adesso è fermo: il riavvio prova a farlo partire.", idle}},
		{"both", RestartInput{Embedded: true, Counted: true, Torrents: torrents(2, 3)},
			[]string{"Nessuna impostazione aspetta il riavvio.", "2 torrent in download e 3 in semina si fermano per qualche secondo e poi riprendono.", idle}},
	} {
		if got := RestartLines(c.in); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s:\n%s\nwant\n%s", c.name, strings.Join(got, "\n"), strings.Join(c.want, "\n"))
		}
	}
}
