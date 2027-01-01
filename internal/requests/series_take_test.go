package requests

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/tmdb"
)

// duckSeriesEnv is the request of DuckTales for season 1 only, with the
// pack S01-S04 in absolute numbering as its failed import:
// the TMDB summary of the show has the episodes of every
// season, as the real one.
func duckSeriesEnv(t *testing.T) (*monitorEnv, *groupsTMDB, string, store.Grab) {
	t.Helper()
	e, ft, tv := newDuckMatchEnv(t, nil)
	for i, sn := range ft.show.Seasons {
		ft.show.Seasons[i].EpisodeCount = len(ft.seasons[sn.Number].Episodes)
	}
	g := e.check(t).Checks[0].Grab
	if g.State != store.GrabImportFailed {
		t.Fatalf("grab = %+v", g)
	}
	return e, ft, tv, g
}

// «Prendi la serie completa» on the failed import of the pack: seasons 2-4
// are added and sent with the pack, each with its grab on the same torrent,
// nothing is downloaded again, and after one matching every season imports
// its own files.
func TestSeriesTakenFromAFailedImport(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e, _, tv, g := duckSeriesEnv(t)
	ch, err := e.svc.ChoicesFailed(ctx, e.req.ID, g.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(ch.Choices, func(c FailedChoice) bool { return c.Action == FailedSeries && c.Unavailable == "" }) {
		t.Fatalf("choices = %+v", ch.Choices)
	}
	plan, err := e.svc.PlanFailed(ctx, e.req.ID, g.ID, FailedSeries)
	if err != nil {
		t.Fatal(err)
	}
	sp := plan.Series
	if plan.Problem != "" || sp == nil || !sp.Absolute || sp.Base == nil || sp.Base.ID != g.ID || sp.Payload != nil || sp.Range() != "S01-S04" {
		t.Fatalf("plan = %+v, series %+v", plan, sp)
	}
	want := []SeriesSeason{{Number: 1, Episodes: 66, Linked: true}, {Number: 2, Episodes: 10, Add: true}, {Number: 3, Episodes: 18, Add: true}, {Number: 4, Episodes: 7, Add: true}}
	if !slices.Equal(sp.Seasons, want) {
		t.Fatalf("seasons = %+v", sp.Seasons)
	}
	added := len(e.qbt.added)
	res, err := e.svc.DoFailed(ctx, plan)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Lines) == 0 || len(e.qbt.added) != added {
		t.Errorf("result %q, %d torrents added", res.Lines, len(e.qbt.added)-added)
	}
	gs := e.grabs(t)
	if len(gs) != 4 {
		t.Fatalf("grabs = %+v", gs)
	}
	for _, x := range gs {
		if x.InfoHash != g.InfoHash || x.ReleaseID != g.ReleaseID || x.Episode != 0 {
			t.Errorf("grab = %+v", x)
		}
		switch {
		case x.ID == g.ID && (x.State != store.GrabCompleted || x.Note != "import da riprovare"):
			t.Errorf("the failed import = %+v, want back in the queue", x)
		case x.ID != g.ID && x.State != store.GrabDownloading:
			t.Errorf("grab of season %d = %+v", x.Season, x)
		}
	}
	for n := 2; n <= 4; n++ {
		it, err := itemOf(e.st, e.req.ID, n, 0)
		if err != nil || it.State != store.StateSent || it.Note != "pacchetto serie S01-S04" {
			t.Errorf("season %d = %+v, %v", n, it, err)
		}
	}
	// The monitor: every season waits for the one matching, then imports.
	e.check(t)
	e.svc.MatchPending(ctx)
	if rows, how := e.duckMap(t); how != store.MapAuto || len(rows) != 100 {
		t.Fatalf("map: how %q, %d rows", how, len(rows))
	}
	e.check(t)
	files := map[int]string{1: "65 file importati", 2: "10 file importati", 3: "18 file importati", 4: "7 file importati"}
	for _, x := range e.grabs(t) {
		if x.State != store.GrabImported || !strings.Contains(x.Note, files[x.Season]) {
			t.Errorf("grab of season %d = %+v", x.Season, x)
		}
	}
	if _, err := os.Stat(filepath.Join(tv, "Serie Finta (2026) [tmdbid-300]", "Season 04", "Serie Finta (2026) - S04E07.mp4")); err != nil {
		t.Error(err)
	}
	evs, err := e.st.Events(ctx, e.req.ID)
	if err != nil {
		t.Fatal(err)
	}
	count := map[string]int{}
	for _, ev := range evs {
		count[ev.Kind]++
	}
	if count[EventCompleted] != 1 || count[EventAbsoluteMatched] != 1 || count[EventSeriesTaken] != 1 {
		t.Errorf("events = %v", count)
	}
}

