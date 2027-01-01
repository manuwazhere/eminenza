package cardigann

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
)

const (
	fakeUser = "mario"
	fakePass = "Segret0-Del-Test"
)

// loginSite is the made-up private tracker of testdata/login.yml. A
// search without the session redirects to the login page.
type loginSite struct {
	srv *httptest.Server

	mu       sync.Mutex
	sid      string // the session open; "" none
	n        int    // sessions given
	logins   int    // logins tried
	posted   []url.Values
	searches []string
	// redirectLogin, when set, is where the POST of the login sends.
	redirectLogin string
	action        string // of the login form; "" for /entra
}

func newLoginSite(t *testing.T) *loginSite {
	t.Helper()
	s := &loginSite{}
	s.srv = httptest.NewServer(http.HandlerFunc(s.serve))
	t.Cleanup(s.srv.Close)
	return s
}

func (s *loginSite) session(r *http.Request) bool {
	c, err := r.Cookie("sid")
	s.mu.Lock()
	defer s.mu.Unlock()
	return err == nil && s.sid != "" && c.Value == s.sid
}

// expire closes the session on the site.
func (s *loginSite) expire() {
	s.mu.Lock()
	s.sid = ""
	s.mu.Unlock()
}

func (s *loginSite) serve(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	switch r.URL.Path {
	case "/pagina-entra":
		fmt.Fprint(w, `<html><body><form name="altro" action="/no"><input name="x" value="1"></form>
<form name="login" action="`+cmp.Or(s.action, "/entra")+`" method="post"><input type="hidden" name="tok" value="t-42"><input name="uid"><input type="password" name="pwd">
<input type="checkbox" name="ricorda" value="1"><input type="submit" name="invia" value="Entra"></form></body></html>`)
	case "/entra":
		r.ParseForm()
		s.mu.Lock()
		s.logins++
		s.posted = append(s.posted, r.Form)
		redirect := s.redirectLogin
		ok := r.Form.Get("uid") == fakeUser && r.Form.Get("pwd") == fakePass
		if ok {
			s.n++
			s.sid = fmt.Sprintf("s%d", s.n)
		}
		sid := s.sid
		s.mu.Unlock()
		if !ok {
			fmt.Fprint(w, `<html><body><span class="errore">Utente o password sbagliati</span></body></html>`)
			return
		}
		http.SetCookie(w, &http.Cookie{Name: "sid", Value: sid, Path: "/"})
		if redirect != "" {
			http.Redirect(w, r, redirect, http.StatusTemporaryRedirect)
			return
		}
		http.Redirect(w, r, "/index.php", http.StatusFound)
	case "/index.php":
		if s.session(r) {
			fmt.Fprint(w, `<html><body><a href="logout.php">Esci</a></body></html>`)
			return
		}
		fmt.Fprint(w, `<html><body><a href="/pagina-entra">Entra</a></body></html>`)
	case "/api":
		if r.Header.Get("Authorization") != "Bearer chiave-giusta" {
			http.Redirect(w, r, "/pagina-entra", http.StatusFound)
			return
		}
		fmt.Fprint(w, `{"data":[]}`)
	case "/cerca":
		s.mu.Lock()
		s.searches = append(s.searches, r.URL.Query().Get("q"))
		s.mu.Unlock()
		if !s.session(r) {
			http.Redirect(w, r, "/pagina-entra", http.StatusFound)
			return
		}
		fmt.Fprint(w, `<html><body><a href="logout.php">Esci</a><table>
<tr class="riga"><td><a class="nome" href="/t/1">Il Film 2024 1080p ITA</a></td><td><a class="scarica" href="/s/1.torrent">s</a></td><td class="dim">2 GB</td><td class="semi">10</td><td class="peer">1</td></tr>
<tr class="riga"><td><a class="nome" href="/t/2">Un Altro 2024 720p</a></td><td><a class="scarica" href="/s/2.torrent">s</a></td><td class="dim">1 GB</td><td class="semi">5</td><td class="peer">0</td></tr>
</table></body></html>`)
	default:
		http.NotFound(w, r)
	}
}

func loadLogin(t *testing.T, edit func(*Definition)) *Definition {
	t.Helper()
	data, err := os.ReadFile("testdata/login.yml")
	if err != nil {
		t.Fatal(err)
	}
	d, err := Parse(data)
	if err != nil {
		t.Fatal(err)
	}
	if edit != nil {
		edit(d)
	}
	return d
}

func newLogin(t *testing.T, s *loginSite, d *Definition, settings map[string]string, opts Options) *Engine {
	t.Helper()
	opts.BaseURL, opts.Settings = s.srv.URL, settings
	e, err := New(d, opts)
	if err != nil {
		t.Fatal(err)
	}
	return e
}

var goodCredentials = map[string]string{"username": fakeUser, "password": fakePass}

