package main

import (
	"os"
	"testing"

	"github.com/manuwazhere/eminenza/internal/config"
)

// The commands read their configuration from the environment: a shell with
// the real .env loaded (direnv, export) must not lead a test to the real
// Prowlarr, TMDB or library folders. TestMain empties every variable of the
// configuration; only QBT_URL is set, to an address where nothing listens.
func TestEnvironmentIsEmptied(t *testing.T) {
	for _, k := range config.Keys() {
		if v, ok := os.LookupEnv(k); ok && !(k == "QBT_URL" && v == "http://127.0.0.1:1") {
			t.Errorf("%s is set in the tests' environment", k)
		}
	}
}
