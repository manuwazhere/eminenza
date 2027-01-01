package scheduler

import (
	"bytes"
	"fmt"
	"log/slog"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/store"
)

// A search stopped because its request was deleted meanwhile is neither an
// error nor an attempt: the row stays as it was, the round goes on with the
// next one, and the log says it at info level, without warnings.
func TestAStoppedSearchIsNeitherAFailureNorAnAttempt(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	var logged bytes.Buffer
	e.sc.Log = slog.New(slog.NewTextHandler(&logged, nil))
	a := e.movie(t, 1, long)
	e.movie(t, 2, long)
	e.proc.handle = func(c call) (requests.ItemResult, error) {
		if c.id == a.ID {
			return requests.ItemResult{}, fmt.Errorf("request %d: %w", c.id, requests.ErrSearchStopped)
		}
		return status(requests.ItemNotFound, "nessuna release accettata")
	}
	// The rows are made by the first round; the second searches both.
	e.tick(t)
	before := e.row(t, a.ID, 0, 0)
	e.clock = e.clock.Add(7 * day)
	logged.Reset()
	e.proc.calls = nil
	rep := e.tick(t)
	if len(e.proc.calls) != 2 || rep.Stopped != "" {
		t.Fatalf("calls %+v, stopped %q: the round should go on after a stopped search", e.proc.calls, rep.Stopped)
	}
	if after := e.row(t, a.ID, 0, 0); after != before {
		t.Errorf("the row changed:\nbefore %+v\nafter  %+v", before, after)
	}
	var action string
	for _, en := range rep.Entries {
		if en.Row.RequestID == a.ID {
			action = en.Action
		}
	}
	if action != ActionStopped {
		t.Errorf("action = %q, want %q", action, ActionStopped)
	}
	if strings.Contains(logged.String(), "level=WARN") || strings.Contains(logged.String(), "level=ERROR") {
		t.Errorf("warnings in the log:\n%s", logged.String())
	}
}

// The same for the new search of a blocked download.
func TestAStoppedSearchOfABlockedDownload(t *testing.T) {
	t.Parallel()
	e := blockedEnv(t)
	var logged bytes.Buffer
	e.sc.Log = slog.New(slog.NewTextHandler(&logged, nil))
	e.stalled(t, 1, store.GrabStalled)
	e.stalled(t, 2, store.GrabStalled)
	first := true
	e.proc.refresh = func(c refreshCall) (requests.RefreshResult, error) {
		if first {
			first = false
			return requests.RefreshResult{}, requests.ErrSearchStopped
		}
		return e.saveSearch(t, c.request, c.grab), nil
	}
	rep := e.tick(t)
	if len(e.proc.refreshes) != 2 || rep.Stopped != "" {
		t.Fatalf("refreshes %+v, stopped %q", e.proc.refreshes, rep.Stopped)
	}
	if rep.Blocked[0].Action != ActionStopped {
		t.Errorf("action = %q", rep.Blocked[0].Action)
	}
	if strings.Contains(logged.String(), "level=WARN") || strings.Contains(logged.String(), "level=ERROR") {
		t.Errorf("warnings in the log:\n%s", logged.String())
	}
}

// R21e (a): a delete that stops a search of the round of a request just made
// (TickRequest) ends that round: the other items of the request are not
// searched, their rows stay as they were, and the next round reads them
// again (without those of a season the delete took away). Before, the round
// went on with the next item, of the season being deleted too.
func TestAKickoffStoppedByADeleteStopsAltogether(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	show := e.show(t, 2, false, store.StateRequested, 1)
	e.tmdb.seasons[1] = season(8, long)
	e.proc.handle = func(c call) (requests.ItemResult, error) {
		return requests.ItemResult{}, fmt.Errorf("request %d: %w", c.id, requests.ErrSearchStopped)
	}
	rep, err := e.sc.TickRequest(ctx, show.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(e.proc.calls) != 1 || rep.Searches != 1 || rep.Stopped != StoppedDeleted {
		t.Fatalf("calls %+v, searches %d, stopped %q: the round of a request just made ends at the first search stopped by a delete",
			e.proc.calls, rep.Searches, rep.Stopped)
	}
	rows, err := e.st.Schedules(ctx, show.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) == 0 {
		t.Fatal("no rows")
	}
	for _, r := range rows {
		if r.Attempts != 0 || !r.LastAt.IsZero() || r.State != store.ScheduleActive {
			t.Errorf("a row changed: %+v", r)
		}
	}
	if left := rep.Left(show.ID); left < 2 {
		t.Errorf("Left = %d: the items not searched are still due", left)
	}
}

// R21e (a): in an ordinary round a search stopped by a delete skips the rest
// of that request only; the round goes on with the other requests.
func TestARoundSkipsTheRestOfAStoppedRequest(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.sc.MaxPerTick = 10
	a := e.show(t, 2, false, store.StateRequested, 1)
	e.tmdb.seasons[1] = season(8, long)
	b := e.movie(t, 3, long)
	e.proc.handle = func(c call) (requests.ItemResult, error) {
		if c.id == a.ID {
			return requests.ItemResult{}, fmt.Errorf("request %d: %w", c.id, requests.ErrSearchStopped)
		}
		return status(requests.ItemNotFound, "nessuna release accettata")
	}
	rep := e.tick(t)
	n := map[int64]int{}
	for _, c := range e.proc.calls {
		n[c.id]++
	}
	if n[a.ID] != 1 || n[b.ID] != 1 || rep.Stopped != "" {
		t.Errorf("calls %+v, stopped %q: one search of the request stopped, then the others", e.proc.calls, rep.Stopped)
	}
}