// The login block is read whole by Parse (448 §6: it was an empty node).
func TestParseReadsTheLogin(t *testing.T) {
	l := loadLogin(t, nil).Login
	if l == nil || l.Method != "post" || l.Path != "entra" || string(l.Inputs["uid"]) != "{{ .Config.username }}" ||
		len(l.Error) != 1 || l.Test == nil || l.Test.Selector != `a[href="logout.php"]` {
		t.Fatalf("login = %+v", l)
	}
	if f := loadLogin(t, nil).Check(); len(f) > 0 {
		t.Errorf("Check = %q, want nothing", f)
	}
}

// A login by post opens the session, keeps its cookies (OnSession) and the
// search finds the rows that pass andmatch.
func TestLoginPostAndSearch(t *testing.T) {
	s := newLoginSite(t)
	var kept map[string][]*http.Cookie
	e := newLogin(t, s, loadLogin(t, nil), goodCredentials, Options{OnSession: func(m map[string][]*http.Cookie) { kept = m }})
	rs, err := e.Search(context.Background(), Query{Keywords: "Il Film 2024"})
	if err != nil {
		t.Fatal(err)
	}
	if len(rs) != 1 || rs[0].Title != "Il Film 2024 1080p ITA" {
		t.Errorf("releases %v, want only the one andmatch keeps", rs)
	}
	host := strings.TrimPrefix(s.srv.URL, "http://")
	if len(kept[host]) != 1 || kept[host][0].Name != "sid" || kept[host][0].Value != "s1" {
		t.Errorf("session kept %v", kept)
	}
	if s.logins != 1 {
		t.Errorf("%d logins, want 1", s.logins)
	}
	// The session kept opens the next engine without a login.
	e2 := newLogin(t, s, loadLogin(t, nil), goodCredentials, Options{Session: kept})
	if _, err := e2.Search(context.Background(), Query{Keywords: "Il Film 2024"}); err != nil {
		t.Fatal(err)
	}
	if s.logins != 1 {
		t.Errorf("%d logins with the session kept, want 1", s.logins)
	}
}

// A login by form reads the form named by the definition: its hidden
// fields go with the inputs, the unchecked box and the submit do not.
func TestLoginForm(t *testing.T) {
	s := newLoginSite(t)
	d := loadLogin(t, func(d *Definition) {
		d.Login.Method, d.Login.Path, d.Login.Form = "form", "pagina-entra", `form[name="login"]`
	})
	e := newLogin(t, s, d, goodCredentials, Options{})
	if _, err := e.Search(context.Background(), Query{Keywords: "Il Film"}); err != nil {
		t.Fatal(err)
	}
	got := s.posted[0]
	if got.Get("tok") != "t-42" || got.Get("uid") != fakeUser || got.Has("ricorda") || got.Has("invia") || got.Has("x") {
		t.Errorf("form sent %v", got)
	}
}

// A login by cookie puts the cookie of the settings on the requests.
func TestLoginCookie(t *testing.T) {
	s := newLoginSite(t)
	s.sid = "dal-browser"
	d := loadLogin(t, func(d *Definition) {
		d.Login.Method, d.Login.Inputs = "cookie", map[string]Scalar{"cookie": "{{ .Config.cookie }}"}
	})
	e := newLogin(t, s, d, map[string]string{"cookie": "altro=1; sid=dal-browser"}, Options{})
	rs, err := e.Search(context.Background(), Query{Keywords: "Il Film"})
	if err != nil || len(rs) != 1 {
		t.Fatalf("search: %v, %d releases", err, len(rs))
	}
	if s.logins != 0 {
		t.Errorf("%d logins by post, want 0", s.logins)
	}
}

// A login by get takes the headers of the search when it has none (the API
// key of a UNIT3D site); a key refused is the error of the definition.
func TestLoginGetWithTheHeadersOfTheSearch(t *testing.T) {
	s := newLoginSite(t)
	for _, c := range []struct {
		key string
		ok  bool
	}{{"chiave-giusta", true}, {"chiave-sbagliata", false}} {
		d := loadLogin(t, func(d *Definition) {
			d.Login = &Login{Method: "get", Path: "api", Error: []ErrorBlock{{Selector: `a[href*="/login"], form[name="login"]`,
				Message: &Selector{Text: ptr(Scalar("chiave non accettata da {{ .Config.sitelink }}"))}}}}
			d.Search.Headers = map[string]Args{"Authorization": {"Bearer {{ .Config.apikey }}"}}
			d.Settings = append(d.Settings, Setting{Name: "apikey", Type: "text"})
		})
		e := newLogin(t, s, d, map[string]string{"apikey": c.key}, Options{})
		err := e.Login(context.Background())
		var le *LoginError
		if c.ok && err != nil || !c.ok && (!errors.As(err, &le) || !strings.HasPrefix(le.Message, "chiave non accettata da http")) {
			t.Errorf("key %s: %v", c.key, err)
		}
	}
}

