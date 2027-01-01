package requests

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/tmdb"
)

// A torrent for a season that a request does not have yet: the season enters
// the request only when the plan is confirmed, with the grab.

// addSeasonEnv is the title environment with a request for the show of it, made
// the way the page makes it: season 1 only.
func addSeasonEnv(t *testing.T) (*adoptEnv, store.Request) {
	t.Helper()
	e := titleEnv(t)
	e.svc.TMDB.(*fakeTMDB).seasons = map[int]tmdb.Season{
		1: {Episodes: []tmdb.Episode{{Number: 1}, {Number: 2}}},
		2: {Episodes: []tmdb.Episode{{Number: 1}, {Number: 2}, {Number: 3}}},
	}
	req, _, err := (&Service{Store: e.st, TMDB: e.svc.TMDB}).Create(context.Background(), tmdb.KindShow, titleShowID, []int{1})
	if err != nil {
		t.Fatal(err)
	}
	return e, req
}

func (e *adoptEnv) seasonsOf(t *testing.T, req store.Request) []int {
	t.Helper()
	items, err := e.st.Items(context.Background(), req.ID)
	if err != nil {
		t.Fatal(err)
	}
	var out []int
	for _, it := range items {
		if it.Episode == 0 {
			out = append(out, it.Season)
		}
	}
	return out
}

func addSeasonRequest(req store.Request, pl *indexer.Payload, season int) AdoptRequest {
	return AdoptRequest{RequestID: req.ID, Payload: pl, AddSeason: season}
}

// The plan adds nothing, however many times it is made or dropped: no season,
// no item to search, no schedule.
func TestPlanOfASeasonToAddChangesNothing(t *testing.T) {
	t.Parallel()
	e, req := addSeasonEnv(t)
	ctx := context.Background()
	itemsBefore, _ := e.st.Items(ctx, req.ID)
	pl := indexer.Payload{Torrent: torrentOf(titleShowS2)}
	for range 2 { // planned again after cancelling
		plan, err := e.svc.PlanAdopt(ctx, addSeasonRequest(req, &pl, 2))
		if err != nil {
			t.Fatal(err)
		}
		if plan.AddSeason != 2 || plan.Request.ID != req.ID || plan.Target == nil || plan.Target.Season != 2 {
			t.Errorf("plan = %+v, want season 2 to add to request %d", plan, req.ID)
		}
	}
	if got := e.seasonsOf(t, req); !slices.Equal(got, []int{1}) {
		t.Errorf("seasons = %v after the plan, want [1]", got)
	}
	if itemsAfter, _ := e.st.Items(ctx, req.ID); !slices.Equal(itemsAfter, itemsBefore) {
		t.Errorf("items = %+v, were %+v", itemsAfter, itemsBefore)
	}
	if sc, _ := e.st.Schedules(ctx, req.ID); len(sc) != 0 {
		t.Errorf("schedules = %+v, want none", sc)
	}
	if sn, _ := e.st.Seasons(ctx, req.ID); len(sn) != 0 {
		t.Errorf("saved seasons = %+v, want none: nothing of season 2 is read into the request", sn)
	}
	e.untouched(t)
}

// Planning refuses what Create refuses: a season the show does not have.
func TestPlanOfASeasonToAddRefusesWhatCreateRefuses(t *testing.T) {
	t.Parallel()
	e, req := addSeasonEnv(t)
	pl := indexer.Payload{Torrent: torrentOf(titleShowS2)}
	if _, err := e.svc.PlanAdopt(context.Background(), addSeasonRequest(req, &pl, 9)); err == nil {
		t.Error("a season the show does not have was accepted")
	}
	if _, err := e.svc.PlanAdopt(context.Background(), addSeasonRequest(req, &pl, 3)); !errors.Is(err, ErrAdoptBadTarget) {
		t.Errorf("a torrent of season 2 for season 3: err = %v, want ErrAdoptBadTarget", err)
	}
	if got := e.seasonsOf(t, req); !slices.Equal(got, []int{1}) {
		t.Errorf("seasons = %v, want [1]", got)
	}
	e.untouched(t)
}

