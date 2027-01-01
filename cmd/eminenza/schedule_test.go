package main

import (
	"bytes"
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/store"
)

// A dry run prints what would be searched and when the next search of each
// item is, and changes nothing.
func TestScheduleDryRun(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("DATA_DIR", dir)
	t.Setenv("TMDB_READ_TOKEN", "") // TMDB is not reachable: the rows stay as they are
	st, err := store.Open(filepath.Join(dir, "eminenza.db"))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	now := time.Now().Truncate(time.Second)
	var ids []int64
	for i, tmdbID := range []int{192, 193} {
		r, _, err := st.AddRequest(ctx, store.Request{Kind: "movie", TMDBID: tmdbID, Title: "Film"}, []store.Item{{}})
		if err != nil {
			t.Fatal(err)
		}
		if err := st.SetItem(ctx, r.ID, 0, 0, store.StateNotFound, "nessuna release accettata"); err != nil {
			t.Fatal(err)
		}
		if err := st.SetMeta(ctx, r.ID, "", now.AddDate(-1, 0, 0), now); err != nil { // metadata read earlier
			t.Fatal(err)
		}
		next := now.Add(-time.Hour) // due
		if i == 1 {
			next = now.Add(5 * time.Hour) // not yet
		}
		if err := st.SaveSchedule(ctx, store.Schedule{RequestID: r.ID, Season: 0, Episode: 0, AirAt: now.AddDate(-1, 0, 0).Truncate(time.Second), AnchorAt: now.Add(-day), NextAt: next, Attempts: 2}); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, r.ID)
	}
	st.Close()

	var out, errOut bytes.Buffer
	if err := runSchedule([]string{"-dry-run"}, &out, &errOut); err != nil {
		t.Fatalf("%v\n%s", err, errOut.String())
	}
	text := out.String()
	for _, want := range []string{"Prova: nessuna ricerca", "cercata in questo giro", "non ancora dovuta, prossima", "PROSSIMA", "Film", "Massimo "} {
		if !strings.Contains(text, want) {
			t.Errorf("output lacks %q:\n%s", want, text)
		}
	}
	if strings.Count(text, "cercata in questo giro") != 1 {
		t.Errorf("only the due item would be searched:\n%s", text)
	}

	st, _ = store.Open(filepath.Join(dir, "eminenza.db"))
	defer st.Close()
	row, err := st.Schedule(ctx, ids[0], 0, 0)
	if err != nil || row.Attempts != 2 || row.LastAt.Unix() != 0 && !row.LastAt.IsZero() {
		t.Errorf("a dry run changed the row: %+v, %v", row, err)
	}
}

const day = 24 * time.Hour

// The dry run lists the blocked downloads too.
func TestScheduleDryRunBlocked(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("DATA_DIR", dir)
	st, err := store.Open(filepath.Join(dir, "eminenza.db"))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	r, _, _ := st.AddRequest(ctx, store.Request{Kind: "movie", TMDBID: 192, Title: "Il nome della rosa"}, []store.Item{{}})
	st.SetItem(ctx, r.ID, 0, 0, store.StateSent, "")
	g, err := st.AddGrab(ctx, store.Grab{RequestID: r.ID, ReleaseID: "x", InfoHash: strings.Repeat("a", 40), Title: "Il.Nome.Della.Rosa.1986.1080p", Method: "magnet"})
	if err != nil {
		t.Fatal(err)
	}
	g.State = store.GrabStalled
	st.UpdateGrab(ctx, g)
	st.Close()

	var out, errOut bytes.Buffer
	if err := runSchedule([]string{"-dry-run"}, &out, &errOut); err != nil {
		t.Fatalf("%v\n%s", err, errOut.String())
	}
	for _, want := range []string{"Download bloccati", "Il.Nome.Della.Rosa.1986.1080p", "cercata in questo giro"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output lacks %q:\n%s", want, out.String())
		}
	}
}

// A request just made has nothing in the schedule yet: the dry run says its
// data will be read at the first round; once read, it says when the first
// search would be.
func TestScheduleDryRunNewRequests(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("DATA_DIR", dir)
	st, err := store.Open(filepath.Join(dir, "eminenza.db"))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	fresh, _, _ := st.AddRequest(ctx, store.Request{Kind: "movie", TMDBID: 192, Title: "Il nome della rosa", Year: 1986}, []store.Item{{}})
	read, _, _ := st.AddRequest(ctx, store.Request{Kind: "movie", TMDBID: 603, Title: "Matrix", Year: 1999}, []store.Item{{}})
	release := time.Now().AddDate(0, 0, 20).Truncate(time.Hour) // not out for 20 days
	if err := st.SetMeta(ctx, read.ID, "", release, time.Now()); err != nil {
		t.Fatal(err)
	}
	st.Close()

	var out, errOut bytes.Buffer
	if err := runSchedule([]string{"-dry-run"}, &out, &errOut); err != nil {
		t.Fatalf("%v\n%s", err, errOut.String())
	}
	text := out.String()
	for _, want := range []string{
		"verranno letti al primo giro",
		fmt.Sprintf("%d Il nome della rosa", fresh.ID),
		"nuova",
		"non ancora in programma, prima ricerca " + release.Add(12*time.Hour).Local().Format("2006-01-02 15:04"),
	} {
		if !strings.Contains(text, want) {
			t.Errorf("output lacks %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "Niente in programma") {
		t.Errorf("output:\n%s", text)
	}
	if strings.Contains(text, "Matrix (1999)") && strings.Contains(text, "verranno letti") && strings.Index(text, "Matrix") < strings.Index(text, "verranno letti") {
		t.Errorf("the request with data is listed as unread:\n%s", text)
	}

	st, _ = store.Open(filepath.Join(dir, "eminenza.db"))
	defer st.Close()
	if rows, _ := st.Schedules(ctx, 0); len(rows) != 0 {
		t.Errorf("a dry run saved rows: %+v", rows)
	}
}
