package requests

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/download/downloadtest"
	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/tmdb"
)

// A special of a show that has no request yet: the adoption makes a request of
// specials only, with no season, born with season 0 saved from TMDB.

const titleSpecial2 = "Altra.Serie.S00E02.1080p.WEB-DL.ITA.x264-GRP"

// specialTitleEnv is titleEnv with a season 0 of three specials on TMDB.
func specialTitleEnv(t *testing.T) *adoptEnv {
	t.Helper()
	e := titleEnv(t)
	f := e.svc.TMDB.(*fakeTMDB)
	f.seasons = map[int]tmdb.Season{0: {Number: 0, AirDate: day("2020-01-01"), Episodes: []tmdb.Episode{
		{Number: 1, Name: "Uno", AirDate: day("2020-01-01"), Runtime: 20},
		{Number: 2, Name: "Due", AirDate: day("2020-02-01"), Runtime: 30},
		{Number: 3, Name: "Tre"},
	}}}
	return e
}

func specialTitle(pl *indexer.Payload, eps ...int) AdoptTitleRequest {
	return AdoptTitleRequest{Title: TitleRef{Kind: tmdb.KindShow, TMDBID: titleShowID}, Payload: pl,
		Target: &AdoptTarget{Episodes: eps, Kind: TargetSpecial}}
}

func TestAdoptSpecialForATitleMakesARequestOfSpecialsOnly(t *testing.T) {
	t.Parallel()
	e := specialTitleEnv(t)
	ctx := context.Background()
	before := len(requestsOf(t, e.st))
	pl := indexer.Payload{Torrent: torrentOf(titleSpecial2)}
	plan, err := e.titlePlan(t, specialTitle(&pl, 2))
	if err != nil {
		t.Fatal(err)
	}
	if plan.ForTitle == nil || !plan.ForTitle.SpecialsOnly || plan.Request.ID != 0 || !plan.Target.IsSpecial() {
		t.Fatalf("plan = %+v, target %+v", plan.ForTitle, plan.Target)
	}
	if got := len(requestsOf(t, e.st)); got != before {
		t.Fatalf("the plan stored a request (%d, %d before)", got, before)
	}
	e.untouched(t)

	res, err := e.svc.AdoptForTitle(ctx, plan)
	if err != nil {
		t.Fatal(err)
	}
	req, err := e.st.RequestByTMDB(ctx, "tv", titleShowID)
	if err != nil {
		t.Fatalf("the request was not made: %v", err)
	}
	if req.Followed || req.SeenSeason != 0 || req.Title != "Altra Serie" {
		t.Errorf("request = %+v: not followed, from no season", req)
	}
	if got := itemKeys(t, e.st, req.ID); !slices.Equal(got, [][2]int{{0, 2}}) {
		t.Errorf("items = %v, want only the special (0, 2): no season item", got)
	}
	if st := stateOf(t, e.st, req.ID, 0, 2); st != store.StateSent {
		t.Errorf("special state = %q, want sent", st)
	}
	if res.Grab.RequestID != req.ID || res.Grab.Season != 0 || res.Grab.Episode != 2 {
		t.Errorf("grab = %+v", res.Grab)
	}
	seasons, _ := e.st.Seasons(ctx, req.ID)
	if len(seasons) != 1 || seasons[0].Season != 0 {
		t.Errorf("seasons = %+v, want season 0 saved", seasons)
	}
	eps, _ := e.st.Episodes(ctx, req.ID)
	if len(eps) != 3 || eps[1].Episode != 2 || eps[1].Runtime != 30 || eps[1].AirDate.IsZero() {
		t.Errorf("episodes = %+v, want the three specials of TMDB", eps)
	}
}

// A request of specials only is never complete: it has no season to look at.
func TestARequestOfSpecialsOnlyIsNeverDone(t *testing.T) {
	t.Parallel()
	e := specialTitleEnv(t)
	ctx := context.Background()
	pl := indexer.Payload{Torrent: torrentOf(titleSpecial2)}
	plan, err := e.titlePlan(t, specialTitle(&pl, 2))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.AdoptForTitle(ctx, plan); err != nil {
		t.Fatal(err)
	}
	req, _ := e.st.RequestByTMDB(ctx, "tv", titleShowID)
	if err := e.st.SetMeta(ctx, req.ID, "Ended", time.Time{}, e.now); err != nil {
		t.Fatal(err)
	}
	req, _ = e.st.Request(ctx, req.ID)
	if done, err := Done(ctx, e.st, req); err != nil || done {
		t.Errorf("Done = %v, %v: a request with no season is never done", done, err)
	}
}

