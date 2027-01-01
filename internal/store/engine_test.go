package store

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"reflect"
	"sort"
	"testing"
	"time"
)

func TestEngineTorrents(t *testing.T) {
	st, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	added := time.Date(2026, 11, 10, 9, 0, 0, 0, time.UTC)

	if got, err := st.EngineTorrents(ctx); err != nil || len(got) != 0 {
		t.Fatalf("no torrents = %v, %v", got, err)
	}
	file := EngineTorrent{Hash: "aa", V1: "aa", Role: "managed", Metainfo: []byte("d4:infod...ee"), ContentPath: "/dl/Film",
		Trackers: [][]string{{"udp://a:1"}, {"http://b/announce"}}, AddedAt: added}
	magnet := EngineTorrent{Hash: "bb", V1: "bb", Role: "manual", Magnet: "magnet:?xt=urn:btih:bb", AddedAt: added.Add(time.Minute), Paused: true}
	for _, tor := range []EngineTorrent{file, magnet} {
		if err := st.AddEngineTorrent(ctx, tor); err != nil {
			t.Fatal(err)
		}
	}
	got, err := st.EngineTorrents(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if want := []EngineTorrent{file, magnet}; !sameEngineTorrents(got, want) {
		t.Fatalf("read back\n%+v\nwant\n%+v", got, want)
	}
	if got[1].Metainfo != nil || got[1].Trackers != nil {
		t.Errorf("magnet without metadata: metainfo %v, trackers %v; want nil", got[1].Metainfo, got[1].Trackers)
	}

	// The same hash again is a duplicate, and the row is left as it was.
	if err := st.AddEngineTorrent(ctx, EngineTorrent{Hash: "aa", Role: "manual", AddedAt: added}); !errors.Is(err, ErrDuplicate) {
		t.Errorf("same hash again: %v, want ErrDuplicate", err)
	}
	// A role that is not one is refused by the table.
	if err := st.AddEngineTorrent(ctx, EngineTorrent{Hash: "cc", Role: "seeding", AddedAt: added}); err == nil {
		t.Error("a role that is not one was kept")
	}

	// A save: the magnet gets its metadata and its v2, the file torrent its
	// bytes and its time complete; a metainfo not given stays. A torrent
	// removed meanwhile is not added back.
	file.Uploaded, file.Downloaded, file.CompleteAt, file.Role, file.IgnoreMax = 300, 1000, added.Add(time.Hour), "retiring", true
	file.Metainfo, file.ContentPath = nil, "" // not taken away: kept as they were
	magnet.Metainfo, magnet.V2, magnet.ContentPath, magnet.Paused = []byte("d4:info...e"), "ff", "/dl/Other", false
	gone := EngineTorrent{Hash: "dd", Role: "managed", AddedAt: added}
	if err := st.SaveEngineTorrents(ctx, []EngineTorrent{file, magnet, gone}, EngineMoved{}); err != nil {
		t.Fatal(err)
	}
	got, _ = st.EngineTorrents(ctx)
	file.Metainfo, file.ContentPath = []byte("d4:infod...ee"), "/dl/Film"
	if want := []EngineTorrent{file, magnet}; !sameEngineTorrents(got, want) {
		t.Fatalf("after the save\n%+v\nwant\n%+v", got, want)
	}

	if err := st.DeleteEngineTorrent(ctx, "aa", EngineMoved{}); err != nil {
		t.Fatal(err)
	}
	if err := st.DeleteEngineTorrent(ctx, "aa", EngineMoved{}); err != nil {
		t.Errorf("deleting what is not there: %v", err)
	}
	if got, _ = st.EngineTorrents(ctx); len(got) != 1 || got[0].Hash != "bb" {
		t.Errorf("after the delete = %+v", got)
	}
}

// The import of a state file: all or none, and only into an empty table.
func TestImportEngineTorrents(t *testing.T) {
	st, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	at := time.Date(2026, 11, 10, 9, 0, 0, 0, time.UTC)
	a := EngineTorrent{Hash: "aa", V1: "aa", Role: "managed", AddedAt: at}
	b := EngineTorrent{Hash: "bb", V1: "bb", Role: "manual", AddedAt: at.Add(time.Minute)}

	// One row that cannot go in: none goes in.
	if err := st.ImportEngineTorrents(ctx, []EngineTorrent{a, {Hash: "cc", Role: "seeding", AddedAt: at}}); err == nil {
		t.Error("an import with a role that is not one went through")
	}
	if got, _ := st.EngineTorrents(ctx); len(got) != 0 {
		t.Fatalf("rows after a failed import = %+v, want none", got)
	}
	if err := st.ImportEngineTorrents(ctx, []EngineTorrent{a, b}); err != nil {
		t.Fatal(err)
	}
	if got, _ := st.EngineTorrents(ctx); !sameEngineTorrents(got, []EngineTorrent{a, b}) {
		t.Errorf("imported = %+v", got)
	}
	// Torrents kept already: refused, nothing changed.
	err = st.ImportEngineTorrents(ctx, []EngineTorrent{{Hash: "dd", Role: "managed", AddedAt: at}})
	if !errors.Is(err, ErrEngineTorrentsKept) {
		t.Errorf("import into a table with rows: %v, want ErrEngineTorrentsKept", err)
	}
	if got, _ := st.EngineTorrents(ctx); len(got) != 2 {
		t.Errorf("rows after a refused import = %+v, want the 2 of before", got)
	}
	if st.Path() != ":memory:" {
		t.Errorf("Path = %q", st.Path())
	}
}

func sameEngineTorrents(got, want []EngineTorrent) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range got {
		g, w := got[i], want[i]
		if !g.AddedAt.Equal(w.AddedAt) || !g.CompleteAt.Equal(w.CompleteAt) {
			return false
		}
		g.AddedAt, w.AddedAt, g.CompleteAt, w.CompleteAt = time.Time{}, time.Time{}, time.Time{}, time.Time{}
		if !reflect.DeepEqual(g, w) {
			return false
		}
	}
	return true
}

