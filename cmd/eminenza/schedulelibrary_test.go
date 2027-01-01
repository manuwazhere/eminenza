package main

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/config"
	"github.com/manuwazhere/eminenza/internal/scheduler"
	"github.com/manuwazhere/eminenza/internal/store"
)

// The library rows (D48) from the command line: `eminenza schedule` reads the
// settings of the database as serve does, so AUTO_UPGRADE=on saved there makes
// the row of an imported item below 1080p, and `request show` and the report
// of the round say it; with the setting gone the row goes.
func TestScheduleWithAutoUpgradeInTheDatabaseMakesTheLibraryRow(t *testing.T) {
	e := searchSetup(t, false)
	ctx := context.Background()
	st := e.open(t)
	now := time.Now().Truncate(time.Second)
	if err := st.SetMeta(ctx, e.id, "", now.AddDate(-1, 0, 0), now); err != nil {
		t.Fatal(err)
	}
	if err := st.SetItem(ctx, e.id, 0, 0, store.StateSent, ""); err != nil {
		t.Fatal(err)
	}
	if err := st.DeleteSchedule(ctx, e.id, 0, 0); err != nil { // the item is sent: its own row is gone
		t.Fatal(err)
	}
	g, err := st.AddGrab(ctx, store.Grab{RequestID: e.id, ReleaseID: "old", InfoHash: strings.Repeat("a", 40), Title: "Il.Nome.Della.Rosa.1986.720p.BluRay.x264.ITA-OLD", Method: "manual", State: store.GrabImported})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.AddImport(ctx, store.Import{RequestID: e.id, GrabID: g.ID, Source: "/downloads/x.mkv", Dest: "/mnt/film.mkv", Method: "hardlink", Size: 1}); err != nil {
		t.Fatal(err)
	}
	if err := st.SetSetting(ctx, "AUTO_UPGRADE", "on"); err != nil { // saved in the database, not in the environment
		t.Fatal(err)
	}
	st.Close()
	t.Setenv("AUTO_UPGRADE", "")

	var out, errOut bytes.Buffer
	if err := runSchedule(nil, &out, &errOut); err != nil {
		t.Fatalf("%v\n%s", err, errOut.String())
	}
	st = e.open(t)
	row, err := st.Schedule(ctx, e.id, 0, 0)
	if err != nil || row.Kind != store.ScheduleLibrary || row.State != store.ScheduleActive {
		t.Fatalf("row = %+v, %v, want a library row", row, err)
	}
	if want := row.LastAt.Add(168 * time.Hour); !row.NextAt.Equal(want) || row.LastAt.After(time.Now()) {
		t.Errorf("row = %+v, want next a week (the default interval) after the import", row)
	}
	st.Close()
	line := "in libreria: prossima ricerca di una versione migliore (1080p o più): " + row.NextAt.In(time.Local).Format("02/01")
	if !strings.Contains(out.String(), line) || !strings.Contains(out.String(), "In libreria (ricerca di una versione migliore)") {
		t.Errorf("the report lacks the library line %q:\n%s", line, out.String())
	}
	// The dry run says it too, and the row is not touched.
	var dry bytes.Buffer
	if err := runSchedule([]string{"-dry-run"}, &dry, &errOut); err != nil || !strings.Contains(dry.String(), line) {
		t.Errorf("dry run: %v\n%s", err, dry.String())
	}
	var show bytes.Buffer
	if err := runRequest([]string{"show", "1"}, &show, &errOut); err != nil || !strings.Contains(show.String(), line) {
		t.Errorf("request show: %v\n%s", err, show.String())
	}

	// With the setting gone, the row goes.
	st = e.open(t)
	if err := st.UnsetSetting(ctx, "AUTO_UPGRADE"); err != nil {
		t.Fatal(err)
	}
	st.Close()
	if err := runSchedule(nil, &out, &errOut); err != nil {
		t.Fatal(err)
	}
	st = e.open(t)
	defer st.Close()
	if _, err := st.Schedule(ctx, e.id, 0, 0); err == nil {
		t.Error("the library row is still there with the switch off")
	}
}

// A round with library rows only is not «Niente in programma»; the rows say
// when they are searched and, in a round, what came of the search.
func TestPrintScheduleReportOfLibraryRows(t *testing.T) {
	next := time.Date(2026, 12, 12, 10, 0, 0, 0, time.Local)
	r := store.Request{ID: 4, Title: "Film", Kind: "movie"}
	rep := scheduler.Report{Now: time.Now(), Library: []scheduler.LibraryEntry{
		{Request: r, Row: store.Schedule{NextAt: next, Kind: store.ScheduleLibrary}},
		{Request: store.Request{ID: 5, Title: "Altro", Kind: "movie"}, Row: store.Schedule{NextAt: next, Kind: store.ScheduleLibrary}, Due: true, Action: "sostituzione automatica in corso: la voce non si cerca"},
	}}
	var b bytes.Buffer
	printScheduleReport(&b, rep, config.Config{}, true)
	for _, want := range []string{"In libreria (ricerca di una versione migliore)", "4 Film, Film: in libreria: prossima ricerca di una versione migliore (1080p o più): 12/12",
		"(sostituzione automatica in corso: la voce non si cerca)"} {
		if !strings.Contains(b.String(), want) {
			t.Errorf("the report lacks %q:\n%s", want, b.String())
		}
	}
	if strings.Contains(b.String(), "Niente in programma.") {
		t.Errorf("a report with library rows says nothing is scheduled:\n%s", b.String())
	}
	var rows bytes.Buffer
	printLibraryRows(&rows, []store.Schedule{{Season: 1, Episode: 2, NextAt: next, LastNote: "nessuna release migliore", Kind: store.ScheduleLibrary}}, "tv")
	if !strings.Contains(rows.String(), "S01E02: in libreria: prossima ricerca di una versione migliore (1080p o più): 12/12") || !strings.Contains(rows.String(), "nessuna release migliore") {
		t.Errorf("request show lines:\n%s", rows.String())
	}
}
