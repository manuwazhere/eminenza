package store

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func open(t *testing.T) *Store {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "sub", "eminenza.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	clock := time.Unix(1_700_000_000, 0)
	s.now = func() time.Time { clock = clock.Add(time.Second); return clock }
	return s
}

var ctx = context.Background()

func movie() Request {
	return Request{Kind: "movie", TMDBID: 192, Title: "Il nome della rosa", OriginalTitle: "The Name of the Rose", OriginalLanguage: "en", Year: 1986, IMDbID: "tt0091605", Runtime: 131}
}

func TestOpenCreatesDirectoryAndMigratesOnce(t *testing.T) {
	path := filepath.Join(t.TempDir(), "data", "eminenza.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.AddRequest(ctx, movie(), []Item{{}}); err != nil {
		t.Fatal(err)
	}
	s.Close()

	// Reopening keeps the data and does not migrate again.
	s, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	rs, err := s.Requests(ctx)
	if err != nil || len(rs) != 1 || rs[0].Title != "Il nome della rosa" {
		t.Fatalf("requests = %+v, %v", rs, err)
	}
	var version int
	if err := s.db.QueryRow("PRAGMA user_version").Scan(&version); err != nil || version != 39 {
		t.Errorf("user_version = %d, %v", version, err)
	}
}

