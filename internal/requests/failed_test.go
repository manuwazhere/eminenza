package requests

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/store"
)

// The ways out of a failed import (message 389, G1-4).

// failedPack is the pack env with its import failed: the files of the
// DuckTales pack numbered across the seasons, none with an episode.
func failedPack(t *testing.T) (*monitorEnv, string) {
	t.Helper()
	e := newPackEnvNamed(t, duckName)
	im, _ := withLibrary(t, e, map[string]int{
		"DuckTales/DVD1/DuckTales 001 - Il tesoro del sole d'oro - Non abbandonate la nave.mp4": 100,
		"DuckTales/DVD2/DuckTales 051 - Lo specchio magico & I Bassotti in fuorigioco.mp4":      100,
		"DuckTales/DVD2/DuckTales 051 - Lo specchio magico & I Bassotti in fuorigioco.it.srt":   1,
		"DuckTales/info.nfo": 1,
	})
	if g := e.check(t).Checks[0].Grab; g.State != store.GrabImportFailed {
		t.Fatalf("setup: grab = %+v", g)
	}
	return e, im.TVDir
}

func TestFailedAsIs(t *testing.T) {
	t.Parallel()
	e, tv := failedPack(t)
	ctx := context.Background()
	plan, err := e.svc.PlanFailed(ctx, e.req.ID, e.grab.ID, FailedAsIs)
	if err != nil {
		t.Fatal(err)
	}
	show := filepath.Join(tv, "Serie Finta (2026) [tmdbid-300]")
	want := []string{
		filepath.Join(show, "DVD1", "DuckTales 001 - Il tesoro del sole d'oro - Non abbandonate la nave.mp4"),
		filepath.Join(show, "DVD2", "DuckTales 051 - Lo specchio magico & I Bassotti in fuorigioco.it.srt"),
		filepath.Join(show, "DVD2", "DuckTales 051 - Lo specchio magico & I Bassotti in fuorigioco.mp4"),
	}
	var dests []string
	for _, f := range plan.Files {
		dests = append(dests, f.Dest)
	}
	slices.Sort(dests)
	if plan.Problem != "" || !slices.Equal(dests, want) {
		t.Fatalf("plan: problem %q, dests %v; want %v", plan.Problem, dests, want)
	}
	if _, err := os.Stat(want[0]); err == nil {
		t.Fatal("the plan placed a file")
	}
	res, err := e.svc.DoFailed(ctx, plan)
	if err != nil {
		t.Fatal(err)
	}
	if res.Grab.State != store.GrabImported || !strings.HasPrefix(res.Grab.Note, AsIsNotePrefix+"3 file importati") {
		t.Errorf("grab = %+v", res.Grab)
	}
	for _, d := range want {
		if _, err := os.Stat(d); err != nil {
			t.Error(err)
		}
	}
	imports, _ := e.st.Imports(ctx, e.req.ID)
	if len(imports) != 3 || imports[0].Season != 1 || imports[0].Episode != 0 || imports[0].GrabID != e.grab.ID {
		t.Errorf("imports = %+v", imports)
	}
	for _, im := range imports {
		if got := ImportedEpisodes(im); got != nil {
			t.Errorf("%s: episodes %v, want none (not verified)", im.Dest, got)
		}
	}
	if got := e.events(t); !strings.HasSuffix(got, EventFailedAsIs) {
		t.Errorf("events = %s", got)
	}
	e.untouched(t)
	// Not a failed import any more.
	if _, err := e.svc.PlanFailed(ctx, e.req.ID, e.grab.ID, FailedAsIs); !errors.Is(err, ErrNotFailed) {
		t.Errorf("plan again: %v", err)
	}
}

