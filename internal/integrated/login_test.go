package integrated

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/cardigann"
	"github.com/manuwazhere/eminenza/internal/catalog"
	"github.com/manuwazhere/eminenza/internal/store"
)

const (
	loginUser = "mario"
	loginPass = "Segret0-Del-Test"
)

// loginSite is the made-up tracker of testdata/finto-login.yml.
type loginSite struct {
	srv    *httptest.Server
	mu     sync.Mutex
	sid    string
	n      int
	logins int
	// hold, when set, is called before each answer, once it is worked out.
	hold func(path string, open bool)
}

func newLoginSite(t *testing.T) *loginSite {
	s := &loginSite{}
	s.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, cerr := r.Cookie("sid")
		s.mu.Lock()
		open := cerr == nil && s.sid != "" && c.Value == s.sid
		hold := s.hold
		s.mu.Unlock()
		if hold == nil {
			hold = func(string, bool) {}
		}
		if r.URL.Path != "/entra" {
			hold(r.URL.Path, open)
		}
		switch r.URL.Path {
		case "/entra":
			r.ParseForm()
			s.mu.Lock()
			s.logins++
			ok := r.Form.Get("uid") == loginUser && r.Form.Get("pwd") == loginPass
			if ok {
				s.n++
				s.sid = fmt.Sprintf("s%d", s.n)
			}
			sid := s.sid
			s.mu.Unlock()
			hold(r.URL.Path, ok)
			if !ok {
				fmt.Fprint(w, `<html><span class="errore">Credenziali non valide</span></html>`)
				return
			}
			http.SetCookie(w, &http.Cookie{Name: "sid", Value: sid})
			http.Redirect(w, r, "/index.php", http.StatusFound)
		case "/index.php":
			if open {
				fmt.Fprint(w, `<html><a href="logout.php">Esci</a></html>`)
				return
			}
			fmt.Fprint(w, `<html>entra</html>`)
		case "/cerca":
			if !open {
				http.Redirect(w, r, "/index.php", http.StatusFound)
				return
			}
			fmt.Fprint(w, `<html><a href="logout.php">Esci</a><table><tr class="riga"><td><a class="nome" href="/t/1">Il Film 2024 1080p WEB-DL ITA</a></td>
<td><a class="magnet" href="magnet:?xt=urn:btih:00112233445566778899aabbccddeeff00112233&dn=x">m</a></td><td class="dim">2 GB</td><td class="semi">9</td><td class="peer">1</td></tr></table></html>`)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(s.srv.Close)
	return s
}

func (s *loginSite) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.logins
}

// loginCatalog writes a catalog with the definition of the made-up tracker
// at the address of s.
func loginCatalog(t *testing.T, s *loginSite) (string, []byte) {
	t.Helper()
	b, err := os.ReadFile("testdata/finto-login.yml")
	if err != nil {
		t.Fatal(err)
	}
	def := []byte(strings.Replace(string(b), "https://finto-login.example/", s.srv.URL+"/", 1))
	dataDir := t.TempDir()
	dir := catalog.Folder(dataDir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "finto-login.yml"), def, 0o644); err != nil {
		t.Fatal(err)
	}
	list, _ := json.Marshal([]catalog.Entry{{ID: "finto-login", Name: "finto-login", Type: "private", SHA: catalog.BlobSHA(def)}})
	if err := os.WriteFile(filepath.Join(dir, "elenco.json"), list, 0o644); err != nil {
		t.Fatal(err)
	}
	return dataDir, def
}

// The test search of «Prova e aggiungi» logs in; the session goes into the
// table with the indexer, and a Set made again (a restart) searches with it,
// without a login.
func TestAddLogsInAndKeepsTheSession(t *testing.T) {
	st, s := openStore(t), newLoginSite(t)
	dataDir, _ := loginCatalog(t, s)
	a := &Admin{Set: New(Options{Store: st, Timeout: time.Second, SearchTimeout: 5 * time.Second}), DataDir: dataDir}
	ctx := context.Background()
	ix, pr, err := a.Add(ctx, "finto-login", AddOptions{Settings: map[string]string{"username": loginUser, "password": loginPass}})
	if err != nil || pr.Count != 1 {
		t.Fatalf("add: %v, %+v", err, pr)
	}
	cookies, err := st.IndexerCookies(ctx, ix.ID)
	host := strings.TrimPrefix(s.srv.URL, "http://")
	if c := cookies[cardigann.SessionHost(host)]; err != nil || len(c.Cookies) != 1 || c.Cookies[0].Value != "s1" {
		t.Fatalf("session in the table: %v, %v", cookies, err)
	}
	if _, _, err := New(Options{Store: st}).Search(ctx, film); err != nil {
		t.Fatal(err)
	}
	if n := s.count(); n != 1 {
		t.Errorf("%d logins, want 1", n)
	}
	if _, _, err := a.Add(ctx, "finto-login", AddOptions{Settings: map[string]string{"info": "x"}}); err == nil {
		t.Error("an info notice taken as a setting")
	}
}

