package main

import (
	"bytes"
	"context"
	"log/slog"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/app"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/view"
)

// withLocal runs the test with the given time zone as the process's local
// one, as TZ would set it.
func withLocal(t *testing.T, zone string) {
	t.Helper()
	loc, err := time.LoadLocation(zone)
	if err != nil {
		t.Fatalf("zone %s: %v", zone, err)
	}
	old := time.Local
	time.Local = loc
	t.Cleanup(func() { time.Local = old })
}

func TestWhenShowsLocalTimeWithZone(t *testing.T) {
	winter := time.Date(2026, 10, 26, 17, 21, 0, 0, time.UTC)
	summer := time.Date(2026, 7, 1, 12, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		zone string
		at   time.Time
		want string
	}{
		{"Europe/Rome", winter, "2026-10-26 18:21 CET"},
		{"Europe/Rome", summer, "2026-07-01 14:00 CEST"},
		{"UTC", winter, "2026-10-26 17:21 UTC"},
		{"UTC", summer, "2026-07-01 12:00 UTC"},
	} {
		t.Run(c.zone+" "+c.at.Format("01"), func(t *testing.T) {
			withLocal(t, c.zone)
			// A time as the store gives it (time.Unix: local) and one in UTC.
			if got := view.When(time.Unix(c.at.Unix(), 0)); got != c.want {
				t.Errorf("view.When(local) = %q, want %q", got, c.want)
			}
			if got := view.When(c.at); got != c.want {
				t.Errorf("view.When(utc) = %q, want %q", got, c.want)
			}
		})
	}
	if got := view.When(time.Time{}); got != "-" {
		t.Errorf("view.When(zero) = %q", got)
	}
}

// Logs stay in UTC whatever the zone of the process.
func TestLoggerStaysInUTC(t *testing.T) {
	at := time.Date(2026, 10, 26, 17, 21, 0, 0, time.UTC)
	for _, zone := range []string{"Europe/Rome", "UTC"} {
		t.Run(zone, func(t *testing.T) {
			withLocal(t, zone)
			var buf bytes.Buffer
			l := app.NewLogger(&buf, slog.LevelInfo)
			rec := slog.NewRecord(at.In(time.Local), slog.LevelInfo, "hello", 0)
			if err := l.Handler().Handle(context.Background(), rec); err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(buf.String(), "time=2026-10-26T17:21:00.000Z ") {
				t.Errorf("log line = %q, want UTC", buf.String())
			}
		})
	}
}

// The tables show the local time with the zone: schedule and request show.
func TestTablesShowLocalTime(t *testing.T) {
	last := time.Date(2026, 10, 26, 17, 21, 0, 0, time.UTC)
	next := time.Date(2026, 10, 27, 5, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		zone       string
		last, next string
	}{
		{"Europe/Rome", "2026-10-26 18:21 CET", "2026-10-27 06:00 CET"},
		{"UTC", "2026-10-26 17:21 UTC", "2026-10-27 05:00 UTC"},
	} {
		t.Run(c.zone, func(t *testing.T) {
			withLocal(t, c.zone)
			dir := t.TempDir()
			t.Setenv("DATA_DIR", dir)
			t.Setenv("TMDB_READ_TOKEN", "")
			st, err := store.Open(filepath.Join(dir, "eminenza.db"))
			if err != nil {
				t.Fatal(err)
			}
			ctx := context.Background()
			m, _, _ := st.AddRequest(ctx, store.Request{Kind: "movie", TMDBID: 192, Title: "Il nome della rosa"}, []store.Item{{}})
			st.SetItem(ctx, m.ID, 0, 0, store.StateNotFound, "")
			st.SetMeta(ctx, m.ID, "", last.AddDate(-1, 0, 0), last)
			if err := st.SaveSchedule(ctx, store.Schedule{RequestID: m.ID, AirAt: last.AddDate(-1, 0, 0), AnchorAt: last.Add(-time.Hour), LastAt: last, NextAt: next, Attempts: 1}); err != nil {
				t.Fatal(err)
			}
			if err := st.ReplaceFound(ctx, m.ID, 0, 0, []store.FoundRelease{{ReleaseID: "x", Status: store.FoundAccepted, Title: "Film.ITA"}}); err != nil {
				t.Fatal(err)
			}
			st.Close()

			var out, errOut bytes.Buffer
			if err := runSchedule([]string{"-dry-run"}, &out, &errOut); err != nil {
				t.Fatalf("%v\n%s", err, errOut.String())
			}
			for _, want := range []string{c.last, c.next} {
				if !strings.Contains(out.String(), want) {
					t.Errorf("schedule lacks %q:\n%s", want, out.String())
				}
			}
			out.Reset()
			if err := runRequest([]string{"show", "1"}, &out, &errOut); err != nil {
				t.Fatalf("%v\n%s", err, errOut.String())
			}
			for _, want := range []string{"ultima " + c.last, "prossima " + c.next, "ultima ricerca ("} {
				if !strings.Contains(out.String(), want) {
					t.Errorf("show lacks %q:\n%s", want, out.String())
				}
			}
			// The time of the last search is the store's clock: it carries the zone too.
			if !regexp.MustCompile(`ultima ricerca \(\d{4}-\d\d-\d\d \d\d:\d\d [A-Z+0-9-]+\)`).MatchString(out.String()) {
				t.Errorf("last search without a zone:\n%s", out.String())
			}
		})
	}
}

// The rejection reasons are in Italian in request show too, as saved with the
// search (verbose lists the rejected releases).
func TestRequestShowRejectionReasonsInItalian(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("DATA_DIR", dir)
	st, err := store.Open(filepath.Join(dir, "eminenza.db"))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	m, _, _ := st.AddRequest(ctx, store.Request{Kind: "movie", TMDBID: 192, Title: "Il nome della rosa"}, []store.Item{{}})
	if err := st.ReplaceFound(ctx, m.ID, 0, 0, []store.FoundRelease{
		{ReleaseID: "a", Status: store.FoundAccepted, Title: "Film.ITA.1080p", Score: 100},
		{ReleaseID: "b", Status: store.FoundRejected, Title: "Film.ENG.1080p", Reason: "punteggio -10000 sotto il minimo 1"},
	}); err != nil {
		t.Fatal(err)
	}
	st.Close()
	var out, errOut bytes.Buffer
	if err := runRequest([]string{"show", "-v", "1"}, &out, &errOut); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "punteggio -10000 sotto il minimo 1") || strings.Contains(out.String(), "below minimum") {
		t.Errorf("output:\n%s", out.String())
	}
}