func TestAdoptAddsTheSeasonWithTheGrab(t *testing.T) {
	t.Parallel()
	e, req := addSeasonEnv(t)
	ctx := context.Background()
	e.qbt.addPath = savePath
	pl := indexer.Payload{Torrent: torrentOf(titleShowS2)}
	hash, _ := pl.InfoHash()
	plan, err := e.svc.PlanAdopt(ctx, addSeasonRequest(req, &pl, 2))
	if err != nil {
		t.Fatal(err)
	}
	res, err := e.svc.Adopt(ctx, plan)
	if err != nil {
		t.Fatal(err)
	}
	if got := e.seasonsOf(t, req); !slices.Equal(got, []int{1, 2}) {
		t.Errorf("seasons = %v, want [1 2]", got)
	}
	if it := e.item(t, req, 2, 0); it.State != store.StateSent {
		t.Errorf("season 2 = %+v, want sent", it)
	}
	if it := e.item(t, req, 1, 0); it.State != store.StateRequested {
		t.Errorf("season 1 = %+v, want it as it was", it)
	}
	if res.Grab.RequestID != req.ID || res.Grab.Season != 2 || res.Grab.InfoHash != hash {
		t.Errorf("grab = %+v", res.Grab)
	}
	if !slices.Equal(e.qbt.added, []string{hash}) {
		t.Errorf("added = %v", e.qbt.added)
	}
	// What TMDB said of the season is kept, as when a season is added by Create.
	eps, _ := e.st.Episodes(ctx, req.ID)
	n := 0
	for _, ep := range eps {
		if ep.Season == 2 {
			n++
		}
	}
	if n != 3 {
		t.Errorf("%d episodes saved for season 2, want 3", n)
	}
	if got := requestsOf(t, e.st); len(got) != 3 { // the movie and the show of the environment, and this show
		t.Errorf("%d requests, want no new one", len(got))
	}
}

// A torrent for the episodes of the season added: the count of the season is
// the one of TMDB, read before the lock.
func TestAdoptAddsTheSeasonForEpisodes(t *testing.T) {
	t.Parallel()
	e, req := addSeasonEnv(t)
	ctx := context.Background()
	pl := indexer.Payload{Torrent: torrentOf("Altra.Serie.S02E01-E02.1080p.WEB-DL.ITA.x264-GRP")}
	plan, err := e.svc.PlanAdopt(ctx, addSeasonRequest(req, &pl, 2))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Adopt(ctx, plan); err != nil {
		t.Fatal(err)
	}
	it := e.item(t, req, 2, 0)
	if it.State != store.StatePartial || !strings.Contains(it.Note, "2 di 3") {
		t.Errorf("season 2 = %+v, want partial, 2 of 3", it)
	}
}

// The request has the season already: nothing is added, the plan is the
// plain one and its confirmation the usual.
func TestSeasonAlreadyInTheRequestIsNotAdded(t *testing.T) {
	t.Parallel()
	e, req := addSeasonEnv(t)
	ctx := context.Background()
	pl := indexer.Payload{Torrent: torrentOf("Altra.Serie.S01.1080p.WEB-DL.ITA.x264-GRP")}
	plan, err := e.svc.PlanAdopt(ctx, addSeasonRequest(req, &pl, 1))
	if err != nil {
		t.Fatal(err)
	}
	if plan.AddSeason != 0 {
		t.Errorf("AddSeason = %d, want 0: the season is there", plan.AddSeason)
	}
	itemsBefore, _ := e.st.Items(ctx, req.ID)
	if got := e.seasonsOf(t, req); !slices.Equal(got, []int{1}) {
		t.Fatalf("seasons = %v", got)
	}
	if _, err := e.svc.Adopt(ctx, plan); err != nil {
		t.Fatal(err)
	}
	if got := e.seasonsOf(t, req); !slices.Equal(got, []int{1}) {
		t.Errorf("seasons = %v, want [1]", got)
	}
	if it := e.item(t, req, 1, 0); it.State != store.StateSent || len(itemsBefore) != 1 {
		t.Errorf("season 1 = %+v", it)
	}
}

