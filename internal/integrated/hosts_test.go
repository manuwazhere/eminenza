package integrated

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/cardigann"
	"github.com/manuwazhere/eminenza/internal/store"
)

// An update that sends requests to a host the definition of now does not,
// or that has a key of the user in it, waits, with the same domains too.
func TestUpdateWithANewHostWaits(t *testing.T) {
	first := fintoAt(t, "https://finto.example/")
	for name, c := range map[string]struct {
		newer string
		hosts []string
	}{
		"path of the search": {strings.Replace(first, "- path: ", "- path: https://altrove.example/", 1), []string{"altrove.example"}},
		"mirror":             {fintoAt(t, "https://finto.example/", "https://specchio.example/"), []string{"specchio.example"}},
		"key":                {strings.Replace(first, "search:\n", "settings:\n  - {name: apikey, type: text, label: Chiave, default: x}\nsearch:\n", 1), nil},
	} {
		if c.newer == first {
			t.Fatalf("%s: the definition did not change", name)
		}
		a, src, ix := updatesAdmin(t, first)
		src.set("finto", c.newer)
		res, err := a.CheckCatalog(context.Background())
		if err != nil || len(res.Applied) != 0 || res.Waiting != 1 {
			t.Errorf("%s: %+v, %v, want it waiting", name, res, err)
			continue
		}
		u, err := a.Update(context.Background(), ix.ID)
		if err != nil || u.DomainChanged() || !slices.Equal(u.NewHosts, c.hosts) {
			t.Errorf("%s: new hosts %v, %v", name, u.NewHosts, err)
		}
	}
}

// Out of the tests of the other files, a definition of the catalog does not
// reach a site of the local network, not even through the solver, which is
// itself there; an own one does.
func TestLocalNetworkOnlyForOwnDefinitions(t *testing.T) {
	s := newSite(t)
	var solved atomic.Int32
	fs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { solved.Add(1) }))
	defer fs.Close()
	for _, mode := range []string{store.SolverNever, store.SolverAlways} {
		st := openStore(t)
		localSites.Store(false)
		add(t, st, s, "finto", definition(t), func(ix *store.Indexer) { ix.Solver = mode })
		set := New(Options{Store: st, SolverURL: fs.URL, Timeout: time.Second, SearchTimeout: 5 * time.Second})
		_, sts, err := set.Search(context.Background(), film)
		if err != nil || len(sts) != 1 || len(sts[0].Errors) == 0 || !errors.Is(sts[0].Errors[0], cardigann.ErrPrivateAddress) {
			t.Errorf("solver %s: %+v, %v", mode, sts, err)
		}
	}
	if solved.Load() != 0 {
		t.Errorf("the solver got %d pages of the local network", solved.Load())
	}
}

// «Lascia com'è» holds for an update that would apply on its own.
func TestIgnoredUpdateIsNotAppliedOnItsOwn(t *testing.T) {
	a, src, ix := updatesAdmin(t, fintoAt(t, "https://finto.example/"))
	ctx := context.Background()
	src.set("finto", strings.Replace(fintoAt(t, "https://finto.example/"), "name: Tracker finto", "name: Tracker finto 2", 1))
	if _, err := a.FetchCatalog(ctx); err != nil {
		t.Fatal(err)
	}
	u, err := a.Update(ctx, ix.ID)
	if err != nil || !u.Auto() {
		t.Fatalf("%v, auto %v", err, u.Auto())
	}
	if err := a.Ignore(ctx, ix.ID, ix.DefSHA, u.NewSHA); err != nil {
		t.Fatal(err)
	}
	if res, err := a.CheckCatalog(ctx); err != nil || len(res.Applied) != 0 || res.Waiting != 0 {
		t.Errorf("%+v, %v, want nothing applied and nothing waiting", res, err)
	}
	if got := row(t, a, ix.ID); got.DefSHA != ix.DefSHA {
		t.Error("the version left as it is was applied")
	}
}

// A state of the catalog that does not read is an empty one: one check
// writes it again, and none is due right after, even when it cannot.
func TestBrokenCatalogStateIsWrittenAgain(t *testing.T) {
	a, _, _ := updatesAdmin(t, fintoAt(t, "https://finto.example/"))
	path := filepath.Join(a.DataDir, "catalogo", stateName)
	if err := os.WriteFile(path, []byte(`{"checked_at":`), 0o600); err != nil {
		t.Fatal(err)
	}
	if !a.CheckDue() {
		t.Error("no check due with a broken state")
	}
	if _, err := a.CheckCatalog(context.Background()); err != nil {
		t.Fatal(err)
	}
	if st, err := a.State(); err != nil || st.Broken != nil || st.CheckedAt.IsZero() || a.CheckDue() {
		t.Errorf("after a check: %+v, %v, due %v", st, err, a.CheckDue())
	}
	if err := os.WriteFile(path, []byte("no"), 0o600); err != nil {
		t.Fatal(err)
	}
	if a.CheckDue() {
		t.Error("a check due at every round")
	}
}
