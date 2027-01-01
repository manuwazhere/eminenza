package cardigann

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// troubledSite is a site with a login (testdata/login.yml) whose answers a
// test decides; it counts the logins.
type troubledSite struct {
	srv *httptest.Server
	mu  sync.Mutex
	// login, test, search, file answer the paths; nil is the good answer.
	login, test, search, file http.HandlerFunc
	logins                    atomic.Int32
	now                       time.Time
}

func newTroubledSite(t *testing.T) *troubledSite {
	s := &troubledSite{now: time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)}
	s.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		defer s.mu.Unlock()
		h, good := http.HandlerFunc(nil), ""
		switch r.URL.Path {
		case "/entra":
			s.logins.Add(1)
			h, good = s.login, `<html>ok</html>`
			http.SetCookie(w, &http.Cookie{Name: "sid", Value: fmt.Sprint(s.logins.Load())})
		case "/index.php":
			h, good = s.test, `<html><a href="logout.php">Esci</a></html>`
		case "/cerca":
			h, good = s.search, `<html><a href="logout.php">Esci</a></html>`
		case "/file":
			h, good = s.file, "d4:infod4:name1:x12:piece lengthi1e6:lengthi1e6:pieces20:aaaaaaaaaaaaaaaaaaaaee"
		}
		if h != nil {
			h(w, r)
			return
		}
		fmt.Fprint(w, good)
	}))
	t.Cleanup(s.srv.Close)
	return s
}

func (s *troubledSite) set(f func()) { s.mu.Lock(); defer s.mu.Unlock(); f() }

func (s *troubledSite) clock() time.Time { return s.now }

func (s *troubledSite) engine(t *testing.T, opts Options) *Engine {
	t.Helper()
	d := loadLogin(t, func(d *Definition) { d.Links = []string{s.srv.URL + "/"} })
	opts.Settings, opts.Now = goodCredentials, s.clock
	e, err := New(d, opts)
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func status(code int) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(code) }
}

func search(e *Engine) error {
	_, err := e.Search(context.Background(), Query{Keywords: "x"})
	return err
}

// A 403 or a page of maintenance during the login is a trouble of the site:
// 15 minutes, 1 hour, 6 hours, and the login goes when the site is back. A
// 401 is a refusal.
func TestTroublesOfTheSiteAreTriedAgain(t *testing.T) {
	maintenance := func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, "<html>in manutenzione</html>") }
	for name, broken := range map[string]func(*troubledSite){
		"403":         func(s *troubledSite) { s.login = status(403) },
		"maintenance": func(s *troubledSite) { s.test = maintenance },
	} {
		t.Run(name, func(t *testing.T) {
			s := newTroubledSite(t)
			broken(s)
			e := s.engine(t, Options{})
			logins := int32(0)
			for _, wait := range []time.Duration{15 * time.Minute, time.Hour, 6 * time.Hour, 6 * time.Hour} {
				logins++
				var we *LoginWaitError
				for range 3 {
					if err := search(e); !errors.As(err, &we) || !we.Until.Equal(s.now.Add(wait)) {
						t.Fatalf("login %d: %v, want a wait of %s", logins, err, wait)
					}
				}
				if s.logins.Load() != logins {
					t.Fatalf("%d logins, want %d", s.logins.Load(), logins)
				}
				s.now = s.now.Add(wait)
			}
			s.set(func() { s.login, s.test = nil, nil })
			if err := search(e); err != nil {
				t.Errorf("the site is back: %v", err)
			}
		})
	}
	s := newTroubledSite(t)
	s.login = status(401)
	e := s.engine(t, Options{})
	for range 3 {
		var le *LoginError
		if err := search(e); !errors.As(err, &le) {
			t.Fatalf("401: %v", err)
		}
		s.now = s.now.Add(24 * time.Hour)
	}
	if s.logins.Load() != 1 {
		t.Errorf("%d logins after a 401, want 1", s.logins.Load())
	}
}

// A 401 or a 403 of the search is a session closed: one new login. One that
// stays after it is a trouble of the site, and makes no login at each search.
func TestSearchRefusedLogsInOnce(t *testing.T) {
	for _, code := range []int{401, 403} {
		s := newTroubledSite(t)
		saved := map[string][]*http.Cookie{strings.TrimPrefix(s.srv.URL, "http://"): {{Name: "sid", Value: "vecchia"}}}
		s.search = func(w http.ResponseWriter, r *http.Request) {
			if c, _ := r.Cookie("sid"); c == nil || c.Value == "vecchia" {
				w.WriteHeader(code)
				return
			}
			fmt.Fprint(w, `<html><a href="logout.php">Esci</a></html>`)
		}
		e := s.engine(t, Options{Session: saved})
		if err := search(e); err != nil || s.logins.Load() != 1 {
			t.Fatalf("%d with an old session: %v, %d logins", code, err, s.logins.Load())
		}
		s.set(func() { s.search = status(code) })
		for range 5 {
			err := search(e)
			if err == nil || !strings.Contains(err.Error(), fmt.Sprint(code)) {
				t.Fatalf("%d after a new login: %v", code, err)
			}
		}
		if s.logins.Load() != 2 {
			t.Errorf("%d logins, want 2", s.logins.Load())
		}
	}
}

