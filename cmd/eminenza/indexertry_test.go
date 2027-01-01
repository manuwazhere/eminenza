package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

const tryList = `<html><body><ul class="lista">
<li><a class="nome" href="/t/1">Il Film 2024 1080p WEB-DL ITA ENG</a> <span class="dim">2.1 GB</span> <span class="semi">40</span> <span class="peer">3</span></li>
<li><a class="nome" href="/t/2">The Movie 2024 1080p WEB-DL</a> <span class="dim">1.9 GB</span> <span class="semi">90</span> <span class="peer">8</span></li>
</ul></body></html>`

const tryDetails = `<html><body><a href="magnet:?xt=urn:btih:00112233445566778899aabbccddeeff00112233&dn=x">magnet</a></body></html>`

// trySite serves the made-up tracker; with challenge set, every request
// without the cookie of the fake solver gets a Cloudflare challenge.
func trySite(t *testing.T, challenge bool, hits *atomic.Int32) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if c, err := r.Cookie("cf_clearance"); challenge && (err != nil || c.Value != "ok") {
			w.Header().Set("Server", "cloudflare")
			w.Header().Set("Cf-Mitigated", "challenge")
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`<html><head><title>Just a moment...</title></head></html>`))
			return
		}
		switch r.URL.Path {
		case "/cerca/il-film-2024/":
			_, _ = w.Write([]byte(tryList))
		case "/t/1", "/t/2":
			_, _ = w.Write([]byte(tryDetails))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func noEnv(string) string { return "" }

func TestIndexerTryPrintsTheRankedReleases(t *testing.T) {
	var hits atomic.Int32
	site := trySite(t, false, &hits)
	var out, errOut strings.Builder
	err := runIndexerTry([]string{"-base", site.URL, "-links", "1", "testdata/try.yml", "Il Film 2024"}, &out, &errOut, noEnv)
	if err != nil {
		t.Fatalf("%v\n%s", err, errOut.String())
	}
	got := out.String()
	for _, want := range []string{"Sito di prova (prova, public, it-IT)", "2 release", "accettata", "scartata", "punteggio -10000 sotto il minimo", "Il Film 2024 1080p WEB-DL ITA ENG",
		"pagina " + site.URL + "/…\n", "magnet, 00112233445566778899aabbccddeeff00112233, 0 tracker"} {
		if !strings.Contains(got, want) {
			t.Errorf("output without %q:\n%s", want, got)
		}
	}
	ita := strings.Index(got, "Il Film 2024 1080p")
	eng := strings.Index(got, "The Movie 2024 1080p")
	if ita < 0 || eng < 0 || ita > eng {
		t.Errorf("the ITA release is not ranked first:\n%s", got)
	}
}

func TestIndexerTryGoesThroughTheSolver(t *testing.T) {
	var hits, calls atomic.Int32
	site := trySite(t, true, &hits)
	fsr := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		var req struct{ Cmd, URL string }
		_ = json.NewDecoder(r.Body).Decode(&req)
		_ = json.NewEncoder(w).Encode(map[string]any{"status": "ok", "solution": map[string]any{
			"url": req.URL, "status": 200, "response": tryList, "userAgent": "finto",
			"cookies": []map[string]any{{"name": "cf_clearance", "value": "ok"}},
		}})
	}))
	defer fsr.Close()
	var out, errOut strings.Builder
	if err := runIndexerTry([]string{"-base", site.URL, "testdata/try.yml", "Il Film 2024"}, &out, &errOut, noEnv); err == nil {
		t.Errorf("challenge without -solver: no error\n%s", out.String())
	} else if !strings.Contains(out.String(), "verifica del sito non superata") {
		t.Errorf("challenge without -solver not said:\n%s", out.String())
	}
	out.Reset()
	err := runIndexerTry([]string{"-base", site.URL, "-solver", fsr.URL, "-links", "2", "testdata/try.yml", "Il Film 2024"}, &out, &errOut, noEnv)
	if err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if !strings.Contains(out.String(), "2 release") || strings.Count(out.String(), "magnet, 0011") != 2 || calls.Load() != 1 {
		t.Errorf("solver calls %d (want 1: the details pages go with the cookie):\n%s", calls.Load(), out.String())
	}
}

