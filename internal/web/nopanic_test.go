package web

import (
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type failingReader struct{}

func (failingReader) Read([]byte) (int, error) { return 0, errors.New("no randomness") }

// Without randomness there is no safe token for a plan: the page says the
// generic error, and the server goes on.
func TestNoRandomnessIsAnErrorNotACrash(t *testing.T) {
	e := newEnv(t)
	e.srv.plans.rand = failingReader{}
	r := e.addMovie()
	e.savedSearch(r)
	w := e.post(fmt.Sprintf("/richieste/%d/release/scegli", r.ID), url.Values{"stagione": {"0"}, "episodio": {"0"}, "release": {"buona"}})
	mustStatus(t, w, http.StatusInternalServerError)
	mustNotContain(t, w, `name="piano"`)
}

// The application code returns errors, it never panics. The
// tests may.
func TestNoPanicInApplicationCode(t *testing.T) {
	root := filepath.Join("..", "..")
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && (d.Name() == ".git" || d.Name() == "testdata" || d.Name() == "node_modules") {
			return filepath.SkipDir
		}
		// third_party at the root holds a copy of a library with local
		// patches (anacrolix/torrent, MPL-2.0): not application code, so
		// outside the rule.
		if d.IsDir() && path == filepath.Join(root, "third_party") {
			return filepath.SkipDir
		}
		if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		src, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		for i, line := range strings.Split(string(src), "\n") {
			if strings.Contains(line, "panic(") && !strings.HasPrefix(strings.TrimSpace(line), "//") {
				t.Errorf("%s:%d: %s", path, i+1, strings.TrimSpace(line))
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