// The most logins in any 60 minutes: every way to fail, searches and
// downloads every minute, a restart of the process at each one, the state
// alone kept. Then the user, by hand.
func TestMaxLoginsInAnHour(t *testing.T) {
	closed := func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "/index.php", http.StatusFound) }
	flip := 0
	for name, broken := range map[string]func(*troubledSite){
		"login 403":      func(s *troubledSite) { s.login = status(403) },
		"session closes": func(s *troubledSite) { s.search, s.file = closed, closed },
		"search 403":     func(s *troubledSite) { s.search, s.file = status(403), status(403) },
		"one time in two": func(s *troubledSite) {
			s.search = func(w http.ResponseWriter, r *http.Request) {
				if flip++; flip%2 == 1 {
					w.WriteHeader(403)
					return
				}
				fmt.Fprint(w, `<html><a href="logout.php">Esci</a></html>`)
			}
		},
		"login never answers": func(s *troubledSite) {
			s.login = func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) }
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := newTroubledSite(t)
			broken(s)
			keep := memoryState()
			var at []time.Time
			for range 180 {
				before := s.logins.Load()
				e := s.engine(t, Options{LoginState: keep}) // a restart, no session saved
				search(e)
				e.Get(context.Background(), s.srv.URL+"/file")
				for range s.logins.Load() - before {
					at = append(at, s.now)
				}
				s.now = s.now.Add(time.Minute)
			}
			for i := range at {
				if i >= MaxLogins && at[i].Sub(at[i-MaxLogins]) < time.Hour {
					t.Fatalf("more than %d logins in an hour: %v", MaxLogins, at)
				}
			}
			if len(at) < 2 {
				t.Errorf("%d logins in 3 hours: never tried again", len(at))
			}
			// The user starts again ten times in a minute.
			s.now = s.now.Add(2 * time.Hour)
			before := s.logins.Load()
			for range 10 {
				keep(func(l *LoginState) { l.Reset() })
				s.engine(t, Options{LoginState: keep}).Search(ByHand(context.Background()), Query{Keywords: "x"})
			}
			if n := s.logins.Load() - before; n != MaxLoginsByHand {
				t.Errorf("%d logins by hand, want %d", n, MaxLoginsByHand)
			}
		})
	}
}

// A site that is down never sees the credentials: no login counted, no wait.
func TestSiteDownIsNotALogin(t *testing.T) {
	s := newTroubledSite(t)
	keep := memoryState()
	e := s.engine(t, Options{LoginState: keep})
	s.srv.Close()
	for range 10 {
		var we *LoginWaitError
		if err := search(e); err == nil || errors.As(err, &we) {
			t.Fatalf("site down: %v", err)
		}
	}
	keep(func(l *LoginState) {
		if len(l.Logins) != 0 {
			t.Errorf("%d logins counted", len(l.Logins))
		}
	})
}

// The download opens again a session that closed, once, and says it when it
// is not enough; a page with the session open is not worth a login.
func TestDownloadLogsInAgain(t *testing.T) {
	s := newTroubledSite(t)
	e := s.engine(t, Options{})
	if err := search(e); err != nil {
		t.Fatal(err)
	}
	link := s.srv.URL + "/file"
	loginPage := func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, "<html>entra</html>") }
	good := "d4:infod4:name1:x12:piece lengthi1e6:lengthi1e6:pieces20:aaaaaaaaaaaaaaaaaaaaee"
	s.set(func() {
		s.file = func(w http.ResponseWriter, r *http.Request) {
			if c, _ := r.Cookie("sid"); c == nil || c.Value == "1" {
				loginPage(w, r)
				return
			}
			fmt.Fprint(w, good)
		}
	})
	if _, b, err := e.Get(context.Background(), link); err != nil || string(b) != good || s.logins.Load() != 2 {
		t.Fatalf("session closed: %v, %d bytes, %d logins", err, len(b), s.logins.Load())
	}
	s.set(func() {
		s.file = func(w http.ResponseWriter, _ *http.Request) {
			fmt.Fprint(w, `<html><a href="logout.php">Esci</a> non c'è</html>`)
		}
	})
	if _, _, err := e.Get(context.Background(), link); err == nil || s.logins.Load() != 2 {
		t.Errorf("a release gone, with the session open: %v, %d logins", err, s.logins.Load())
	}
	s.set(func() { s.file = loginPage })
	if _, _, err := e.Get(context.Background(), link); err == nil || !strings.Contains(err.Error(), "login") || s.logins.Load() != 3 {
		t.Errorf("still the page of the login: %v, %d logins", err, s.logins.Load())
	}
}

