package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
	"time"
)

// One key (request, season, episode) is one row whatever its origin: saving
// again with the other kind replaces it, and the kind read is the last one.
func TestScheduleKindSameKeyIsOneRow(t *testing.T) {
	ctx := context.Background()
	s := open(t)
	r, _, err := s.AddRequest(ctx, Request{Kind: "tv", TMDBID: 5, Title: "Serie"}, []Item{{Season: 1}})
	if err != nil {
		t.Fatal(err)
	}
	at := time.Unix(1000, 0)
	sc := Schedule{RequestID: r.ID, Season: 1, Episode: 2, AnchorAt: at, NextAt: at}
	if err := s.SaveSchedule(ctx, sc); err != nil {
		t.Fatal(err)
	}
	got, err := s.Schedule(ctx, r.ID, 1, 2)
	if err != nil || got.Kind != ScheduleItem {
		t.Fatalf("default kind = %q, %v, want item", got.Kind, err)
	}
	sc.Kind = ScheduleLibrary
	if err := s.SaveSchedule(ctx, sc); err != nil {
		t.Fatal(err)
	}
	got, err = s.Schedule(ctx, r.ID, 1, 2)
	if err != nil || got.Kind != ScheduleLibrary {
		t.Fatalf("kind after the second save = %q, %v, want library", got.Kind, err)
	}
	sc.Kind = ScheduleItem
	sc.Attempts = 3
	if err := s.SaveSchedule(ctx, sc); err != nil {
		t.Fatal(err)
	}
	all, err := s.Schedules(ctx, r.ID)
	if err != nil || len(all) != 1 || all[0].Kind != ScheduleItem || all[0].Attempts != 3 {
		t.Fatalf("schedules = %+v, %v, want one item row", all, err)
	}
}

// Migration 022 on a database of 021 with rows: the old rows are items, and
// the table refuses any other kind.
func TestMigration022SchedulesAreItemsAndKindIsChecked(t *testing.T) {
	path := filepath.Join(t.TempDir(), "eminenza.db")
	atVersion(t, path, 21)
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO requests (id, kind, tmdb_id, title, followed, all_seasons, created_at, updated_at) VALUES (1, 'tv', 10, 'Serie', 0, 0, 1, 1)`,
		`INSERT INTO search_schedule (request_id, season, episode, air_at, anchor_at, last_at, next_at, attempts, failures, state, last_result, last_note) VALUES (1, 1, 0, 0, 5, 0, 6, 2, 0, 'scheduled', '', '')`,
		`INSERT INTO search_schedule (request_id, season, episode, air_at, anchor_at, last_at, next_at, attempts, failures, state, last_result, last_note) VALUES (1, 1, 1, 0, 5, 0, 6, 0, 0, 'suspended', '', '')`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	db.Close()
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if v := userVersion(t, path); v != 39 {
		t.Fatalf("version = %d, want 36", v)
	}
	all, err := s.Schedules(context.Background(), 1)
	if err != nil || len(all) != 2 {
		t.Fatalf("schedules = %+v, %v", all, err)
	}
	for _, sc := range all {
		if sc.Kind != ScheduleItem {
			t.Errorf("row %d/%d has kind %q, want item", sc.Season, sc.Episode, sc.Kind)
		}
	}
	if _, err := s.db.Exec(`UPDATE search_schedule SET kind = 'other' WHERE episode = 1`); err == nil {
		t.Error("the CHECK accepted kind 'other'")
	}
	if err := s.SaveSchedule(context.Background(), Schedule{RequestID: 1, Season: 2, Kind: "other", AnchorAt: time.Unix(1, 0), NextAt: time.Unix(1, 0)}); err == nil {
		t.Error("SaveSchedule accepted kind 'other'")
	}
}
