package integrated

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/cardigann"
	"github.com/manuwazhere/eminenza/internal/store"
)

// loginRow is an indexer of the made-up tracker with a login, in a data
// folder of its own.
func loginRow(t *testing.T, st *store.Store, s *loginSite, settings map[string]string, solverMode string) (string, int64) {
	t.Helper()
	dataDir, def := loginCatalog(t, s)
	id, err := st.AddIndexer(context.Background(), store.Indexer{DefID: "finto-login", Origin: "catalog", Schema: 11, DefSHA: "x", DefYAML: def,
		Name: "Finto", Enabled: true, Settings: settings, Solver: solverMode})
	if err != nil {
		t.Fatal(err)
	}
	return dataDir, id
}

var goodLogin = map[string]string{"username": loginUser, "password": loginPass}

// Credentials refused stay refused after a restart; «Prova» and the same
// settings saved again start from nothing, in the Set of the searches too,
// which is not the one of the page. The logins of the hour stay counted.
func TestLoginStateOutlivesARestart(t *testing.T) {
	st, s := openStore(t), newLoginSite(t)
	wrong := map[string]string{"username": loginUser, "password": "Sbagliata-" + loginPass}
	dataDir, id := loginRow(t, st, s, wrong, "")
	ctx := context.Background()
	open := func() *Set {
		return New(Options{Store: st, Timeout: time.Second, SearchTimeout: 5 * time.Second, LoginFile: LoginFile(dataDir)})
	}
	for range 5 {
		loginFiles.Clear() // another process
		open().Search(ctx, film)
	}
	if n := s.count(); n != 1 {
		t.Fatalf("%d logins in 5 restarts, want 1", n)
	}
	searches, a := open(), &Admin{Set: open(), DataDir: dataDir}
	searches.Search(ctx, film)
	if err := a.SetSettings(ctx, id, wrong); err != nil {
		t.Fatal(err)
	}
	searches.Search(ctx, film)
	if n := s.count(); n != 2 {
		t.Errorf("%d logins after the same settings saved again, want 2", n)
	}
	var le *cardigann.LoginError
	var we *cardigann.LoginWaitError
	for i := range 3 {
		if _, err := a.Test(ctx, id); !errors.As(err, &le) {
			t.Errorf("test %d: %v", i, err)
		}
	}
	for range 3 {
		if _, err := a.Test(ctx, id); !errors.As(err, &we) {
			t.Errorf("a test over the most logins: %v", err)
		}
	}
	if n := s.count(); n != cardigann.MaxLoginsByHand {
		t.Errorf("%d logins, want %d", n, cardigann.MaxLoginsByHand)
	}
	b, err := os.ReadFile(LoginFile(dataDir))
	if err != nil || strings.Contains(string(b), loginPass) || strings.Contains(string(b), loginUser) {
		t.Errorf("file of the logins: %v %s", err, b)
	}
}

// «Prova» closes the saved session and opens a new one, which the searches
// use without a login of their own.
func TestProbeStartsFromNothing(t *testing.T) {
	st, s := openStore(t), newLoginSite(t)
	dataDir, id := loginRow(t, st, s, goodLogin, "")
	ctx := context.Background()
	opts := Options{Store: st, Timeout: time.Second, SearchTimeout: 5 * time.Second, LoginFile: LoginFile(dataDir)}
	searches, a := New(opts), &Admin{Set: New(opts), DataDir: dataDir}
	if rs, _, err := searches.Search(ctx, film); err != nil || len(rs) != 1 {
		t.Fatalf("%d releases, %v", len(rs), err)
	}
	if _, err := a.Test(ctx, id); err != nil || s.count() != 2 {
		t.Fatalf("test: %v, %d logins, want 2", err, s.count())
	}
	if rs, _, err := searches.Search(ctx, film); err != nil || len(rs) != 1 || s.count() != 2 {
		t.Errorf("search after the test: %d releases, %v, %d logins", len(rs), err, s.count())
	}
}

// Searches at once make one engine, so one login.
func TestSearchesAtOnceLogInOnce(t *testing.T) {
	st, s := openStore(t), newLoginSite(t)
	loginRow(t, st, s, map[string]string{"username": loginUser, "password": "no"}, "")
	set := New(Options{Store: st, Timeout: time.Second, SearchTimeout: 5 * time.Second})
	var wg sync.WaitGroup
	for range 6 {
		wg.Go(func() { set.Search(context.Background(), film) })
	}
	wg.Wait()
	if n := s.count(); n != 1 {
		t.Errorf("%d logins, want 1", n)
	}
}