// A season covered by another download between the plan and the
// confirmation: nothing is done, no season added, no grab.
func TestSeriesTakenPlanChanged(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e, _, _, g := duckSeriesEnv(t)
	if err := e.st.Tx(ctx, func(tx *store.Store) error {
		return tx.AddItems(ctx, e.req.ID, []store.Item{{Season: 3}})
	}); err != nil {
		t.Fatal(err)
	}
	plan, err := e.svc.PlanFailed(ctx, e.req.ID, g.ID, FailedSeries)
	if err != nil || plan.Problem != "" {
		t.Fatalf("plan = %+v, %v", plan, err)
	}
	other := store.Grab{RequestID: e.req.ID, Season: 3, ReleaseID: "altra", InfoHash: strings.Repeat("c", 40), Title: "DuckTales S03 ITA", Method: "torrent", State: store.GrabDownloading}
	if _, err := e.st.AddGrab(ctx, other); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.DoFailed(ctx, plan); !errors.Is(err, ErrFailedChanged) {
		t.Fatalf("confirm = %v, want ErrFailedChanged", err)
	}
	if gs := e.grabs(t); len(gs) != 2 || gs[0].State != store.GrabImportFailed {
		t.Errorf("grabs = %+v", gs)
	}
	for _, n := range []int{2, 4} {
		if _, err := itemOf(e.st, e.req.ID, n, 0); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("season %d added: %v", n, err)
		}
	}
	// Made again, the plan replaces the other download of season 3 (G2-6c;
	// before, it could not be taken).
	plan, err = e.svc.PlanFailed(ctx, e.req.ID, g.ID, FailedSeries)
	if err != nil {
		t.Fatal(err)
	}
	if sp := plan.Series; plan.Problem != "" || sp == nil || len(sp.Replaces) != 1 || sp.Replaces[0].Grab.Title != "DuckTales S03 ITA" {
		t.Errorf("plan made again = %+v", plan)
	}
}

// seasonsBlocked is the TMDB of DuckTales whose seasons are held until
// block says go, after saying so on entered.
type seasonsBlocked struct {
	*groupsTMDB
	entered, block chan struct{}
}

func (f *seasonsBlocked) Season(ctx context.Context, id, n int) (tmdb.Season, error) {
	f.entered <- struct{}{}
	select {
	case <-f.block:
	case <-ctx.Done():
		return tmdb.Season{}, ctx.Err()
	}
	return f.groupsTMDB.Season(ctx, id, n)
}

// The plan and its confirmation read the seasons to add from TMDB with the
// lock of the request free.
func TestSeriesTakenReadsTMDBWithoutTheLock(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e, ft, _, g := duckSeriesEnv(t)
	sb := &seasonsBlocked{groupsTMDB: ft, entered: make(chan struct{}), block: make(chan struct{})}
	e.svc.TMDB = sb
	run := func(name string, f func() error) {
		t.Helper()
		done := make(chan error, 1)
		go func() { done <- f() }()
		for reads := 0; ; reads++ {
			select {
			case err := <-done:
				if err != nil {
					t.Fatalf("%s: %v", name, err)
				}
				if reads == 0 {
					t.Errorf("%s: TMDB not read", name)
				}
				return
			case <-sb.entered:
			case <-time.After(10 * time.Second):
				t.Fatalf("%s: stuck", name)
			}
			unlock, ok := e.st.RequestLocks().TryLock(e.req.ID)
			if !ok {
				t.Errorf("%s: the lock of the request is held while TMDB is read", name)
			} else {
				unlock()
			}
			sb.block <- struct{}{}
		}
	}
	var plan FailedPlan
	run("plan", func() (err error) { plan, err = e.svc.PlanFailed(ctx, e.req.ID, g.ID, FailedSeries); return err })
	run("confirm", func() error { _, err := e.svc.DoFailed(ctx, plan); return err })
	if gs := e.grabs(t); len(gs) != 4 {
		t.Errorf("grabs = %+v", gs)
	}
}

