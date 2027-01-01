package requests

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/tmdb"
)

// A torrent for a title with no request: nothing is stored until the plan is
// confirmed, and then the request and the grab are made together.

const (
	titleMovieID = 603
	titleShowID  = 8
	titleMovie   = "Matrix.1999.1080p.BluRay.x264.ITA-GRP"
	titleShowS2  = "Altra.Serie.S02.1080p.WEB-DL.ITA.x264-GRP"
)

// titleEnv is the adoption environment with TMDB, and a movie and a show that
// have no request.
func titleEnv(t *testing.T) *adoptEnv {
	t.Helper()
	e := newAdoptEnv(t)
	e.svc.TMDB = &fakeTMDB{
		movie: tmdb.Movie{Details: tmdb.Details{ID: titleMovieID, Title: "Matrix", Year: 1999}, Runtime: 136},
		show: tmdb.Show{Details: tmdb.Details{ID: titleShowID, Title: "Altra Serie", Year: 2024}, NumberOfSeasons: 3,
			Seasons: []tmdb.SeasonSummary{{Number: 0}, {Number: 1}, {Number: 2}, {Number: 3}}},
	}
	return e
}

func requestsOf(t *testing.T, st *store.Store) []store.Request {
	t.Helper()
	rs, err := st.Requests(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return rs
}

func (e *adoptEnv) titlePlan(t *testing.T, tr AdoptTitleRequest) (AdoptPlan, error) {
	t.Helper()
	return e.svc.PlanAdoptForTitle(context.Background(), tr)
}

func movieTitle(pl *indexer.Payload) AdoptTitleRequest {
	return AdoptTitleRequest{Title: TitleRef{Kind: tmdb.KindMovie, TMDBID: titleMovieID}, Payload: pl}
}

func showTitle(pl *indexer.Payload, seasons ...int) AdoptTitleRequest {
	return AdoptTitleRequest{Title: TitleRef{Kind: tmdb.KindShow, TMDBID: titleShowID, Seasons: seasons}, Payload: pl}
}

func TestPlanForATitleStoresNothing(t *testing.T) {
	t.Parallel()
	e := titleEnv(t)
	before := len(requestsOf(t, e.st)) // the movie and the show of the environment
	pl := indexer.Payload{Torrent: torrentOf(titleMovie)}
	plan, err := e.titlePlan(t, movieTitle(&pl))
	if err != nil {
		t.Fatal(err)
	}
	if plan.ForTitle == nil || plan.Request.ID != 0 || plan.Request.Title != "Matrix" || plan.Request.Year != 1999 || plan.Request.Kind != "movie" {
		t.Errorf("plan = %+v, want the request as it would be made (ID 0)", plan)
	}
	if got := len(requestsOf(t, e.st)); got != before {
		t.Errorf("%d requests after the plan, %d before", got, before)
	}
	e.untouched(t)

	sp := indexer.Payload{Torrent: torrentOf(titleShowS2)}
	plan, err = e.titlePlan(t, showTitle(&sp, 2))
	if err != nil {
		t.Fatal(err)
	}
	if plan.Target == nil || plan.Target.Season != 2 || plan.Request.ID != 0 {
		t.Errorf("plan = %+v, want season 2 read from the name", plan)
	}
	if got := len(requestsOf(t, e.st)); got != before {
		t.Errorf("%d requests after the plan of a show, %d before", got, before)
	}
	// Planning again after cancelling (nothing was confirmed) is the same.
	if _, err := e.titlePlan(t, showTitle(&sp, 2)); err != nil {
		t.Fatal(err)
	}
	if got := len(requestsOf(t, e.st)); got != before {
		t.Errorf("%d requests after planning twice", got)
	}
	e.untouched(t)
}

func TestPlanForATitleRefusesWhatCreateRefuses(t *testing.T) {
	t.Parallel()
	e := titleEnv(t)
	pl := indexer.Payload{Torrent: torrentOf(titleShowS2)}
	// A season the show does not have; no season at all; the torrent is for another season.
	if _, err := e.titlePlan(t, showTitle(&pl, 9)); err == nil {
		t.Error("a season the show does not have was accepted")
	}
	if _, err := e.titlePlan(t, showTitle(&pl)); err == nil {
		t.Error("a show with no season was accepted")
	}
	if _, err := e.titlePlan(t, showTitle(&pl, 1)); !errors.Is(err, ErrAdoptBadTarget) {
		t.Errorf("season 2 torrent for a request of season 1: err = %v, want ErrAdoptBadTarget", err)
	}
	// A title that has a request is for the request.
	other := indexer.Payload{Torrent: torrentOf(movieName)}
	if _, err := e.titlePlan(t, AdoptTitleRequest{Title: TitleRef{Kind: tmdb.KindMovie, TMDBID: 192}, Payload: &other}); err == nil || !IsUserError(err) {
		t.Errorf("a title with a request: err = %v, want a user error", err)
	}
	e.untouched(t)
}

func TestAdoptForATitleMakesTheRequestWithTheGrab(t *testing.T) {
	t.Parallel()
	e := titleEnv(t)
	ctx := context.Background()
	pl := indexer.Payload{Torrent: torrentOf(titleMovie)}
	hash, _ := pl.InfoHash()
	plan, err := e.titlePlan(t, movieTitle(&pl))
	if err != nil {
		t.Fatal(err)
	}
	res, err := e.svc.AdoptForTitle(ctx, plan)
	if err != nil {
		t.Fatal(err)
	}
	req, err := e.st.RequestByTMDB(ctx, "movie", titleMovieID)
	if err != nil {
		t.Fatalf("the request was not made: %v", err)
	}
	if res.Grab.RequestID != req.ID || res.Grab.InfoHash != hash || res.Grab.Method != MethodAdopted {
		t.Errorf("grab = %+v, request %d", res.Grab, req.ID)
	}
	if req.Title != "Matrix" || req.Year != 1999 || req.Runtime != 136 || req.Followed {
		t.Errorf("request = %+v, want what Create would store", req)
	}
	if it := e.item(t, req, 0, 0); it.State != store.StateSent {
		t.Errorf("item = %+v, want sent", it)
	}
	if !slices.Equal(e.qbt.added, []string{hash}) {
		t.Errorf("added = %v", e.qbt.added)
	}
	if got := e.events(t, req); !strings.Contains(got, EventAdopted) {
		t.Errorf("events = %q", got)
	}

	// The same torrent again is the one the request has.
	if _, err := e.svc.PlanAdopt(ctx, AdoptRequest{RequestID: req.ID, Payload: &pl}); !errors.Is(err, ErrAdoptLinked) {
		t.Errorf("planning it again for the request: err = %v, want ErrAdoptLinked", err)
	}
}

func TestAdoptForAShowMakesOnlyTheSeasonAskedFor(t *testing.T) {
	t.Parallel()
	e := titleEnv(t)
	ctx := context.Background()
	pl := indexer.Payload{Torrent: torrentOf(titleShowS2)}
	plan, err := e.titlePlan(t, showTitle(&pl, 2))
	if err != nil {
		t.Fatal(err)
	}
	res, err := e.svc.AdoptForTitle(ctx, plan)
	if err != nil {
		t.Fatal(err)
	}
	req, err := e.st.RequestByTMDB(ctx, "tv", titleShowID)
	if err != nil {
		t.Fatal(err)
	}
	items, _ := e.st.Items(ctx, req.ID)
	if len(items) != 1 || items[0].Season != 2 || items[0].State != store.StateSent {
		t.Errorf("items = %+v, want season 2 sent, and no other", items)
	}
	if res.Grab.RequestID != req.ID || res.Grab.Season != 2 {
		t.Errorf("grab = %+v", res.Grab)
	}
}

// What Create makes and what the adoption makes are the same request.
func TestAdoptForATitleMakesWhatCreateMakes(t *testing.T) {
	t.Parallel()
	e := titleEnv(t)
	ctx := context.Background()
	want, _, err := (&Service{Store: e.st, TMDB: e.svc.TMDB}).Create(ctx, tmdb.KindShow, titleShowID, []int{2})
	if err != nil {
		t.Fatal(err)
	}
	// Another database for the adoption.
	f := titleEnv(t)
	pl := indexer.Payload{Torrent: torrentOf(titleShowS2)}
	plan, err := f.titlePlan(t, showTitle(&pl, 2))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.AdoptForTitle(ctx, plan); err != nil {
		t.Fatal(err)
	}
	got, _ := f.st.RequestByTMDB(ctx, "tv", titleShowID)
	same := func(r store.Request) store.Request {
		return store.Request{Kind: r.Kind, TMDBID: r.TMDBID, Title: r.Title, OriginalTitle: r.OriginalTitle, OriginalLanguage: r.OriginalLanguage, Year: r.Year,
			IMDbID: r.IMDbID, TVDBID: r.TVDBID, Runtime: r.Runtime, PosterPath: r.PosterPath, Followed: r.Followed, SeenSeason: r.SeenSeason, ReleaseDate: r.ReleaseDate}
	}
	if same(got) != same(want) {
		t.Errorf("adopted request = %+v\ncreated request = %+v", same(got), same(want))
	}
}

func TestAdoptForATitleFailingAfterTheSendLeavesNoRequest(t *testing.T) {
	t.Parallel()
	e := titleEnv(t)
	ctx := context.Background()
	before := len(requestsOf(t, e.st))
	e.qbt.addPath = savePath
	pl := indexer.Payload{Torrent: torrentOf(titleMovie)}
	hash, _ := pl.InfoHash()
	plan, err := e.titlePlan(t, movieTitle(&pl))
	if err != nil {
		t.Fatal(err)
	}
	// While the torrent is sent, the database refuses the grab (a trigger of
	// the test): the request made just before it in the transaction must go.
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
	if _, err := e.svc.AdoptForTitle(ctx, plan); err == nil || !strings.Contains(err.Error(), "refused by the test") {
		t.Fatalf("err = %v, want the grab refused", err)
	}
	if _, err := e.st.RequestByTMDB(ctx, "movie", titleMovieID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("the request stayed: err = %v", err)
	}
	if got := len(requestsOf(t, e.st)); got != before {
		t.Errorf("%d requests, %d before", got, before)
	}
	if !slices.Equal(e.qbt.deletes, []string{hash + " false"}) {
		t.Errorf("deletes = %v, want the torrent sent taken back", e.qbt.deletes)
	}
}

func TestAdoptForATitleThatGotARequestMeanwhileIsRefused(t *testing.T) {
	t.Parallel()
	for _, when := range []string{"before the confirmation", "while the torrent is sent"} {
		t.Run(when, func(t *testing.T) {
			e := titleEnv(t)
			ctx := context.Background()
			e.qbt.addPath = savePath
			pl := indexer.Payload{Torrent: torrentOf(titleMovie)}
			hash, _ := pl.InfoHash()
			plan, err := e.titlePlan(t, movieTitle(&pl))
			if err != nil {
				t.Fatal(err)
			}
			make := func() {
				if _, _, err := (&Service{Store: e.st, TMDB: e.svc.TMDB}).Create(ctx, tmdb.KindMovie, titleMovieID, nil); err != nil {
					t.Error(err)
				}
			}
			if when == "before the confirmation" {
				make()
			} else {
				e.qbt.beforeAdd = make
			}
			if _, err := e.svc.AdoptForTitle(ctx, plan); !errors.Is(err, ErrAdoptChanged) {
				t.Fatalf("err = %v, want ErrAdoptChanged", err)
			}
			req, err := e.st.RequestByTMDB(ctx, "movie", titleMovieID)
			if err != nil {
				t.Fatal(err)
			}
			if gs, _ := e.st.Grabs(ctx, req.ID); len(gs) != 0 {
				t.Errorf("grabs = %+v, want none", gs)
			}
			if it := e.item(t, req, 0, 0); it.State != store.StateRequested {
				t.Errorf("item = %+v, want it untouched", it)
			}
			if when == "before the confirmation" {
				e.untouched(t)
			} else if !slices.Equal(e.qbt.deletes, []string{hash + " false"}) {
				t.Errorf("deletes = %v, want the torrent sent taken back", e.qbt.deletes)
			}
		})
	}
}

// Adopt of a request that exists is the code it always was: a plan for a
// request has no ForTitle, and the request is the one of the store.
func TestAdoptOfARequestIsUnchangedByTheTitleWay(t *testing.T) {
	t.Parallel()
	e := titleEnv(t)
	ctx := context.Background()
	pl := indexer.Payload{Torrent: torrentOf(movieName)}
	plan, err := e.svc.PlanAdopt(ctx, AdoptRequest{RequestID: e.movie.ID, Payload: &pl})
	if err != nil {
		t.Fatal(err)
	}
	if plan.ForTitle != nil || plan.Request.ID != e.movie.ID {
		t.Errorf("plan = %+v", plan)
	}
	if _, err := e.svc.AdoptForTitle(ctx, plan); err == nil {
		t.Error("AdoptForTitle took a plan of a request")
	}
	before := len(requestsOf(t, e.st))
	res, err := e.svc.Adopt(ctx, plan)
	if err != nil || res.Grab.RequestID != e.movie.ID {
		t.Fatalf("res = %+v, %v", res, err)
	}
	if got := len(requestsOf(t, e.st)); got != before {
		t.Errorf("%d requests, %d before: Adopt made one", got, before)
	}
}

// lockProbeTMDB says, for each call, whether the lock of the title was free.
type lockProbeTMDB struct {
	*fakeTMDB
	svc  *Service
	key  int64
	held []string // the calls made while the lock of the title was held
}

func (p *lockProbeTMDB) probe(call string) {
	if unlock, ok := p.svc.titleLocks.TryLock(p.key); ok {
		unlock()
		return
	}
	p.held = append(p.held, call)
}

func (p *lockProbeTMDB) Show(ctx context.Context, id int) (tmdb.Show, error) {
	p.probe("show")
	return p.fakeTMDB.Show(ctx, id)
}

func (p *lockProbeTMDB) Season(ctx context.Context, id, n int) (tmdb.Season, error) {
	p.probe("season")
	return p.fakeTMDB.Season(ctx, id, n)
}

// No call to TMDB is made while the lock of the title is held, also when the
// torrent is for episodes of a season (the count of the season is read).
func TestAdoptForATitleCallsNoTMDBUnderTheLock(t *testing.T) {
	t.Parallel()
	e := titleEnv(t)
	ft := e.svc.TMDB.(*fakeTMDB)
	ft.seasons = map[int]tmdb.Season{2: {Episodes: []tmdb.Episode{{Number: 1}, {Number: 2}, {Number: 3}}}}
	probe := &lockProbeTMDB{fakeTMDB: ft, svc: e.svc, key: titleLockKey(TitleRef{Kind: tmdb.KindShow, TMDBID: titleShowID})}
	e.svc.TMDB = probe
	pl := indexer.Payload{Torrent: torrentOf("Altra.Serie.S02E01-E02.1080p.WEB-DL.ITA.x264-GRP")}
	plan, err := e.titlePlan(t, showTitle(&pl, 2))
	if err != nil {
		t.Fatal(err)
	}
	if plan.Target == nil || len(plan.Target.Episodes) == 0 {
		t.Fatalf("target = %+v, want episodes", plan.Target)
	}
	probe.held = nil
	if _, err := e.svc.AdoptForTitle(context.Background(), plan); err != nil {
		t.Fatal(err)
	}
	if len(probe.held) > 0 {
		t.Errorf("TMDB called under the lock of the title: %v", probe.held)
	}
}
