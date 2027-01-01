package web

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/scheduler"
	"github.com/manuwazhere/eminenza/internal/store"
)

// The library rows (D48) on the status page: after the items to find, with
// the line of a library row; and they are no item left to search.

func TestStatusPageShowsTheLibraryRows(t *testing.T) {
	e := newEnvWith(t, func(o *Options) { o.Config.Scheduler = true })
	r := e.addMovie()
	next := time.Date(2026, 12, 12, 10, 0, 0, 0, time.Local)
	e.upcoming = scheduler.Report{Now: e.now, Library: []scheduler.LibraryEntry{
		{Request: r, Row: store.Schedule{RequestID: r.ID, NextAt: next, State: store.ScheduleActive, Kind: store.ScheduleLibrary}},
	}}
	w := e.get("/stato")
	mustStatus(t, w, http.StatusOK)
	mustContain(t, w, "Il nome della rosa (1986)", "in libreria: prossima ricerca di una versione migliore (1080p o più): 12/12")
	mustNotContain(t, w, "Niente in programma.")
}

// A request with only a library row has nothing left to search; with an item
// row it has.
func TestLibraryRowIsNoItemLeftToSearch(t *testing.T) {
	e := newEnvWith(t, func(o *Options) { o.Config.Scheduler = true })
	r := e.addMovie()
	ctx := context.Background()
	if err := e.st.SaveSchedule(ctx, store.Schedule{RequestID: r.ID, AnchorAt: e.now, NextAt: e.now, State: store.ScheduleActive, Kind: store.ScheduleLibrary}); err != nil {
		t.Fatal(err)
	}
	if left, err := e.srv.leftToSearch(ctx, r); err != nil || left {
		t.Errorf("leftToSearch with a library row = %v, %v, want false", left, err)
	}
	if err := e.st.SaveSchedule(ctx, store.Schedule{RequestID: r.ID, Season: 1, Episode: 2, AnchorAt: e.now, NextAt: e.now, State: store.ScheduleActive}); err != nil {
		t.Fatal(err)
	}
	if left, err := e.srv.leftToSearch(ctx, r); err != nil || !left {
		t.Errorf("leftToSearch with an item row = %v, %v, want true", left, err)
	}
}
