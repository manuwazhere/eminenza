package requests

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/store"
)

// sharedPackEnv is the series of seriesEnv with a request of season 1 only
// whose grab is the pack of both seasons (season 2 deleted, its torrent kept
// for season 1), and season 2 asked for again.
func sharedPackEnv(t *testing.T, inClient bool) (*env, store.Request, store.Grab) {
	t.Helper()
	ctx := context.Background()
	e, both, _ := seriesEnv(t)
	req := e.showRequest(t, 1)
	g, err := e.st.AddGrab(ctx, store.Grab{RequestID: req.ID, Season: 1, ReleaseID: both.ID(), InfoHash: strings.Repeat("d", 40),
		Title: both.Title, Indexer: both.Indexer, Size: both.Size, Method: "torrent", State: store.GrabDownloading})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.st.SetItem(ctx, req.ID, 1, 0, store.StateSent, "pacchetto serie S01-S02"); err != nil {
		t.Fatal(err)
	}
	if inClient {
		e.qbt.existing = []download.Torrent{{Hash: g.InfoHash, Name: both.Title}}
	}
	if err := e.st.Tx(ctx, func(tx *store.Store) error { return tx.AddItems(ctx, req.ID, []store.Item{{Season: 2}}) }); err != nil {
		t.Fatal(err)
	}
	return e, req, g
}

// Season 2 asked for again, its pack still in the downloader for season 1:
// a grab of the same torrent at once, nothing sent and no search (G2-7).
func TestSeasonAskedAgainTakesThePackStillThere(t *testing.T) {
	t.Parallel()
	e, req, g := sharedPackEnv(t, true)
	if _, err := e.svc.Process(context.Background(), req.ID, false); err != nil {
		t.Fatal(err)
	}
	if len(e.qbt.added) != 0 {
		t.Errorf("added %d torrents, want none", len(e.qbt.added))
	}
	for _, q := range e.ix.queries {
		if q.Season == 2 {
			t.Errorf("season 2 searched: %+v", e.ix.queries)
		}
	}
	gs := grabsOf(t, e, req.ID)
	if len(gs) != 2 {
		t.Fatalf("grabs = %+v", gs)
	}
	g2 := gs[1]
	if g2.Season != 2 || g2.Episode != 0 || g2.InfoHash != g.InfoHash || g2.ReleaseID != g.ReleaseID || g2.Method != "existing" || g2.State != store.GrabDownloading {
		t.Errorf("grab of season 2 = %+v", g2)
	}
	if it := e.item(t, req.ID, 2, 0); it.State != store.StateSent || it.Note != "pacchetto serie S01-S02, già fra i download" {
		t.Errorf("season 2 = %+v", it)
	}
}

// The torrent of the pack went meanwhile: season 2 is searched as always.
func TestSeasonAskedAgainSearchedWhenThePackIsGone(t *testing.T) {
	t.Parallel()
	e, req, g := sharedPackEnv(t, false)
	if _, err := e.svc.Process(context.Background(), req.ID, false); err != nil {
		t.Fatal(err)
	}
	searched := false
	for _, q := range e.ix.queries {
		searched = searched || q.Season == 2
	}
	if !searched {
		t.Errorf("season 2 not searched: %+v", e.ix.queries)
	}
	for _, gr := range grabsOf(t, e, req.ID) {
		if gr.Season == 2 && gr.InfoHash == g.InfoHash {
			t.Errorf("season 2 linked to a pack no longer there: %+v", gr)
		}
	}
}

// DuckTales in absolute numbering: season 1 imported from the map, season 2
// deleted and asked for again; its grab comes from the torrent still there
// and the import takes its 10 files from the map, with no new matching.
func TestSeasonAskedAgainImportsFromTheMap(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e, ft, tv := newDuckMatchEnv(t, nil)
	g1 := e.check(t).Checks[0].Grab
	// The pack has seasons 2-4 too: the round leaves the choice to the
	// person (K4a), who imports season 1 only.
	e.svc.MatchPending(ctx)
	plan, err := e.svc.PlanFailed(ctx, e.req.ID, g1.ID, FailedMatch)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.DoFailed(ctx, plan); err != nil {
		t.Fatal(err)
	}
	if g := e.check(t).Checks[0].Grab; g.State != store.GrabImported {
		t.Fatalf("grab of season 1 = %+v", g)
	}
	if err := e.st.Tx(ctx, func(tx *store.Store) error { return tx.AddItems(ctx, e.req.ID, []store.Item{{Season: 2}}) }); err != nil {
		t.Fatal(err)
	}
	var eps []store.Episode
	for _, ep := range ft.seasons[2].Episodes {
		eps = append(eps, store.Episode{Season: 2, Episode: ep.Number, AirDate: e.now.AddDate(-38, 0, ep.Number)})
	}
	if err := e.st.ReplaceSeason(ctx, e.req.ID, 2, eps[0].AirDate, eps, e.now); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Process(ctx, e.req.ID, false); err != nil {
		t.Fatal(err)
	}
	if len(e.ix.queries) != 0 {
		t.Errorf("searched: %+v", e.ix.queries)
	}
	e.check(t)
	var g2 *store.Grab
	for _, g := range e.grabs(t) {
		if g.Season == 2 {
			g2 = &g
		}
	}
	if g2 == nil || g2.Method != "existing" || g2.State != store.GrabImported || !strings.Contains(g2.Note, "10 file importati") {
		t.Fatalf("grab of season 2 = %+v", g2)
	}
	if _, err := os.Stat(filepath.Join(tv, "Serie Finta (2026) [tmdbid-300]", "Season 02", "Serie Finta (2026) - S02E10.mp4")); err != nil {
		t.Error(err)
	}
	evs, err := e.st.Events(ctx, e.req.ID)
	if err != nil {
		t.Fatal(err)
	}
	matched := 0
	for _, ev := range evs {
		if ev.Kind == EventAbsoluteMatched {
			matched++
		}
	}
	if matched != 1 {
		t.Errorf("%d matchings, want the first one only", matched)
	}
}