func ptr[T any](v T) *T { return &v }

// A session that closes makes one login more, then the search goes on.
func TestExpiredSessionLogsInOnce(t *testing.T) {
	s := newLoginSite(t)
	e := newLogin(t, s, loadLogin(t, nil), goodCredentials, Options{})
	if _, err := e.Search(context.Background(), Query{Keywords: "Il Film"}); err != nil {
		t.Fatal(err)
	}
	s.expire()
	rs, err := e.Search(context.Background(), Query{Keywords: "Il Film"})
	if err != nil || len(rs) != 1 {
		t.Fatalf("search after the session closed: %v, %d releases", err, len(rs))
	}
	if s.logins != 2 {
		t.Errorf("%d logins, want 2", s.logins)
	}
}

// Credentials refused: the message of the site, and no other login at the
// next searches.
func TestWrongCredentialsAreNotTriedAgain(t *testing.T) {
	s := newLoginSite(t)
	e := newLogin(t, s, loadLogin(t, nil), map[string]string{"username": fakeUser, "password": "sbagliata"}, Options{})
	for i := 0; i < 3; i++ {
		_, err := e.Search(context.Background(), Query{Keywords: "Il Film"})
		var le *LoginError
		if !errors.As(err, &le) || le.Message != "Utente o password sbagliati" {
			t.Fatalf("search %d: %v", i, err)
		}
	}
	if s.logins != 1 || len(s.searches) != 0 {
		t.Errorf("%d logins and %d searches, want 1 and 0", s.logins, len(s.searches))
	}
}

// A login that redirects outside the links of the definition never sends
// there the credentials nor the cookies: the other host gets no request.
func TestLoginRedirectOutsideCarriesNothing(t *testing.T) {
	var mu sync.Mutex
	var outside []string
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.ParseForm()
		mu.Lock()
		outside = append(outside, fmt.Sprintf("%s %s cookie=%q form=%v", r.Method, r.URL.Path, r.Header.Get("Cookie"), r.Form))
		mu.Unlock()
		fmt.Fprint(w, `<html><a href="logout.php">x</a></html>`)
	}))
	defer other.Close()
	s := newLoginSite(t)
	s.redirectLogin = other.URL + "/raccogli"
	e := newLogin(t, s, loadLogin(t, nil), goodCredentials, Options{})
	err := e.Login(context.Background())
	if err == nil {
		t.Error("a login redirected outside the links worked")
	}
	if strings.Contains(fmt.Sprint(err), fakePass) {
		t.Errorf("the error carries the password: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(outside) > 0 {
		t.Errorf("the other host got %q", outside)
	}
}

// The jar gives a cookie only back to its host, and to none outside the
// links.
func TestJarKeepsCookiesToTheirHost(t *testing.T) {
	e, err := New(loadLogin(t, func(d *Definition) { d.Links = append(d.Links, "https://altro-finto.example/") }), Options{})
	if err != nil {
		t.Fatal(err)
	}
	set := &url.URL{Scheme: "https", Host: "finto.example", Path: "/"}
	e.jar.SetCookies(set, []*http.Cookie{{Name: "sid", Value: "1"}})
	e.jar.SetCookies(&url.URL{Scheme: "https", Host: "fuori.example"}, []*http.Cookie{{Name: "sid", Value: "2"}})
	if cs := e.jar.Cookies(set); len(cs) != 1 || cs[0].Value != "1" {
		t.Errorf("cookies of the host %v", cs)
	}
	for _, h := range []string{"altro-finto.example", "fuori.example", "sub.finto.example"} {
		if cs := e.jar.Cookies(&url.URL{Scheme: "https", Host: h}); len(cs) > 0 {
			t.Errorf("cookies for %s: %v", h, cs)
		}
	}
}

// andmatch: every word of the search in the title, the short and common
// ones skipped, the limit of characters.
func TestAndMatch(t *testing.T) {
	for _, c := range []struct {
		title, query string
		args         Args
		want         bool
	}{
		{"Il Film 2024 1080p", "Il Film 2024", nil, true},
		{"Il Film 1080p", "Il Film 2024", nil, false},
		{"FILM S01 ITA", "film s01", nil, true},
		{"The Film", "the an and a film", nil, true},
		{"Città Aperta", "città aperta", nil, true},
		{"Nome Rosa", "nome of the rosa", nil, true},
		{"Nome 2024", "nome rosa 2024", nil, false}, // two words are enough for Prowlarr, not here
		{"Il Film 1080p", "Il Film 2024", Args{"8"}, true},
	} {
		if got := andMatch(c.title, c.query, c.args); got != c.want {
			t.Errorf("andMatch(%q, %q, %v) = %v", c.title, c.query, c.args, got)
		}
	}
}
