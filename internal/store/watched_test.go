package store

import (
	"database/sql"
	"path/filepath"
	"testing"
	"time"
)

// Migration 037 (message 634) on a database of schema 36 with a request in it:
// the request stays, and the new table is there and empty.
func TestWatchedComesToADatabaseOfBefore(t *testing.T) {
	path := filepath.Join(t.TempDir(), "eminenza.db")
	atVersion(t, path, 36)
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO requests (id, kind, tmdb_id, title, original_title, original_language, year, created_at, updated_at) VALUES (7, 'movie', 603, 'Matrix', 'The Matrix', 'en', 1999, 1, 1)`); err != nil {
		t.Fatal(err)
	}
	db.Close()
	st, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if v := userVersion(t, path); v != 39 {
		t.Errorf("schema %d", v)
	}
	r, err := st.Request(t.Context(), 7)
	if err != nil || r.Title != "Matrix" {
		t.Errorf("the request: %+v, %v", r, err)
	}
	if _, ok, err := st.Watched(t.Context(), WatchedKey{Kind: "movie", TMDBID: 603}); ok || err != nil {
		t.Errorf("a row before anybody watched: %v, %v", ok, err)
	}
}

// Where one is, that it was seen, and that it was taken off the row of the
// home are three things: none undoes another, except that watching again brings
// the film back in the row.
func TestWatched(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "eminenza.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := t.Context()
	k := WatchedKey{Kind: "tv", TMDBID: 1, Season: 2, Episode: 3}
	day := func(n int) time.Time { return time.Unix(int64(n)*86400, 0) }
	check := func(what string, position time.Duration, watched, seen, hidden time.Time) {
		t.Helper()
		w, ok, err := st.Watched(ctx, k)
		if err != nil || !ok {
			t.Fatalf("%s: %v, %v", what, ok, err)
		}
		if w.WatchedKey != k || w.Position != position || w.Duration != 40*time.Minute || !w.WatchedAt.Equal(watched) || !w.SeenAt.Equal(seen) || !w.HiddenAt.Equal(hidden) {
			t.Errorf("%s: %+v", what, w)
		}
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	var never time.Time
	at := 12*time.Minute + 345*time.Millisecond
	must(st.SavePosition(ctx, k, at, 40*time.Minute, day(1)))
	check("begun", at, day(1), never, never)
	must(st.MarkSeen(ctx, k, 40*time.Minute, day(2)))
	check("seen", 0, day(2), day(2), never)
	must(st.SavePosition(ctx, k, at, 40*time.Minute, day(3)))
	check("begun again", at, day(3), day(2), never)
	if _, err := st.db.Exec(`UPDATE watched SET hidden_at = ?`, day(4).Unix()); err != nil {
		t.Fatal(err)
	}
	check("off the row", at, day(3), day(2), day(4))
	must(st.SavePosition(ctx, k, 2*at, 40*time.Minute, day(5)))
	check("watched after that", 2*at, day(5), day(2), never)
	for _, other := range []WatchedKey{{"movie", 1, 0, 0}, {"tv", 1, 2, 4}, {"tv", 1, 3, 3}, {"tv", 2, 2, 3}} {
		if _, ok, err := st.Watched(ctx, other); ok || err != nil {
			t.Errorf("%+v has the row of %+v (%v)", other, k, err)
		}
	}
}