// A database of the M4 (schema 1) with a grab keeps it and starts following
// it as downloading, with its progress clock at the time it was sent.
func TestMigrateGrabsFromVersion1(t *testing.T) {
	path := filepath.Join(t.TempDir(), "eminenza.db")
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	v1, err := migrations.ReadFile("migrations/001_requests.sql")
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{string(v1), "PRAGMA user_version = 1",
		`INSERT INTO requests (id, kind, tmdb_id, title, created_at, updated_at) VALUES (1, 'movie', 192, 'Film', 1, 1)`,
		`INSERT INTO grabs (request_id, season, episode, release_id, info_hash, title, method, sent_at) VALUES (1, 0, 0, 'abc', 'abc', 'Film', 'torrent', 1700000000)`,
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
	gs, err := s.ActiveGrabs(ctx)
	if err != nil || len(gs) != 1 {
		t.Fatalf("ActiveGrabs = %+v, %v", gs, err)
	}
	if g := gs[0]; g.State != GrabDownloading || g.ProgressAt.Unix() != 1700000000 || !g.CheckedAt.IsZero() {
		t.Errorf("migrated grab = %+v", g)
	}
}

func TestGrabStateAndEvents(t *testing.T) {
	s := open(t)
	r, _, _ := s.AddRequest(ctx, movie(), []Item{{}})
	g, err := s.AddGrab(ctx, Grab{RequestID: r.ID, ReleaseID: "a", InfoHash: "a", Title: "A", Method: "torrent"})
	if err != nil || g.State != GrabDownloading || !g.ProgressAt.Equal(g.SentAt) {
		t.Fatalf("AddGrab = %+v, %v", g, err)
	}
	g.State, g.Progress, g.ProgressAt, g.Note = GrabStalled, 0.4, time.Unix(1700000000, 0), "bloccato"
	if err := s.UpdateGrab(ctx, g); err != nil {
		t.Fatal(err)
	}
	gs, _ := s.Grabs(ctx, r.ID)
	if got := gs[0]; got.State != GrabStalled || got.Progress != 0.4 || got.ProgressAt.Unix() != 1700000000 || got.Note != "bloccato" || got.CheckedAt.IsZero() {
		t.Errorf("updated grab = %+v", got)
	}
	g.State = GrabReplaced
	s.UpdateGrab(ctx, g)
	if gs, _ := s.ActiveGrabs(ctx); len(gs) != 0 {
		t.Errorf("replaced grab still active: %+v", gs)
	}

	s.AddEvent(ctx, Event{RequestID: r.ID, GrabID: g.ID, Kind: "stalled", Message: "fermo"})
	s.AddEvent(ctx, Event{RequestID: r.ID, Kind: "replaced", Message: "sostituito"})
	ev, err := s.Events(ctx, r.ID)
	if err != nil || len(ev) != 2 || ev[0].Kind != "stalled" || ev[0].GrabID != g.ID || ev[1].Message != "sostituito" {
		t.Errorf("Events = %+v, %v", ev, err)
	}
}

func TestFoundReleaseLinks(t *testing.T) {
	s := open(t)
	r, _, _ := s.AddRequest(ctx, movie(), []Item{{}})
	in := FoundRelease{ReleaseID: "a", Status: FoundAccepted, Title: "A", Indexer: "Alfa", GUID: "g", InfoHash: "a",
		DownloadURL: "http://prowlarr/1/download?link=x", MagnetURL: "magnet:?xt=urn:btih:a"}
	if err := s.ReplaceFound(ctx, r.ID, 0, 0, []FoundRelease{in}); err != nil {
		t.Fatal(err)
	}
	got, _ := s.Found(ctx, r.ID, 0, 0)
	if len(got) != 1 || got[0].Indexer != "Alfa" || got[0].GUID != "g" || got[0].DownloadURL != in.DownloadURL || got[0].MagnetURL != in.MagnetURL || got[0].InfoHash != "a" {
		t.Errorf("Found = %+v", got)
	}
}

func TestOpenMemory(t *testing.T) {
	s, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, _, err := s.AddRequest(ctx, movie(), nil); err != nil {
		t.Fatal(err)
	}
}

func TestAddRequestMovie(t *testing.T) {
	s := open(t)
	r, created, err := s.AddRequest(ctx, movie(), []Item{{}})
	if err != nil || !created || r.ID == 0 {
		t.Fatalf("AddRequest = %+v, %v, %v", r, created, err)
	}
	if r.Runtime != 131 || r.OriginalLanguage != "en" || r.CreatedAt.IsZero() {
		t.Errorf("request = %+v", r)
	}
	items, err := s.Items(ctx, r.ID)
	if err != nil || len(items) != 1 || items[0].State != StateRequested || items[0].Season != 0 || items[0].Episode != 0 {
		t.Errorf("items = %+v, %v", items, err)
	}
	got, err := s.Request(ctx, r.ID)
	if err != nil || !reflect.DeepEqual(got, r) {
		t.Errorf("Request = %+v, %v; want %+v", got, err, r)
	}
}

// Asking again for a show adds the new seasons and keeps the others as they are.
func TestAddRequestAddsSeasons(t *testing.T) {
	s := open(t)
	show := Request{Kind: "tv", TMDBID: 7, Title: "Il Gattopardo", OriginalLanguage: "it", Year: 2025, Runtime: 50}
	r, created, err := s.AddRequest(ctx, show, []Item{{Season: 1}})
	if err != nil || !created {
		t.Fatal(created, err)
	}
	if err := s.SetItem(ctx, r.ID, 1, 0, StateSent, "pacchetto"); err != nil {
		t.Fatal(err)
	}
	show.Title = "Il Gattopardo (2025)"
	again, created, err := s.AddRequest(ctx, show, []Item{{Season: 1}, {Season: 2}})
	if err != nil || created || again.ID != r.ID || again.Title != "Il Gattopardo (2025)" {
		t.Fatalf("second AddRequest = %+v, %v, %v", again, created, err)
	}
	items, _ := s.Items(ctx, r.ID)
	if len(items) != 2 || items[0].State != StateSent || items[0].Note != "pacchetto" || items[1].Season != 2 || items[1].State != StateRequested {
		t.Errorf("items = %+v", items)
	}
	// The same TMDB id as a movie is another request.
	if _, created, err := s.AddRequest(ctx, Request{Kind: "movie", TMDBID: 7, Title: "Altro"}, []Item{{}}); err != nil || !created {
		t.Errorf("movie with the show's id: %v, %v", created, err)
	}
}

func TestSetItemAddsEpisodes(t *testing.T) {
	s := open(t)
	r, _, _ := s.AddRequest(ctx, Request{Kind: "tv", TMDBID: 1, Title: "T"}, []Item{{Season: 1}})
	for e, st := range map[int]State{1: StateSent, 2: StateNotFound} {
		if err := s.SetItem(ctx, r.ID, 1, e, st, ""); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.SetItem(ctx, r.ID, 1, 2, StateSent, "ok"); err != nil {
		t.Fatal(err)
	}
	items, _ := s.Items(ctx, r.ID)
	var got []string
	for _, it := range items {
		got = append(got, string(it.State)+"/"+it.Note)
	}
	if want := []string{"requested/", "sent/", "sent/ok"}; !reflect.DeepEqual(got, want) {
		t.Errorf("items = %v, want %v", got, want)
	}
}

func TestRequestNotFound(t *testing.T) {
	s := open(t)
	if _, err := s.Request(ctx, 99); !errors.Is(err, ErrNotFound) {
		t.Errorf("Request err = %v", err)
	}
	if err := s.DeleteRequest(ctx, 99); !errors.Is(err, ErrNotFound) {
		t.Errorf("DeleteRequest err = %v", err)
	}
}

func TestFoundReleasesReplaced(t *testing.T) {
	s := open(t)
	r, _, _ := s.AddRequest(ctx, movie(), []Item{{}})
	first := []FoundRelease{
		{ReleaseID: "b", Status: FoundAccepted, Title: "B", Score: 100, Quality: "Bluray-1080p", Codec: "HEVC", Seeders: 3, Size: 5 << 30, Indexers: "Alfa,TKB"},
		{ReleaseID: "a", Status: FoundAccepted, Title: "A", OverLimit: true, Note: "sopra il limite"},
		{ReleaseID: "c", Status: FoundRejected, Title: "C", Reason: "punteggio -10000 sotto il minimo 1"},
		{ReleaseID: "d", Status: FoundFiltered, Title: "D", Reason: "pacchetto parziale (6 di 10 episodi)"},
		{ReleaseID: "b", Status: FoundAccepted, Title: "B again"}, // same ID: ignored
	}
	if err := s.ReplaceFound(ctx, r.ID, 0, 0, first); err != nil {
		t.Fatal(err)
	}
	got, err := s.Found(ctx, r.ID, 0, 0)
	if err != nil || len(got) != 4 {
		t.Fatalf("Found = %+v, %v", got, err)
	}
	if got[0].ReleaseID != "b" || got[0].Title != "B" || got[0].Indexers != "Alfa,TKB" || got[0].Size != 5<<30 || got[0].Codec != "HEVC" {
		t.Errorf("first = %+v", got[0])
	}
	if !got[1].OverLimit || got[1].Note != "sopra il limite" || got[3].Reason != "pacchetto parziale (6 di 10 episodi)" || got[0].OverLimit {
		t.Errorf("flags: %+v", got)
	}

	// A new search replaces the old result, and only for that item.
	if err := s.ReplaceFound(ctx, r.ID, 1, 0, first[:1]); err != nil {
		t.Fatal(err)
	}
	if err := s.ReplaceFound(ctx, r.ID, 0, 0, first[2:3]); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Found(ctx, r.ID, 0, 0); len(got) != 1 || got[0].ReleaseID != "c" {
		t.Errorf("after replace = %+v", got)
	}
	if got, _ := s.Found(ctx, r.ID, 1, 0); len(got) != 1 {
		t.Errorf("other item = %+v", got)
	}
}

func TestDiscarded(t *testing.T) {
	s := open(t)
	r, _, _ := s.AddRequest(ctx, movie(), []Item{{}})
	other, _, _ := s.AddRequest(ctx, Request{Kind: "movie", TMDBID: 2, Title: "Altro"}, []Item{{}})
	if err := s.Discard(ctx, r.ID, "abc", "Film", "bloccato"); err != nil {
		t.Fatal(err)
	}
	if err := s.Discard(ctx, r.ID, "abc", "Film", "altro motivo"); err != nil {
		t.Fatal(err)
	}
	got, err := s.Discarded(ctx, r.ID)
	if err != nil || !reflect.DeepEqual(got, map[string]bool{"abc": true}) {
		t.Errorf("Discarded = %v, %v", got, err)
	}
	if got, _ := s.Discarded(ctx, other.ID); len(got) != 0 {
		t.Errorf("another request's discards = %v", got)
	}
	var reason string
	s.db.QueryRow(`SELECT reason FROM discarded_releases WHERE release_id = 'abc'`).Scan(&reason)
	if reason != "bloccato" {
		t.Errorf("reason = %q, want the first one", reason)
	}
}

func TestGrabs(t *testing.T) {
	s := open(t)
	r, _, _ := s.AddRequest(ctx, movie(), []Item{{}})
	g, err := s.AddGrab(ctx, Grab{RequestID: r.ID, ReleaseID: "abc", InfoHash: "abc", Title: "Film", Indexer: "Alfa", Size: 1 << 30, Score: 100, Quality: "Bluray-1080p", Method: "torrent"})
	if err != nil || g.ID == 0 || g.SentAt.IsZero() {
		t.Fatalf("AddGrab = %+v, %v", g, err)
	}
	if _, err := s.AddGrab(ctx, Grab{RequestID: r.ID, ReleaseID: "abc", InfoHash: "abc", Title: "Film", Method: "torrent"}); !errors.Is(err, ErrDuplicate) {
		t.Errorf("duplicate err = %v", err)
	}
	got, err := s.Grabs(ctx, r.ID)
	if err != nil || len(got) != 1 || got[0].Method != "torrent" || got[0].Quality != "Bluray-1080p" {
		t.Errorf("Grabs = %+v, %v", got, err)
	}

	r2, _, _ := s.AddRequest(ctx, Request{Kind: "tv", TMDBID: 1, Title: "Serie"}, []Item{{Season: 1}})
	s.AddGrab(ctx, Grab{RequestID: r2.ID, Season: 1, ReleaseID: "abc", InfoHash: "ABC", Title: "Film", Method: "existing"})
	ids, err := s.RequestsWithHashes(ctx, "abc")
	if err != nil || len(ids) != 2 || ids[0] != r.ID || ids[1] != r2.ID {
		t.Errorf("RequestsWithHashes = %v, %v, want [%d %d]", ids, err, r.ID, r2.ID)
	}
}

func TestDeleteRequestCascades(t *testing.T) {
	s := open(t)
	r, _, _ := s.AddRequest(ctx, movie(), []Item{{}})
	s.ReplaceFound(ctx, r.ID, 0, 0, []FoundRelease{{ReleaseID: "a", Status: FoundAccepted, Title: "A"}})
	s.Discard(ctx, r.ID, "x", "X", "r")
	s.AddGrab(ctx, Grab{RequestID: r.ID, ReleaseID: "a", InfoHash: "a", Title: "A", Method: "magnet"})
	if err := s.DeleteRequest(ctx, r.ID); err != nil {
		t.Fatal(err)
	}
	for _, table := range []string{"request_items", "found_releases", "discarded_releases", "grabs"} {
		var n int
		s.db.QueryRow("SELECT COUNT(*) FROM " + table).Scan(&n)
		if n != 0 {
			t.Errorf("%s has %d rows after delete", table, n)
		}
	}
}

func TestImports(t *testing.T) {
	s := open(t)
	r, _, _ := s.AddRequest(ctx, movie(), []Item{{}})
	in := Import{RequestID: r.ID, GrabID: 4, Source: "/dl/a.mkv", Dest: "/movies/A/A.mkv", Method: "hardlink", Size: 10}
	if err := s.AddImport(ctx, in); err != nil {
		t.Fatal(err)
	}
	s.AddImport(ctx, in) // same destination: kept once
	got, err := s.Imports(ctx, r.ID)
	if err != nil || len(got) != 1 || got[0].Dest != in.Dest || got[0].Method != "hardlink" || got[0].GrabID != 4 {
		t.Errorf("Imports = %+v, %v", got, err)
	}
	s.DeleteRequest(ctx, r.ID)
	if got, _ := s.Imports(ctx, r.ID); len(got) != 0 {
		t.Errorf("imports left after delete: %+v", got)
	}
}

func TestFollowedFlags(t *testing.T) {
	s := open(t)
	show := Request{Kind: "tv", TMDBID: 7, Title: "Serie"}
	r, _, err := s.AddRequest(ctx, show, []Item{{Season: 1}})
	if err != nil || r.Followed || r.SeenSeason != 0 {
		t.Fatalf("new show: %+v, %v", r, err)
	}
	if err := s.SetFollowing(ctx, r.ID, true, 3); err != nil {
		t.Fatal(err)
	}
	// Asking again without the flag never turns it off, nor lowers the season seen.
	if got, _, err := s.AddRequest(ctx, show, []Item{{Season: 2}}); err != nil || !got.Followed || got.SeenSeason != 3 {
		t.Fatalf("asked again: %+v, %v", got, err)
	}
	if err := s.SetFollowing(ctx, r.ID, false, 0); err != nil {
		t.Fatal(err)
	}
	got, err := s.Request(ctx, r.ID)
	if err != nil || got.Followed || got.SeenSeason != 0 {
		t.Errorf("unfollowed: %+v, %v, want the season seen dropped", got, err)
	}
	if err := s.SetFollowing(ctx, 99, true, 1); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown request err = %v", err)
	}
}

func TestSchedule(t *testing.T) {
	s := open(t)
	r, _, _ := s.AddRequest(ctx, Request{Kind: "tv", TMDBID: 7, Title: "Serie"}, []Item{{Season: 1}})
	other, _, _ := s.AddRequest(ctx, movie(), []Item{{}})
	base := time.Unix(1_800_000_000, 0)

	if _, err := s.Schedule(ctx, r.ID, 1, 1); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing schedule err = %v", err)
	}
	// Never searched, unknown air date: both stored as 0 and read back as zero times.
	first := Schedule{RequestID: r.ID, Season: 1, Episode: 1, AnchorAt: base, NextAt: base.Add(time.Hour)}
	if err := s.SaveSchedule(ctx, first); err != nil {
		t.Fatal(err)
	}
	got, err := s.Schedule(ctx, r.ID, 1, 1)
	first.State, first.Kind = ScheduleActive, ScheduleItem
	if err != nil || got != first || !got.AirAt.IsZero() || !got.LastAt.IsZero() {
		t.Fatalf("schedule = %+v, %v; want %+v", got, err, first)
	}

	// Saving again replaces it: a search that found nothing, then a suspension.
	first.AirAt, first.LastAt, first.NextAt, first.Attempts = base.Add(-48*time.Hour), base.Add(time.Hour), base.Add(7*time.Hour), 1
	first.Failures = 2
	first.LastResult, first.LastNote = "not_found", "nessuna release accettata"
	if err := s.SaveSchedule(ctx, first); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Schedule(ctx, r.ID, 1, 1); got != first {
		t.Errorf("after update = %+v, want %+v", got, first)
	}

	for _, sc := range []Schedule{
		{RequestID: r.ID, Season: 1, Episode: 2, AnchorAt: base, NextAt: base.Add(-time.Hour)},
		{RequestID: r.ID, Season: 1, Episode: 3, AnchorAt: base, NextAt: base.Add(-2 * time.Hour)},
		{RequestID: r.ID, Season: 1, Episode: 4, AnchorAt: base, NextAt: base.Add(-3 * time.Hour), State: ScheduleSuspended},
		{RequestID: other.ID, Season: 0, Episode: 0, AnchorAt: base, NextAt: base.Add(-4 * time.Hour)},
	} {
		if err := s.SaveSchedule(ctx, sc); err != nil {
			t.Fatal(err)
		}
	}

	if all, _ := s.Schedules(ctx, r.ID); len(all) != 4 {
		t.Errorf("schedules of the request = %d, want 4", len(all))
	}
	if all, _ := s.Schedules(ctx, 0); len(all) != 5 {
		t.Errorf("all schedules = %d, want 5", len(all))
	}

	if err := s.DeleteSchedule(ctx, r.ID, 1, 2); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteSchedule(ctx, r.ID, 1, 2); err != nil {
		t.Errorf("deleting twice: %v", err)
	}
	// Deleting the request takes its schedules with it.
	if err := s.DeleteRequest(ctx, r.ID); err != nil {
		t.Fatal(err)
	}
	if all, _ := s.Schedules(ctx, 0); len(all) != 1 || all[0].RequestID != other.ID {
		t.Errorf("after deleting the request: %+v", all)
	}
}

