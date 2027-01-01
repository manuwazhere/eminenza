package store

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

// The migration to 17 takes as judged (owned_at) only the rows of before
// with their metadata: a magnet whose metadata had not come was never
// judged, and is judged when they come.
func TestMigrationOwnsOnlyRowsWithMetadata(t *testing.T) {
	path := filepath.Join(t.TempDir(), "eminenza.db")
	atVersion(t, path, 16)
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	added := time.Now().Add(-time.Hour).Unix()
	for _, q := range []string{
		`INSERT INTO engine_torrents (hash, role, metainfo, added_at) VALUES ('withmeta', 'managed', x'64656565', ` + strconv.FormatInt(added, 10) + `)`,
		`INSERT INTO engine_torrents (hash, role, magnet, added_at) VALUES ('magnet', 'managed', 'magnet:?xt=urn:btih:00', ` + strconv.FormatInt(added, 10) + `)`,
		`INSERT INTO engine_torrents (hash, role, metainfo, added_at) VALUES ('nodate', 'manual', x'64656565', 0)`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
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
	got := map[string]time.Time{}
	for _, r := range rows {
		got[r.Hash] = r.OwnedAt
	}
	if !got["withmeta"].Equal(time.Unix(added, 0)) || got["nodate"].IsZero() || !got["magnet"].IsZero() {
		t.Errorf("owned_at = %v; want the time added with metadata, none for the magnet", got)
	}
}

// OwnEngineTorrent marks a row judged with its metadata; a second mark
// keeps the first time and the metadata; a save of the torrents does not
// take the mark away; a row not kept is ErrNotFound. A new row is not
// judged.
func TestOwnEngineTorrent(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	if err := s.AddEngineTorrent(ctx, EngineTorrent{Hash: "aa", Role: "managed", Magnet: "magnet:?xt=urn:btih:aa", AddedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if ts, _ := s.EngineTorrents(ctx); len(ts) != 1 || !ts[0].OwnedAt.IsZero() {
		t.Fatalf("rows = %+v, want not judged", ts)
	}
	first := time.Now().Add(-time.Minute).Truncate(time.Second)
	meta := []byte("d4:infod4:name1:aee")
	if err := s.OwnEngineTorrent(ctx, "aa", meta, "/d/Uno", first); err != nil {
		t.Fatal(err)
	}
	if err := s.OwnEngineTorrent(ctx, "aa", nil, "", time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveEngineTorrents(ctx, []EngineTorrent{{Hash: "aa", Role: "managed"}}, EngineMoved{}); err != nil {
		t.Fatal(err)
	}
	if ts, _ := s.EngineTorrents(ctx); len(ts) != 1 || !ts[0].OwnedAt.Equal(first) || !bytes.Equal(ts[0].Metainfo, meta) || ts[0].ContentPath != "/d/Uno" {
		t.Errorf("rows = %+v, want judged at %v with its metadata", ts, first)
	}
	if err := s.OwnEngineTorrent(ctx, "bb", nil, "", time.Now()); !errors.Is(err, ErrNotFound) {
		t.Errorf("own of a row not kept = %v, want ErrNotFound", err)
	}
}

// The torrents of a state file are imported as judged when they have their
// metadata, as the migration does; a magnet without them is not.
func TestImportOwnsRowsWithMetadata(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	added := time.Now().Add(-time.Hour).Truncate(time.Second)
	if err := s.ImportEngineTorrents(ctx, []EngineTorrent{
		{Hash: "aa", Role: "managed", Metainfo: []byte("d4:infod4:name1:aee"), AddedAt: added},
		{Hash: "bb", Role: "manual", Magnet: "magnet:?xt=urn:btih:bb", AddedAt: added},
	}); err != nil {
		t.Fatal(err)
	}
	ts, err := s.EngineTorrents(ctx)
	if err != nil || len(ts) != 2 {
		t.Fatalf("rows = %+v, %v", ts, err)
	}
	for _, r := range ts {
		if want := r.Hash == "aa"; r.OwnedAt.IsZero() == want || (want && !r.OwnedAt.Equal(added)) {
			t.Errorf("%s owned at %v, want judged %t", r.Hash, r.OwnedAt, want)
		}
	}
}