// The selector of the test of the login is looked for only in HTML.
func TestSessionOfAJSONAnswer(t *testing.T) {
	s := newTroubledSite(t)
	s.search = func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"data":[]}`)
	}
	e := s.engine(t, Options{})
	if err := search(e); err != nil || s.logins.Load() != 1 {
		t.Errorf("JSON answer: %v, %d logins", err, s.logins.Load())
	}
}

// A login put off, for the wait or for the most logins in an hour, leaves the
// session as it was: when the site is back the searches work at once, with no
// login more (message 531, part 2, 1).
func TestALoginPutOffLeavesTheSessionOpen(t *testing.T) {
	loginPage := func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, "<html>entra</html>") }
	good := func(s *troubledSite) { s.set(func() { s.search, s.file = nil, nil }) }
	for name, c := range map[string]struct {
		logins int32
		bad    func(*testing.T, *troubledSite, *Engine)
	}{
		"wait": {2, func(t *testing.T, s *troubledSite, e *Engine) {
			s.set(func() { s.search = status(403) })
			for range 2 {
				if search(e) == nil {
					t.Fatal("a 403 is no error")
				}
			}
		}},
		"most logins in an hour": {MaxLogins, func(t *testing.T, s *troubledSite, e *Engine) {
			for range MaxLogins - 1 {
				s.set(func() { s.search = status(403) })
				search(e)
				good(s)
				if err := search(e); err != nil { // no wait left, the logins of the hour stay
					t.Fatal(err)
				}
			}
			s.set(func() { s.search = status(403) })
			for range 2 {
				if err := search(e); err == nil || !strings.Contains(err.Error(), "già 3 login") {
					t.Fatalf("over the most logins: %v", err)
				}
			}
		}},
		"downloads": {2, func(t *testing.T, s *troubledSite, e *Engine) {
			s.set(func() { s.file = loginPage })
			for range 3 {
				if _, _, err := e.Get(context.Background(), s.srv.URL+"/file"); err == nil {
					t.Fatal("a page is no error")
				}
			}
		}},
		"login asked for": {2, func(t *testing.T, s *troubledSite, e *Engine) {
			s.set(func() { s.search = status(403) })
			search(e)
			var we *LoginWaitError
			if err := e.Login(context.Background()); !errors.As(err, &we) {
				t.Fatalf("a login in the wait: %v", err)
			}
		}},
	} {
		t.Run(name, func(t *testing.T) {
			s := newTroubledSite(t)
			e := s.engine(t, Options{})
			if err := search(e); err != nil {
				t.Fatal(err)
			}
			c.bad(t, s, e)
			good(s)
			if err := search(e); err != nil {
				t.Errorf("the site is back, the session open: %v", err)
			}
			if _, _, err := e.Get(context.Background(), s.srv.URL+"/file"); err != nil {
				t.Errorf("download: %v", err)
			}
			if n := s.logins.Load(); n != c.logins {
				t.Errorf("%d logins, want %d", n, c.logins)
			}
		})
	}
}

// gate holds the answers of the first searches until all of them are there.
type gate struct {
	Doer
	left atomic.Int32
	all  sync.WaitGroup
}

func (g *gate) Do(r *http.Request) (*http.Response, error) {
	resp, err := g.Doer.Do(r)
	if r.URL.Path == "/cerca" && g.left.Add(-1) >= 0 {
		g.all.Done()
		g.all.Wait()
	}
	return resp, err
}

// Three searches that find the session closed at once make one login, and
// when it does not hold they count one trouble: 15 minutes, not 6 hours. The
// next login that does not hold is the second (message 531, part 2, 2).
func TestSearchesAtOnceCountOneTrouble(t *testing.T) {
	s := newTroubledSite(t)
	keep := memoryState()
	g := &gate{}
	e := s.engine(t, Options{LoginState: keep, Wrap: func(d Doer) Doer { g.Doer = d; return g }})
	if err := search(e); err != nil {
		t.Fatal(err)
	}
	s.set(func() { s.search = status(403) })
	for i, wait := range []time.Duration{15 * time.Minute, time.Hour} {
		g.all.Add(3)
		g.left.Store(3)
		var wg sync.WaitGroup
		for range 3 {
			wg.Go(func() {
				var we *LoginWaitError
				if err := search(e); !errors.As(err, &we) || !we.Until.Equal(s.now.Add(wait)) {
					t.Errorf("round %d: %v, want a wait of %s", i+1, err, wait)
				}
			})
		}
		wg.Wait()
		keep(func(l *LoginState) {
			if w := l.Until.Sub(s.now); w != wait || l.Fails != i+1 || s.logins.Load() != int32(i+2) {
				t.Errorf("round %d: wait %s, %d troubles, %d logins", i+1, w, l.Fails, s.logins.Load())
			}
		})
		s.now = s.now.Add(wait)
	}
}
