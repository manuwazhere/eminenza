package requests

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/download/downloadtest"
	"github.com/manuwazhere/eminenza/internal/store"
)

// seasonEnv is a show asked for with seasons 1 and 2, its library in a
// folder of the test.
type seasonEnv struct {
	*deleteEnv
	show   store.Request
	series string
}

func newSeasonEnv(t *testing.T, torrents ...downloadtest.Entry) *seasonEnv {
	t.Helper()
	e := &seasonEnv{deleteEnv: newDeleteEnv(t, torrents...), series: t.TempDir()}
	e.d.TVDir = e.series
	r, _, err := e.st.AddRequest(context.Background(), store.Request{Kind: "tv", TMDBID: 105, Title: "Show", Year: 1998},
		[]store.Item{{Season: 1}, {Season: 2}})
	if err != nil {
		t.Fatal(err)
	}
	e.show = r
	return e
}

// grab records a torrent of the show for a season (episode 0: a pack).
func (e *seasonEnv) grab(t *testing.T, season, episode int, h string) store.Grab {
	t.Helper()
	g, err := e.st.AddGrab(context.Background(), store.Grab{RequestID: e.show.ID, Season: season, Episode: episode,
		ReleaseID: fmt.Sprintf("r%d-%d-%s", season, episode, h[:1]), InfoHash: h, Title: fmt.Sprintf("Show.S%02d", season), Method: "torrent"})
	if err != nil {
		t.Fatal(err)
	}
	return g
}

// file puts an episode of a grab in the library, as the import does.
func (e *seasonEnv) file(t *testing.T, g store.Grab, episode int) string {
	t.Helper()
	p := filepath.Join(e.series, "Show (1998)", fmt.Sprintf("Season %02d", g.Season), fmt.Sprintf("Show (1998) - S%02dE%02d.mkv", g.Season, episode))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := e.st.AddImport(context.Background(), store.Import{RequestID: e.show.ID, GrabID: g.ID, Season: g.Season, Episode: episode,
		Source: "/dl/" + filepath.Base(p), Dest: p, Method: "hardlink"}); err != nil {
		t.Fatal(err)
	}
	return p
}

func (e *seasonEnv) seasonsOf(t *testing.T) (items, grabs, imports []int) {
	t.Helper()
	ctx := context.Background()
	its, _ := e.st.Items(ctx, e.show.ID)
	for _, it := range its {
		items = append(items, it.Season)
	}
	gs, _ := e.st.Grabs(ctx, e.show.ID)
	for _, g := range gs {
		grabs = append(grabs, g.Season)
	}
	ims, _ := e.st.Imports(ctx, e.show.ID)
	for _, im := range ims {
		imports = append(imports, im.Season)
	}
	return
}

// «Elimina» on season 1 of a show with a pack for each season: the pack of
// season 1 goes with its files, and so do the files of season 1 in the
// library and its rows; season 2 stays as it is (its torrent, files, item),
// and the request too. An event tells it.
func TestDeleteASeasonPack(t *testing.T) {
	t.Parallel()
	e := newSeasonEnv(t,
		downloadtest.Ours(download.Torrent{Hash: hash('a'), Name: "Show.S01", ContentPath: savePath + "/Show.S01", Progress: 1}),
		downloadtest.Ours(download.Torrent{Hash: hash('b'), Name: "Show.S02", ContentPath: savePath + "/Show.S02", Progress: 1}),
	)
	ctx := context.Background()
	g1, g2 := e.grab(t, 1, 0, hash('a')), e.grab(t, 2, 0, hash('b'))
	f1, f1b, f2 := e.file(t, g1, 1), e.file(t, g1, 2), e.file(t, g2, 1)

	plan, err := e.d.PlanSeason(ctx, e.show.ID, 1, DeleteAll)
	if err != nil {
		t.Fatal(err)
	}
	if plan.Season != 1 || len(plan.Torrents) != 1 || plan.Torrents[0].Hash != hash('a') || !plan.Torrents[0].Remove || !plan.Torrents[0].DeleteFiles {
		t.Fatalf("torrents of the plan = %+v, want the pack of season 1 removed with its files", plan.Torrents)
	}
	var paths []string
	for _, lp := range plan.Library {
		paths = append(paths, lp.Path)
	}
	if !slices.Equal(paths, []string{f1, f1b}) {
		t.Fatalf("library of the plan = %v, want the files of season 1", paths)
	}
	if len(e.qbt.deletes) != 0 || !exists(f1) {
		t.Fatal("the plan changed something")
	}

	if _, err := e.d.Execute(ctx, plan); err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if !slices.Equal(e.qbt.deletes, []string{hash('a') + " true"}) {
		t.Errorf("deletes = %v, want the pack of season 1 with its files", e.qbt.deletes)
	}
	if exists(f1) || exists(f1b) || !exists(f2) {
		t.Errorf("library: season 1 %v %v (want gone), season 2 %v (want there)", exists(f1), exists(f1b), exists(f2))
	}
	items, grabs, imports := e.seasonsOf(t)
	if !slices.Equal(items, []int{2}) || !slices.Equal(grabs, []int{2}) || !slices.Equal(imports, []int{2}) {
		t.Errorf("rows left: items %v, grabs %v, imports %v; want only season 2", items, grabs, imports)
	}
	if _, err := e.st.Request(ctx, e.show.ID); err != nil {
		t.Errorf("the request went: %v", err)
	}
	evs, _ := e.st.Events(ctx, e.show.ID)
	if !slices.ContainsFunc(evs, func(ev store.Event) bool {
		return ev.Kind == EventSeasonDeleted && strings.HasPrefix(ev.Message, "stagione 1 eliminata (2 file dalla libreria, 1 torrent)")
	}) {
		t.Errorf("events = %+v", evs)
	}
}

