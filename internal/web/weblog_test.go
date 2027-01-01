package web

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
)

// syncBuffer is a log written by the handlers and by the work in the
// background at the same time.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// newLoggedEnv is newEnv with its log kept.
func newLoggedEnv(t *testing.T) (*env, *syncBuffer) {
	logs := &syncBuffer{}
	e := newEnvWith(t, func(o *Options) { o.Log = slog.New(slog.NewTextHandler(logs, nil)) })
	return e, logs
}

var reTook = regexp.MustCompile(` took=(\S+)`)

// «Usa questa» that has the file of the release says so in the log, with
// how long it took from the click: before, a success wrote nothing and the
// time of a slow indexer could not be read.
func TestUseThisLogsHowLongTheFileTook(t *testing.T) {
	e, logs := newLoggedEnv(t)
	r := e.addMovie()
	e.chooseSearch(r)
	e.adopter.fetchDelay = 50 * time.Millisecond
	listPath := fmt.Sprintf("/richieste/%d/release", r.ID)
	list := body(e.get(listPath))
	rows := formsIn(list, listPath, list)
	if len(rows) == 0 {
		t.Fatal("no form of «Usa questa» in the list")
	}
	mustStatus(t, e.post(rows[0].action, rows[0].values), http.StatusOK)
	var line string
	for _, l := range strings.Split(logs.String(), "\n") {
		if strings.Contains(l, `msg="release fetched for «Usa questa»"`) {
			line = l
		}
	}
	for _, want := range []string{"level=INFO", fmt.Sprintf("request=%d", r.ID), "release=prima", "method=magnet"} {
		if !strings.Contains(line, want) {
			t.Fatalf("line %q lacks %q\n%s", line, want, logs.String())
		}
	}
	m := reTook.FindStringSubmatch(line)
	if m == nil {
		t.Fatalf("no took in %q", line)
	}
	if took, err := time.ParseDuration(m[1]); err != nil || took < 50*time.Millisecond {
		t.Errorf("took = %s (%v), want at least the 50 ms of the indexer", m[1], err)
	}
}

// A request the browser left (a new click, the page closed) is not an
// error of ours: an INFO line, no WARN «web request failed», nothing
// written (before: list grabs: context canceled).
func TestARequestLeftByTheBrowserIsNoWarning(t *testing.T) {
	e, logs := newLoggedEnv(t)
	r := e.addMovie()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	req := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/richieste/%d/stato", r.ID), nil).WithContext(ctx)
	req.Host = "arr.lan:8787"
	w := httptest.NewRecorder()
	e.h.ServeHTTP(w, req)
	out := logs.String()
	if strings.Contains(out, "web request failed") {
		t.Errorf("a WARN for a request the browser left:\n%s", out)
	}
	if !strings.Contains(out, `level=INFO msg="web request left by the client"`) {
		t.Errorf("no INFO line for the request left:\n%s", out)
	}
	if w.Body.Len() != 0 {
		t.Errorf("written to nobody: %q", w.Body.String())
	}
}

// The page of the releases no longer describes the interface with «"Usa
// questa" e "Accetta comunque" non inviano subito…»: it did not help.
func TestTheReleasesPageDoesNotDescribeItsButtons(t *testing.T) {
	e := newEnv(t)
	r := e.addMovie()
	e.chooseSearch(r)
	w := e.get(fmt.Sprintf("/richieste/%d/release", r.ID))
	mustStatus(t, w, http.StatusOK)
	mustContain(t, w, "Release trovate", "Usa questa")
	mustNotContain(t, w, "non inviano subito", "mostrano prima il piano")
}
