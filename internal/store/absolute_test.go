package store

import (
	"database/sql"
	"errors"
	"path/filepath"
	"reflect"
	"testing"
)

// Migration 025 rebuilds grabs: every row and every column stays, with its
// id, and the uniqueness becomes (request, season, release).
func TestMigration025KeepsTheGrabs(t *testing.T) {
	path := filepath.Join(t.TempDir(), "eminenza.db")
	atVersion(t, path, 24)
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO requests (id, kind, tmdb_id, title, created_at, updated_at) VALUES (96, 'tv', 720, 'DuckTales', 1, 1)`,
		`INSERT INTO grabs (id, request_id, season, episode, release_id, info_hash, title, indexer, size, score, quality, method, sent_at,
			state, progress, progress_at, checked_at, note, extra_hashes, remove_pending, no_alt_searches)
			VALUES (37, 96, 1, 0, 'rel-1', 'ef2791f1', 'DuckTales S01-04', 'ilcorallo', 9100000000, 100, '720p', 'torrent', 5,
			'import_failed', 1, 6, 7, 'numerazione assoluta', 'aa bb', 1, 2)`,
		`INSERT INTO grabs (id, request_id, season, episode, release_id, info_hash, title, method, sent_at) VALUES (40, 96, 1, 3, 'rel-2', 'cc', 'E03', 'magnet', 8)`,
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
	type row struct {
		ID, Req                   int64
		Season, Episode           int
		Rel, Hash, Title, Indexer string
		Size                      int64
		Score                     int
		Quality, Method           string
		Sent                      int64
		State                     string
		Progress                  float64
		ProgressAt, Checked       int64
		Note, Extra               string
		Remove, NoAlt             int
	}
	rows, err := st.db.Query(`SELECT id, request_id, season, episode, release_id, info_hash, title, indexer, size, score, quality, method, sent_at,
		state, progress, progress_at, checked_at, note, extra_hashes, remove_pending, no_alt_searches FROM grabs ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	var got []row
	for rows.Next() {
		var r row
		if err := rows.Scan(&r.ID, &r.Req, &r.Season, &r.Episode, &r.Rel, &r.Hash, &r.Title, &r.Indexer, &r.Size, &r.Score, &r.Quality, &r.Method, &r.Sent,
			&r.State, &r.Progress, &r.ProgressAt, &r.Checked, &r.Note, &r.Extra, &r.Remove, &r.NoAlt); err != nil {
			t.Fatal(err)
		}
		got = append(got, r)
	}
	rows.Close()
	want := []row{
		{37, 96, 1, 0, "rel-1", "ef2791f1", "DuckTales S01-04", "ilcorallo", 9100000000, 100, "720p", "torrent", 5, "import_failed", 1, 6, 7, "numerazione assoluta", "aa bb", 1, 2},
		{40, 96, 1, 3, "rel-2", "cc", "E03", "", 0, 0, "", "magnet", 8, "downloading", 0, 0, 0, "", "", 0, 0},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("grabs after 025:\n got %+v\nwant %+v", got, want)
	}
	var idx int
	if err := st.db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type = 'index' AND tbl_name = 'grabs' AND name LIKE 'grabs_by_%'`).Scan(&idx); err != nil || idx != 3 {
		t.Errorf("indexes of grabs = %d, %v; want the three of before", idx, err)
	}
	var fk int
	if err := st.db.QueryRow(`SELECT COUNT(*) FROM pragma_foreign_key_check`).Scan(&fk); err != nil || fk != 0 {
		t.Errorf("foreign key check = %d, %v", fk, err)
	}

	// The same release in another season is another grab; in the same
	// season it is the same sending.
	g, err := st.AddGrab(ctx, Grab{RequestID: 96, Season: 2, ReleaseID: "rel-1", InfoHash: "ef2791f1", Title: "DuckTales S01-04", Method: "existing"})
	if err != nil || g.ID == 37 {
		t.Fatalf("season 2 of the same pack: %+v, %v", g, err)
	}
	if _, err := st.AddGrab(ctx, Grab{RequestID: 96, Season: 2, ReleaseID: "rel-1", InfoHash: "ef2791f1", Method: "existing"}); !errors.Is(err, ErrDuplicate) {
		t.Errorf("season 2 again: %v, want ErrDuplicate", err)
	}
	if _, err := st.AddGrab(ctx, Grab{RequestID: 96, Season: 1, ReleaseID: "rel-1", InfoHash: "ef2791f1", Method: "torrent"}); !errors.Is(err, ErrDuplicate) {
		t.Errorf("season 1 again: %v, want ErrDuplicate", err)
	}
}

// A binary at 25 does not open a database at 24 without migrating it.
func TestOpenExistingRefuses24(t *testing.T) {
	path := filepath.Join(t.TempDir(), "eminenza.db")
	atVersion(t, path, 24)
	if _, err := OpenExisting(path); !errors.Is(err, ErrSchemaBehind) {
		t.Errorf("OpenExisting at 24: %v, want ErrSchemaBehind", err)
	}
	if v := userVersion(t, path); v != 24 {
		t.Errorf("version = %d, want 24 untouched", v)
	}
}

func TestAbsoluteMap(t *testing.T) {
	s := open(t)
	r, _, err := s.AddRequest(ctx, Request{Kind: "tv", TMDBID: 720, Title: "DuckTales"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if rows, how, err := s.AbsoluteMap(ctx, r.ID, "h"); err != nil || rows != nil || how != "" {
		t.Fatalf("empty map = %v, %q, %v", rows, how, err)
	}
	first := []MapRow{
		{Path: "DVD2/DuckTales 066 - Il tempo è denaro.mp4", Season: 2, First: 1, Last: 1},
		{Path: "DVD2/DuckTales 051 - Lo specchio magico & I Bassotti in fuorigioco.mp4", Season: 1, First: 51, Last: 52},
	}
	if err := s.SetAbsoluteMap(ctx, r.ID, "h", MapAuto, first); err != nil {
		t.Fatal(err)
	}
	rows, how, err := s.AbsoluteMap(ctx, r.ID, "h")
	if err != nil || how != MapAuto || !reflect.DeepEqual(rows, []MapRow{first[1], first[0]}) {
		t.Errorf("map = %+v, %q, %v; want by season", rows, how, err)
	}
	// Replaced as a whole.
	if err := s.SetAbsoluteMap(ctx, r.ID, "h", MapConfirmed, first[:1]); err != nil {
		t.Fatal(err)
	}
	if rows, how, _ := s.AbsoluteMap(ctx, r.ID, "h"); how != MapConfirmed || len(rows) != 1 {
		t.Errorf("replaced map = %+v, %q", rows, how)
	}
	// A wrong row writes nothing.
	if err := s.SetAbsoluteMap(ctx, r.ID, "h", MapAuto, []MapRow{first[1], {Path: "x", Season: 1, First: 3, Last: 2}}); err == nil {
		t.Error("last < first accepted")
	}
	if rows, how, _ := s.AbsoluteMap(ctx, r.ID, "h"); how != MapConfirmed || len(rows) != 1 {
		t.Errorf("after a refused write = %+v, %q; want the map of before", rows, how)
	}
	if err := s.DeleteAbsoluteMap(ctx, r.ID, "h"); err != nil {
		t.Fatal(err)
	}
	if rows, _, _ := s.AbsoluteMap(ctx, r.ID, "h"); rows != nil {
		t.Errorf("deleted map = %+v", rows)
	}
	// It goes with the request.
	if err := s.SetAbsoluteMap(ctx, r.ID, "h", MapAuto, first); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteRequest(ctx, r.ID); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM absolute_map`).Scan(&n); err != nil || n != 0 {
		t.Errorf("rows after the request went = %d, %v", n, err)
	}
}

