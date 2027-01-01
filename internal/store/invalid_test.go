package store

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
	"time"
)

// The migration to 18 keeps the rows of before as they were, none of them
// invalid: their metadata judge them again as before.
func TestMigrationKeepsRowsValid(t *testing.T) {
	path := filepath.Join(t.TempDir(), "eminenza.db")
	atVersion(t, path, 17)
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO engine_torrents (hash, role, magnet, added_at) VALUES ('magnet', 'managed', 'magnet:?xt=urn:btih:00', 1)`); err != nil {
		t.Fatal(err)
	}
	db.Close()
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	rows, err := s.EngineTorrents(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].Hash != "magnet" || rows[0].Invalid {
		t.Errorf("rows = %+v, want the magnet, not invalid", rows)
	}
}

// MarkEngineTorrentInvalid marks a row; a save of the torrents does not
// take the mark away; a row not kept is ErrNotFound; removed, the row goes
// whole, mark included. A new row is not invalid.
func TestMarkEngineTorrentInvalid(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	if err := s.AddEngineTorrent(ctx, EngineTorrent{Hash: "aa", Role: "managed", Magnet: "magnet:?xt=urn:btih:aa", AddedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if ts, _ := s.EngineTorrents(ctx); len(ts) != 1 || ts[0].Invalid {
		t.Fatalf("rows = %+v, want one not invalid", ts)
	}
	if err := s.MarkEngineTorrentInvalid(ctx, "aa"); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveEngineTorrents(ctx, []EngineTorrent{{Hash: "aa", Role: "managed"}}, EngineMoved{}); err != nil {
		t.Fatal(err)
	}
	if ts, _ := s.EngineTorrents(ctx); len(ts) != 1 || !ts[0].Invalid {
		t.Errorf("rows = %+v, want it invalid after a save", ts)
	}
	if err := s.MarkEngineTorrentInvalid(ctx, "bb"); !errors.Is(err, ErrNotFound) {
		t.Errorf("mark of a row not kept = %v, want ErrNotFound", err)
	}
	if err := s.DeleteEngineTorrent(ctx, "aa", EngineMoved{}); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := s.q().QueryRowContext(ctx, `SELECT COUNT(*) FROM engine_torrents`).Scan(&n); err != nil || n != 0 {
		t.Errorf("rows after the removal = %d (%v), want none", n, err)
	}
}
