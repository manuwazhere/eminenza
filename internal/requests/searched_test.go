package requests

import (
	"errors"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/svcerr"
)

// Result.Searched tells the caller whether a search by hand was really done:
// the automatic searches start over only then. A search that could not be
// done leaves the item states and the saved releases as they were.
func TestProcessSearched(t *testing.T) {
	t.Parallel()
	down := []indexer.Status{{Indexer: "a", Planned: 1, Timeout: time.Minute}, {Indexer: "b", Planned: 1, Errors: []error{errors.New("HTTP 500")}}}
	cases := []struct {
		name         string
		show         bool
		setup        func(e *env)
		wantErr      bool
		wantSearched bool
	}{
		{"movie, TMDB down", false, func(e *env) { e.tmdb.err = errors.New("tmdb down") }, true, false},
		{"movie, Prowlarr down", false, func(e *env) { e.ix.err = errors.New("prowlarr down") }, true, false},
		{"movie, every indexer failed", false, func(e *env) { e.ix.statuses = down }, true, false},
		{"movie, nothing found", false, func(*env) {}, false, true},
		{"show, TMDB down", true, func(e *env) { e.tmdb.err = errors.New("tmdb down") }, true, false},
		{"show, Prowlarr down", true, func(e *env) { e.ix.err = errors.New("prowlarr down") }, true, false},
		{"show, every indexer failed", true, func(e *env) { e.ix.statuses = down }, true, false},
		{"show, nothing found", true, func(*env) {}, false, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t)
			e.tmdb.seasons[1] = season(1, 2, "2025-01-01")
			var r store.Request
			if c.show {
				r = e.showRequest(t, 1)
			} else {
				r = e.movieRequest(t)
			}
			before := e.item(t, r.ID, 1*b2i(c.show), 0)
			c.setup(e)

			res, err := e.svc.Process(ctx, r.ID, false)
			if (err != nil) != c.wantErr {
				t.Fatalf("err = %v, want error: %v", err, c.wantErr)
			}
			if res.Searched != c.wantSearched {
				t.Errorf("Searched = %v, want %v", res.Searched, c.wantSearched)
			}
			if c.wantErr {
				if len(res.Outcomes) != 0 {
					t.Errorf("outcomes of a search that was not done: %+v", res.Outcomes)
				}
				after := e.item(t, r.ID, 1*b2i(c.show), 0)
				if after.State != before.State || after.Note != before.Note {
					t.Errorf("the state changed: %+v -> %+v", before, after)
				}
				if found := e.remembered(t, r.ID, 1*b2i(c.show), 0); len(found) != 0 {
					t.Errorf("releases saved by a search that was not done: %+v", found)
				}
			}
		})
	}
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

// A search where every indexer failed is an error the person reads as
// "Prowlarr non risponde".
func TestAllFailedIsAServiceError(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.ix.statuses = []indexer.Status{{Indexer: "a", Planned: 1, Timeout: time.Minute}}
	m := e.movieRequest(t)
	_, err := e.svc.Process(ctx, m.ID, false)
	msg, ok := svcerr.Message(err)
	if !ok || msg != "Prowlarr non risponde: riprova più tardi." {
		t.Errorf("message = %q, %v (err %v)", msg, ok, err)
	}
}