// What the plan said is no longer true: the request is gone, or someone else
// added the season. Nothing is written, nothing is sent.
func TestAdoptOfASeasonThatChangedMeanwhileIsRefused(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name   string
		change func(t *testing.T, e *adoptEnv, req store.Request)
	}{
		{"request deleted", func(t *testing.T, e *adoptEnv, req store.Request) {
			if err := e.st.DeleteRequest(context.Background(), req.ID); err != nil {
				t.Fatal(err)
			}
		}},
		{"season added by others", func(t *testing.T, e *adoptEnv, req store.Request) {
			if _, _, err := (&Service{Store: e.st, TMDB: e.svc.TMDB}).Create(context.Background(), tmdb.KindShow, titleShowID, []int{2}); err != nil {
				t.Fatal(err)
			}
		}},
	}
	for _, c := range cases {
		for _, when := range []string{"before the confirmation", "while the torrent is sent"} {
			t.Run(c.name+", "+when, func(t *testing.T) {
				e, req := addSeasonEnv(t)
				ctx := context.Background()
				e.qbt.addPath = savePath
				pl := indexer.Payload{Torrent: torrentOf(titleShowS2)}
				hash, _ := pl.InfoHash()
				plan, err := e.svc.PlanAdopt(ctx, addSeasonRequest(req, &pl, 2))
				if err != nil {
					t.Fatal(err)
				}
				if when == "before the confirmation" {
					c.change(t, e, req)
				} else {
					e.qbt.beforeAdd = func() { c.change(t, e, req) }
				}
				if _, err := e.svc.Adopt(ctx, plan); !errors.Is(err, ErrAdoptChanged) {
					t.Fatalf("err = %v, want ErrAdoptChanged", err)
				}
				if c.name == "request deleted" {
					if _, err := e.st.Request(ctx, req.ID); !errors.Is(err, store.ErrNotFound) {
						t.Errorf("the request came back: %v", err)
					}
				} else {
					if gs, _ := e.st.Grabs(ctx, req.ID); len(gs) != 0 {
						t.Errorf("grabs = %+v, want none", gs)
					}
					if it := e.item(t, req, 2, 0); it.State != store.StateRequested {
						t.Errorf("season 2 = %+v, want it as the others made it", it)
					}
				}
				if when == "before the confirmation" {
					e.untouched(t)
				} else if !slices.Equal(e.qbt.deletes, []string{hash + " false"}) {
					t.Errorf("deletes = %v, want the torrent sent taken back", e.qbt.deletes)
				}
			})
		}
	}
}

// The grab cannot be recorded after the torrent was sent: the season is not
// added, and the torrent is taken back.
func TestAdoptOfASeasonFailingAfterTheSendAddsNoSeason(t *testing.T) {
	t.Parallel()
	e, req := addSeasonEnv(t)
	ctx := context.Background()
	e.qbt.addPath = savePath
	pl := indexer.Payload{Torrent: torrentOf(titleShowS2)}
	hash, _ := pl.InfoHash()
	plan, err := e.svc.PlanAdopt(ctx, addSeasonRequest(req, &pl, 2))
	if err != nil {
		t.Fatal(err)
	}
	e.qbt.beforeAdd = func() {
		db, err := sql.Open("sqlite", "file:"+e.st.Path())
		if err != nil {
			t.Error(err)
			return
		}
		defer db.Close()
		if _, err := db.Exec(`CREATE TRIGGER no_grab BEFORE INSERT ON grabs BEGIN SELECT RAISE(ABORT, 'refused by the test'); END`); err != nil {
			t.Error(err)
		}
	}
	if _, err := e.svc.Adopt(ctx, plan); err == nil || !strings.Contains(err.Error(), "refused by the test") {
		t.Fatalf("err = %v, want the grab refused", err)
	}
	if got := e.seasonsOf(t, req); !slices.Equal(got, []int{1}) {
		t.Errorf("seasons = %v, want [1]: the season stayed", got)
	}
	if sn, _ := e.st.Seasons(ctx, req.ID); len(sn) != 0 {
		t.Errorf("saved seasons = %+v, want none", sn)
	}
	if !slices.Equal(e.qbt.deletes, []string{hash + " false"}) {
		t.Errorf("deletes = %v, want the torrent sent taken back", e.qbt.deletes)
	}
}

