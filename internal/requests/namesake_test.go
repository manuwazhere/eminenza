package requests

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/tmdb"
)

// namesakeTMDB is fakeTMDB that also finds shows by title: the show of the
// requests and its namesake of another year (message 420, K3).
type namesakeTMDB struct {
	*fakeTMDB
	other     tmdb.Show
	searchErr error
	searches  []string
	locked    func() bool // reports whether the lock of the request is held
	lockedAt  []string    // the calls made with the lock held
}

func (f *namesakeTMDB) SearchShows(_ context.Context, q string, _ tmdb.SearchOptions) ([]tmdb.SearchResult, error) {
	f.searches = append(f.searches, q)
	if f.locked != nil && f.locked() {
		f.lockedAt = append(f.lockedAt, "search "+q)
	}
	if f.searchErr != nil {
		return nil, f.searchErr
	}
	sh := f.fakeTMDB.show
	return []tmdb.SearchResult{
		{Kind: tmdb.KindShow, ID: sh.ID, Title: sh.Title, OriginalTitle: sh.OriginalTitle, Year: sh.Year},
		{Kind: tmdb.KindShow, ID: f.other.ID, Title: f.other.Title, OriginalTitle: f.other.OriginalTitle, Year: f.other.Year},
		{Kind: tmdb.KindShow, ID: 71, Title: "DuckTales Remastered", Year: 2013},
	}, nil
}

func (f *namesakeTMDB) Show(ctx context.Context, id int) (tmdb.Show, error) {
	if id == f.other.ID {
		if f.locked != nil && f.locked() {
			f.lockedAt = append(f.lockedAt, fmt.Sprint("show ", id))
		}
		return f.other, nil
	}
	return f.fakeTMDB.Show(ctx, id)
}

// duckEnv is DuckTales (1987, four seasons, the request's show) with its
// namesake of 2017 (three seasons, season 1 of two episodes) on TMDB.
func duckEnv(t *testing.T) (*env, *namesakeTMDB, *bytes.Buffer) {
	t.Helper()
	e := newEnv(t)
	e.tmdb.show.Details = tmdb.Details{ID: 7, Title: "DuckTales - Avventure di paperi", OriginalTitle: "DuckTales", OriginalLanguage: "en", Year: 1987}
	e.tmdb.show.Seasons = []tmdb.SeasonSummary{{Number: 1, EpisodeCount: 3, AirDate: day("1987-09-18")}, {Number: 2, EpisodeCount: 2, AirDate: day("1988-11-26")},
		{Number: 3, EpisodeCount: 2, AirDate: day("1989-09-11")}, {Number: 4, EpisodeCount: 1, AirDate: day("1990-09-10")}}
	e.tmdb.seasons[1] = season(1, 3, "1987-09-18")
	e.tmdb.seasons[2] = season(2, 2, "1988-11-26")
	e.tmdb.seasons[3] = season(3, 2, "1989-09-11")
	e.tmdb.seasons[4] = season(4, 1, "1990-09-10")
	ft := &namesakeTMDB{fakeTMDB: e.tmdb, other: tmdb.Show{Details: tmdb.Details{ID: 70, Title: "DuckTales", OriginalTitle: "DuckTales", Year: 2017},
		Seasons: []tmdb.SeasonSummary{{Number: 0, EpisodeCount: 4}, {Number: 1, EpisodeCount: 2}, {Number: 2, EpisodeCount: 2}, {Number: 3, EpisodeCount: 2}}}}
	var logs bytes.Buffer
	e.svc.TMDB = ft
	e.svc.Log = slog.New(slog.NewTextHandler(&logs, nil))
	return e, ft, &logs
}

// mcNelly is the name of a McNelly episode of the DuckTales of 2017, with
// no year (outcome 413 §4).
func mcNelly(s, ep int) string {
	return fmt.Sprintf("Ducktales S%02dE%02d, [1080p - H264 - Ita Ac3 2.0 Eng Ac3 2.0] WEB-DL by McNelly T7ST", s, ep)
}

