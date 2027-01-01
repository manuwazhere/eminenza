package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// Migration 030 (message 488): a GUID that is a download link or carries a
// key leaves the ids and the GUIDs of found_releases, grabs and
// discarded_releases. The new id is the info hash, else "guid:" and the
// page, else title; a grab keeps the id of its row of the search; a row
// whose new id another row of the item has goes, its indexer names to that
// row; nothing of the key is left. A row whose download link is its page
// (and its GUID) stays as it is (message 489).
func TestMigration030TakesTheKeysOutOfTheIDs(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "eminenza.db")
	atVersion(t, path, 29)
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	const key = "SECRETTOKEN0123456789"
	found := func(id, title, indexers, guid, hash, details string) string {
		d := "NULL"
		if details != "" {
			d = "'" + details + "'"
		}
		return `INSERT INTO found_releases (request_id, season, episode, release_id, position, status, title, indexers, found_at, indexer, guid, info_hash, download_url, details_url)
			VALUES (1, 0, 0, '` + id + `', 0, 'accepted', '` + title + `', '` + indexers + `', 1, '` + strings.Split(indexers, ",")[0] + `', '` + guid + `', '` + hash + `', 'http://prowlarr.lan/1/download?file=x&link=y', ` + d + `)`
	}
	sevenOld := "guid:https://si.example/torrent/download/7." + key
	eightOld := "guid:https://si.example/torrent/download/8." + key
	for _, q := range []string{
		`INSERT INTO requests (id, kind, tmdb_id, title, created_at, updated_at) VALUES (1, 'movie', 603, 'Matrix', 1, 1)`,
		found(sevenOld, "Seven", "SI", strings.TrimPrefix(sevenOld, "guid:"), "", "https://si.example/torrents/7"),
		found("guid:https://si.example/torrents/7", "Seven", "SI · integrato", "https://si.example/torrents/7", "", "https://si.example/torrents/7"),
		found(eightOld, "Eight", "SI", strings.TrimPrefix(eightOld, "guid:"), "", "https://si.example/torrents/8"),
		found("aa", "Nine", "X", "https://x.example/dl/9?passkey="+key, "aa", ""),
		found("guid:https://x.example/download.php?id=10&torrent_pass="+key, "Ten", "X", "https://x.example/download.php?id=10&torrent_pass="+key, "", ""),
		found("guid:https://alfa.example/torrent/1/", "Eleven", "Alfa", "https://alfa.example/torrent/1/", "", "https://alfa.example/torrent/1/"),
		`INSERT INTO found_releases (request_id, season, episode, release_id, position, status, title, indexers, found_at, indexer, guid, info_hash, download_url, details_url)
			VALUES (1, 0, 0, 'guid:https://lime.example/Twelve.html', 0, 'accepted', 'Twelve', 'Lime · integrato', 1, 'Lime · integrato', 'https://lime.example/Twelve.html', '', 'https://lime.example/Twelve.html', 'https://lime.example/Twelve.html')`,
		`INSERT INTO grabs (id, request_id, season, episode, release_id, info_hash, title, indexer, method, sent_at) VALUES
			(1, 1, 0, 0, '` + eightOld + `', 'cc', 'Eight', 'SI', 'torrent', 1),
			(2, 1, 1, 0, '` + sevenOld + `', 'dd', 'Seven', 'SI', 'torrent', 1),
			(3, 1, 2, 0, 'guid:https://y.example/download/3.` + key + `', 'bb', 'Three', 'Y', 'torrent', 1)`,
		`INSERT INTO discarded_releases (request_id, release_id, title, reason, discarded_at) VALUES
			(1, '` + eightOld + `', 'Eight', 'bloccata', 1),
			(1, 'guid:https://y.example/download/4.` + key + `', 'Four', 'bloccata', 1)`,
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
	if v := userVersion(t, path); v < 30 {
		t.Fatalf("version = %d, want 30", v)
	}
	got, err := st.Found(ctx, 1, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	ids := map[string]FoundRelease{}
	for _, r := range got {
		ids[r.ReleaseID] = r
	}
	want := map[string]struct{ guid, indexers string }{
		"guid:https://si.example/torrents/7":    {"https://si.example/torrents/7", "SI · integrato,SI"},
		"guid:https://si.example/torrents/8":    {"https://si.example/torrents/8", "SI"},
		"aa":                                    {"", "X"},
		"title:X/Ten":                           {"", "X"},
		"guid:https://alfa.example/torrent/1/":  {"https://alfa.example/torrent/1/", "Alfa"},
		"guid:https://lime.example/Twelve.html": {"https://lime.example/Twelve.html", "Lime · integrato"},
	}
	if len(ids) != len(want) {
		t.Errorf("found ids = %v, want %d rows", got, len(want))
	}
	for id, w := range want {
		r, ok := ids[id]
		if !ok || r.GUID != w.guid || r.Indexers != w.indexers {
			t.Errorf("%s: %+v (present %v), want guid %q, indexers %q", id, r, ok, w.guid, w.indexers)
		}
	}
	grabs := map[int64]string{}
	rows, err := st.db.Query(`SELECT id, release_id FROM grabs`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var id int64
		var rid string
		if err := rows.Scan(&id, &rid); err != nil {
			t.Fatal(err)
		}
		grabs[id] = rid
	}
	rows.Close()
	if grabs[1] != "guid:https://si.example/torrents/8" || grabs[2] != "guid:https://si.example/torrents/7" || grabs[3] != "bb" {
		t.Errorf("grabs = %v: want the ids of their rows of the search, else the hash", grabs)
	}
	var disc []string
	rows, err = st.db.Query(`SELECT release_id FROM discarded_releases`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var rid string
		if err := rows.Scan(&rid); err != nil {
			t.Fatal(err)
		}
		disc = append(disc, rid)
	}
	rows.Close()
	if len(disc) != 1 || disc[0] != "guid:https://si.example/torrents/8" {
		t.Errorf("discarded = %v, want the one of Eight with its new id", disc)
	}
	var n int
	if err := st.db.QueryRow(`SELECT (SELECT count(*) FROM found_releases WHERE release_id || guid || coalesce(details_url, '') LIKE '%' || ? || '%')
		+ (SELECT count(*) FROM grabs WHERE release_id LIKE '%' || ? || '%') + (SELECT count(*) FROM discarded_releases WHERE release_id LIKE '%' || ? || '%')`, key, key, key).Scan(&n); err != nil || n != 0 {
		t.Errorf("rows with the key: %d, %v", n, err)
	}
}

// Migration 031: a row left out by the search, saved with no GUID, whose id
// is "guid:" and a GUID with a key, takes the id of its page, else of its
// title; one whose new id another row of the item has goes (message 489).
func TestMigration031TakesTheKeysOutOfTheRowsLeftOut(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "eminenza.db")
	atVersion(t, path, 30)
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	const key = "SECRETTOKEN0123456789"
	left := func(id, title, details string) string {
		d := "NULL"
		if details != "" {
			d = "'" + details + "'"
		}
		return `INSERT INTO found_releases (request_id, season, episode, release_id, position, status, title, indexers, found_at, details_url)
			VALUES (1, 0, 0, '` + id + `', 0, 'filtered', '` + title + `', 'SI,Altro', 1, ` + d + `)`
	}
	for _, q := range []string{
		`INSERT INTO requests (id, kind, tmdb_id, title, created_at, updated_at) VALUES (1, 'movie', 603, 'Matrix', 1, 1)`,
		left("guid:https://si.example/torrent/download/1."+key, "Uno", "https://si.example/torrents/1"),
		left("guid:https://si.example/torrent/download/2."+key, "Due", ""),
		left("guid:https://si.example/torrent/download/3."+key, "Tre", "https://si.example/torrents/3"),
		left("guid:https://si.example/torrents/3", "Tre", "https://si.example/torrents/3"),
		left("guid:https://alfa.example/torrent/4/", "Quattro", "https://alfa.example/torrent/4/"),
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
	got, err := st.Found(ctx, 1, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, r := range got {
		ids = append(ids, r.ReleaseID)
		if strings.Contains(r.ReleaseID, key) {
			t.Errorf("row %q keeps the key", r.ReleaseID)
		}
	}
	slices.Sort(ids)
	want := []string{"guid:https://alfa.example/torrent/4/", "guid:https://si.example/torrents/1", "guid:https://si.example/torrents/3", "title:SI/Due"}
	if !slices.Equal(ids, want) {
		t.Errorf("ids = %q, want %q", ids, want)
	}
}