func TestMetadataAndSeasons(t *testing.T) {
	s := open(t)
	r, _, _ := s.AddRequest(ctx, Request{Kind: "tv", TMDBID: 7, Title: "Serie"}, []Item{{Season: 1}, {Season: 2}})
	base := time.Unix(1_800_000_000, 0)
	if got, _ := s.Request(ctx, r.ID); !got.MetaCheckedAt.IsZero() || !got.CompletedAt.IsZero() || got.TMDBStatus != "" || !got.ReleaseDate.IsZero() {
		t.Fatalf("new request = %+v", got)
	}

	// Zero release date and zero checked time leave what is there.
	if err := s.SetMeta(ctx, r.ID, "Returning Series", base.Add(-100*24*time.Hour), base); err != nil {
		t.Fatal(err)
	}
	if err := s.SetMeta(ctx, r.ID, "Ended", time.Time{}, time.Time{}); err != nil {
		t.Fatal(err)
	}
	got, _ := s.Request(ctx, r.ID)
	if got.TMDBStatus != "Ended" || !got.MetaCheckedAt.Equal(base) || !got.ReleaseDate.Equal(base.Add(-100*24*time.Hour)) {
		t.Errorf("after SetMeta: %+v", got)
	}
	if err := s.SetMeta(ctx, 99, "", time.Time{}, base); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown request err = %v", err)
	}

	// A season is replaced with its episodes; the other season stays.
	air := func(d int) time.Time { return base.AddDate(0, 0, d) }
	if err := s.ReplaceSeason(ctx, r.ID, 1, air(-30), []Episode{{Episode: 1, AirDate: air(-30), Runtime: 50}, {Episode: 2, AirDate: air(-23)}, {Episode: 3}}, base); err != nil {
		t.Fatal(err)
	}
	if err := s.ReplaceSeason(ctx, r.ID, 2, time.Time{}, []Episode{{Episode: 1}}, base); err != nil {
		t.Fatal(err)
	}
	if err := s.ReplaceSeason(ctx, r.ID, 1, air(-30), []Episode{{Episode: 1, AirDate: air(-29)}, {Episode: 2, AirDate: air(-23)}}, base.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	eps, err := s.Episodes(ctx, r.ID)
	if err != nil || len(eps) != 3 {
		t.Fatalf("episodes = %+v, %v", eps, err)
	}
	if eps[0].Season != 1 || eps[0].Episode != 1 || !eps[0].AirDate.Equal(air(-29)) || eps[0].Runtime != 0 || eps[2].Season != 2 || !eps[2].AirDate.IsZero() {
		t.Errorf("episodes = %+v", eps)
	}
	sn, _ := s.Seasons(ctx, r.ID)
	if len(sn) != 2 || !sn[0].RefreshedAt.Equal(base.Add(time.Hour)) || !sn[1].RefreshedAt.Equal(base) || !sn[1].AirDate.IsZero() {
		t.Errorf("seasons = %+v", sn)
	}

	if err := s.SetCompleted(ctx, r.ID, base); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Request(ctx, r.ID); !got.CompletedAt.Equal(base) {
		t.Errorf("completed at %s", got.CompletedAt)
	}
	if err := s.SetCompleted(ctx, r.ID, time.Time{}); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Request(ctx, r.ID); !got.CompletedAt.IsZero() {
		t.Errorf("not reopened: %s", got.CompletedAt)
	}
	// Deleting the request takes the seasons and episodes with it.
	if err := s.DeleteRequest(ctx, r.ID); err != nil {
		t.Fatal(err)
	}
	if eps, _ := s.Episodes(ctx, r.ID); len(eps) != 0 {
		t.Errorf("episodes left: %+v", eps)
	}
	if sn, _ := s.Seasons(ctx, r.ID); len(sn) != 0 {
		t.Errorf("seasons left: %+v", sn)
	}
}

