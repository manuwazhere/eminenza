package view

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/scheduler"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/store/storetest"
)

// The library rows (D48) are not the rows of the items of a request.

func libSched(season, episode int, kind store.ScheduleKind) store.Schedule {
	return store.Schedule{RequestID: 1, Season: season, Episode: episode, State: store.ScheduleActive, NextAt: time.Now(), Kind: kind}
}

func TestItemRowsTakesAwayTheLibraryRows(t *testing.T) {
	t.Parallel()
	rows := []store.Schedule{libSched(1, 1, store.ScheduleItem), libSched(1, 2, store.ScheduleLibrary), libSched(2, 0, ""), libSched(0, 0, store.ScheduleLibrary)}
	items, lib := ItemRows(rows), LibraryRows(rows)
	if len(items) != 2 || items[0].Episode != 1 || items[1].Season != 2 || len(lib) != 2 || lib[0].Episode != 2 || lib[1].Season != 0 {
		t.Errorf("items %+v, library %+v", items, lib)
	}
}

// A request whose only row is a library row has the badge and the status of a
// request with no automatic search: «Disponibile», not «In ricerca».
func TestALibraryRowChangesNeitherTheBadgeNorTheList(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)
	defer st.Close()
	ctx := context.Background()
	r, _, err := st.AddRequest(ctx, store.Request{Kind: "movie", TMDBID: 1, Title: "Film", Year: 2000}, []store.Item{{}})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetItem(ctx, r.ID, 0, 0, store.StateSent, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := st.AddGrab(ctx, store.Grab{RequestID: r.ID, ReleaseID: "a", InfoHash: strings.Repeat("a", 40), Title: "Film.2000.720p.ITA", State: store.GrabImported}); err != nil {
		t.Fatal(err)
	}
	fetch := func(context.Context, []store.Grab) Live { return Live{} }
	without, _, err := LoadRow(ctx, st, r.ID, fetch, false, true)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SaveSchedule(ctx, store.Schedule{RequestID: r.ID, AnchorAt: time.Now(), NextAt: time.Now(), State: store.ScheduleActive, Kind: store.ScheduleLibrary}); err != nil {
		t.Fatal(err)
	}
	with, _, err := LoadRow(ctx, st, r.ID, fetch, false, true)
	if err != nil {
		t.Fatal(err)
	}
	if with.Badge != without.Badge || len(with.Schedules) != 0 {
		t.Errorf("badge with a library row = %+v, without %+v; schedules %+v", with.Badge, without.Badge, with.Schedules)
	}
	d, err := LoadDetail(ctx, st, r.ID, fetch, func(bool) (int, bool) { return 100, false }, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(d.Schedules) != 0 || len(d.Library) != 1 || d.Library[0].Kind != store.ScheduleLibrary {
		t.Errorf("detail: schedules %+v, library %+v, want the row apart", d.Schedules, d.Library)
	}
}

func TestLibraryNextText(t *testing.T) {
	t.Parallel()
	next := time.Date(2026, 12, 12, 10, 0, 0, 0, time.Local)
	if got, want := LibraryNextText(next), "in libreria: prossima ricerca di una versione migliore (1080p o più): 12/12"; got != want {
		t.Errorf("text = %q, want %q", got, want)
	}
}

// The library rows are after the items to find, whatever their time.
func TestUpcomingSearchesPutsTheLibraryRowsLast(t *testing.T) {
	t.Parallel()
	now := time.Now()
	r := store.Request{ID: 1, Kind: "movie", Title: "Film", Year: 2000}
	rep := scheduler.Report{Now: now,
		Library: []scheduler.LibraryEntry{{Request: r, Row: store.Schedule{NextAt: now.Add(time.Hour), Kind: store.ScheduleLibrary}, Due: true}},
		Entries: []scheduler.Entry{{Request: r, Row: store.Schedule{NextAt: now.Add(48 * time.Hour), State: store.ScheduleActive}}}}
	up := UpcomingSearches(rep)
	if len(up) != 2 || strings.Contains(up[0].Note, "in libreria") || !strings.HasPrefix(up[1].Note, "in libreria: prossima ricerca") || !up[1].Due {
		t.Errorf("upcoming = %+v, want the item first and the library row after", up)
	}
}

// The page of the item says that an automatic replacement that stopped partial
// does not start again by itself; no other grab says it.
func TestPartialUpgradeNote(t *testing.T) {
	t.Parallel()
	const want = "Sostituzione automatica ferma: ha dato solo una parte degli episodi e la voce non riparte da sola. Decidi tu cosa fare."
	partial := store.Grab{Title: "Serie.S01.1080p", Method: requests.MethodUpgrade, State: store.GrabPartial}
	if UpgradePartialText != want || UpgradePartialNote(partial) != want {
		t.Errorf("note = %q", UpgradePartialNote(partial))
	}
	for _, g := range []store.Grab{{Method: requests.MethodManual, State: store.GrabPartial}, {Method: requests.MethodUpgrade, State: store.GrabHeld}, {Method: "torrent", State: store.GrabPartial}} {
		if UpgradePartialNote(g) != "" {
			t.Errorf("%+v has a note", g)
		}
	}
	if notes := ReplacementNotes([]store.Grab{partial}); len(notes) != 1 || notes[0] != "Serie.S01.1080p: "+want {
		t.Errorf("replacement notes = %q", notes)
	}
}

// A library row with an automatic replacement on its way says so in front of
// the next search.
func TestLibraryRowTextSaysTheReplacementIsOnItsWay(t *testing.T) {
	t.Parallel()
	next := time.Date(2026, 12, 13, 10, 0, 0, 0, time.Local)
	row := store.Schedule{NextAt: next, Kind: store.ScheduleLibrary}
	if got, want := LibraryRowText(row), LibraryNextText(next); got != want {
		t.Errorf("plain row: %q, want %q", got, want)
	}
	row.LastResult, row.LastNote = requests.ResultLibraryReplacing, "sostituzione avviata il 06/12 alle 10:00"
	want := "sostituzione avviata il 06/12 alle 10:00; in libreria: prossima ricerca di una versione migliore (1080p o più): 13/12"
	if got := LibraryRowText(row); got != want {
		t.Errorf("row of a replacement: %q, want %q", got, want)
	}
	r := store.Request{ID: 1, Kind: "movie", Title: "Film", Year: 2000}
	up := UpcomingSearches(scheduler.Report{Now: next, Library: []scheduler.LibraryEntry{{Request: r, Row: row}}})
	if len(up) != 1 || up[0].Note != want {
		t.Errorf("upcoming = %+v, want the note %q", up, want)
	}
}
