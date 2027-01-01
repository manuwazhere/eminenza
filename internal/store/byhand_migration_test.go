package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
)

// The requests of before (schema 38) are automatic after the migration, and
// keep what they had.
func TestMigration039RequestsOfBeforeAreAutomatic(t *testing.T) {
	t.Parallel()
	ctx, path := context.Background(), filepath.Join(t.TempDir(), "eminenza.db")
	st, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	was, _, err := st.AddRequest(ctx, Request{Kind: "tv", TMDBID: 7, Title: "Serie", Followed: true, Quality: 1080}, []Item{{Season: 1}})
	if err != nil {
		t.Fatal(err)
	}
	st.Close()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("ALTER TABLE requests DROP COLUMN by_hand; PRAGMA user_version = 38"); err != nil {
		t.Fatal(err)
	}
	db.Close()
	if st, err = Open(path); err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if v := userVersion(t, path); v != 39 {
		t.Errorf("version %d", v)
	}
	now, err := st.Request(ctx, was.ID)
	if err != nil || now.ByHand || now.Title != was.Title || !now.Followed || now.Quality != 1080 {
		t.Errorf("request = %+v, %v", now, err)
	}
	if its, err := st.Items(ctx, was.ID); err != nil || len(its) != 1 {
		t.Errorf("items = %+v, %v", its, err)
	}
}