// The server and the command line open the same file. A second connection
// that finds the database locked by a transaction waits (busy_timeout) and
// goes on when it is free, instead of failing with "database is locked"; the
// file is in WAL mode so readers never wait for a writer.
func TestSecondConnectionWaitsForTheLock(t *testing.T) {
	path := filepath.Join(t.TempDir(), "eminenza.db")
	a, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	b, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	ctx := context.Background()

	for name, s := range map[string]*Store{"first": a, "second": b} {
		var mode string
		var busy int
		if err := s.db.QueryRow(`PRAGMA journal_mode`).Scan(&mode); err != nil || mode != "wal" {
			t.Errorf("%s connection: journal_mode = %q, %v; want wal", name, mode, err)
		}
		if err := s.db.QueryRow(`PRAGMA busy_timeout`).Scan(&busy); err != nil || busy < 3000 {
			t.Errorf("%s connection: busy_timeout = %d, %v; want some seconds", name, busy, err)
		}
	}

	held, release := make(chan struct{}), make(chan struct{})
	holder := make(chan error, 1)
	go func() {
		holder <- a.Tx(ctx, func(tx *Store) error {
			close(held)
			<-release
			_, err := tx.q().ExecContext(ctx, `INSERT INTO requests (kind, tmdb_id, title, created_at, updated_at) VALUES ('movie', 1, 'A', 0, 0)`)
			return err
		})
	}()
	<-held

	const hold = 400 * time.Millisecond
	time.AfterFunc(hold, func() { close(release) })
	start := time.Now()
	// A write from the other connection, and a transaction like the one that
	// records a grab: both must wait, not fail.
	_, _, err = b.AddRequest(ctx, Request{Kind: "movie", TMDBID: 2, Title: "B"}, []Item{{}})
	if err != nil {
		t.Fatalf("second connection failed instead of waiting: %v", err)
	}
	if waited := time.Since(start); waited < hold-100*time.Millisecond {
		t.Errorf("second connection returned after %v, it did not wait for the lock held for %v", waited, hold)
	}
	if err := <-holder; err != nil {
		t.Fatal(err)
	}
	if err := b.Tx(ctx, func(tx *Store) error { return nil }); err != nil {
		t.Errorf("transaction after the lock was released: %v", err)
	}
	rs, err := a.Requests(ctx)
	if err != nil || len(rs) != 2 {
		t.Errorf("requests = %d, %v; want both writes", len(rs), err)
	}
}

