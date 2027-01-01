package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"strings"
	"testing"
)

// Migration 035 (message 558): a GUID that is a magnet leaves the ids and the
// GUIDs. No row of a search is lost, two with the same id included, and what was
// discarded stays so.
func TestMigration035TakesTheMagnetsOutOfTheIDs(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "eminenza.db")
	atVersion(t, path, 34)
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	a, b, c := strings.Repeat("a1", 20), strings.Repeat("B2", 20), strings.Repeat("c3", 20)
	magnet := func(hash string) string {
		return "magnet:?xt=urn:btih:" + hash + "&dn=x&tr=http://t.example/PASS123/announce"
	}
	found := func(id, title, guid, hash, details string) string {
		return `INSERT INTO found_releases (request_id, season, episode, release_id, position, status, title, indexers, found_at, indexer, guid, info_hash, details_url)
			VALUES (1, 0, 0, '` + id + `', 0, 'accepted', '` + title + `', 'P', 1, 'P', '` + guid + `', '` + hash + `', ` + details + `)`
	}
	const short = "magnet:?xt=urn:btih:zz"
	for _, q := range []string{
		`INSERT INTO requests (id, kind, tmdb_id, title, created_at, updated_at) VALUES (1, 'movie', 603, 'Matrix', 1, 1)`,
		found(a, "hash and page", magnet(a), a, "'https://p.example/1'"),
		found("guid:"+magnet(b), "no hash", magnet(b), "", "NULL"),
		found("guid:"+magnet(a), "the hash of the first", magnet(a), "", "NULL"),
		found("guid:"+short+"1", "same page", short+"1", "", "'https://p.example/4'"),
		found("guid:"+short+"2", "same page too", short+"2", "", "'https://p.example/4'"),
		found("guid:"+short+"3", "no page", short+"3", "", "NULL"),
		found("guid:https://p.example/9", "no magnet", "https://p.example/9", "", "'https://p.example/9'"),
		`INSERT INTO grabs (id, request_id, season, episode, release_id, info_hash, title, indexer, method, sent_at) VALUES
			(1, 1, 0, 0, 'guid:` + magnet(b) + `', '` + strings.ToLower(b) + `', 'no hash', 'P', 'magnet', 1),
			(2, 1, 0, 0, '` + a + `', '` + a + `', 'first', 'P', 'magnet', 1),
			(3, 1, 0, 0, 'guid:` + magnet(a) + `', '` + a + `', 'again', 'P', 'magnet', 1)`,
		`INSERT INTO discarded_releases (request_id, release_id, title, reason, discarded_at) VALUES
			(1, 'guid:` + magnet(c) + `', 'gone', 'bloccata', 1), (1, 'guid:https://p.example/9', 'page', 'bloccata', 1)`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	db.Close()

	st, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	got, err := st.Found(ctx, 1, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	ids := map[string]string{} // by title
	seen := map[string]bool{}
	for _, r := range got {
		ids[r.Title] = r.ReleaseID
		if seen[r.ReleaseID] {
			t.Errorf("two rows with the id %s", r.ReleaseID)
		}
		seen[r.ReleaseID] = true
		if s := r.ReleaseID + r.GUID + r.Details; strings.Contains(s, "magnet:") || strings.Contains(s, "PASS123") {
			t.Errorf("%s keeps the magnet: %+v", r.Title, r)
		}
	}
	if len(got) != 7 {
		t.Errorf("%d rows, want all 7: %v", len(got), ids)
	}
	for title, want := range map[string]string{"hash and page": a, "no hash": strings.ToLower(b), "same page": "guid:https://p.example/4", "no page": "title:P/no page", "no magnet": "guid:https://p.example/9"} {
		if ids[title] != want {
			t.Errorf("%s: id %q, want %q", title, ids[title], want)
		}
	}
	for i := range got {
		if got[i].Title == "no hash" && got[i].InfoHash != strings.ToLower(b) || got[i].Title == "hash and page" && got[i].GUID != "https://p.example/1" {
			t.Errorf("%+v", got[i])
		}
	}
	grabs, err := st.Grabs(ctx, 1)
	if err != nil || len(grabs) != 3 || grabs[0].ReleaseID != strings.ToLower(b) || grabs[1].ReleaseID != a || grabs[2].ReleaseID != "grab:3" {
		t.Errorf("grabs %+v, %v", grabs, err)
	}
	out, err := st.Discarded(ctx, 1)
	if err != nil || len(out) != 2 || !out[c] || !out["guid:https://p.example/9"] {
		t.Errorf("discarded %v, %v", out, err)
	}
}
