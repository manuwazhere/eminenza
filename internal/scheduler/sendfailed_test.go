package scheduler

import (
	"errors"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/store"
)

// A send that failed after its grab (a torrent in conflict, found by the
// monitor) is a search that could not be done: the row of the item, made
// again, takes a failure, so the next search is after SEARCH_RETRY_MINUTES,
// not at once; the band does not move.
func TestSendFailedRetriesAfterTheRetryTime(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	m := e.movie(t, 1, long)
	e.proc.handle = func(call) (requests.ItemResult, error) { return sent("Film.ITA") }
	e.tick(t)
	if _, err := e.st.Schedule(ctx, m.ID, 0, 0); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("row after the send: %v", err)
	}
	// The monitor found the torrent in conflict: grab gone, item chosen.
	if err := e.st.SetItem(ctx, m.ID, 0, 0, store.StateChosen, "invio non riuscito"); err != nil {
		t.Fatal(err)
	}
	e.clock = t0.Add(time.Hour)
	e.sc.SendFailed(ctx, m.ID, 0, []int{0}, "invio non riuscito")
	row := e.row(t, m.ID, 0, 0)
	if row.Failures != 1 || row.Attempts != 0 || row.LastResult != "conflict" || !row.NextAt.Equal(e.clock.Add(30*time.Minute)) || row.State != store.ScheduleActive {
		t.Fatalf("row = %+v, want a failure, next in 30 minutes", row)
	}

	e.proc.calls = nil
	e.proc.handle = func(call) (requests.ItemResult, error) { return status(requests.ItemNotFound, "") }
	e.clock = t0.Add(time.Hour + 29*time.Minute)
	if rep := e.tick(t); rep.Searches != 0 {
		t.Errorf("searched before the retry time: %+v", rep)
	}
	e.clock = t0.Add(time.Hour + 30*time.Minute)
	if rep := e.tick(t); rep.Searches != 1 {
		t.Errorf("not searched at the retry time: %+v", rep)
	}
}

// For episodes, only the rows of those episodes take the failure; with
// episode 0 (a season pack) every row of the season.
func TestSendFailedEpisodesAndPack(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	s := e.show(t, 7, false, store.StateNotFound, 1)
	e.tmdb.seasons[1] = season(3, day0(-60))
	e.tick(t) // metadata read, rows made
	before := map[int]store.Schedule{}
	for _, ep := range []int{0, 1, 2, 3} {
		before[ep] = e.row(t, s.ID, 1, ep)
	}
	e.clock = t0.Add(time.Hour)
	e.sc.SendFailed(ctx, s.ID, 1, []int{2}, "invio non riuscito")
	for ep, b := range before {
		r := e.row(t, s.ID, 1, ep)
		switch {
		case ep == 2 && (r.Failures != b.Failures+1 || r.LastResult != "conflict" || !r.NextAt.Equal(e.clock.Add(30*time.Minute))):
			t.Errorf("episode 2: %+v, want a failure", r)
		case ep != 2 && r != b:
			t.Errorf("episode %d changed: %+v, was %+v", ep, r, b)
		}
	}
	e.sc.SendFailed(ctx, s.ID, 1, []int{0}, "invio non riuscito")
	for ep := range before {
		if r := e.row(t, s.ID, 1, ep); r.LastResult != "conflict" || !r.NextAt.Equal(e.clock.Add(30*time.Minute)) {
			t.Errorf("pack: episode %d %+v, want a failure", ep, r)
		}
	}
}

// The row of an item written while its search went on is left as it is: a
// send that failed asks for a new search soon, an adoption takes the row away
// (message 540, 9: the searches are in a loop of their own).
func TestARowWrittenDuringItsSearchIsLeft(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name  string
		write func(t *testing.T, e *env, id int64)
		check func(t *testing.T, e *env, id int64)
	}{
		{"a send that failed", func(t *testing.T, e *env, id int64) { e.sc.SendFailed(ctx, id, 0, []int{0}, "non inviata") },
			func(t *testing.T, e *env, id int64) {
				if r := e.row(t, id, 0, 0); r.LastResult != "conflict" || r.Failures != 1 || r.Attempts != 0 || !r.NextAt.Equal(e.clock.Add(30*time.Minute)) {
					t.Errorf("row = %+v, want the one of the send that failed", r)
				}
			}},
		{"an adoption", func(t *testing.T, e *env, id int64) {
			if err := e.st.DeleteSchedule(ctx, id, 0, 0); err != nil {
				t.Fatal(err)
			}
		}, func(t *testing.T, e *env, id int64) {
			if r, err := e.st.Schedule(ctx, id, 0, 0); err == nil {
				t.Errorf("row = %+v, want none: it was taken away", r)
			}
		}},
	} {
		for _, res := range []requests.ItemStatus{requests.ItemNotFound, requests.ItemFailed} {
			t.Run(c.name+", "+string(res), func(t *testing.T) {
				e := newEnv(t)
				r := e.movie(t, 1, e.clock.AddDate(-1, 0, 0))
				e.proc.handle = func(call) (requests.ItemResult, error) {
					c.write(t, e, r.ID)
					return status(res, "")
				}
				e.tick(t)
				if len(e.proc.calls) != 1 {
					t.Fatalf("calls = %+v", e.proc.calls)
				}
				c.check(t, e, r.ID)
			})
		}
	}
}