// Loose episodes of season 1: every torrent of the season goes, the
// torrents of season 2 do not.
func TestDeleteASeasonOfLooseEpisodes(t *testing.T) {
	t.Parallel()
	e := newSeasonEnv(t,
		downloadtest.Ours(download.Torrent{Hash: hash('a'), Name: "Show.S01E01", ContentPath: savePath + "/Show.S01E01", Progress: 1}),
		downloadtest.Ours(download.Torrent{Hash: hash('c'), Name: "Show.S01E02", ContentPath: savePath + "/Show.S01E02", Progress: .5}),
		downloadtest.Ours(download.Torrent{Hash: hash('b'), Name: "Show.S02E01", ContentPath: savePath + "/Show.S02E01", Progress: 1}),
	)
	ctx := context.Background()
	e.file(t, e.grab(t, 1, 1, hash('a')), 1)
	e.grab(t, 1, 2, hash('c'))
	e.file(t, e.grab(t, 2, 1, hash('b')), 1)
	plan, err := e.d.PlanSeason(ctx, e.show.ID, 1, DeleteAll)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.d.Execute(ctx, plan); err != nil {
		t.Fatal(err)
	}
	slices.Sort(e.qbt.deletes)
	if want := []string{hash('a') + " true", hash('c') + " true"}; !slices.Equal(e.qbt.deletes, want) {
		t.Errorf("deletes = %v, want %v", e.qbt.deletes, want)
	}
	if items, grabs, imports := e.seasonsOf(t); !slices.Equal(items, []int{2}) || !slices.Equal(grabs, []int{2}) || !slices.Equal(imports, []int{2}) {
		t.Errorf("rows left: items %v, grabs %v, imports %v", items, grabs, imports)
	}
}

// A torrent that season 2 has too (a pack of the whole series linked to
// both) stays, and the plan says why; the files of season 1 in the library
// go, and the grab of season 1 with them.
func TestDeleteASeasonKeepsATorrentAnotherSeasonHas(t *testing.T) {
	t.Parallel()
	e := newSeasonEnv(t, downloadtest.Ours(download.Torrent{Hash: hash('a'), Name: "Show.Complete", ContentPath: savePath + "/Show.Complete", Progress: 1}))
	ctx := context.Background()
	f1 := e.file(t, e.grab(t, 1, 0, hash('a')), 1)
	f2 := e.file(t, e.grab(t, 2, 0, hash('a')), 1)
	plan, err := e.d.PlanSeason(ctx, e.show.ID, 1, DeleteAll)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Torrents) != 1 || plan.Torrents[0].Remove || plan.Torrents[0].Note != "tenuto: serve anche alla stagione 2; lo spazio nei download si libera quando togli tutte le stagioni del pacchetto" {
		t.Fatalf("torrents = %+v, want the shared one kept", plan.Torrents)
	}
	if _, err := e.d.Execute(ctx, plan); err != nil {
		t.Fatal(err)
	}
	if len(e.qbt.deletes) != 0 {
		t.Errorf("deletes = %v, want none", e.qbt.deletes)
	}
	if exists(f1) || !exists(f2) {
		t.Errorf("library: season 1 %v (want gone), season 2 %v (want there)", exists(f1), exists(f2))
	}
	if _, grabs, _ := e.seasonsOf(t); !slices.Equal(grabs, []int{2}) {
		t.Errorf("grabs left of seasons %v, want 2", grabs)
	}
}