// The download line of a magnet counts its trackers.
func TestMagnetTrackers(t *testing.T) {
	for link, want := range map[string]int{
		"magnet:?xt=urn:btih:00112233445566778899aabbccddeeff00112233&dn=x":                                         0,
		"magnet:?xt=urn:btih:00&tr=udp%3A%2F%2Fa.example%3A1%2Fannounce&dn=x&tr=https%3A%2F%2Fb.example%2Fannounce": 2,
	} {
		if got := magnetTrackers(link); got != want {
			t.Errorf("magnetTrackers(%q) = %d, want %d", link, got, want)
		}
	}
}

func TestIndexerTryRefusesAnUnsupportedDefinition(t *testing.T) {
	var out, errOut strings.Builder
	err := runIndexerTry([]string{"testdata/try-login.yml", "x"}, &out, &errOut, noEnv)
	if err == nil || !strings.Contains(err.Error(), "login") {
		t.Errorf("definition with a login: %v", err)
	}
}

// -dump writes one file per request, with the status, the headers and the
// body as the site sent them; the search goes on as without it.
func TestIndexerTryDumpsTheAnswers(t *testing.T) {
	var hits atomic.Int32
	site := trySite(t, false, &hits)
	dir := filepath.Join(t.TempDir(), "risposte")
	var out, errOut strings.Builder
	err := runIndexerTry([]string{"-base", site.URL, "-links", "1", "-dump", dir, "testdata/try.yml", "Il Film 2024"}, &out, &errOut, noEnv)
	if err != nil {
		t.Fatalf("%v\n%s", err, errOut.String())
	}
	if !strings.Contains(out.String(), "2 release") || !strings.Contains(out.String(), "magnet, 00112233445566778899aabbccddeeff00112233") {
		t.Errorf("output with -dump:\n%s", out.String())
	}
	files, err := filepath.Glob(filepath.Join(dir, "*.txt"))
	if err != nil || len(files) != int(hits.Load()) || len(files) != 2 {
		t.Fatalf("files %q, %v; want one per request (%d)", files, err, hits.Load())
	}
	search, err := os.ReadFile(files[0])
	if err != nil {
		t.Fatal(err)
	}
	if got := string(search); !strings.HasPrefix(got, "GET "+site.URL+"/cerca/il-film-2024/\n") || !strings.Contains(got, " 200 OK\n") ||
		!strings.Contains(got, "Content-Type: text/html") || !strings.HasSuffix(got, "\n\n"+tryList) {
		t.Errorf("dump of the search:\n%s", got)
	}
}

// No address on the screen has more than its host: a key may be in the
// path (message 492).
func TestIndexerTryHidesTheAddresses(t *testing.T) {
	for link, want := range map[string]string{
		"https://utente:SEGRETA@sito.example/dl/SEGRETA/1.torrent?k=SEGRETA": "https://sito.example/…",
		"https://sito.example/?k=SEGRETA":                                    "https://sito.example/…",
		"https://sito.example/":                                              "https://sito.example",
		"/dl/SEGRETA":                                                        "(link non leggibile)",
	} {
		if got := hostOnly(link); got != want {
			t.Errorf("hostOnly(%q) = %q, want %q", link, got, want)
		}
	}
	got := hideLinks(`GET https://sito.example/dl/SEGRETA/1?k=SEGRETA: answered 404 for "http://altro.example:81/SEGRETA" and magnet:?xt=SEGRETA`)
	if want := `GET https://sito.example/… answered 404 for "http://altro.example:81/…" and magnet:…`; got != want {
		t.Errorf("hideLinks = %q, want %q", got, want)
	}

	// The error of a download link and the one of the search.
	var hits atomic.Int32
	site := trySite(t, false, &hits)
	gone := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/cerca/") {
			_, _ = w.Write([]byte(tryList))
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(gone.Close)
	var out, errOut strings.Builder
	if err := runIndexerTry([]string{"-base", gone.URL, "-links", "1", "testdata/try.yml", "Il Film 2024"}, &out, &errOut, noEnv); err != nil {
		t.Fatal(err)
	}
	if s := out.String(); !strings.Contains(s, "errore: ") || strings.Contains(s, "/t/1") {
		t.Errorf("output with the path of the link:\n%s", s)
	}
	err := runIndexerTry([]string{"-base", site.URL, "testdata/try.yml", "Altro Film"}, &out, &errOut, noEnv)
	if err == nil || strings.Contains(err.Error(), "/cerca/") {
		t.Errorf("error of the search = %v, want one without the path", err)
	}
}
