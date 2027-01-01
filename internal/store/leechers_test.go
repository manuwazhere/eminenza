package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
)

// Migration 029 adds leechers: a database at 28 with rows goes to 29 with
// every row as it was and no leechers (NULL); a search saved after it keeps
// the leechers of each release, a zero as a zero and none as nil.
func TestMigration029KeepsTheRowsAndSavesTheLeechers(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "eminenza.db")
	atVersion(t, path, 28)
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO requests (id, kind, tmdb_id, title, created_at, updated_at) VALUES (1, 'movie', 603, 'Matrix', 1, 1)`,
		`INSERT INTO found_releases (request_id, season, episode, release_id, position, status, reason, reason_code, note, title, indexers, size, seeders, score, quality, codec, over_limit, found_at, indexer, guid, info_hash, download_url, magnet_url, details_url)
		 VALUES (1, 0, 0, 'hash:aa', 0, 'accepted', '', '', '', 'Matrix.1999.iTA.1080p', 'Alfa', 1000, 5, 100, '1080p', 'x264', 0, 1, 'Alfa', '', 'aa', '', '', 'https://alfa.example/torrent/1/')`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	db.Close()

	st, err := Open(path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()
	if v := userVersion(t, path); v != 39 {
		t.Fatalf("version = %d, want 36", v)
	}
	got, err := st.Found(ctx, 1, 0, 0)
	if err != nil || len(got) != 1 || got[0].Leechers != nil || got[0].Seeders != 5 || got[0].Details != "https://alfa.example/torrent/1/" {
		t.Fatalf("found = %+v, %v: want the row as it was, no leechers", got, err)
	}

	n := func(v int) *int { return &v }
	rels := []FoundRelease{
		{ReleaseID: "hash:cc", Status: FoundAccepted, Title: "Matrix.1999.iTA.2160p", Seeders: 3, Leechers: n(12)},
		{ReleaseID: "hash:dd", Status: FoundFiltered, Title: "Matrix.Reloaded.2003.iTA", Leechers: n(0)},
		{ReleaseID: "hash:ee", Status: FoundRejected, Title: "Matrix.1999.ENG", NoSeeders: true},
	}
	if err := st.ReplaceFound(ctx, 1, 0, 0, rels); err != nil {
		t.Fatal(err)
	}
	got, err = st.Found(ctx, 1, 0, 0)
	if err != nil || len(got) != 3 {
		t.Fatalf("found = %+v, %v", got, err)
	}
	for i, r := range rels {
		if got[i].Seeders != r.Seeders || got[i].NoSeeders != r.NoSeeders {
			t.Errorf("%s: seeders %d, unknown %v", r.Title, got[i].Seeders, got[i].NoSeeders)
		}
		g := got[i].Leechers
		if (g == nil) != (r.Leechers == nil) || g != nil && *g != *r.Leechers {
			t.Errorf("%s: leechers %v, want %v", r.Title, g, r.Leechers)
		}
	}
}
