package view

import (
	"testing"

	"github.com/manuwazhere/eminenza/internal/config"
	"github.com/manuwazhere/eminenza/internal/upnp"
)

// The port found on the router while the engine runs on another waits for the
// restart too, unless the settings saved ask for something else.
func TestThePortFoundWaitsForTheRestart(t *testing.T) {
	ok := config.Config{Downloader: config.DownloaderEmbedded, TorrentUPnP: true}
	fixed, off, bound, qbit := ok, ok, ok, ok
	fixed.TorrentPort, off.TorrentUPnP, bound.TorrentBind, qbit.Downloader = 36001, false, "wg0", config.DownloaderQBittorrent
	for i, c := range []struct {
		saved config.Config
		want  int
	}{{ok, 40055}, {fixed, 0}, {off, 0}, {bound, 0}, {qbit, 0}} {
		if got := NextPort(upnp.Status{Next: 40055}, c.saved); got != c.want {
			t.Errorf("%d: %d", i, got)
		}
	}
	for _, c := range []struct {
		in   RestartInput
		want string
	}{
		{RestartInput{Port: 40055}, "Entra in uso: la porta 40055 trovata sul router."},
		{RestartInput{Port: 40055, Waiting: []string{"TORRENT_DNS"}}, "Entrano in uso: server DNS, la porta 40055 trovata sul router."},
		{RestartInput{Waiting: []string{"TORRENT_DNS"}}, "Entra in uso: server DNS."},
	} {
		if got := RestartLines(c.in)[0]; got != c.want {
			t.Errorf("got %q, want %q", got, c.want)
		}
	}
}
