package web

import (
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/config"
)

var reDNSHint = regexp.MustCompile(`<p class="sethint" id="i-TORRENT_DNS">([^<]*)</p>`)

// inUseLine is the line under «Server DNS» of the page; "" when there is none.
func inUseLine(t *testing.T, page string) string {
	t.Helper()
	m := reDNSHint.FindStringSubmatch(page)
	if m == nil {
		return ""
	}
	return strings.ReplaceAll(m[1], "&#39;", "'")
}

// Message 684, 3: the page says the DNS the engine asks now, from the engine,
// and where it comes from: not the value saved, which waits for the restart.
func TestSettingsSayTheDNSInUse(t *testing.T) {
	withDNS := func(v string) config.Config {
		env := engineConfig(t)
		env.TorrentDNS = v
		return env
	}
	// the DNS of the environment, then another saved and not in use yet
	e, _, st := settingsEnv(t, withDNS("127.0.0.1:1"), nil, map[string]string{"TORRENT_DNS": "127.0.0.1:1"})
	if got := inUseLine(t, body(e.get("/impostazioni"))); got != "In uso: 127.0.0.1:1, dall'ambiente" {
		t.Errorf("of the environment: %q", got)
	}
	mustStatus(t, e.post("/impostazioni", url.Values{"TORRENT_DNS": {"192.0.2.7"}, "era.TORRENT_DNS": {"127.0.0.1:1"}}), http.StatusSeeOther)
	if v := settingsSaved(t, st); v["TORRENT_DNS"] != "192.0.2.7" {
		t.Fatalf("saved = %v", v)
	}
	w := e.get("/impostazioni")
	mustContain(t, w, `value="192.0.2.7"`)
	if got := inUseLine(t, body(w)); got != "In uso: 127.0.0.1:1, dall'ambiente" {
		t.Errorf("saved and not in use: %q", got)
	}
	// one chosen here, port 53 not said
	e, eng, _ := settingsEnv(t, withDNS(""), map[string]string{"TORRENT_DNS": "127.0.0.1"}, nil)
	if got := inUseLine(t, body(e.get("/impostazioni"))); got != "In uso: 127.0.0.1, scelto qui" {
		t.Errorf("chosen here: %q", got)
	}
	// the engine closed: nothing is in use, and nothing is made up
	eng.Close()
	if got := inUseLine(t, body(e.get("/impostazioni"))); got != "" {
		t.Errorf("engine closed: %q", got)
	}
	// that of the system: an engine with no bind would be on the real network, so what it says is given
	for _, c := range []struct {
		dns  []string
		want string
	}{{[]string{"192.0.2.1:53", "192.0.2.2:53"}, "In uso: 192.0.2.1 e 192.0.2.2, dal sistema"}, {nil, ""}} { // none: with qBittorrent
		e, db, _ := restartEnv(t, nil)
		db.dns = c.dns
		if got := inUseLine(t, body(e.get("/impostazioni"))); got != c.want {
			t.Errorf("of the system %v: %q, want %q", c.dns, got, c.want)
		}
	}
}
