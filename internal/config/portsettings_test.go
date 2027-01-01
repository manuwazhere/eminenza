package config

import (
	"errors"
	"testing"
)

// The six variables of the engine that are settings (message 676): what they
// take, from the environment and from the database alike.
func TestEngineSettings(t *testing.T) {
	for _, c := range []struct {
		key, def  string
		good, bad []string // good: value, then how it is written
	}{
		{"TORRENT_PORT", "0", []string{"0", "0", " 51413 ", "51413", "65535", "65535"}, []string{"65536", "-1", "+53", "x", ""}},
		{"TORRENT_UPNP", "false", []string{"true", "true", "1", "true", "F", "false"}, []string{"si", "on", ""}},
		{"TORRENT_UTP", "false", []string{"true", "true", "0", "false"}, []string{"si", ""}},
		{"TORRENT_MAX_CONNS", "400", []string{"0", "0", "200", "200", "10000", "10000"}, []string{"-1", "1.5", "", "10001", "1000000000"}},
		{"TORRENT_MAX_CONNS_PER_TORRENT", "80", []string{"1", "1", "50", "50", "10000", "10000"}, []string{"0", "-1", "", "10001", "1000000000"}},
		{"TORRENT_SEED_CONNS", "10", []string{"1", "1", "4", "4", "10000", "10000"}, []string{"0", "x", "", "10001", "1000000000"}},
	} {
		env, err := Load(func(string) string { return "" })
		if err != nil {
			t.Fatal(err)
		}
		if got := env.SettingValue(c.key); got != c.def || SettingDefault(c.key) != c.def {
			t.Errorf("%s: default %q, want %q", c.key, got, c.def)
		}
		for i := 0; i < len(c.good); i += 2 {
			v, want := c.good[i], c.good[i+1]
			e, err := Load(func(k string) string { return map[string]string{c.key: v}[k] })
			if err != nil || e.SettingValue(c.key) != want {
				t.Errorf("%s=%q in the environment: %q, %v", c.key, v, e.SettingValue(c.key), err)
			}
			d, err := env.WithSettings(map[string]string{c.key: v})
			if err != nil || d.SettingValue(c.key) != want {
				t.Errorf("%s=%q in the database: %q, %v", c.key, v, d.SettingValue(c.key), err)
			}
			// The database over the environment, and back without it.
			if d, err = e.WithSettings(map[string]string{c.key: c.def}); err != nil || d.SettingValue(c.key) != c.def || e.SettingValue(c.key) != want {
				t.Errorf("%s: database %q over the environment %q: %q, %v", c.key, c.def, v, d.SettingValue(c.key), err)
			}
		}
		for _, v := range c.bad {
			if _, err := env.WithSettings(map[string]string{c.key: v}); err == nil {
				t.Errorf("%s=%q accepted from the database", c.key, v)
			}
			if _, err := Load(func(k string) string { return map[string]string{c.key: v}[k] }); err == nil && v != "" {
				t.Errorf("%s=%q accepted from the environment", c.key, v)
			}
		}
	}
}

// The port of LISTEN_ADDR is refused for a value to save, never by the check
// serve makes at its start.
func TestTorrentPortOfTheWebInterface(t *testing.T) {
	for _, c := range []struct {
		listen, port string
		web          bool
	}{
		{":8787", "8787", true}, {"127.0.0.1:8787", "8787", true}, {"[::1]:8787", "8787", true}, {":http", "80", true}, {"", "8787", true},
		{":8787", "8788", false}, {":0", "0", false}, {":", "0", false}, {"no-port", "8787", false},
	} {
		env, err := Load(func(k string) string { return map[string]string{"LISTEN_ADDR": c.listen}[k] })
		if err != nil {
			t.Fatal(err)
		}
		cfg, err := env.WithSettings(map[string]string{"TORRENT_PORT": c.port})
		if err != nil {
			t.Fatalf("LISTEN_ADDR %q, TORRENT_PORT %s: serve would not start: %v", c.listen, c.port, err)
		}
		if err := cfg.CheckTorrentPort(); errors.Is(err, ErrPortIsWeb) != c.web || (err != nil) != c.web {
			t.Errorf("LISTEN_ADDR %q, TORRENT_PORT %s: %v", c.listen, c.port, err)
		}
	}
}

// The port of the web interface is a conflict only where the two addresses
// meet; the name of an interface is left to the start of the engine.
func TestTorrentPortOnAnotherAddress(t *testing.T) {
	for _, c := range []struct {
		host, bind string
		conflict   bool
	}{
		{"127.0.0.1", "10.0.0.2", false}, {"10.0.0.2", "10.0.0.2", true}, {"localhost", "127.0.0.1", true}, {"localhost", "10.0.0.2", false},
		{"", "10.0.0.2", true}, {"0.0.0.0", "10.0.0.2", true}, {"[::]", "10.0.0.2", true}, {"[::1]", "10.0.0.2", false},
		{"127.0.0.1", "", true}, {"127.0.0.1", "0.0.0.0", true},
		{"127.0.0.1", "wg0", false}, {"", "wg0", true}, {"0.0.0.0", "wg0", true},
		{"casa.example", "10.0.0.2", true}, // a name is not resolved
	} {
		env, err := Load(func(k string) string { return map[string]string{"LISTEN_ADDR": c.host + ":8787"}[k] })
		if err != nil {
			t.Fatal(err)
		}
		cfg, err := env.WithSettings(map[string]string{"TORRENT_PORT": "8787", "TORRENT_BIND": c.bind, "TORRENT_DNS": "10.0.0.1"})
		if err != nil {
			t.Fatal(err)
		}
		if err := cfg.CheckTorrentPort(); errors.Is(err, ErrPortIsWeb) != c.conflict {
			t.Errorf("web on %q, bind %q: %v", c.host, c.bind, err)
		}
	}
}