// Credentials refused: the add says the message of the site and adds
// nothing; an indexer in the table with them is in error with the message,
// and the next searches do not log in again.
func TestWrongCredentials(t *testing.T) {
	st, s := openStore(t), newLoginSite(t)
	dataDir, def := loginCatalog(t, s)
	var logs bytes.Buffer
	set := New(Options{Store: st, Timeout: time.Second, SearchTimeout: 5 * time.Second, Log: slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))})
	a := &Admin{Set: set, DataDir: dataDir}
	ctx := context.Background()
	wrong := map[string]string{"username": loginUser, "password": "Sbagliata-" + loginPass}
	_, _, err := a.Add(ctx, "finto-login", AddOptions{Settings: wrong})
	var le *cardigann.LoginError
	if !errors.As(err, &le) || le.Message != "Credenziali non valide" {
		t.Fatalf("add with wrong credentials: %v", err)
	}
	if rows, _ := st.Indexers(ctx); len(rows) != 0 {
		t.Fatalf("added with wrong credentials: %v", rows)
	}
	id, err := st.AddIndexer(ctx, store.Indexer{DefID: "finto-login", Origin: "catalog", Schema: 11, DefSHA: catalog.BlobSHA(def), DefYAML: def,
		Name: "Finto", Enabled: true, Settings: wrong})
	if err != nil {
		t.Fatal(err)
	}
	before := s.count()
	for i := 0; i < 3; i++ {
		set.Search(ctx, film)
	}
	if n := s.count() - before; n != 1 {
		t.Errorf("%d logins in 3 searches, want 1", n)
	}
	ix, _ := st.FindIndexer(ctx, fmt.Sprint(id))
	if ix.LastOK || ix.LastError != "login rifiutato dal sito: Credenziali non valide" {
		t.Errorf("last search %v %q", ix.LastOK, ix.LastError)
	}
	if strings.Contains(logs.String(), loginPass) || strings.Contains(ix.LastError, loginPass) {
		t.Errorf("the password is in the log or in the error:\n%s", logs.String())
	}
}

// SetSettings: a password left empty keeps the one saved, the session is
// forgotten, the next search logs in with the new values.
func TestSetSettings(t *testing.T) {
	st, s := openStore(t), newLoginSite(t)
	dataDir, _ := loginCatalog(t, s)
	set := New(Options{Store: st, Timeout: time.Second, SearchTimeout: 5 * time.Second})
	a := &Admin{Set: set, DataDir: dataDir}
	ctx := context.Background()
	ix, _, err := a.Add(ctx, "finto-login", AddOptions{Settings: map[string]string{"username": loginUser, "password": loginPass}})
	if err != nil {
		t.Fatal(err)
	}
	if err := a.SetSettings(ctx, ix.ID, map[string]string{"username": loginUser, "password": "", "freeleech": "true"}); err != nil {
		t.Fatal(err)
	}
	got, _ := st.FindIndexer(ctx, fmt.Sprint(ix.ID))
	if got.Settings["password"] != loginPass || got.Settings["freeleech"] != "true" {
		t.Errorf("settings %v", got.Settings)
	}
	if cookies, _ := st.IndexerCookies(ctx, ix.ID); len(cookies) != 0 {
		t.Errorf("session kept after the change: %v", cookies)
	}
	before := s.count()
	if _, _, err := set.Search(ctx, film); err != nil {
		t.Fatal(err)
	}
	if n := s.count() - before; n != 1 {
		t.Errorf("%d logins after the change, want 1", n)
	}
	if err := a.SetSettings(ctx, ix.ID, map[string]string{"freeleech": "forse"}); err == nil {
		t.Error("a checkbox «forse» taken")
	}
}

// The test search writes a line with how it went (esito 476): requests by
// host, rows read and kept; never the credentials or an address.
func TestProbeLogsHowItWent(t *testing.T) {
	st, s := openStore(t), newLoginSite(t)
	dataDir, _ := loginCatalog(t, s)
	var logs bytes.Buffer
	set := New(Options{Store: st, Timeout: time.Second, SearchTimeout: 5 * time.Second, Log: slog.New(slog.NewTextHandler(&logs, nil))})
	a := &Admin{Set: set, DataDir: dataDir}
	if _, _, err := a.Add(context.Background(), "finto-login", AddOptions{Settings: map[string]string{"username": loginUser, "password": loginPass}}); err != nil {
		t.Fatal(err)
	}
	line := logs.String()
	host := strings.TrimPrefix(s.srv.URL, "http://")
	if !strings.Contains(line, `msg="indexer test search" definition=finto-login outcome=found count=1`) ||
		!strings.Contains(line, "POST "+host+" ") || !strings.Contains(line, "rows 1 kept 1") {
		t.Errorf("log:\n%s", line)
	}
	if strings.Contains(line, loginPass) || strings.Contains(line, loginUser) || strings.Contains(line, "/entra") || strings.Contains(line, "/cerca") {
		t.Errorf("credentials or a path in the log:\n%s", line)
	}
}

// A test search whose engine is not built (a definition saved and no longer
// readable) writes its line too (proposal (c) of outcome 481), with
// outcome="not built" and without the reason, which stays in the row.
func TestProbeLogsAnEngineNotBuilt(t *testing.T) {
	ctx := context.Background()
	st := openStore(t)
	var logs bytes.Buffer
	set := New(Options{Store: st, Timeout: time.Second, SearchTimeout: 5 * time.Second, Log: slog.New(slog.NewTextHandler(&logs, nil))})
	a := &Admin{Set: set, DataDir: t.TempDir()}
	def := []byte("id: rotta\nname: [non chiusa\n")
	id, err := st.AddIndexer(ctx, store.Indexer{DefID: "rotta", Origin: "catalog", Schema: 11, DefSHA: catalog.BlobSHA(def), DefYAML: def, Name: "Rotta", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.Test(ctx, id); err == nil {
		t.Fatal("a definition that is not readable was tested")
	}
	line := logs.String()
	if !strings.Contains(line, `msg="indexer test search" definition=rotta outcome="not built"`) || strings.Contains(line, "non più leggibile") {
		t.Errorf("log:\n%s", line)
	}
	rows, err := st.Indexers(ctx)
	if err != nil || len(rows) != 1 || !strings.Contains(rows[0].LastError, "non più leggibile") {
		t.Errorf("the reason is not in the row: %+v, %v", rows, err)
	}
}
