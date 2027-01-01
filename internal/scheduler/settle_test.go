package scheduler

import (
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/store"
)

// R20h: a show not followed whose backlog is all sent is completed; followed
// it is open again (it is on, new episodes will come); not followed any more
// it is closed at once by «Non seguire più», not at the next round.
func TestUnfollowClosesACompleteShowAtOnce(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	s := e.show(t, 7, false, store.StateRequested, 1, 2)
	e.tmdb.status = "Returning Series"
	e.tmdb.seasons[1] = season(2, day0(-60))
	e.tmdb.seasons[2] = season(2, day0(-30))
	e.sc.MaxPerTick = 100
	e.tick(t)
	e.sendEpisodes(t, s.ID, 1, 1, 2)
	e.sendEpisodes(t, s.ID, 2, 1, 2)
	e.clock = t0.Add(time.Hour)
	e.tick(t)
	if e.request(t, s.ID).CompletedAt.IsZero() {
		t.Fatal("not completed before the test")
	}
	svc := &requests.Service{Store: e.st, TMDB: e.tmdb, Now: func() time.Time { return e.clock }}
	if _, err := svc.SetFollowed(ctx, s.ID, true); err != nil {
		t.Fatal(err)
	}
	if !e.request(t, s.ID).CompletedAt.IsZero() {
		t.Fatal("following a show that is on did not open it again")
	}
	e.clock = t0.Add(2 * time.Hour)
	if _, err := svc.SetFollowed(ctx, s.ID, false); err != nil {
		t.Fatal(err)
	}
	if r := e.request(t, s.ID); !r.CompletedAt.Equal(e.clock) {
		t.Fatalf("not followed any more and nothing left to search: completed at %v, want %v (closed at once, not at the next round)", r.CompletedAt, e.clock)
	}
}

// R20g: Left counts the items of a request that were due in the round and
// were not searched (beyond MaxPerTick), for the summary of the search of a
// request just made; the other requests do not count.
func TestReportLeftCountsWhatWasDueAndNotSearched(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	a := e.movie(t, 1, long)
	b := e.movie(t, 2, long)
	rep := e.tick(t) // MaxPerTick 3: both searched
	if rep.Left(a.ID) != 0 || rep.Left(b.ID) != 0 {
		t.Errorf("left %d and %d, want 0", rep.Left(a.ID), rep.Left(b.ID))
	}
	e2 := newEnv(t)
	e2.sc.MaxPerTick = 1
	c := e2.movie(t, 1, long)
	d := e2.movie(t, 2, long)
	rep = e2.tick(t)
	if got := rep.Left(c.ID) + rep.Left(d.ID); got != 1 || rep.Searches != 1 {
		t.Errorf("searched %d, left %d (c %d, d %d); want 1 and 1", rep.Searches, got, rep.Left(c.ID), rep.Left(d.ID))
	}
}
