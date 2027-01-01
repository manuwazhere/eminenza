package view

import (
	"testing"

	"github.com/manuwazhere/eminenza/internal/config"
)

func TestDNSInUse(t *testing.T) {
	for _, c := range []struct {
		servers []string
		system  bool
		env, db string
		want    string
	}{
		{nil, false, "", "", ""},
		{nil, true, "", "", ""}, // the system has none
		{[]string{"192.0.2.1:53"}, true, "", "", "In uso: 192.0.2.1, dal sistema"},
		{[]string{"192.0.2.1:53", "[2001:db8::1]:53"}, true, "", "192.0.2.9", "In uso: 192.0.2.1 e 2001:db8::1, dal sistema"},
		{[]string{"192.0.2.1:5353"}, false, "192.0.2.1:5353", "", "In uso: 192.0.2.1:5353, dall'ambiente"},
		{[]string{"192.0.2.1:53"}, false, "192.0.2.1", "192.0.2.9", "In uso: 192.0.2.1, dall'ambiente"},
		{[]string{"192.0.2.1:53"}, false, "192.0.2.1", "192.0.2.1", "In uso: 192.0.2.1, scelto qui"},
		{[]string{"192.0.2.1:53"}, false, "", "192.0.2.1", "In uso: 192.0.2.1, scelto qui"},
		{[]string{"192.0.2.1:53"}, false, "", "", "In uso: 192.0.2.1, scelto qui"}, // removed, and in use until the restart
	} {
		in := SettingsInput{Env: config.Config{TorrentDNS: c.env}, DB: map[string]string{"TORRENT_DNS": c.db}, DNS: c.servers, SystemDNS: c.system}
		if got := dnsInUse(in); got != c.want {
			t.Errorf("%v (system %v, env %q, saved %q): %q, want %q", c.servers, c.system, c.env, c.db, got, c.want)
		}
	}
}
