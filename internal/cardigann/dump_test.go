package cardigann

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDumpWritesEachAnswer(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/vecchia" {
			http.Redirect(w, r, "/nuova?q=x", http.StatusFound)
			return
		}
		http.SetCookie(w, &http.Cookie{Name: "sessione", Value: "segreto123"})
		w.Header().Set("X-Prova", "sì")
		w.WriteHeader(http.StatusTeapot)
		_, _ = io.WriteString(w, "<p>corpo</p>")
	}))
	t.Cleanup(srv.Close)
	dir := t.TempDir()
	d := Dump(dir, http.DefaultClient)

	req, _ := http.NewRequest(http.MethodGet, srv.URL+"/vecchia?apikey=abc&passkey=def&q=Il+Film", nil)
	resp, err := d.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil || string(body) != "<p>corpo</p>" || resp.StatusCode != http.StatusTeapot {
		t.Errorf("answer to the engine: %d %q, %v", resp.StatusCode, body, err)
	}
	files, _ := filepath.Glob(filepath.Join(dir, "*"))
	host := strings.ReplaceAll(strings.TrimPrefix(srv.URL, "http://"), ":", "_")
	if len(files) != 1 || filepath.Base(files[0]) != "001-"+host+".txt" {
		t.Fatalf("files %q", files)
	}
	data, _ := os.ReadFile(files[0])
	got := string(data)
	for _, want := range []string{
		"GET " + srv.URL + "/vecchia?apikey=(nascosto)&passkey=(nascosto)&q=Il+Film\n",
		"risposta da " + srv.URL + "/nuova?q=x\n",
		"HTTP/1.1 418 I'm a teapot\n",
		"Set-Cookie: sessione=(nascosto)\n",
		"X-Prova: sì\n",
		"\n\n<p>corpo</p>",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("dump without %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "segreto123") || strings.Contains(got, "abc") || strings.Contains(got, "def") {
		t.Errorf("dump with a secret:\n%s", got)
	}
}

func TestDumpWritesTheErrorOfARequest(t *testing.T) {
	dir := t.TempDir()
	fail := errors.New("connessione rifiutata")
	d := Dump(dir, doerFunc(func(*http.Request) (*http.Response, error) { return nil, fail }))
	req, _ := http.NewRequest(http.MethodPost, "https://sito.example/login", strings.NewReader("password=x"))
	if _, err := d.Do(req); !errors.Is(err, fail) {
		t.Errorf("error = %v, want the one of the request", err)
	}
	data, err := os.ReadFile(filepath.Join(dir, "001-sito.example.txt"))
	if got := string(data); err != nil || got != "POST https://sito.example/login\nerrore: connessione rifiutata\n" {
		t.Errorf("dump = %q, %v", got, err)
	}
}
