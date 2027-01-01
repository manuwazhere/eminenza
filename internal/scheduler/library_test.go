package scheduler

import (
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/store"
)

// libraryRow saves a library row (D48) for the item and returns it as stored.
func (e *env) libraryRow(t *testing.T, id int64, season, episode int, next time.Time) store.Schedule {
	t.Helper()
	sc := store.Schedule{RequestID: id, Season: season, Episode: episode, AnchorAt: t0, LastAt: t0, NextAt: next, State: store.ScheduleActive, Kind: store.ScheduleLibrary}
	if err := e.st.SaveSchedule(ctx, sc); err != nil {
		t.Fatal(err)
	}
	return e.row(t, id, season, episode)
}

// A library row survives reconcile untouched: when the item is no longer
// wanted (the row is not deleted) and when it is (neither kind nor time move).
func TestLibraryRowSurvivesReconcile(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.sc.AutoUpgrade, e.sc.UpgradeEvery = true, 40*day
	m := e.libMovie(t, 1)
	e.imported(t, m.ID, 0, 0, title720, "torrent", store.GrabImported)
	// The row is legitimate: an imported item below 1080p, last searched at t0.
	want := e.libraryRow(t, m.ID, 0, 0, t0.Add(40*day))
	rep := e.tick(t)
	if len(e.proc.calls) != 0 || len(rep.Entries) != 0 {
		t.Fatalf("a library row was taken as an item: calls %+v, entries %+v", e.proc.calls, rep.Entries)
	}
	for _, w := range []store.Schedule{want} {
		got := e.row(t, w.RequestID, w.Season, w.Episode)
		if got.Kind != store.ScheduleLibrary || !got.NextAt.Equal(w.NextAt) || got != w {
			t.Errorf("row %d/%d = %+v, want %+v untouched", w.Season, w.Episode, got, w)
		}
	}
}

// A library row is not searched by the round (ProcessItem is never called for
// it, so the row is not removed as «already sent»), even when search is
// given it directly.
func TestLibraryRowIsNotSearched(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.sc.AutoUpgrade, e.sc.UpgradeEvery = true, day
	m := e.libMovie(t, 1)
	e.imported(t, m.ID, 0, 0, title720, "torrent", store.GrabImported)
	row := e.libraryRow(t, m.ID, 0, 0, t0.Add(day))
	e.clock = t0.Add(day)
	e.tick(t)
	stop, err := e.sc.search(ctx, &Entry{Request: m, Row: row})
	if stop || err != nil {
		t.Fatalf("search = %v, %v", stop, err)
	}
	if len(e.proc.calls) != 0 {
		t.Fatalf("ProcessItem called: %+v", e.proc.calls)
	}
	if got := e.row(t, m.ID, 0, 0); got != row {
		t.Errorf("row = %+v, want %+v", got, row)
	}
}

// A search by hand restarts the item rows of a request, not the library ones.
func TestRestartSkipsLibraryRows(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	m := e.movie(t, 1, long)
	row := e.libraryRow(t, m.ID, 0, 0, t0.Add(30*day))
	e.clock = t0.Add(day)
	if err := e.sc.Restart(ctx, m.ID); err != nil {
		t.Fatal(err)
	}
	if got := e.row(t, m.ID, 0, 0); got != row {
		t.Errorf("row = %+v, want %+v", got, row)
	}
}