// With a login the solver, «always» too, only gets the clearance: the
// session goes with the request, and is not opened again at each search.
func TestSolverAlwaysWithALogin(t *testing.T) {
	st, s := openStore(t), newLoginSite(t)
	var calls atomic.Int32
	guest := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		fmt.Fprint(w, `{"status":"ok","solution":{"status":200,"response":"<html>entra</html>","userAgent":"x"}}`)
	}))
	defer guest.Close()
	loginRow(t, st, s, goodLogin, store.SolverAlways)
	set := New(Options{Store: st, SolverURL: guest.URL, Timeout: time.Second, SearchTimeout: 5 * time.Second})
	for range 3 {
		if rs, sts, err := set.Search(context.Background(), film); err != nil || len(rs) != 1 {
			t.Fatalf("%d releases, %v, %v", len(rs), err, sts)
		}
	}
	if s.count() != 1 || calls.Load() != 0 {
		t.Errorf("%d logins and %d pages through the solver, want 1 and 0", s.count(), calls.Load())
	}
}

// A login begun before the settings were saved, or before «Prova», ends after:
// whatever it says is of before. No refusal, no wait and no session of its
// own go in the new state; only its login is counted (message 531, part 2, 3).
func TestALoginOfBeforeDoesNotTouchTheNewState(t *testing.T) {
	wrong := map[string]string{"username": loginUser, "password": "Sbagliata-" + loginPass}
	save := func(a *Admin, id int64) error { return a.SetSettings(context.Background(), id, goodLogin) }
	test := func(a *Admin, id int64) error { _, err := a.Test(context.Background(), id); return err }
	for name, c := range map[string]struct {
		settings map[string]string
		// The answer held is the nth of path, with a session open.
		path string
		open bool
		nth  int32
		then func(*Admin, int64) error
	}{
		"refused, settings saved": {wrong, "/entra", false, 1, save},
		"trouble, «Prova»":        {goodLogin, "/entra", true, 1, test},
		"session, «Prova»":        {goodLogin, "/index.php", true, 2, test},
	} {
		t.Run(name, func(t *testing.T) {
			st, s, ctx := openStore(t), newLoginSite(t), context.Background()
			dataDir, id := loginRow(t, st, s, c.settings, "")
			opts := Options{Store: st, Timeout: 5 * time.Second, SearchTimeout: 10 * time.Second, LoginFile: LoginFile(dataDir)}
			searches, a := New(opts), &Admin{Set: New(opts), DataDir: dataDir}
			held, goOn := make(chan struct{}), make(chan struct{})
			var seen atomic.Int32
			s.hold = func(path string, open bool) {
				if path == c.path && open == c.open && seen.Add(1) == c.nth {
					close(held)
					<-goOn
				}
			}
			done := make(chan struct{})
			go func() { defer close(done); searches.Search(ctx, film) }()
			select {
			case <-held:
			case <-done:
				t.Fatal("the login ended with no answer held")
			}
			err := c.then(a, id)
			close(goOn)
			<-done
			if err != nil {
				t.Fatal(err)
			}
			if r := a.Set.logins.get("finto-login"); r.Refused != "" || r.Why != "" || !r.Until.IsZero() || r.Fails != 0 {
				t.Errorf("the login of before in the new state: %+v", r.LoginState)
			}
			for i, set := range []*Set{searches, New(opts)} { // the second is a restart
				if rs, sts, err := set.Search(ctx, film); err != nil || len(rs) != 1 {
					t.Errorf("search %d: %d releases, %v, %v", i, len(rs), err, sts[0].Errors)
				}
			}
			if r := a.Set.logins.get("finto-login"); s.count() != 2 || len(r.Logins) != 2 {
				t.Errorf("%d logins, %d counted, want 2 and 2", s.count(), len(r.Logins))
			}
		})
	}
}