// No call to TMDB is made while the lock of the request is held.
type requestLockProbeTMDB struct {
	*fakeTMDB
	svc  *Service
	id   int64
	held []string
	seen []string // every call, held or not
}

func (p *requestLockProbeTMDB) probe(call string) {
	p.seen = append(p.seen, call)
	if unlock, ok := p.svc.Store.RequestLocks().TryLock(p.id); ok {
		unlock()
		return
	}
	p.held = append(p.held, call)
}

func (p *requestLockProbeTMDB) Show(ctx context.Context, id int) (tmdb.Show, error) {
	p.probe("show")
	return p.fakeTMDB.Show(ctx, id)
}

func (p *requestLockProbeTMDB) Season(ctx context.Context, id, n int) (tmdb.Season, error) {
	p.probe("season")
	return p.fakeTMDB.Season(ctx, id, n)
}

func TestAdoptOfASeasonCallsNoTMDBUnderTheLock(t *testing.T) {
	t.Parallel()
	e, req := addSeasonEnv(t)
	probe := &requestLockProbeTMDB{fakeTMDB: e.svc.TMDB.(*fakeTMDB), svc: e.svc, id: req.ID}
	e.svc.TMDB = probe
	pl := indexer.Payload{Torrent: torrentOf("Altra.Serie.S02E01-E02.1080p.WEB-DL.ITA.x264-GRP")}
	plan, err := e.svc.PlanAdopt(context.Background(), addSeasonRequest(req, &pl, 2))
	if err != nil {
		t.Fatal(err)
	}
	probe.held = nil
	if _, err := e.svc.Adopt(context.Background(), plan); err != nil {
		t.Fatal(err)
	}
	if len(probe.held) > 0 {
		t.Errorf("TMDB called under the lock of the request: %v", probe.held)
	}
}

