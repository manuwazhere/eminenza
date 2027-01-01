package requests

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/download/downloadtest"
	"github.com/manuwazhere/eminenza/internal/store"
)

// specials saves season 0 of the show of a seasonEnv (episodes 5 and 6) and
// marks both as sent, as the adoption of a special leaves them.
func (e *seasonEnv) specials(t *testing.T) {
	t.Helper()
	ctx := context.Background()
	eps := []store.Episode{{RequestID: e.show.ID, Season: 0, Episode: 5}, {RequestID: e.show.ID, Season: 0, Episode: 6}}
	if err := e.st.ReplaceSeason(ctx, e.show.ID, 0, time.Time{}, eps, time.Now()); err != nil {
		t.Fatal(err)
	}
	for _, ep := range []int{5, 6} {
		if err := e.st.SetItem(ctx, e.show.ID, 0, ep, store.StateSent, ""); err != nil {
			t.Fatal(err)
		}
	}
}

// specialTorrents are the torrents of a show with a pack of season 1 (a),
// an imported special (b, complete) and a special still downloading (c).
func specialTorrents() []downloadtest.Entry {
	return []downloadtest.Entry{
		downloadtest.Ours(download.Torrent{Hash: hash('a'), Name: "Show.S01", ContentPath: savePath + "/Show.S01", Progress: 1}),
		downloadtest.Ours(download.Torrent{Hash: hash('b'), Name: "Show.S00E05", ContentPath: savePath + "/Show.S00E05", Progress: 1}),
		downloadtest.Ours(download.Torrent{Hash: hash('c'), Name: "Show.S00E06", ContentPath: savePath + "/Show.S00E06", Progress: .5}),
	}
}

// rowsOfSeasonZero counts what a request keeps of its specials.
func (e *seasonEnv) rowsOfSeasonZero(t *testing.T) (items, grabs, imports, episodes, seasons int) {
	t.Helper()
	ctx := context.Background()
	its, _ := e.st.Items(ctx, e.show.ID)
	for _, it := range its {
		if it.Season == 0 {
			items++
		}
	}
	gs, _ := e.st.Grabs(ctx, e.show.ID)
	for _, g := range gs {
		if g.Season == 0 {
			grabs++
		}
	}
	ims, _ := e.st.Imports(ctx, e.show.ID)
	for _, im := range ims {
		if im.Season == 0 {
			imports++
		}
	}
	eps, _ := e.st.Episodes(ctx, e.show.ID)
	for _, ep := range eps {
		if ep.Season == 0 {
			episodes++
		}
	}
	sns, _ := e.st.Seasons(ctx, e.show.ID)
	for _, sn := range sns {
		if sn.Season == 0 {
			seasons++
		}
	}
	return
}