// From the list of the releases: a request of season 1 whose search (a dry
// run: since K4c the round sends such a pack for season 1) found only the
// pack of both seasons, kept for season 1 only. The plan fetches the
// torrent and adds season 2; the confirmation sends the torrent once, with
// a grab for each season.
func TestSeriesTakenFromTheList(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e, both, _ := seriesEnv(t)
	e.ix.search = func(q indexer.Query) []indexer.Release { return []indexer.Release{both} }
	req := e.showRequest(t, 1)
	if _, err := e.svc.Process(ctx, req.ID, true); err != nil {
		t.Fatal(err)
	}
	f := e.remembered(t, req.ID, 1, 0)
	if len(f) != 1 || f[0].Status != store.FoundAccepted || f[0].Note != "pacchetto con le stagioni 1 e 2: si usa solo per la 1, l'unica richiesta" {
		t.Fatalf("found = %+v", f)
	}
	sr := SeriesRequest{RequestID: req.ID, Season: 1, ReleaseID: both.ID()}
	plan, err := e.svc.PlanSeries(ctx, sr)
	if err != nil {
		t.Fatal(err)
	}
	want := []SeriesSeason{{Number: 1, Episodes: 3}, {Number: 2, Episodes: 2, Add: true}}
	if plan.Problem != "" || plan.Payload == nil || plan.Base != nil || plan.Refused != "" || !slices.Equal(plan.Seasons, want) {
		t.Fatalf("plan = %+v", plan)
	}
	// The downloader refuses it: nothing stays.
	e.qbt.addErr = errors.New("qbittorrent down")
	if _, err := e.svc.TakeSeries(ctx, plan); err == nil {
		t.Fatal("taken with the downloader down")
	}
	if gs := grabsOf(t, e, req.ID); len(gs) != 0 {
		t.Errorf("grabs = %+v", gs)
	}
	if _, err := itemOf(e.st, req.ID, 2, 0); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("season 2 added: %v", err)
	}
	e.qbt.addErr = nil
	added := len(e.qbt.added)
	if _, err := e.svc.TakeSeries(ctx, plan); err != nil {
		t.Fatal(err)
	}
	if len(e.qbt.added) != added+1 {
		t.Errorf("%d torrents added, want 1", len(e.qbt.added)-added)
	}
	gs := grabsOf(t, e, req.ID)
	if len(gs) != 2 {
		t.Fatalf("grabs = %+v", gs)
	}
	for i, g := range gs {
		if g.Season != i+1 || g.ReleaseID != both.ID() || g.InfoHash != gs[0].InfoHash || g.State != store.GrabDownloading || g.Method != MethodManual {
			t.Errorf("grab %d = %+v", i, g)
		}
	}
	for n := 1; n <= 2; n++ {
		if it := e.item(t, req.ID, n, 0); it.State != store.StateSent || it.Note != "pacchetto serie S01-S02" {
			t.Errorf("season %d = %+v", n, it)
		}
	}
	// The same plan again: it changed (the seasons have the torrent now).
	if _, err := e.svc.TakeSeries(ctx, plan); !errors.Is(err, ErrSeriesChanged) {
		t.Errorf("second confirmation = %v, want ErrSeriesChanged", err)
	}
}

// itemOf reads the item (season, episode) of a request, store.ErrNotFound
// when the request does not have it.
func itemOf(st *store.Store, requestID int64, season, episode int) (store.Item, error) {
	items, err := st.Items(context.Background(), requestID)
	if err != nil {
		return store.Item{}, err
	}
	for _, it := range items {
		if it.Season == season && it.Episode == episode {
			return it, nil
		}
	}
	return store.Item{}, store.ErrNotFound
}
