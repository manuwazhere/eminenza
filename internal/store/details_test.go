package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"reflect"
	"testing"
)

// Migration 027 adds details_url: a database at 26 with rows goes to 27
// with every row as it was and no link (NULL); a search saved after it
// keeps the link of each release and reads it back, "" for one with none.
func TestMigration027KeepsTheRowsAndSavesTheLink(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "eminenza.db")
	atVersion(t, path, 26)
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO requests (id, kind, tmdb_id, title, created_at, updated_at) VALUES (1, 'movie', 603, 'Matrix', 1, 1)`,
		`INSERT INTO found_releases (request_id, season, episode, release_id, position, status, reason, reason_code, note, title, indexers, size, seeders, score, quality, codec, over_limit, found_at, indexer, guid, info_hash, download_url, magnet_url)
		 VALUES (1, 0, 0, 'hash:aa', 0, 'accepted', '', '', 'nota', 'Matrix.1999.iTA.1080p', 'Alfa', 1000, 5, 100, '1080p', 'x264', 0, 1, 'Alfa', 'https://alfa.example/torrent/1/', 'aa', 'http://prowlarr.test/1/download', '')`,
		`INSERT INTO found_releases (request_id, season, episode, release_id, position, status, reason, reason_code, title, found_at) VALUES (1, 0, 0, 'hash:bb', 1, 'rejected', 'punteggio -9900 sotto il minimo 1', 'score_non_ita', 'Matrix.1999.ENG', 1)`,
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
	if err != nil || len(got) != 2 {
		t.Fatalf("found = %+v, %v", got, err)
	}
	want := FoundRelease{RequestID: 1, ReleaseID: "hash:aa", Status: FoundAccepted, Note: "nota", Title: "Matrix.1999.iTA.1080p", Indexers: "Alfa", Size: 1000, Seeders: 5,
		Score: 100, Quality: "1080p", Codec: "x264", FoundAt: got[0].FoundAt, Indexer: "Alfa", GUID: "https://alfa.example/torrent/1/", InfoHash: "aa",
		DownloadURL: "http://prowlarr.test/1/download"}
	if !reflect.DeepEqual(got[0], want) || got[1].ReasonCode != "score_non_ita" || got[1].Reason != "punteggio -9900 sotto il minimo 1" || got[1].Details != "" {
		t.Errorf("rows after the migration:\n got %+v\n     %+v\nwant %+v", got[0], got[1], want)
	}
	var nulls int
	if err := st.db.QueryRow(`SELECT COUNT(*) FROM found_releases WHERE details_url IS NULL`).Scan(&nulls); err != nil || nulls != 2 {
		t.Errorf("rows of before with no link: %d, %v; want 2", nulls, err)
	}

	rels := []FoundRelease{
		{ReleaseID: "hash:cc", Status: FoundAccepted, Title: "Matrix.1999.iTA.2160p", Details: "https://tracker.example/details/3"},
		{ReleaseID: "hash:dd", Status: FoundFiltered, Title: "Matrix.Reloaded.2003.iTA", Details: "http://lime.example/4.html"},
		{ReleaseID: "hash:ee", Status: FoundRejected, Title: "Matrix.1999.ENG"},
	}
	if err := st.ReplaceFound(ctx, 1, 0, 0, rels); err != nil {
		t.Fatal(err)
	}
	got, err = st.Found(ctx, 1, 0, 0)
	if err != nil || len(got) != 3 {
		t.Fatalf("found = %+v, %v", got, err)
	}
	for i, r := range rels {
		if got[i].Details != r.Details {
			t.Errorf("%s: link %q, want %q", r.Title, got[i].Details, r.Details)
		}
	}
}
