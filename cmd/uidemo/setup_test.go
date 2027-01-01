package main

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/config"
)

// The page of the first start has its prototype too, and the one of the
// settings the addresses of the folders.
func TestTheFirstStartInTheDemo(t *testing.T) {
	env, err := config.Load(func(k string) string { return fakeEnv[k] })
	if err != nil {
		t.Fatal(err)
	}
	for path, primo := range map[string]bool{"/benvenuto": true, "/benvenuto/sfoglia?percorso=/dati": true, "/impostazioni/sfoglia?percorso=/dati": false} {
		h, err := demoHandler(env, primo, slog.New(slog.DiscardHandler))
		if err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", "http://localhost"+path, nil))
		if want := map[bool]string{true: "/var/lib/eminenza", false: "/dati/film"}[path == "/benvenuto"]; w.Code != http.StatusOK || !strings.Contains(w.Body.String(), want) {
			t.Errorf("%s: %d %s", path, w.Code, w.Body)
		}
	}
}
