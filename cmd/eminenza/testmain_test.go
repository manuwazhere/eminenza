package main

import (
	"os"
	"testing"

	"github.com/manuwazhere/eminenza/internal/config"
)

// No test may reach a real service or touch a real folder: every variable of
// the configuration is emptied first (a shell may have the real .env loaded),
// and the read-only commands, which ask qBittorrent for the live state of the
// downloads, get an address where nothing listens unless a test sets its own
// fake.
func TestMain(m *testing.M) {
	if os.Getenv(serveChildEnv) != "" {
		serveChild() // the server itself, in a process of its own (restart_test.go)
	}
	for _, k := range config.Keys() {
		os.Unsetenv(k)
	}
	os.Setenv("QBT_URL", "http://127.0.0.1:1")
	os.Exit(m.Run())
}