// Season 1 of a pack of seasons 1 and 2 deleted, then season 2, the last
// one of the pack (season 3 has another torrent): the torrent goes with it now, through the decision of every torrent
// (seedDecision, filesVerdict: no other torrent there, so its files go).
func TestDeleteTheLastSeasonOfAPackRemovesItsTorrent(t *testing.T) {
	t.Parallel()
	e := newSeasonEnv(t, downloadtest.Ours(download.Torrent{Hash: hash('a'), Name: "Show.Complete", ContentPath: savePath + "/Show.Complete", Progress: 1}))
	ctx := context.Background()
	e.file(t, e.grab(t, 1, 0, hash('a')), 1)
	f2 := e.file(t, e.grab(t, 2, 0, hash('a')), 1)
	if err := e.st.Tx(ctx, func(tx *store.Store) error { return tx.AddItems(ctx, e.show.ID, []store.Item{{Season: 3}}) }); err != nil {
		t.Fatal(err)
	}
	e.grab(t, 3, 0, hash('b'))
	plan, err := e.d.PlanSeason(ctx, e.show.ID, 1, DeleteAll)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.d.Execute(ctx, plan); err != nil {
		t.Fatal(err)
	}
	if len(e.qbt.deletes) != 0 {
		t.Fatalf("deletes after season 1 = %v, want none", e.qbt.deletes)
	}
	plan, err = e.d.PlanSeason(ctx, e.show.ID, 2, DeleteAll)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Torrents) != 1 || !plan.Torrents[0].Remove || strings.Contains(plan.Torrents[0].Note, "serve anche") {
		t.Fatalf("torrents = %+v, want the pack removed", plan.Torrents)
	}
	if _, err := e.d.Execute(ctx, plan); err != nil {
		t.Fatal(err)
	}
	if want := []string{hash('a') + " true"}; !slices.Equal(e.qbt.deletes, want) {
		t.Errorf("deletes = %v, want %v", e.qbt.deletes, want)
	}
	if exists(f2) {
		t.Error("library file of season 2 still there")
	}
}

// The files of a torrent of season 1 in the same place as those of a torrent
// of season 2 (samePlace): the torrent of season 1 goes, its files stay.
func TestDeleteASeasonKeepsFilesInTheSamePlace(t *testing.T) {
	t.Parallel()
	e := newSeasonEnv(t,
		downloadtest.Ours(download.Torrent{Hash: hash('a'), Name: "Show", ContentPath: savePath + "/Show", Progress: 1}),
		downloadtest.Ours(download.Torrent{Hash: hash('b'), Name: "Show", ContentPath: savePath + "/Show/S02", Progress: 1}),
	)
	ctx := context.Background()
	e.grab(t, 1, 0, hash('a'))
	e.grab(t, 2, 0, hash('b'))
	plan, err := e.d.PlanSeason(ctx, e.show.ID, 1, DeleteAll)
	if err != nil {
		t.Fatal(err)
	}
	if tp := planFor(t, plan, hash('a')); !tp.Remove || tp.DeleteFiles || !strings.Contains(tp.Note, "file tenuti") {
		t.Fatalf("plan %+v, want the torrent removed and its files kept", tp)
	}
	if _, err := e.d.Execute(ctx, plan); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(e.qbt.deletes, []string{hash('a') + " false"}) {
		t.Errorf("deletes = %v, want season 1's without its files", e.qbt.deletes)
	}
}

// An import of season 1 after the plan: nothing is deleted, the plan is to
// be made again (ErrDeleteChanged). One of season 2 does not matter: the
// delete of season 1 goes on.
func TestDeleteASeasonChangedMeanwhile(t *testing.T) {
	t.Parallel()
	e := newSeasonEnv(t, downloadtest.Ours(download.Torrent{Hash: hash('a'), Name: "Show.S01", ContentPath: savePath + "/Show.S01", Progress: 1}))
	ctx := context.Background()
	g1 := e.grab(t, 1, 0, hash('a'))
	g2 := e.grab(t, 2, 0, hash('b'))
	plan, err := e.d.PlanSeason(ctx, e.show.ID, 1, DeleteAll)
	if err != nil {
		t.Fatal(err)
	}
	f := e.file(t, g1, 1)
	if _, err := e.d.Execute(ctx, plan); !errors.Is(err, ErrDeleteChanged) {
		t.Fatalf("Execute = %v, want ErrDeleteChanged", err)
	}
	if len(e.qbt.deletes) != 0 || !exists(f) {
		t.Fatalf("something was deleted: deletes %v, file %v", e.qbt.deletes, exists(f))
	}

	plan, err = e.d.PlanSeason(ctx, e.show.ID, 1, DeleteAll)
	if err != nil {
		t.Fatal(err)
	}
	e.file(t, g2, 1)
	if _, err := e.d.Execute(ctx, plan); err != nil {
		t.Fatalf("Execute after an import of season 2 = %v, want done", err)
	}
	if items, _, _ := e.seasonsOf(t); !slices.Equal(items, []int{2}) {
		t.Errorf("items left of seasons %v", items)
	}
}

