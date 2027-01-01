package integrated

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/config"
	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/store"
)

// before is the solver s with fn run at each request, before its answer.
func before(t *testing.T, s *httptest.Server, fn func()) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fn()
		s.Config.Handler.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	return srv
}

// A new address counts from the next search, on every Set; what the solver of
// before gave is neither used nor kept, also of an indexer that is off, and the
// session of a login stays.
func TestAnotherSolverFromTheNextSearch(t *testing.T) {
	ctx := context.Background()
	st, s := openStore(t), newSite(t)
	s.set("primo", 0)
	var callsA, callsB atomic.Int32
	a, b := solverFor(t, s, &callsA), solverFor(t, s, &callsB)
	id := add(t, st, s, "finto", definition(t), nil)
	host := strings.TrimPrefix(s.srv.URL, "http://")
	set, admin := New(Options{Store: st, SolverURL: a.URL, Sweep: true}), New(Options{Store: st, SolverURL: a.URL, Sweep: true})
	search := func(set *Set, wantA, wantB int32) {
		t.Helper()
		rels, sts, err := set.Search(ctx, film)
		if err != nil || len(rels) != 1 || callsA.Load() != wantA || callsB.Load() != wantB {
			t.Fatalf("%d releases, calls %d and %d (want %d and %d), %+v, %v", len(rels), callsA.Load(), callsB.Load(), wantA, wantB, sts, err)
		}
	}
	search(set, 1, 0)
	search(admin, 1, 0)
	if err := st.SaveIndexerCookies(ctx, id, "session:"+host, store.SolverCookies{Cookies: []*http.Cookie{{Name: "sid", Value: "x"}}, SolvedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	r := indexer.Release{Indexer: "finto"}
	if ix, _ := st.FindIndexer(ctx, "finto"); true {
		r.Indexer = ix.Name
	}
	if !set.UsesSolver(ctx, r) {
		t.Error("the solver got cookies, and the indexer does not use it")
	}

	if err := st.SetSetting(ctx, config.SolverKey, b.URL); err != nil {
		t.Fatal(err)
	}
	if set.UsesSolver(ctx, r) {
		t.Error("the cookies of the solver of before count for the new one")
	}
	search(set, 1, 1)
	search(admin, 1, 1) // its engine had the cookies of A in memory: it takes those of B
	cs, _ := st.IndexerCookies(ctx, id)
	if len(cs) != 2 || cs[host].Solver != solverMark(b.URL) || strings.Contains(cs[host].Solver, "127") || len(cs["session:"+host].Cookies) != 1 {
		t.Errorf("cookies kept: %+v", cs)
	}

	// None, though the environment has one: the challenge is an error, and
	// there are no cookies of a solver any more, the login's only.
	if err := st.SetSetting(ctx, config.SolverKey, ""); err != nil {
		t.Fatal(err)
	}
	if _, sts, err := set.Search(ctx, film); err != nil || len(sts[0].Errors) == 0 || !strings.Contains(sts[0].Errors[0].Error(), "no solver") {
		t.Errorf("no solver: %+v, %v", sts, err)
	}
	if cs, _ = st.IndexerCookies(ctx, id); len(cs) != 1 || len(cs["session:"+host].Cookies) != 1 {
		t.Errorf("cookies without a solver: %+v", cs)
	}

	// Out of the database: the one of the environment again.
	if err := st.UnsetSetting(ctx, config.SolverKey); err != nil {
		t.Fatal(err)
	}
	search(set, 2, 1)
}

// What is saved for an indexer that is off goes too.
func TestTheCookiesOfEveryIndexerAreForgotten(t *testing.T) {
	ctx := context.Background()
	st, s := openStore(t), newSite(t)
	var calls atomic.Int32
	add(t, st, s, "finto", definition(t), nil)
	off := add(t, st, s, "altro", bytes.Replace(definition(t), []byte("id: finto"), []byte("id: altro"), 1), func(ix *store.Indexer) { ix.Enabled = false })
	set := New(Options{Store: st, SolverURL: "http://192.0.2.1:8191", Sweep: true})
	old := store.SolverCookies{Cookies: []*http.Cookie{{Name: "cf", Value: "x"}}, SolvedAt: time.Now()} // as 0.9.6 saves them
	if err := st.SaveIndexerCookies(ctx, off, "sito.example", old); err != nil {
		t.Fatal(err)
	}
	set.Search(ctx, film)
	if cs, _ := st.IndexerCookies(ctx, off); len(cs) != 1 {
		t.Errorf("same solver, cookies gone: %+v", cs)
	}
	if err := st.SetSetting(ctx, config.SolverKey, solverFor(t, s, &calls).URL); err != nil {
		t.Fatal(err)
	}
	set.Search(ctx, film)
	if cs, _ := st.IndexerCookies(ctx, off); len(cs) != 0 {
		t.Errorf("another solver, cookies kept: %+v", cs)
	}
}

// A search that is with the old solver while the address changes ends, and
// writes nothing.
func TestALateSolutionIsNotKept(t *testing.T) {
	ctx := context.Background()
	st, s := openStore(t), newSite(t)
	s.set("primo", 0)
	var calls atomic.Int32
	slow := before(t, solverFor(t, s, &calls), func() {
		if err := st.SetSetting(ctx, config.SolverKey, "http://192.0.2.1:8191"); err != nil {
			t.Error(err)
		}
	})
	id := add(t, st, s, "finto", definition(t), nil)
	if rels, _, err := New(Options{Store: st, SolverURL: slow.URL}).Search(ctx, film); err != nil || len(rels) != 1 || calls.Load() != 1 {
		t.Fatalf("%d releases, %d calls, %v", len(rels), calls.Load(), err)
	}
	if cs, _ := st.IndexerCookies(ctx, id); len(cs) != 0 {
		t.Errorf("cookies of the solver of before: %+v", cs)
	}
}

// A command with another solver in its environment does not use the cookies of
// the one of serve, and leaves them.
func TestACommandLeavesTheCookiesOfServe(t *testing.T) {
	ctx := context.Background()
	st, s := openStore(t), newSite(t)
	s.set("primo", 0)
	var calls atomic.Int32
	id := add(t, st, s, "finto", definition(t), nil)
	mine := store.SolverCookies{Cookies: []*http.Cookie{{Name: "cf_clearance", Value: "primo"}}, SolvedAt: time.Now(), Solver: solverMark("http://192.0.2.1:8191")}
	for _, host := range []string{strings.TrimPrefix(s.srv.URL, "http://"), "altro.example"} {
		if err := st.SaveIndexerCookies(ctx, id, host, mine); err != nil {
			t.Fatal(err)
		}
	}
	if _, sts, err := New(Options{Store: st}).Search(ctx, film); err != nil || len(sts[0].Errors) == 0 {
		t.Errorf("the cookies of another solver were used: %+v, %v", sts, err)
	}
	if cs, _ := st.IndexerCookies(ctx, id); len(cs) != 2 {
		t.Errorf("without a solver: %+v", cs)
	}
	if rels, _, err := New(Options{Store: st, SolverURL: solverFor(t, s, &calls).URL}).Search(ctx, film); err != nil || len(rels) != 1 || calls.Load() != 1 {
		t.Errorf("%d releases, %d calls, %v", len(rels), calls.Load(), err)
	}
	if cs, _ := st.IndexerCookies(ctx, id); cs["altro.example"].Solver != mine.Solver {
		t.Errorf("with another one: %+v", cs)
	}
}