// The matching of a torrent goes with its last download, never before: another
// season of the request, or a replaced one whose torrent has still to go, keeps it.
func TestTheMatchingGoesWithTheLastDownload(t *testing.T) {
	s := open(t)
	r, _, err := s.AddRequest(ctx, Request{Kind: "tv", TMDBID: 7, Title: "Serie"}, []Item{{Season: 1}, {Season: 2}, {Season: 3}})
	if err != nil {
		t.Fatal(err)
	}
	add := func(season int, id string) Grab {
		t.Helper()
		g, err := s.AddGrab(ctx, Grab{RequestID: r.ID, Season: season, ReleaseID: id, InfoHash: "aa", Title: "Serie"})
		if err != nil {
			t.Fatal(err)
		}
		return g
	}
	there := func(when string, want bool) {
		t.Helper()
		if rows, _, err := s.AbsoluteMap(ctx, r.ID, "aa"); err != nil || (len(rows) > 0) != want {
			t.Errorf("%s: %d rows, %v; want them there: %t", when, len(rows), err, want)
		}
	}
	add(1, "a")
	add(2, "a")
	if err := s.SetAbsoluteMap(ctx, r.ID, "aa", MapConfirmed, []MapRow{{Path: "x.mkv", Season: 1, First: 1, Last: 1}}); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteSeason(ctx, r.ID, 1); err != nil {
		t.Fatal(err)
	}
	there("the season 1 deleted, with the 2 there", true)
	g := add(3, "a")
	if err := s.DeleteSeason(ctx, r.ID, 2); err != nil {
		t.Fatal(err)
	}
	there("the season 2 deleted, with the 3 there", true)
	g.State = GrabReplaced
	if err := s.UpdateGrab(ctx, g); err != nil {
		t.Fatal(err)
	}
	if err := s.SetRemovePending(ctx, g.ID, true); err != nil {
		t.Fatal(err)
	}
	o := add(3, "b")
	there("the 3 replaced, with its torrent still to go", true)
	if err := s.DeleteGrab(ctx, o.ID); err != nil {
		t.Fatal(err)
	}
	there("a download that was never sent taken away", true)
	if err := s.SetRemovePending(ctx, g.ID, false); err != nil {
		t.Fatal(err)
	}
	add(3, "c")
	there("the torrent went, and is taken again", false)
}
