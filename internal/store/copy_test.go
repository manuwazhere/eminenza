package store

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// noPaths are the columns of text without whole paths of files: a path of
// absolute_map is inside its torrent; the texts for the person (note, message,
// reason) are history and stay as they were written; the settings are changed
// one by one (Adapt).
var noPaths = strings.Fields(`
requests.kind requests.title requests.original_title requests.original_language requests.imdb_id requests.poster_path requests.tmdb_status
request_items.state request_items.note
found_releases.release_id found_releases.status found_releases.reason found_releases.note found_releases.title found_releases.indexers
found_releases.quality found_releases.codec found_releases.indexer found_releases.guid found_releases.info_hash found_releases.download_url
found_releases.magnet_url found_releases.reason_code found_releases.details_url
discarded_releases.release_id discarded_releases.title discarded_releases.reason
grabs.release_id grabs.info_hash grabs.title grabs.indexer grabs.quality grabs.method grabs.state grabs.note grabs.extra_hashes grabs.gives grabs.silent grabs.untaken
events.kind events.message imports.method
search_schedule.state search_schedule.last_result search_schedule.last_note search_schedule.kind
episodes.title episodes.original_title watchlist.kind watchlist.title watchlist.poster_path
engine_torrents.hash engine_torrents.v1 engine_torrents.v2 engine_torrents.role engine_torrents.metainfo engine_torrents.magnet engine_torrents.trackers
settings.key settings.value library_swaps.state library_swap_files.method
absolute_map.info_hash absolute_map.path absolute_map.how
indexers.def_id indexers.origin indexers.def_sha indexers.def_yaml indexers.name indexers.base_url indexers.settings indexers.solver indexers.last_error
indexer_cookies.host indexer_cookies.cookies indexer_cookies.user_agent watched.kind item_searches.silent
`)

// A column added later must be judged: with paths of files in it and not in
// PathColumns, a restore on other folders would leave it behind.
func TestEveryColumnIsJudged(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "x.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	rows, err := st.db.Query(`SELECT t.name || '.' || c.name FROM sqlite_schema t, pragma_table_info(t.name) c
		WHERE t.type = 'table' AND t.name NOT LIKE 'sqlite_%' AND upper(c.type) NOT IN ('INTEGER', 'REAL')`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var all []string
	for rows.Next() {
		var c string
		if err := rows.Scan(&c); err != nil {
			t.Fatal(err)
		}
		all = append(all, c)
	}
	known := slices.Clone(noPaths)
	for _, c := range PathColumns {
		known = append(known, c.Table+"."+c.Column)
	}
	for _, c := range all {
		if !slices.Contains(known, c) {
			t.Errorf("%s: whole paths of files in it? Then in PathColumns, otherwise in noPaths", c)
		}
	}
	for _, c := range known {
		if !slices.Contains(all, c) {
			t.Errorf("%s is no column", c)
		}
	}
}

// A torrent that was to go at the minimum ratio is marked as of the copy, or of
// the person when it was never whole; one whose replacement was done is of the
// person, unless another download of the requests is the same torrent; and a
// replacement of files of the library cut halfway takes nothing away.
func TestAdaptLeavesNothingToRemove(t *testing.T) {
	ctx := t.Context()
	st, err := Open(filepath.Join(t.TempDir(), "x.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	h := func(c string) string { return strings.Repeat(c, 40) }
	for _, q := range []string{
		`INSERT INTO requests (id, kind, tmdb_id, title, created_at, updated_at) VALUES (1, 'tv', 1, 'Uno', 1, 1)`,
		`INSERT INTO engine_torrents (hash, v1, v2, role, added_at, complete_at, owned_at) VALUES
			('` + h("a") + `', '` + h("a") + `', '', 'retiring', 1, 1, 1), ('` + h("b") + `', '` + h("b") + `', '', 'managed', 1, 1, 1),
			('` + h("c") + `', '` + h("c") + `', '', 'managed', 1, 1, 1), ('` + h("d") + `', '` + h("d") + `', '', 'managed', 1, 1, 1),
			('` + h("e") + `', '` + h("e") + `', '', 'managed', 1, 1, 1), ('` + h("f") + `', '` + h("f") + `', '', 'retiring', 1, 0, 1)`,
	} {
		if _, err := st.db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	for i, g := range []Grab{
		{InfoHash: strings.ToUpper(h("b")), State: GrabReplaced, RemovePending: true},
		{InfoHash: "", ExtraHashes: []string{h("e")}, State: GrabReplaced, RemovePending: true},
		{InfoHash: h("c"), State: GrabReplaced, RemovePending: true}, // of a season
		{InfoHash: h("c"), State: GrabImported},                      // and of another
		{InfoHash: "", State: GrabReplaced, RemovePending: true},
	} {
		pending := g.RemovePending
		g.RequestID, g.Season, g.ReleaseID = 1, i+1, string(rune('a'+i))
		g, err := st.AddGrab(ctx, g)
		if err != nil {
			t.Fatal(err)
		}
		if err := st.SetRemovePending(ctx, g.ID, pending); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := st.BeginSwap(ctx, 1, 9, []SwapFile{{Temp: "/l/.t", Dest: "/l/n", Source: "/d/n", Method: "copy"}}, []string{"/l/old"}); err != nil {
		t.Fatal(err)
	}
	if err := st.Adapt(ctx, nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	rows, err := st.EngineTorrents(ctx)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, r := range rows {
		got[r.Hash[:1]] = r.Role
		if r.OwnedAt.Equal(OwnedByCopy) != (r.Hash == h("a")) {
			t.Errorf("%s owned at %s", r.Hash[:1], r.OwnedAt)
		}
	}
	if c, err := st.Contents(ctx); err != nil || c.Retiring != 1 {
		t.Errorf("contents %+v, %v", c, err)
	}
	if got["a"] != "retiring" || got["f"] != "manual" || got["b"] != "manual" || got["e"] != "manual" || got["c"] != "managed" || got["d"] != "managed" {
		t.Errorf("roles %v", got)
	}
	sws, err := st.ListSwaps(ctx)
	if err != nil || len(sws) != 1 || len(sws[0].Old) != 0 || len(sws[0].Files) != 1 {
		t.Errorf("swaps %+v, %v", sws, err)
	}
}
