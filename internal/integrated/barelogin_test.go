package integrated

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/store"
)

// keySite is a site whose login is a GET with the key in a header, which
// leaves no cookie. key is the one it accepts, "" for none.
type keySite struct {
	srv    *httptest.Server
	key    atomic.Value
	logins atomic.Int32
}

func newKeySite(t *testing.T) *keySite {
	data, err := os.ReadFile("../cardigann/testdata/api-unit3d.json")
	if err != nil {
		t.Fatal(err)
	}
	s := &keySite{}
	s.key.Store("segreta")
	s.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		login := r.URL.Path == "/api/torrents"
		if login {
			s.logins.Add(1)
		}
		if k := s.key.Load().(string); k == "" || r.Header.Get("Authorization") != "Bearer "+k {
			http.Error(w, "no", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if login {
			fmt.Fprint(w, `{"data": []}`)
			return
		}
		w.Write(data)
	}))
	t.Cleanup(s.srv.Close)
	return s
}

// A login that leaves no cookie counts for the engines made after it too:
// «Prova», a search, three restarts with a search each are one login. A key
// changed, or refused, makes a new one.
func TestALoginWithoutCookiesOutlivesARestart(t *testing.T) {
	st, s, ctx := openStore(t), newKeySite(t), context.Background()
	def, err := os.ReadFile("../cardigann/testdata/api-unit3d.yml")
	if err != nil {
		t.Fatal(err)
	}
	id, err := st.AddIndexer(ctx, store.Indexer{DefID: "api-unit3d-finto", Origin: "local", Schema: 11, DefSHA: "x", DefYAML: def,
		Name: "Finto", Enabled: true, BaseURL: s.srv.URL + "/", Settings: map[string]string{"apikey": "segreta"}})
	if err != nil {
		t.Fatal(err)
	}
	dataDir := t.TempDir()
	open := func() *Set {
		return New(Options{Store: st, Timeout: time.Second, SearchTimeout: 5 * time.Second, LoginFile: LoginFile(dataDir)})
	}
	want := func(when string, n int32) {
		t.Helper()
		if got := s.logins.Load(); got != n {
			t.Fatalf("%s: %d logins, want %d", when, got, n)
		}
	}
	search := func(set *Set, ok bool) {
		t.Helper()
		rs, sts, err := set.Search(ctx, film)
		if err != nil || (len(rs) > 0) != ok {
			t.Fatalf("%d releases, %v, %+v", len(rs), err, sts)
		}
	}
	searches, a := open(), &Admin{Set: open(), DataDir: dataDir}
	if _, err := a.Test(ctx, id); err != nil {
		t.Fatal(err)
	}
	search(searches, true)
	want("test and search", 1)
	for range 3 {
		loginFiles.Clear() // another process
		search(open(), true)
	}
	want("three restarts", 1)
	if err := a.SetTimeout(ctx, id, 2*time.Second); err != nil {
		t.Fatal(err)
	}
	if err := a.SetSolver(ctx, id, store.SolverNever); err != nil {
		t.Fatal(err)
	}
	search(open(), true)
	want("timeout and solver changed", 1)

	if b, err := os.ReadFile(LoginFile(dataDir)); err != nil || !strings.Contains(string(b), `"bare"`) || strings.Contains(string(b), "segreta") {
		t.Errorf("file of the logins: %v %s", err, b)
	}

	// The key is no longer good: one login, refused, and then nothing.
	s.key.Store("")
	for range 2 {
		loginFiles.Clear()
		search(open(), false)
	}
	want("key refused", 2)

	// A new key logs in once.
	s.key.Store("nuova")
	if err := a.SetSettings(ctx, id, map[string]string{"apikey": "nuova"}); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		loginFiles.Clear()
		search(open(), true)
	}
	want("new key", 3)

	// Settings changed by another road: the mark is of other credentials.
	s.key.Store("terza")
	if err := st.SetIndexerSettings(ctx, id, map[string]string{"apikey": "terza"}); err != nil {
		t.Fatal(err)
	}
	loginFiles.Clear()
	open().logins.change("api-unit3d-finto", func(r *loginRecord) { r.Logins = nil }) // an hour later
	search(open(), true)
	want("key changed in the table", 4)
}