// Deleting the request of a show with specials is complete: the torrents of
// the specials go with their files (the one still downloading too), the file
// of the special in «Season 00» goes and its folder with it, and so do the
// items (0, N), the grabs, the imports and the saved rows of season 0.
func TestDeleteRequestRemovesTheSpecials(t *testing.T) {
	t.Parallel()
	e := newSeasonEnv(t, specialTorrents()...)
	ctx := context.Background()
	e.specials(t)
	e.file(t, e.grab(t, 1, 0, hash('a')), 1)
	special := e.file(t, e.grab(t, 0, 5, hash('b')), 5)
	e.grab(t, 0, 6, hash('c'))
	if items, grabs, imports, eps, sns := e.rowsOfSeasonZero(t); items != 2 || grabs != 2 || imports != 1 || eps != 2 || sns != 1 {
		t.Fatalf("setup: season 0 rows = %d %d %d %d %d", items, grabs, imports, eps, sns)
	}
	if filepath.Base(filepath.Dir(special)) != "Season 00" {
		t.Fatalf("the special is at %s, want Season 00", special)
	}

	plan, err := e.d.Plan(ctx, e.show.ID, DeleteAll)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Torrents) != 3 || len(plan.Library) != 2 || len(plan.Leftovers) != 0 {
		t.Fatalf("plan: %d torrents, %d library files, leftovers %v", len(plan.Torrents), len(plan.Library), plan.Leftovers)
	}
	for _, tp := range plan.Torrents {
		if !tp.Remove || !tp.DeleteFiles {
			t.Errorf("torrent %+v: want removed with its files", tp)
		}
		if (tp.Hash == hash('b') || tp.Hash == hash('c')) && tp.Season != 0 {
			t.Errorf("torrent %s has season %d, want 0 (a special)", tp.Hash, tp.Season)
		}
	}
	if !exists(special) || len(e.qbt.deletes) != 0 {
		t.Fatal("the plan changed something")
	}
	if _, err := e.d.Execute(ctx, plan); err != nil {
		t.Fatal(err)
	}
	slices.Sort(e.qbt.deletes)
	if want := []string{hash('a') + " true", hash('b') + " true", hash('c') + " true"}; !slices.Equal(e.qbt.deletes, want) {
		t.Errorf("deletes = %v, want %v", e.qbt.deletes, want)
	}
	if exists(special) || exists(filepath.Dir(special)) || exists(filepath.Join(e.series, "Show (1998)")) {
		t.Error("the file of the special, its Season 00 folder or the folder of the show are still there")
	}
	if _, err := e.st.Request(ctx, e.show.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("the request is still there: %v", err)
	}
	if items, grabs, imports, eps, sns := e.rowsOfSeasonZero(t); items+grabs+imports+eps+sns != 0 {
		t.Errorf("season 0 rows left: %d %d %d %d %d", items, grabs, imports, eps, sns)
	}
}

// With «keep files» the request and the torrents go, the files of the
// special (downloaded and in the library) stay; the rows of season 0 go.
func TestDeleteRequestKeepFilesKeepsTheSpecialFiles(t *testing.T) {
	t.Parallel()
	e := newSeasonEnv(t, specialTorrents()...)
	ctx := context.Background()
	e.specials(t)
	special := e.file(t, e.grab(t, 0, 5, hash('b')), 5)
	plan, err := e.d.Plan(ctx, e.show.ID, KeepFiles)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.d.Execute(ctx, plan); err != nil {
		t.Fatal(err)
	}
	if !exists(special) {
		t.Error("the file of the special went with -keep-files")
	}
	if want := []string{hash('b') + " false"}; !slices.Equal(e.qbt.deletes, want) {
		t.Errorf("deletes = %v, want %v", e.qbt.deletes, want)
	}
	if items, grabs, imports, eps, sns := e.rowsOfSeasonZero(t); items+grabs+imports+eps+sns != 0 {
		t.Errorf("season 0 rows left: %d %d %d %d %d", items, grabs, imports, eps, sns)
	}
}

// Deleting a season does not touch the specials: their torrents, files,
// items, grabs, imports and the saved season 0 stay as they are.
func TestDeleteASeasonLeavesTheSpecials(t *testing.T) {
	t.Parallel()
	e := newSeasonEnv(t, specialTorrents()...)
	ctx := context.Background()
	e.specials(t)
	f1 := e.file(t, e.grab(t, 1, 0, hash('a')), 1)
	special := e.file(t, e.grab(t, 0, 5, hash('b')), 5)
	e.grab(t, 0, 6, hash('c'))

	plan, err := e.d.PlanSeason(ctx, e.show.ID, 1, DeleteAll)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Torrents) != 1 || plan.Torrents[0].Hash != hash('a') || len(plan.Library) != 1 {
		t.Fatalf("plan = %d torrents %+v, %d library files: want only season 1", len(plan.Torrents), plan.Torrents, len(plan.Library))
	}
	if _, err := e.d.Execute(ctx, plan); err != nil {
		t.Fatal(err)
	}
	if want := []string{hash('a') + " true"}; !slices.Equal(e.qbt.deletes, want) {
		t.Errorf("deletes = %v, want only the pack of season 1", e.qbt.deletes)
	}
	if exists(f1) || !exists(special) {
		t.Errorf("season 1 file there = %v (want gone), special there = %v (want there)", exists(f1), exists(special))
	}
	if items, grabs, imports, eps, sns := e.rowsOfSeasonZero(t); items != 2 || grabs != 2 || imports != 1 || eps != 2 || sns != 1 {
		t.Errorf("season 0 rows = %d %d %d %d %d, want untouched 2 2 1 2 1", items, grabs, imports, eps, sns)
	}
	if got := stateOfSeason(t, e, 0, 5); got != store.StateSent {
		t.Errorf("item (0,5) = %q", got)
	}
}

