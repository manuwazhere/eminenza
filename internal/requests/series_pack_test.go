package requests

import (
	"context"
	"testing"

	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/tmdb"
)

// seriesEnv is a show of two seasons over (3 and 2 episodes) whose pack
// search finds a pack of both and a pack of season 1.
func seriesEnv(t *testing.T) (*env, indexer.Release, indexer.Release) {
	t.Helper()
	e := newEnv(t)
	e.tmdb.show.Seasons = []tmdb.SeasonSummary{{Number: 0}, {Number: 1, EpisodeCount: 3}, {Number: 2, EpisodeCount: 2}}
	e.tmdb.seasons[1] = season(1, 3, "2025-01-01")
	e.tmdb.seasons[2] = season(2, 2, "2025-03-01")
	both := rel("Fake.Show.S01-S02.ITA.1080p.WEB-DL.x264-ALL", gibs(12), 10)
	one := rel("Fake.Show.S01.ITA.1080p.WEB-DL.x264-ONE", gibs(8), 1)
	e.ix.search = func(q indexer.Query) []indexer.Release {
		if q.Episode == 0 {
			return []indexer.Release{both, one}
		}
		return nil
	}
	return e, both, one
}

// A request of the whole series takes the pack of both seasons (deviation
// 13): one torrent, a grab for each season, both seasons sent with the
// note of the pack, and season 2 not searched.
func TestSeriesPackSentForAWholeRequest(t *testing.T) {
	t.Parallel()
	e, both, _ := seriesEnv(t)
	req := e.showRequest(t, 1, 2)
	if _, err := e.svc.Process(context.Background(), req.ID, false); err != nil {
		t.Fatal(err)
	}
	if len(e.qbt.added) != 1 {
		t.Fatalf("added %d torrents, want the pack once", len(e.qbt.added))
	}
	gs := grabsOf(t, e, req.ID)
	if len(gs) != 2 {
		t.Fatalf("grabs = %+v", gs)
	}
	for i, g := range gs {
		if g.Season != i+1 || g.Episode != 0 || g.ReleaseID != both.ID() || g.InfoHash != gs[0].InfoHash || g.State != store.GrabDownloading {
			t.Errorf("grab %d = %+v", i, g)
		}
	}
	for n := 1; n <= 2; n++ {
		if it := e.item(t, req.ID, n, 0); it.State != store.StateSent || it.Note != "pacchetto serie S01-S02" {
			t.Errorf("season %d = %+v", n, it)
		}
	}
	for _, q := range e.ix.queries {
		if q.Season == 2 {
			t.Errorf("season 2 searched: %+v", e.ix.queries)
		}
	}
}

// A request of season 1 only: the pack of season 1 goes before the pack of
// both, which is kept for season 1 only (K4c; before, decision (b) of 13
// December left it out with the label of the series).
func TestSeriesPackNotForAPartialRequest(t *testing.T) {
	t.Parallel()
	e, both, one := seriesEnv(t)
	req := e.showRequest(t, 1)
	if _, err := e.svc.Process(context.Background(), req.ID, false); err != nil {
		t.Fatal(err)
	}
	gs := grabsOf(t, e, req.ID)
	if len(gs) != 1 || gs[0].ReleaseID != one.ID() || gs[0].Season != 1 {
		t.Fatalf("grabs = %+v", gs)
	}
	found := e.remembered(t, req.ID, 1, 0)
	for _, f := range found {
		if f.ReleaseID == both.ID() && (f.Status != store.FoundAccepted || f.Note != "pacchetto con le stagioni 1 e 2: si usa solo per la 1, l'unica richiesta") {
			t.Errorf("pack of both = %+v", f)
		}
	}
}

// A season with something already sent: the pack is not taken
// automatically (decision 5 of message 388).
func TestSeriesPackNotOverASeasonAlreadyCovered(t *testing.T) {
	t.Parallel()
	e, _, one := seriesEnv(t)
	req := e.showRequest(t, 1, 2)
	if err := e.st.SetItem(context.Background(), req.ID, 2, 1, store.StateSent, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Process(context.Background(), req.ID, false); err != nil {
		t.Fatal(err)
	}
	gs := grabsOf(t, e, req.ID)
	if len(gs) == 0 || gs[0].ReleaseID != one.ID() {
		t.Fatalf("grabs = %+v", gs)
	}
}
