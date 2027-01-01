package main

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/config"
	"github.com/manuwazhere/eminenza/internal/scoring"
	"github.com/manuwazhere/eminenza/internal/store"
)

// torznab-search ranks with the limits of now: MAX_BITRATE of the database, else
// of the environment, also with no database, and it says so.
func TestTorznabSearchHasTheBitrateOfNow(t *testing.T) {
	dir := t.TempDir()
	env := map[string]string{"DATA_DIR": dir, "MAX_BITRATE": "15", "TMDB_READ_TOKEN": "x"}
	cfg, err := config.Load(func(k string) string { return env[k] })
	if err != nil {
		t.Fatal(err)
	}
	p, err := scoring.Load("", 1)
	if err != nil {
		t.Fatal(err)
	}
	rate := func(want float64, told bool) {
		t.Helper()
		var out bytes.Buffer
		if got := withBitrate(cfg, p, &out).MaxBitrate(); got < want-1e-9 || got > want+1e-9 {
			t.Errorf("%v Mbit/s, want %v", got, want)
		}
		if strings.Contains(out.String(), "non lette") != told {
			t.Errorf("said %q", out.String())
		}
	}
	rate(15, true)
	st, err := store.Open(store.DBPath(dir))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	rate(15, false)
	if err := st.SetSetting(context.Background(), "MAX_BITRATE", "12"); err != nil {
		t.Fatal(err)
	}
	rate(12, false)
}