// What cannot be deleted on its own: the only season of a request (it is
// «Elimina tutto»), a season not asked for, a season of a request followed
// with all its seasons (it would come back at the next round). A followed
// show with the seasons chosen by hand can.
func TestDeleteASeasonRefused(t *testing.T) {
	t.Parallel()
	e := newSeasonEnv(t)
	ctx := context.Background()
	if _, err := e.d.PlanSeason(ctx, e.show.ID, 3, DeleteAll); !errors.Is(err, ErrNoSuchSeason) {
		t.Errorf("season not asked for: %v", err)
	}
	if _, err := e.d.PlanSeason(ctx, e.request(t, 7), 1, DeleteAll); !errors.Is(err, ErrNoSuchSeason) {
		t.Errorf("a movie: %v", err)
	}
	only, _, err := e.st.AddRequest(ctx, store.Request{Kind: "tv", TMDBID: 106, Title: "Only"}, []store.Item{{Season: 4}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.d.PlanSeason(ctx, only.ID, 4, DeleteAll); !errors.Is(err, ErrLastSeason) || !IsUserError(err) {
		t.Errorf("the only season: %v", err)
	}
	all, _, err := e.st.AddRequest(ctx, store.Request{Kind: "tv", TMDBID: 107, Title: "All", Followed: true, SeenSeason: 2}, []store.Item{{Season: 1}, {Season: 2}})
	if err != nil {
		t.Fatal(err)
	}
	// The plan of the last season asked for of a followed show asks about the
	// following; the plan of another one does not.
	if p, err := e.d.PlanSeason(ctx, all.ID, 2, DeleteAll); err != nil || !p.AskFollow {
		t.Errorf("followed, its last season: %+v, %v, want a plan that asks about the following", p, err)
	}
	if p, err := e.d.PlanSeason(ctx, all.ID, 1, DeleteAll); err != nil || p.AskFollow {
		t.Errorf("followed, another season: %+v, %v, want a plan that asks nothing", p, err)
	}
	chosen, _, err := e.st.AddRequest(ctx, store.Request{Kind: "tv", TMDBID: 108, Title: "Chosen", Followed: true}, []store.Item{{Season: 1}, {Season: 2}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.d.PlanSeason(ctx, chosen.ID, 1, DeleteAll); err != nil {
		t.Errorf("followed with its seasons chosen: %v", err)
	}
}

// R21d: what a plan of a show removes knows its season (from the import and
// from the grab), so that the plan is shown by season; whole or of a season.
func TestDeletePlanKnowsTheSeasons(t *testing.T) {
	t.Parallel()
	e := newSeasonEnv(t)
	g1, g2 := e.grab(t, 1, 0, hash('a')), e.grab(t, 2, 0, hash('b'))
	e.file(t, g1, 1)
	e.file(t, g2, 1)
	e.file(t, g2, 2)
	whole, err := e.d.Plan(context.Background(), e.show.ID, DeleteAll)
	if err != nil {
		t.Fatal(err)
	}
	for _, lp := range whole.Library {
		if want := map[bool]int{true: 1, false: 2}[strings.Contains(lp.Path, "Season 01")]; lp.Season != want {
			t.Errorf("%s: season %d, want %d", lp.Path, lp.Season, want)
		}
	}
	seasons := map[int]bool{}
	for _, tp := range whole.Torrents {
		seasons[tp.Season] = true
	}
	if len(whole.Torrents) != 2 || !seasons[1] || !seasons[2] {
		t.Errorf("torrents = %+v, want one of each season", whole.Torrents)
	}
	one, err := e.d.PlanSeason(context.Background(), e.show.ID, 2, DeleteAll)
	if err != nil {
		t.Fatal(err)
	}
	if len(one.Library) != 2 || one.Library[0].Season != 2 || len(one.Torrents) != 1 || one.Torrents[0].Season != 2 {
		t.Errorf("plan of the season 2: %+v, %+v", one.Library, one.Torrents)
	}
}
