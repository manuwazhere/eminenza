package store

import (
	"database/sql"
	"fmt"
	"path/filepath"
	"sort"
	"testing"
)

// The rebuild of requests (migration 009) must keep every row of every table
// that refers to it: dropping the old table with foreign keys on would
// cascade and empty them all. Ids stay, and a deleted id is never given again.
func TestMigrationRequestIDsKeepsEverything(t *testing.T) {
	path := filepath.Join(t.TempDir(), "eminenza.db")
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	entries, err := migrations.ReadDir("migrations")
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		if e.Name() < "009" {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)
	for _, n := range names {
		body, _ := migrations.ReadFile("migrations/" + n)
		if _, err := db.Exec(string(body)); err != nil {
			t.Fatalf("%s: %v", n, err)
		}
	}
	// A database like a real one: ids with a hole (a request was deleted),
	// a movie and a show, with rows in every table that refers to requests.
	seed := []string{
		`PRAGMA user_version = 8`,
		`INSERT INTO requests (id, kind, tmdb_id, title, year, followed, all_seasons, tmdb_status, completed_at, created_at, updated_at)
		 VALUES (1, 'movie', 192, 'Il nome della rosa', 1986, 0, 0, '', 0, 1700000000, 1700000000),
		        (2, 'tv', 87108, 'Chernobyl', 2019, 1, 1, 'Ended', 1700000500, 1700000100, 1700000100),
		        (5, 'tv', 67070, 'Fleabag', 2016, 0, 0, 'Ended', 0, 1700000200, 1700000200)`,
		`INSERT INTO request_items (request_id, season, episode, state, updated_at) VALUES (1, 0, 0, 'sent', 1), (2, 1, 0, 'sent', 1), (5, 1, 0, 'requested', 1)`,
		`INSERT INTO found_releases (request_id, season, episode, release_id, position, status, title, found_at) VALUES (1, 0, 0, 'r1', 0, 'accepted', 'Film', 1)`,
		`INSERT INTO discarded_releases (request_id, release_id, reason, discarded_at) VALUES (1, 'old', 'bloccato', 1)`,
		`INSERT INTO grabs (id, request_id, season, episode, release_id, info_hash, title, method, sent_at) VALUES (7, 1, 0, 0, 'r1', 'abc', 'Film', 'magnet', 1), (8, 2, 1, 0, 'r2', 'def', 'Chernobyl S01', 'torrent', 1)`,
		`INSERT INTO events (request_id, kind, message, at) VALUES (1, 'sent', 'inviato', 1), (2, 'sent', 'inviato', 1)`,
		`INSERT INTO imports (request_id, grab_id, season, episode, source, dest, method, at) VALUES (1, 7, 0, 0, '/downloads/a', '/movies/a', 'hardlink', 1)`,
		`INSERT INTO search_schedule (request_id, season, episode, anchor_at, next_at) VALUES (5, 1, 0, 1, 2)`,
		`INSERT INTO seasons (request_id, season, refreshed_at) VALUES (2, 1, 1)`,
		`INSERT INTO episodes (request_id, season, episode) VALUES (2, 1, 1), (2, 1, 2)`,
	}
	for _, q := range seed {
		if _, err := db.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	tables := []string{"requests", "request_items", "found_releases", "discarded_releases", "grabs", "events", "imports", "search_schedule", "seasons", "episodes"}
	before := map[string]int{}
	for _, tb := range tables {
		before[tb] = count(t, db, tb)
	}
	db.Close()

	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for _, tb := range tables {
		var n int
		if err := s.db.QueryRow("SELECT COUNT(*) FROM " + tb).Scan(&n); err != nil || n != before[tb] {
			t.Errorf("%s: %d rows after the migration, %d before (%v)", tb, n, before[tb], err)
		}
	}
	r, err := s.Request(ctx, 2)
	if err != nil || r.Title != "Chernobyl" || !r.Followed || r.SeenSeason != 1 || r.TMDBStatus != "Ended" || r.CompletedAt.IsZero() {
		t.Errorf("request 2 after the migration = %+v, %v", r, err)
	}
	if gs, err := s.Grabs(ctx, 1); err != nil || len(gs) != 1 || gs[0].ID != 7 {
		t.Errorf("grabs of request 1 = %+v, %v", gs, err)
	}
	var fkOn int
	if err := s.db.QueryRow("PRAGMA foreign_keys").Scan(&fkOn); err != nil || fkOn != 1 {
		t.Errorf("foreign_keys = %d, %v: must be on again after the migration", fkOn, err)
	}
	rows, err := s.db.Query("PRAGMA foreign_key_check")
	if err != nil {
		t.Fatal(err)
	}
	if rows.Next() {
		t.Error("foreign_key_check reports a broken reference")
	}
	rows.Close()
	// The cascade still works...
	if err := s.DeleteRequest(ctx, 5); err != nil {
		t.Fatal(err)
	}
	if n := count(t, s.db, "search_schedule"); n != 0 {
		t.Errorf("search_schedule has %d rows after deleting request 5: the cascade is gone", n)
	}
	// ...and the id of the deleted request is not given again.
	got, _, err := s.AddRequest(ctx, Request{Kind: "movie", TMDBID: 1, Title: "Nuovo"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got.ID <= 5 {
		t.Errorf("new request got id %d, but 5 was used before: ids must not be reused", got.ID)
	}
	if err := s.DeleteRequest(ctx, got.ID); err != nil {
		t.Fatal(err)
	}
	again, _, err := s.AddRequest(ctx, Request{Kind: "movie", TMDBID: 2, Title: "Ancora"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if again.ID <= got.ID {
		t.Errorf("id %d reused after deleting the highest one (%d)", again.ID, got.ID)
	}
}

func count(t *testing.T, db *sql.DB, table string) int {
	t.Helper()
	var n int
	if err := db.QueryRow(fmt.Sprintf("SELECT COUNT(*) FROM %s", table)).Scan(&n); err != nil {
		t.Fatalf("count %s: %v", table, err)
	}
	return n
}
