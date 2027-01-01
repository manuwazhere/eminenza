package view

import (
	"slices"
	"testing"

	"github.com/manuwazhere/eminenza/internal/config"
)

var bindTestInterfaces = []NetInterface{
	{Name: "lo", IPv4: "127.0.0.1", Up: true, Loopback: true},
	{Name: "eth0", IPv4: "192.168.50.108", Up: true},
}

// The choices of TORRENT_BIND beyond the interfaces offered: a loopback is
// never offered, but a value in force that is one (by name or address) is
// shown as there; an address is told as one, there or absent; a name not
// there is absent; the value a reset gives back is a choice too, so that
// the box can put it in the select.
func TestBindOptions(t *testing.T) {
	for _, c := range []struct {
		values []string
		want   []SettingOption
	}{
		{nil, []SettingOption{{"", "Nessun vincolo"}, {"eth0", "eth0 — 192.168.50.108"}}},
		{[]string{"lo"}, []SettingOption{{"", "Nessun vincolo"}, {"eth0", "eth0 — 192.168.50.108"}, {"lo", "lo — 127.0.0.1"}}},
		{[]string{"127.0.0.1"}, []SettingOption{{"", "Nessun vincolo"}, {"eth0", "eth0 — 192.168.50.108"}, {"127.0.0.1", "127.0.0.1 (indirizzo)"}}},
		{[]string{"192.168.50.108", ""}, []SettingOption{{"", "Nessun vincolo"}, {"eth0", "eth0 — 192.168.50.108"}, {"192.168.50.108", "192.168.50.108 (indirizzo)"}}},
		{[]string{"10.9.9.9", "wg0"}, []SettingOption{{"", "Nessun vincolo"}, {"eth0", "eth0 — 192.168.50.108"}, {"10.9.9.9", "10.9.9.9 (indirizzo, assente ora)"}, {"wg0", "wg0 (assente ora)"}}},
		{[]string{"eth0", "eth0"}, []SettingOption{{"", "Nessun vincolo"}, {"eth0", "eth0 — 192.168.50.108"}}},
	} {
		if got := bindOptions(bindTestInterfaces, c.values...); !slices.Equal(got, c.want) {
			t.Errorf("bindOptions(%q) = %q, want %q", c.values, got, c.want)
		}
	}
	for v, want := range map[string]bool{"": false, "eth0": false, "lo": false, "127.0.0.1": false, "192.168.50.108": false, "wg0": true, "10.9.9.9": true} {
		if got := bindAbsent(bindTestInterfaces, v); got != want {
			t.Errorf("bindAbsent(%q) = %v, want %v", v, got, want)
		}
	}
}

// The two checks of values together, at once: the bind without its DNS is
// told under the DNS, the maximum ratio under the maximum; the bind alone
// is not marked, and nothing is to save.
func TestCheckSettingsFormBindAndRatio(t *testing.T) {
	env, err := config.Load(func(k string) string {
		return map[string]string{"DOWNLOADER": "embedded", "DOWNLOAD_DIR": "/dl"}[k]
	})
	if err != nil {
		t.Fatal(err)
	}
	ch := CheckSettingsForm(env, nil, nil, map[string]string{"TORRENT_BIND": "wg0", "TORRENT_DNS": "", "SEED_RATIO_MIN": "2", "SEED_RATIO_MAX": "1,5"}, nil)
	if ch.Errors["TORRENT_DNS"] != bindNeedsDNSText || ch.Errors["SEED_RATIO_MAX"] == "" || ch.Errors["TORRENT_BIND"] != "" || len(ch.Errors) != 2 {
		t.Errorf("errors = %q", ch.Errors)
	}
	ch = CheckSettingsForm(env, nil, nil, map[string]string{"TORRENT_BIND": "wg0", "TORRENT_DNS": ""}, nil)
	if ch.Errors["TORRENT_DNS"] != bindNeedsDNSText || len(ch.Errors) != 1 {
		t.Errorf("errors of the bind alone = %q, want only under the DNS", ch.Errors)
	}
	ch = CheckSettingsForm(env, nil, nil, map[string]string{"TORRENT_BIND": "wg 0"}, nil)
	if ch.Errors["TORRENT_BIND"] != settingInfos["TORRENT_BIND"].Wrong {
		t.Errorf("errors of a bind of a wrong form = %q", ch.Errors)
	}
	ch = CheckSettingsForm(env, nil, nil, map[string]string{"TORRENT_BIND": "wg0", "TORRENT_DNS": "10.128.0.1"}, nil)
	if len(ch.Errors) != 0 || ch.Set["TORRENT_BIND"] != "wg0" || ch.Set["TORRENT_DNS"] != "10.128.0.1" || ch.Config.TorrentBind != "wg0" {
		t.Errorf("bind with its DNS = %+v", ch)
	}
}

// The value a reset gives back is among the choices even when its interface
// is not there now (a bind of the environment hidden by «Nessun vincolo»
// in the database), so that the box can put it in the select; the box says
// the empty bind in words.
func TestSettingsFormBindBack(t *testing.T) {
	environ := map[string]string{"DOWNLOADER": "embedded", "DOWNLOAD_DIR": "/dl", "TORRENT_BIND": "eth9", "TORRENT_DNS": "10.0.0.1"}
	env, err := config.Load(func(k string) string { return environ[k] })
	if err != nil {
		t.Fatal(err)
	}
	var bind, dns SettingField
	for _, s := range SettingsForm(SettingsInput{Env: env, Getenv: func(k string) string { return environ[k] }, DB: map[string]string{"TORRENT_BIND": ""},
		Interfaces: bindTestInterfaces}) {
		for _, f := range s.Fields {
			switch f.Key {
			case "TORRENT_BIND":
				bind = f
			case "TORRENT_DNS":
				dns = f
			}
		}
	}
	want := []SettingOption{{"", "Nessun vincolo"}, {"eth0", "eth0 — 192.168.50.108"}, {"eth9", "eth9 (assente ora)"}}
	if bind.Value != "" || bind.Back != "eth9" || !slices.Equal(bind.Options, want) || bind.Hint != "" || bind.Reset != "Usa il valore dell'ambiente (eth9)" {
		t.Errorf("bind = %+v", bind)
	}
	if dns.Value != "10.0.0.1" || dns.Origin != "ambiente" {
		t.Errorf("dns = %+v", dns)
	}
	bind = SettingField{}
	for _, s := range SettingsForm(SettingsInput{Env: env, DB: map[string]string{"TORRENT_BIND": "wg0"}, Interfaces: bindTestInterfaces}) {
		for _, f := range s.Fields {
			if f.Key == "TORRENT_BIND" {
				bind = f
			}
		}
	}
	if bind.Reset != "Usa il predefinito (nessun vincolo)" || bind.Back != "" || bind.Hint != absentBindText {
		t.Errorf("bind over the default = %+v", bind)
	}
}