// A delete of the request after «Importa così com'è» takes those files away
// (the season is the only one: its delete is the request's).
func TestFailedAsIsThenDeleteSeason(t *testing.T) {
	t.Parallel()
	e, tv := failedPack(t)
	ctx := context.Background()
	plan, err := e.svc.PlanFailed(ctx, e.req.ID, e.grab.ID, FailedAsIs)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.DoFailed(ctx, plan); err != nil {
		t.Fatal(err)
	}
	d := &Deleter{Store: e.st, Torrents: e.svc.Torrents, SavePath: e.svc.SavePath, TVDir: tv, Log: e.svc.Log}
	dp, err := d.Plan(ctx, e.req.ID, DeleteAll)
	if err != nil {
		t.Fatal(err)
	}
	if len(dp.Library) != 3 || slices.ContainsFunc(dp.Library, func(l LibraryPlan) bool { return !l.Remove }) {
		t.Fatalf("library of the plan = %+v, want the 3 files removed", dp.Library)
	}
	if _, err := d.Execute(ctx, dp); err != nil {
		t.Fatal(err)
	}
	left := 0
	filepath.WalkDir(tv, func(p string, de os.DirEntry, err error) error {
		if err == nil && !de.IsDir() {
			left++
		}
		return nil
	})
	if left != 0 {
		t.Errorf("%d files left in the library, want none", left)
	}
}

func TestFailedRetry(t *testing.T) {
	t.Parallel()
	e := newPackEnv(t)
	im, _ := withLibrary(t, e, map[string]int{
		"Serie/Serie.Finta.S01E01.mkv": 100,
		"Serie/Serie.Finta.S01E02.mkv": 100,
	})
	dest := filepath.Join(im.TVDir, "Serie Finta (2026) [tmdbid-300]", "Season 01", "Serie Finta (2026) - S01E01.mkv")
	os.MkdirAll(filepath.Dir(dest), 0o755)
	os.WriteFile(dest, []byte("someone else's"), 0o644)
	if g := e.check(t).Checks[0].Grab; g.State != store.GrabImportFailed {
		t.Fatalf("setup: grab = %+v", g)
	}
	ctx := context.Background()
	plan, err := e.svc.PlanFailed(ctx, e.req.ID, e.grab.ID, FailedRetry)
	if err != nil || !strings.Contains(plan.Problem, "c'è già un altro file") {
		t.Fatalf("plan with the file in the way: %+v, %v", plan, err)
	}
	// The file goes away: the plan shown is not the one of now.
	os.Remove(dest)
	if _, err := e.svc.DoFailed(ctx, plan); !errors.Is(err, ErrFailedChanged) {
		t.Fatalf("confirm of a changed plan: %v", err)
	}
	if g := e.packGrab(t); g.State != store.GrabImportFailed {
		t.Fatalf("changed plan did something: %+v", g)
	}
	plan, err = e.svc.PlanFailed(ctx, e.req.ID, e.grab.ID, FailedRetry)
	if err != nil || plan.Problem != "" || len(plan.Files) != 2 {
		t.Fatalf("plan = %+v, %v", plan, err)
	}
	res, err := e.svc.DoFailed(ctx, plan)
	if err != nil || res.Grab.State != store.GrabCompleted {
		t.Fatalf("retry: %+v, %v", res, err)
	}
	// The pack has two of the three episodes: the third is searched again.
	if g := e.check(t).Checks[0].Grab; g.State != store.GrabPartial {
		t.Errorf("after the retry: %+v", g)
	}
	if _, err := os.Stat(dest); err != nil {
		t.Error(err)
	}
}

func TestFailedDiscard(t *testing.T) {
	t.Parallel()
	e, _ := failedPack(t)
	ctx := context.Background()
	plan, err := e.svc.PlanFailed(ctx, e.req.ID, e.grab.ID, FailedDiscard)
	if err != nil {
		t.Fatal(err)
	}
	if plan.Torrent != CancelTorrentRemove || !plan.DeleteFiles {
		t.Fatalf("plan = %+v, want the torrent removed with its files", plan)
	}
	e.untouched(t)
	res, err := e.svc.DoFailed(ctx, plan)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{e.grab.InfoHash + " true"}; !slices.Equal(e.qbt.deletes, want) {
		t.Errorf("deletes = %v, want %v", e.qbt.deletes, want)
	}
	if res.Grab.State != store.GrabReplaced || !strings.HasPrefix(res.Grab.Note, failedDiscardReason) {
		t.Errorf("grab = %+v", res.Grab)
	}
	discarded, _ := e.st.Discarded(ctx, e.req.ID)
	if !discarded[e.grab.ReleaseID] {
		t.Errorf("discarded = %v, want the release", discarded)
	}
	// The season is to search again: no pack holds it, its aired episodes
	// are requested.
	if st := e.seasonItem(t); st != store.StatePartial {
		t.Errorf("season item = %s, want partial", st)
	}
	items, _ := e.st.Items(ctx, e.req.ID)
	requested := 0
	for _, it := range items {
		if it.Season == 1 && it.Episode > 0 && it.State == store.StateRequested {
			requested++
		}
	}
	if requested != 3 {
		t.Errorf("items = %+v, want the 3 episodes requested", items)
	}
	if got := e.events(t); !strings.HasSuffix(got, EventFailedDiscarded) {
		t.Errorf("events = %s", got)
	}
}