func stateOfSeason(t *testing.T, e *seasonEnv, season, episode int) store.State {
	t.Helper()
	return stateOf(t, e.st, e.show.ID, season, episode)
}

// Season 0 of a show is not a season to delete as a whole, with a message
// that says so; and the specials never count as a season of the request: a
// show with season 1 and its specials has one season, whose delete is the
// delete of the request.
func TestDeleteSeasonZeroIsRefused(t *testing.T) {
	t.Parallel()
	e := newSeasonEnv(t)
	ctx := context.Background()
	e.specials(t)
	if _, err := e.d.PlanSeason(ctx, e.show.ID, 0, DeleteAll); !errors.Is(err, ErrSeasonZero) || !IsUserError(err) {
		t.Errorf("season 0: err = %v, want ErrSeasonZero", err)
	}
	if _, err := e.d.PlanSeason(ctx, e.show.ID, -1, DeleteAll); !errors.Is(err, ErrNoSuchSeason) {
		t.Errorf("season -1: err = %v, want ErrNoSuchSeason", err)
	}
	// A movie has no season 0 to delete either: as before.
	if _, err := e.d.PlanSeason(ctx, e.request(t, 9), 0, DeleteAll); !errors.Is(err, ErrNoSuchSeason) {
		t.Errorf("movie, season 0: err = %v, want ErrNoSuchSeason", err)
	}
	only, _, err := e.st.AddRequest(ctx, store.Request{Kind: "tv", TMDBID: 106, Title: "One", Year: 2001}, []store.Item{{Season: 4}})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.st.SetItem(ctx, only.ID, 0, 5, store.StateSent, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := e.d.PlanSeason(ctx, only.ID, 4, DeleteAll); !errors.Is(err, ErrLastSeason) {
		t.Errorf("the only season with a special: err = %v, want ErrLastSeason", err)
	}
	if _, err := e.d.PlanSeason(ctx, only.ID, 0, DeleteAll); !errors.Is(err, ErrSeasonZero) {
		t.Errorf("season 0 of the show with one season: err = %v", err)
	}
}

// A film is deleted as before: its file in the movies folder goes with its
// folder, the torrent with its files, the item (0, 0) and the grab.
func TestDeleteAFilmIsUnchanged(t *testing.T) {
	t.Parallel()
	e := newDeleteEnv(t, downloadtest.Ours(download.Torrent{Hash: hash('a'), Name: "Film", ContentPath: savePath + "/Film", Progress: 1}))
	ctx := context.Background()
	movies := t.TempDir()
	e.d.MoviesDir = movies
	id := e.request(t, 55, hash('a'))
	gs, _ := e.st.Grabs(ctx, id)
	file := filepath.Join(movies, "Film (2000)", "Film (2000).mkv")
	write(t, file, "x")
	if err := e.st.AddImport(ctx, store.Import{RequestID: id, GrabID: gs[0].ID, Source: "/dl/Film.mkv", Dest: file, Method: "hardlink"}); err != nil {
		t.Fatal(err)
	}
	plan, err := e.d.Plan(ctx, id, DeleteAll)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Torrents) != 1 || !plan.Torrents[0].Remove || !plan.Torrents[0].DeleteFiles || len(plan.Library) != 1 || !plan.Library[0].Remove {
		t.Fatalf("plan = %+v", plan)
	}
	if _, err := e.d.Execute(ctx, plan); err != nil {
		t.Fatal(err)
	}
	if exists(file) || exists(filepath.Dir(file)) {
		t.Error("the film or its folder is still there")
	}
	if !slices.Equal(e.qbt.deletes, []string{hash('a') + " true"}) || e.exists(t, id) {
		t.Errorf("deletes = %v, request there = %v", e.qbt.deletes, e.exists(t, id))
	}
}
