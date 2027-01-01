package app

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
)

// openDownEngine opens the embedded engine with a bind that leaves it down:
// an interface that is not there (it looks for it again, forever here), or an
// address that is not IPv4 (it does not try again).
func openDownEngine(t *testing.T, bind string) (d interface{ Down() error }, status func() error, logs func() string) {
	t.Helper()
	cfg := embeddedConfig(t)
	cfg.TorrentBind = bind
	dl, closeDL, err := OpenDownloader(cfg, openStore(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { closeDL() })
	var buf bytes.Buffer
	CheckDownloader(context.Background(), slog.New(slog.NewTextHandler(&buf, nil)), dl, false)
	return dl.(interface{ Down() error }), func() error {
		_, err := ReadDownloaderStatus(context.Background(), dl)
		return err
	}, buf.String
}

// With the engine down the status is ErrEngineNotListening, with the
// engine's own error inside, and ErrEngineNotStarted too only when it does
// not try again; and CheckDownloader does not say "ready" (the engine told
// the ERROR itself). Up, the status is as it was and the line is there.
func TestEngineDownStatusAndReady(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name, bind string
		notStarted bool
	}{
		{"the bind is not there (it tries again)", "nessuna-interfaccia0", false},
		{"the bind cannot come back (it does not)", "::1", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			d, status, logs := openDownEngine(t, c.bind)
			if d.Down() == nil {
				t.Fatal("the engine is up")
			}
			err := status()
			if !errors.Is(err, ErrEngineNotListening) {
				t.Fatalf("status err = %v, want ErrEngineNotListening", err)
			}
			if got := errors.Is(err, ErrEngineNotStarted); got != c.notStarted {
				t.Errorf("ErrEngineNotStarted = %t, want %t (%v)", got, c.notStarted, err)
			}
			if !errors.Is(err, d.Down()) {
				t.Errorf("the error of the engine is not inside: %v", err)
			}
			if strings.Contains(logs(), "embedded engine ready") {
				t.Errorf("ready said with the engine down: %q", logs())
			}
		})
	}
}
