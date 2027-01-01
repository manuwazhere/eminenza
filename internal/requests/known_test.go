package requests

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/library"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/tmdb"
)

// Message 389, G1-2: an episode TMDB does not have is never marked, and a
// release holding one is left out of an automatic search. Season 1 of the
// show has 4 episodes here; the release of episode 4 holds 4 and 5.
func TestAutomaticSearchLeavesOutEpisodesTMDBDoesNotHave(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.tmdb.seasons[1] = season(1, 4, "2025-01-01")
	e.ix.search = func(q indexer.Query) []indexer.Release {
		if q.Episode == 0 {
			return nil
		}
		if q.Episode == 4 {
			return []indexer.Release{rel("Fake.Show.S01E04E05.ITA.1080p.WEB-DL.x264-GRP", gibs(6), 50)}
		}
		return []indexer.Release{ep(q.Episode, "ITA.1080p.WEB-DL.x264-GRP", gibs(3))}
	}
	req := e.showRequest(t, 1)
	if _, err := e.svc.Process(context.Background(), req.ID, false); err != nil {
		t.Fatal(err)
	}
	if it := e.item(t, req.ID, 1, 4); it.State != store.StateNotFound {
		t.Errorf("episode 4 = %+v, want not found (its only release holds E05)", it)
	}
	items, _ := e.st.Items(context.Background(), req.ID)
	if slices.ContainsFunc(items, func(it store.Item) bool { return it.Season == 1 && it.Episode == 5 }) {
		t.Errorf("items = %+v: episode 5 is not on TMDB", items)
	}
	found, err := e.st.Found(context.Background(), req.ID, 1, 4)
	if err != nil || len(found) != 1 || found[0].Status != store.FoundFiltered || found[0].Reason != "contiene E05, TMDB ne ha 4" {
		t.Errorf("found = %+v, %v", found, err)
	}
}

// onSeason keeps the episodes TMDB has, all of them when it lists none.
func TestOnSeason(t *testing.T) {
	sd := season(3, 18, "1989-09-18")
	if got := onSeason(sd, 11, []int{11, 12, 18, 19, 20}); !slices.Equal(got, []int{11, 11, 12, 18}) {
		t.Errorf("onSeason = %v", got)
	}
	if got := onSeason(tmdb.Season{Number: 3}, 19, []int{20}); !slices.Equal(got, []int{19, 20}) {
		t.Errorf("no episodes known: %v", got)
	}
}

// Accepted anyway by hand, a release with episodes TMDB does not have marks
// only those it has (season 1 of the adopt env has 10 episodes).
func TestChosenByHandMarksOnlyEpisodesTMDBHas(t *testing.T) {
	t.Parallel()
	e := newAdoptEnv(t)
	ctx := context.Background()
	r := rel("Serie.Finta.S01E09-E12.ITA.1080p.WEB-DL.x264-GRP", 4*gib, 10)
	f := store.FoundRelease{ReleaseID: r.ID(), Status: store.FoundFiltered, Reason: "contiene E11-E12, TMDB ne ha 10", Title: r.Title, Indexer: "fake",
		InfoHash: r.InfoHash, DownloadURL: r.DownloadURL, Size: r.Size, Score: 100, Quality: "WEBDL-1080p"}
	if err := e.st.ReplaceFound(ctx, e.show.ID, 1, 9, []store.FoundRelease{f}); err != nil {
		t.Fatal(err)
	}
	e.svc.Indexer = &fakeIndexer{}
	plan, err := e.svc.PlanChoose(ctx, ChooseRequest{RequestID: e.show.ID, Season: 1, Episode: 9, ReleaseID: f.ReleaseID, Override: true})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(plan.Warnings, func(w string) bool { return strings.HasPrefix(w, "TMDB non ha gli episodi 11, 12:") }) {
		t.Errorf("warnings = %v", plan.Warnings)
	}
	if _, err := e.svc.Adopt(ctx, plan); err != nil {
		t.Fatal(err)
	}
	items, _ := e.st.Items(ctx, e.show.ID)
	var sent []int
	for _, it := range items {
		if it.Season == 1 && it.Episode > 0 && it.State == store.StateSent {
			sent = append(sent, it.Episode)
		}
		if it.Season == 1 && it.Episode > 10 {
			t.Errorf("item %+v: not on TMDB", it)
		}
	}
	if !slices.Equal(sent, []int{9, 10}) {
		t.Errorf("sent = %v, want 9 and 10", sent)
	}
}

// The import of that grab takes the files of the episodes TMDB has; the
// others stay in the torrent. With none of its episodes on TMDB it fails,
// never taken for a pack.
func TestImportTakesOnlyEpisodesTMDBHas(t *testing.T) {
	t.Parallel()
	e := newAdoptEnv(t)
	ctx := context.Background()
	root := t.TempDir()
	n, err := library.ParseNaming("", "")
	if err != nil {
		t.Fatal(err)
	}
	e.svc.Library = &library.Importer{MoviesDir: filepath.Join(root, "movies"), TVDir: filepath.Join(root, "series"), Naming: n}
	save := filepath.Join(root, "downloads")
	var files []download.File
	for i := 9; i <= 12; i++ {
		name := "Serie/Serie.Finta.S01E" + []string{"09", "10", "11", "12"}[i-9] + ".mkv"
		p := filepath.Join(save, filepath.FromSlash(name))
		os.MkdirAll(filepath.Dir(p), 0o755)
		os.WriteFile(p, []byte("x"), 0o644)
		files = append(files, download.File{Name: name, Size: 1, Progress: 1, Wanted: true})
	}
	g := store.Grab{RequestID: e.show.ID, Season: 1, Episode: 9, Title: "Serie.Finta.S01E09-E12.ITA.1080p.WEB-DL.x264-GRP"}
	items, err := e.svc.importItems(ctx, e.show, g, save, files, true)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, it := range items {
		got = append(got, filepath.Base(it.Dest))
	}
	slices.Sort(got)
	if !slices.Equal(got, []string{"Serie Finta (2025) - S01E09.mkv", "Serie Finta (2025) - S01E10.mkv"}) {
		t.Errorf("imported %v, want E09 and E10", got)
	}
	g.Episode, g.Title = 11, "Serie.Finta.S01E11-E12.ITA.1080p.WEB-DL.x264-GRP"
	if _, err := e.svc.importItems(ctx, e.show, g, save, files, true); err == nil || !strings.Contains(err.Error(), "nessuna delle puntate della release è su TMDB") {
		t.Errorf("err = %v", err)
	}
}