// A failed import with files in the library already is not discarded from
// here: those files would stay with no grab.
func TestFailedDiscardRefusedWithFilesInTheLibrary(t *testing.T) {
	t.Parallel()
	e, _ := failedPack(t)
	ctx := context.Background()
	if err := e.st.AddImport(ctx, store.Import{RequestID: e.req.ID, GrabID: e.grab.ID, Season: 1, Episode: 1, Source: "/x", Dest: "/y", Method: "hardlink"}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.PlanFailed(ctx, e.req.ID, e.grab.ID, FailedDiscard); !errors.Is(err, ErrFailedInLibrary) {
		t.Errorf("err = %v", err)
	}
}

// With the engine, a complete torrent below the minimum ratio stays to seed
// to it (seedDecision), its files with it.
func TestFailedDiscardBelowTheMinimumSeeds(t *testing.T) {
	t.Parallel()
	e, _ := failedPack(t)
	s := &seedingTorrents{torrents: map[string]download.Torrent{}, minimum: 1}
	s.torrents[e.grab.InfoHash] = download.Torrent{Hash: e.grab.InfoHash, Name: "DuckTales", Progress: 1, Ratio: 0.4, SavePath: savePath, ContentPath: savePath + "/DuckTales"}
	e.svc.Torrents, e.svc.SavePath = engineFake{s}, savePath
	ctx := context.Background()
	plan, err := e.svc.PlanFailed(ctx, e.req.ID, e.grab.ID, FailedDiscard)
	if err != nil {
		t.Fatal(err)
	}
	if plan.Torrent != CancelTorrentRetire {
		t.Fatalf("plan = %+v, want the torrent to seed to the minimum", plan)
	}
	if _, err := e.svc.DoFailed(ctx, plan); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(s.retired, []string{e.grab.InfoHash}) || len(s.deleted) != 0 {
		t.Errorf("retired %v, deleted %v", s.retired, s.deleted)
	}
}

// A movie has no «Importa così com'è».
func TestFailedAsIsNotForAMovie(t *testing.T) {
	t.Parallel()
	e := newMonitorEnv(t)
	withLibrary(t, e, map[string]int{"Rosa/nothing.nfo": 1})
	if g := e.check(t).Checks[0].Grab; g.State != store.GrabImportFailed {
		t.Fatalf("setup: grab = %+v", g)
	}
	if _, err := e.svc.PlanFailed(context.Background(), e.req.ID, e.grab.ID, FailedAsIs); !errors.Is(err, ErrFailedAction) {
		t.Errorf("err = %v", err)
	}
	if got := FailedActions("movie"); !slices.Equal(got, []FailedAction{FailedRetry, FailedDiscard}) {
		t.Errorf("actions of a movie = %v", got)
	}
}

// engineFake makes the engine fake of the delete tests a downloader of the
// service.
type engineFake struct{ *seedingTorrents }

func (engineFake) Add(context.Context, download.AddOptions) error { return errors.New("no add") }

func (s engineFake) List(context.Context) ([]download.Torrent, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []download.Torrent
	for _, t := range s.torrents {
		out = append(out, t)
	}
	return out, nil
}

func (engineFake) Files(context.Context, string) ([]download.File, error) { return nil, nil }