// The season is read from the name (SeasonFromName): a season the request
// lacks is planned as an addition and entered only by the confirmation; the
// plain refusal stays for a caller that does not ask for it.
func TestSeasonOfTheNameIsAddedOnlyByTheConfirmation(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	pl := indexer.Payload{Torrent: torrentOf(titleShowS2)}
	fromName := func(req store.Request) AdoptRequest {
		return AdoptRequest{RequestID: req.ID, Payload: &pl, SeasonFromName: true}
	}
	t.Run("plan and confirmation", func(t *testing.T) {
		e, req := addSeasonEnv(t)
		itemsBefore, _ := e.st.Items(ctx, req.ID)
		for range 2 { // planned again after cancelling
			plan, err := e.svc.PlanAdopt(ctx, fromName(req))
			if err != nil {
				t.Fatal(err)
			}
			if plan.AddSeason != 2 || plan.SeasonFromName || plan.Target == nil || plan.Target.Season != 2 {
				t.Errorf("plan = %+v, want season 2 to add", plan)
			}
		}
		if itemsAfter, _ := e.st.Items(ctx, req.ID); !slices.Equal(itemsAfter, itemsBefore) {
			t.Errorf("items = %+v, were %+v", itemsAfter, itemsBefore)
		}
		plan, _ := e.svc.PlanAdopt(ctx, fromName(req))
		if _, err := e.svc.Adopt(ctx, plan); err != nil {
			t.Fatal(err)
		}
		if got := e.seasonsOf(t, req); !slices.Equal(got, []int{1, 2}) {
			t.Errorf("seasons = %v, want [1 2]", got)
		}
		if gs, _ := e.st.Grabs(ctx, req.ID); len(gs) != 1 || gs[0].Season != 2 {
			t.Errorf("grabs = %+v", gs)
		}
	})
	t.Run("changed meanwhile", func(t *testing.T) {
		e, req := addSeasonEnv(t)
		plan, err := e.svc.PlanAdopt(ctx, fromName(req))
		if err != nil {
			t.Fatal(err)
		}
		if err := e.st.SetItem(ctx, req.ID, 2, 0, store.StateRequested, ""); err != nil {
			t.Fatal(err)
		}
		if _, err := e.svc.Adopt(ctx, plan); !errors.Is(err, ErrAdoptChanged) {
			t.Errorf("err = %v, want ErrAdoptChanged", err)
		}
		if gs, _ := e.st.Grabs(ctx, req.ID); len(gs) != 0 {
			t.Errorf("grabs = %+v, want none", gs)
		}
	})
	t.Run("not asked", func(t *testing.T) {
		e, req := addSeasonEnv(t)
		if _, err := e.svc.PlanAdopt(ctx, AdoptRequest{RequestID: req.ID, Payload: &pl}); !errors.Is(err, ErrAdoptBadTarget) {
			t.Errorf("err = %v, want ErrAdoptBadTarget", err)
		}
	})
	t.Run("season the show lacks", func(t *testing.T) {
		e, req := addSeasonEnv(t)
		bad := indexer.Payload{Torrent: torrentOf("Altra.Serie.S09.1080p.WEB-DL.ITA.x264-GRP")}
		_, err := e.svc.PlanAdopt(ctx, AdoptRequest{RequestID: req.ID, Payload: &bad, SeasonFromName: true})
		if err == nil {
			t.Error("a season the show does not have was accepted")
		} else if !IsUserError(err) || !strings.Contains(err.Error(), "non ha la stagione 9") {
			t.Errorf("err = %v, want a message in Italian that the page shows", err)
		}
		if got := e.seasonsOf(t, req); !slices.Equal(got, []int{1}) {
			t.Errorf("seasons = %v, want [1]", got)
		}
	})
}

// The same for a request that has the season already (nothing to add): the
// episodes of its season are counted before the lock, when none are saved.
func TestAdoptOfEpisodesOfASeasonThatIsThereCallsNoTMDBUnderTheLock(t *testing.T) {
	t.Parallel()
	e, req := addSeasonEnv(t)
	ctx := context.Background()
	// Nothing saved of the season: the count has to come from TMDB.
	if err := e.st.ReplaceSeason(ctx, req.ID, 1, time.Time{}, nil, time.Now()); err != nil {
		t.Fatal(err)
	}
	probe := &requestLockProbeTMDB{fakeTMDB: e.svc.TMDB.(*fakeTMDB), svc: e.svc, id: req.ID}
	e.svc.TMDB = probe
	pl := indexer.Payload{Torrent: torrentOf("Altra.Serie.S01E01.1080p.WEB-DL.ITA.x264-GRP")}
	plan, err := e.svc.PlanAdopt(ctx, AdoptRequest{RequestID: req.ID, Payload: &pl})
	if err != nil {
		t.Fatal(err)
	}
	probe.held, probe.seen = nil, nil
	if _, err := e.svc.Adopt(ctx, plan); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(probe.seen, "season") {
		t.Fatalf("TMDB calls = %v: the count of the season was not read at all, the test proves nothing", probe.seen)
	}
	if len(probe.held) > 0 {
		t.Errorf("TMDB called under the lock of the request: %v", probe.held)
	}
}