// The same with «Prova e aggiungi»: a try with the wrong password still
// waiting for the site says nothing of the one that added the indexer.
func TestATryOfBeforeDoesNotTouchTheIndexerAdded(t *testing.T) {
	st, s, ctx := openStore(t), newLoginSite(t), context.Background()
	dataDir, _ := loginCatalog(t, s)
	a := &Admin{Set: New(Options{Store: st, Timeout: 5 * time.Second, SearchTimeout: 10 * time.Second, LoginFile: LoginFile(dataDir)}), DataDir: dataDir}
	held, goOn := make(chan struct{}), make(chan struct{})
	s.hold = func(path string, open bool) {
		if path == "/entra" && !open {
			close(held)
			<-goOn
		}
	}
	first := make(chan error, 1)
	go func() {
		_, _, err := a.Add(ctx, "finto-login", AddOptions{Settings: map[string]string{"username": loginUser, "password": "no"}})
		first <- err
	}()
	select {
	case <-held:
	case err := <-first:
		t.Fatalf("the first try ended with no answer held: %v", err)
	}
	_, _, err := a.Add(ctx, "finto-login", AddOptions{Settings: goodLogin})
	epoch := a.Set.logins.get("finto-login").Epoch
	close(goOn)
	var le *cardigann.LoginError
	if ferr := <-first; !errors.As(ferr, &le) || err != nil {
		t.Fatalf("first try: %v; second: %v", ferr, err)
	}
	r := a.Set.logins.get("finto-login")
	if r.Refused != "" || r.Epoch != epoch || len(r.Logins) != 2 {
		t.Errorf("after the try of before: epoch %d, want %d; %+v", r.Epoch, epoch, r.LoginState)
	}
	if rs, sts, err := a.Set.Search(ctx, film); err != nil || len(rs) != 1 || s.count() != 2 {
		t.Errorf("search: %d releases, %v, %v, %d logins", len(rs), err, sts, s.count())
	}
}

// A search that goes on with the engine of before the settings were saved can
// still log in: its login is counted with the others, its refusal is
// remembered by that engine only, which does not try again.
// A search has read the row with the old password, and the right one is saved
// before it makes the engine: the old one is not tried as if it were of now, and
// the new one is not stopped by its refusal (review of message 548, 6).
func TestARowReadBeforeTheNewSettingsMakesNoEngineOfTheOldOnes(t *testing.T) {
	st, s, ctx := openStore(t), newLoginSite(t), context.Background()
	dataDir, id := loginRow(t, st, s, map[string]string{"username": loginUser, "password": "no"}, "")
	a := &Admin{Set: New(Options{Store: st, Timeout: 5 * time.Second, SearchTimeout: 5 * time.Second, LoginFile: LoginFile(dataDir)}), DataDir: dataDir}
	old, err := st.FindIndexer(ctx, fmt.Sprint(id))
	if err != nil {
		t.Fatal(err)
	}
	if err := a.SetSettings(ctx, id, goodLogin); err != nil {
		t.Fatal(err)
	}
	eng, err := a.Set.engine(ctx, old)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := eng.Search(ctx, cardigann.Query{Keywords: "x"}); err != nil {
		t.Errorf("the engine made from the row of before: %v", err)
	}
	if _, sts, err := a.Set.Search(ctx, film); err != nil || len(sts) != 1 || len(sts[0].Errors) != 0 {
		t.Errorf("the search after: %+v, %v", sts, err)
	}
	if r := a.Set.logins.get("finto-login"); s.count() != 1 || r.Refused != "" {
		t.Errorf("%d logins, want 1; %+v", s.count(), r.LoginState)
	}
}

func TestAnEngineOfBeforeKeepsAStateOfItsOwn(t *testing.T) {
	st, s, ctx := openStore(t), newLoginSite(t), context.Background()
	dataDir, id := loginRow(t, st, s, map[string]string{"username": loginUser, "password": "no"}, "")
	a := &Admin{Set: New(Options{Store: st, Timeout: 5 * time.Second, LoginFile: LoginFile(dataDir)}), DataDir: dataDir}
	ix, err := st.FindIndexer(ctx, fmt.Sprint(id))
	if err != nil {
		t.Fatal(err)
	}
	before, err := a.Set.engine(ctx, ix)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.SetSettings(ctx, id, goodLogin); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		var le *cardigann.LoginError
		if _, err := before.Search(ctx, cardigann.Query{Keywords: "x"}); !errors.As(err, &le) {
			t.Errorf("the engine of before: %v", err)
		}
	}
	if r := a.Set.logins.get("finto-login"); s.count() != 1 || len(r.Logins) != 1 || r.Refused != "" {
		t.Errorf("%d logins, want 1; %+v", s.count(), r.LoginState)
	}
}