func TestGrabHashesAndRequestsWithHashes(t *testing.T) {
	ctx := context.Background()
	s, err := Open(filepath.Join(t.TempDir(), "eminenza.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	v1 := "9d6d2ac0dd454a2adc6be664fb262d96f2105150"
	v2 := "39055dfbdc40fbf1eb0e3868321410b97f4c92c7dd80e5443b113eee7aeabf61"
	r1, _, _ := s.AddRequest(ctx, Request{Kind: "movie", TMDBID: 1, Title: "A"}, []Item{{}})
	r2, _, _ := s.AddRequest(ctx, Request{Kind: "movie", TMDBID: 2, Title: "B"}, []Item{{}})
	g, err := s.AddGrab(ctx, Grab{RequestID: r1.ID, ReleaseID: "a", InfoHash: v1, ExtraHashes: []string{v2[:40]}, Title: "A", Method: "magnet"})
	if err != nil {
		t.Fatal(err)
	}
	s.AddGrab(ctx, Grab{RequestID: r2.ID, ReleaseID: "b", InfoHash: strings.Repeat("b", 40), Title: "B", Method: "magnet"})

	for name, hashes := range map[string][]string{"primary": {v1}, "extra": {v2[:40]}, "full v2": {v2}, "upper case": {strings.ToUpper(v1)}, "any of several": {strings.Repeat("c", 40), v2}} {
		if ids, err := s.RequestsWithHashes(ctx, hashes...); err != nil || len(ids) != 1 || ids[0] != r1.ID {
			t.Errorf("%s: %v, %v; want [%d]", name, ids, err, r1.ID)
		}
	}
	if ids, _ := s.RequestsWithHashes(ctx, strings.Repeat("d", 40), ""); len(ids) != 0 {
		t.Errorf("unknown hash: %v", ids)
	}
	if ids, _ := s.RequestsWithHashes(ctx, strings.Repeat("b", 40)); len(ids) != 1 || ids[0] != r2.ID {
		t.Errorf("RequestsWithHashes = %v", ids)
	}

	// New hashes are added once and saved by UpdateGrab.
	if !g.AddHashes(v2, v1, " "+strings.ToUpper(v2[:40])) || g.AddHashes(v2) {
		t.Error("AddHashes: first call must add, second must not")
	}
	if want := []string{v1, v2[:40], v2}; !reflect.DeepEqual(g.IDs(), want) {
		t.Errorf("IDs = %v, want %v", g.IDs(), want)
	}
	if err := s.UpdateGrab(ctx, g); err != nil {
		t.Fatal(err)
	}
	gs, _ := s.Grabs(ctx, r1.ID)
	if !reflect.DeepEqual(gs[0].IDs(), g.IDs()) {
		t.Errorf("stored IDs = %v, want %v", gs[0].IDs(), g.IDs())
	}
}