// Migration 013 on a database at 012 with a request in it: the request
// stays, the new table is empty.
func TestMigration013OnADatabaseAt012(t *testing.T) {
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
		if e.Name() < "013" {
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
	for _, q := range []string{
		`PRAGMA user_version = 12`,
		`INSERT INTO requests (id, kind, tmdb_id, title, year, followed, all_seasons, tmdb_status, completed_at, created_at, updated_at)
		 VALUES (1, 'movie', 192, 'Il nome della rosa', 1986, 0, 0, '', 0, 1700000000, 1700000000)`,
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
	var version int
	if err := st.db.QueryRow("PRAGMA user_version").Scan(&version); err != nil || version < 13 {
		t.Fatalf("user_version = %d, %v", version, err)
	}
	if n := count(t, st.db, "requests"); n != 1 {
		t.Errorf("requests = %d, want 1", n)
	}
	if got, err := st.EngineTorrents(context.Background()); err != nil || len(got) != 0 {
		t.Errorf("engine torrents = %v, %v; want none", got, err)
	}
}

// Migration 015 starts the totals of all time with the counters of the
// torrents kept; on a database without torrents, at zero.
func TestMigration015StartsTheTotalsFromTheTorrentsKept(t *testing.T) {
	for _, withTorrents := range []bool{false, true} {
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
			if e.Name() < "015" {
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
		qs := []string{`PRAGMA user_version = 14`}
		if withTorrents {
			qs = append(qs,
				`INSERT INTO engine_torrents (hash, v1, v2, role, magnet, content_path, trackers, added_at, complete_at, uploaded, downloaded, paused, ignore_max)
				 VALUES ('aa', 'aa', '', 'managed', '', '', '[]', 1700000000, 0, 300, 1000, 0, 0),
				        ('bb', 'bb', '', 'manual', '', '', '[]', 1700000001, 0, 20, 5000, 0, 0)`)
		}
		for _, q := range qs {
			if _, err := db.Exec(q); err != nil {
				t.Fatalf("%s: %v", q, err)
			}
		}
		db.Close()

		st, err := Open(path)
		if err != nil {
			t.Fatal(err)
		}
		want := EngineMoved{}
		if withTorrents {
			want = EngineMoved{Downloaded: 6000, Uploaded: 320}
		}
		if got, err := st.EngineTotals(context.Background()); err != nil || got != want {
			t.Errorf("with torrents %v: totals = %+v, %v; want %+v", withTorrents, got, err, want)
		}
		st.Close()
	}
}

// The saves, the deletions and the import add the bytes moved to the totals
// in their transaction; negative parts count as none; a transaction that
// fails adds nothing.
func TestEngineTotals(t *testing.T) {
	st, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	want := func(what string, down, up int64) {
		t.Helper()
		if got, err := st.EngineTotals(ctx); err != nil || got != (EngineMoved{Downloaded: down, Uploaded: up}) {
			t.Errorf("%s: totals = %+v, %v; want %d down, %d up", what, got, err, down, up)
		}
	}
	want("new", 0, 0)
	if err := st.ImportEngineTorrents(ctx, []EngineTorrent{{Hash: "aa", V1: "aa", Role: "managed", Magnet: "m", Downloaded: 100, Uploaded: 10},
		{Hash: "bb", V1: "bb", Role: "manual", Magnet: "m", Downloaded: 50, Uploaded: 5}}); err != nil {
		t.Fatal(err)
	}
	want("import", 150, 15)
	if err := st.SaveEngineTorrents(ctx, []EngineTorrent{{Hash: "aa", V1: "aa", Role: "managed", Downloaded: 130, Uploaded: 10}}, EngineMoved{Downloaded: 30, Uploaded: -4}); err != nil {
		t.Fatal(err)
	}
	want("save", 180, 15)
	if err := st.DeleteEngineTorrent(ctx, "bb", EngineMoved{Downloaded: 7, Uploaded: 3}); err != nil {
		t.Fatal(err)
	}
	want("delete", 187, 18)
	if rows, _ := st.EngineTorrents(ctx); len(rows) != 1 || rows[0].Hash != "aa" {
		t.Errorf("rows after the deletion = %+v", rows)
	}
	// A save that fails within its transaction adds nothing.
	ctxDone, cancel := context.WithCancel(ctx)
	cancel()
	if err := st.SaveEngineTorrents(ctxDone, []EngineTorrent{{Hash: "aa", V1: "aa", Role: "managed"}}, EngineMoved{Downloaded: 1000}); err == nil {
		t.Fatal("save with a canceled context went through")
	}
	want("failed save", 187, 18)
	if err := st.ImportEngineTorrents(ctx, []EngineTorrent{{Hash: "cc", V1: "cc", Role: "managed", Magnet: "m", Downloaded: 9}}); err == nil {
		t.Fatal("import into a table not empty went through")
	}
	want("import refused", 187, 18)
}