func TestSpecialForATitleRefusals(t *testing.T) {
	t.Parallel()
	e := specialTitleEnv(t)
	ctx := context.Background()
	before := len(requestsOf(t, e.st))
	pl := indexer.Payload{Torrent: torrentOf(titleSpecial2)}

	// A special TMDB does not list.
	if _, err := e.titlePlan(t, specialTitle(&pl, 9)); !errors.Is(err, ErrAdoptBadTarget) {
		t.Errorf("special 9: err = %v, want ErrAdoptBadTarget", err)
	}
	if _, err := e.titlePlan(t, specialTitle(&pl, 1, 9)); !errors.Is(err, ErrAdoptBadTarget) {
		t.Errorf("specials 1 and 9: err = %v, want ErrAdoptBadTarget", err)
	}
	// The whole of season 0 is never a target.
	if _, err := e.titlePlan(t, specialTitle(&pl)); err == nil {
		t.Error("no episodes was accepted")
	}
	// With a season asked for, a special still waits for the request.
	two := specialTitle(&pl, 2)
	two.Title.Seasons = []int{1}
	if _, err := e.titlePlan(t, two); !errors.Is(err, ErrAdoptBadTarget) {
		t.Errorf("a special with a season: err = %v, want ErrAdoptBadTarget", err)
	}
	// The name alone does not make a request of specials only: season 0 is
	// said by the target, never deduced.
	byName := AdoptTitleRequest{Title: TitleRef{Kind: tmdb.KindShow, TMDBID: titleShowID}, Payload: &pl}
	if _, err := e.titlePlan(t, byName); err == nil {
		t.Error("a show with no season and no target was accepted")
	}
	// A season target with no season is still refused.
	season := AdoptTitleRequest{Title: TitleRef{Kind: tmdb.KindShow, TMDBID: titleShowID}, Payload: &pl, Target: &AdoptTarget{Season: 2}}
	if _, err := e.titlePlan(t, season); err == nil {
		t.Error("a season target with no season was accepted")
	}
	// TMDB that does not give season 0 is a message, and nothing is made.
	e.svc.TMDB.(*fakeTMDB).seasons = nil
	if _, err := e.titlePlan(t, specialTitle(&pl, 2)); err == nil || !IsUserError(err) {
		t.Errorf("season 0 unreadable: err = %v, want a user error", err)
	}
	if got := len(requestsOf(t, e.st)); got != before {
		t.Errorf("%d requests, %d before: a refused plan made one", got, before)
	}
	e.untouched(t)
	if _, err := e.st.RequestByTMDB(ctx, "tv", titleShowID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("the request exists: %v", err)
	}
}

// The form «Richiedi» still has to ask for a season.
func TestCreateStillAsksForASeason(t *testing.T) {
	t.Parallel()
	e := specialTitleEnv(t)
	if _, _, err := e.svc.Create(context.Background(), tmdb.KindShow, titleShowID, nil); err == nil {
		t.Fatal("Create with no season was accepted")
	}
}

// A request made meanwhile makes the plan of specials only stale: nothing is
// written for the special.
func TestSpecialForATitleThatGotARequestMeanwhile(t *testing.T) {
	t.Parallel()
	e := specialTitleEnv(t)
	ctx := context.Background()
	e.qbt.addPath = savePath
	pl := indexer.Payload{Torrent: torrentOf(titleSpecial2)}
	plan, err := e.titlePlan(t, specialTitle(&pl, 2))
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.svc.Create(ctx, tmdb.KindShow, titleShowID, []int{1}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.AdoptForTitle(ctx, plan); !errors.Is(err, ErrAdoptChanged) {
		t.Fatalf("err = %v, want ErrAdoptChanged", err)
	}
	req, _ := e.st.RequestByTMDB(ctx, "tv", titleShowID)
	if got := itemKeys(t, e.st, req.ID); slices.Contains(got, [2]int{0, 2}) {
		t.Errorf("items = %v: the special was recorded", got)
	}
	if seasons, _ := e.st.Seasons(ctx, req.ID); slices.ContainsFunc(seasons, func(s store.Season) bool { return s.Season == 0 }) {
		t.Errorf("seasons = %+v: season 0 was saved", seasons)
	}
}

// The plan confirmed holds specials: a plan of specials only with another
// target is no longer true.
func TestSpecialsOnlyPlanNeedsASpecialTarget(t *testing.T) {
	t.Parallel()
	e := specialTitleEnv(t)
	pl := indexer.Payload{Torrent: torrentOf(titleSpecial2)}
	plan, err := e.titlePlan(t, specialTitle(&pl, 2))
	if err != nil {
		t.Fatal(err)
	}
	plan.Target = &AdoptTarget{Season: 2}
	if _, err := e.svc.AdoptForTitle(context.Background(), plan); !errors.Is(err, ErrAdoptChanged) {
		t.Errorf("err = %v, want ErrAdoptChanged", err)
	}
	e.untouched(t)
}

// «Elimina tutto…» of a request of specials only goes by the plan of any
// request: its torrent decided by the one rule, the request and everything of
// it (items, season 0) gone.
func TestDeleteARequestOfSpecialsOnly(t *testing.T) {
	t.Parallel()
	e := newDeleteEnv(t, downloadtest.Ours(download.Torrent{Hash: hash('a'), Name: "Altra.Serie.S00E02", ContentPath: savePath + "/Altra.Serie.S00E02"}))
	ctx := context.Background()
	r, _, err := e.st.AddRequest(ctx, store.Request{Kind: "tv", TMDBID: 8, Title: "Altra Serie"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.st.ReplaceSeason(ctx, r.ID, 0, time.Time{}, []store.Episode{{RequestID: r.ID, Season: 0, Episode: 2}}, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := e.st.SetItem(ctx, r.ID, 0, 2, store.StateSent, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := e.st.AddGrab(ctx, store.Grab{RequestID: r.ID, Season: 0, Episode: 2, ReleaseID: hash('a'), InfoHash: hash('a'), Title: "Altra.Serie.S00E02", Method: "torrent"}); err != nil {
		t.Fatal(err)
	}
	plan, err := e.d.Plan(ctx, r.ID, DeleteAll)
	if err != nil {
		t.Fatal(err)
	}
	if tp := planFor(t, plan, hash('a')); !tp.Remove || !tp.DeleteFiles {
		t.Errorf("torrent plan = %+v, want the torrent and its files removed", tp)
	}
	if _, err := e.d.Execute(ctx, plan); err != nil {
		t.Fatal(err)
	}
	if e.exists(t, r.ID) {
		t.Error("request still in the database")
	}
	if got := itemKeys(t, e.st, r.ID); len(got) != 0 {
		t.Errorf("items left: %v", got)
	}
	if seasons, _ := e.st.Seasons(ctx, r.ID); len(seasons) != 0 {
		t.Errorf("seasons left: %+v", seasons)
	}
}
