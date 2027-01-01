package requests

import (
	"context"
	"os"
	"testing"

	"github.com/manuwazhere/eminenza/internal/indexer"
)

// Working tells a search and an import while they go on, and nothing after.
func TestWorkingTellsWhatGoesOn(t *testing.T) {
	t.Parallel()
	want := func(s *Service, searches, imports int) {
		t.Helper()
		if a, b := s.Working(); a != searches || b != imports {
			t.Errorf("%d searches and %d imports, want %d and %d", a, b, searches, imports)
		}
	}
	e := newEnv(t)
	asked := 0
	e.ix.search = func(indexer.Query) []indexer.Release {
		asked++
		want(e.svc, 1, 0)
		return nil
	}
	if _, err := e.svc.BrowseTorrents(context.Background(), "ubuntu", nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	want(e.svc, 0, 0)
	if _, err := e.svc.Process(context.Background(), e.movieRequest(t).ID, false); err != nil {
		t.Fatal(err)
	}
	want(e.svc, 0, 0)

	d := newDuckEnv(t)
	im, _ := withLibrary(t, d, duckPack)
	placed := 0
	im.Link = func(from, to string) error {
		placed++
		want(d.svc, 0, 1)
		return os.Link(from, to)
	}
	d.check(t)
	want(d.svc, 0, 0)

	if asked < 2 || placed == 0 {
		t.Errorf("%d searches and %d files: nothing was looked at", asked, placed)
	}
}