// The search of season 1 of the DuckTales of 1987 episode by episode: the
// McNelly episodes E01 and E02, possible for the namesake of 2017, are left
// out with the note; E03, which the namesake does not have, is sent. TMDB
// is read with no lock, once for the run.
func TestNamesakeLeavesOutTheEpisodesItHasToo(t *testing.T) {
	t.Parallel()
	e, ft, logs := duckEnv(t)
	req := e.showRequest(t, 1)
	ft.locked = func() bool {
		unlock, ok := e.st.RequestLocks().TryLock(req.ID)
		if ok {
			unlock()
		}
		return !ok
	}
	e.ix.search = func(q indexer.Query) []indexer.Release {
		if q.Episode == 0 {
			return nil
		}
		return []indexer.Release{rel(mcNelly(q.Season, q.Episode), gibs(1), 20)}
	}
	if _, err := e.svc.Process(context.Background(), req.ID, false); err != nil {
		t.Fatal(err)
	}
	gs := grabsOf(t, e, req.ID)
	if len(gs) != 1 || gs[0].Episode != 3 {
		t.Fatalf("grabs = %+v, want E03 only", gs)
	}
	for ep := 1; ep <= 2; ep++ {
		found := e.remembered(t, req.ID, 1, ep)
		if len(found) != 1 || found[0].Status != store.FoundFiltered || found[0].Reason != "nome senza anno, può essere DuckTales (2017)" {
			t.Errorf("E%02d remembered = %+v", ep, found)
		}
	}
	if len(ft.searches) != 2 || len(ft.lockedAt) > 0 {
		t.Errorf("TMDB searches %q, with the lock held %q", ft.searches, ft.lockedAt)
	}
	if !strings.Contains(logs.String(), "namesakes=\"DuckTales (2017)\"") {
		t.Errorf("log:\n%s", logs)
	}
}

// A pack S01-S04 (its true name in
// internal/search/testdata/namesakes.tsv): the namesake has no season 4,
// so it is kept, and sent for season 1 (K4c).
func TestNamesakeKeepsAPackOfASeasonItLacks(t *testing.T) {
	t.Parallel()
	e, _, _ := duckEnv(t)
	pack := rel("DuckTales Avventure di paperi S01-S04 ITA 1080p WEB-DL x264", gibs(30), 10)
	e.ix.search = func(q indexer.Query) []indexer.Release {
		if q.Episode == 0 {
			return []indexer.Release{pack}
		}
		return []indexer.Release{rel(mcNelly(q.Season, q.Episode), gibs(1), 20)}
	}
	req := e.showRequest(t, 1)
	if _, err := e.svc.ProcessItem(context.Background(), req.ID, 1, 0, false); err != nil {
		t.Fatal(err)
	}
	gs := grabsOf(t, e, req.ID)
	if len(gs) != 1 || gs[0].ReleaseID != pack.ID() || gs[0].Season != 1 || gs[0].Episode != 0 {
		t.Fatalf("grabs = %+v", gs)
	}
}

// TMDB not answering the search of the namesakes: the releases with no
// year are decided as before (the McNelly episodes are sent), and the log
// says so once.
func TestNamesakesUnknownDecideAsBefore(t *testing.T) {
	t.Parallel()
	e, ft, logs := duckEnv(t)
	ft.searchErr = errors.New("tmdb down")
	e.ix.search = func(q indexer.Query) []indexer.Release {
		if q.Episode == 0 {
			return nil
		}
		return []indexer.Release{rel(mcNelly(q.Season, q.Episode), gibs(1), 20)}
	}
	req := e.showRequest(t, 1)
	if _, err := e.svc.Process(context.Background(), req.ID, false); err != nil {
		t.Fatal(err)
	}
	if gs := grabsOf(t, e, req.ID); len(gs) != 3 {
		t.Fatalf("grabs = %+v, want the three episodes", gs)
	}
	if n := strings.Count(logs.String(), "namesakes of the show not read from TMDB"); n != 1 || len(ft.searches) != 1 {
		t.Errorf("%d warnings, %d searches:\n%s", n, len(ft.searches), logs)
	}
}
