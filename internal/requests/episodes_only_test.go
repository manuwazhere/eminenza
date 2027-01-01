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

// D50, a show with no request: the adoption of a torrent for an episode of a
// season makes a request of episodes only, with the items of those episodes,
// no item of the season, and the season saved from TMDB.

const titleEpisode2 = "Altra.Serie.S02E02.1080p.WEB-DL.ITA.x264-GRP"

// episodeTitleEnv is titleEnv with a season 2 of four episodes on TMDB.
func episodeTitleEnv(t *testing.T) *adoptEnv {
	t.Helper()
	e := titleEnv(t)
	f := e.svc.TMDB.(*fakeTMDB)
	f.seasons = map[int]tmdb.Season{2: {Number: 2, AirDate: day("2020-01-01"), Episodes: []tmdb.Episode{
		{Number: 1, Name: "Uno", AirDate: day("2020-01-01"), Runtime: 20},
		{Number: 2, Name: "Due", AirDate: day("2020-01-08"), Runtime: 30},
		{Number: 3, Name: "Tre", AirDate: day("2020-01-15")},
		{Number: 4, Name: "Quattro"},
	}}}
	return e
}

func episodeTitle(pl *indexer.Payload, season int, eps ...int) AdoptTitleRequest {
	return AdoptTitleRequest{Title: TitleRef{Kind: tmdb.KindShow, TMDBID: titleShowID}, Payload: pl,
		Target: &AdoptTarget{Season: season, Episodes: eps}}
}

// adoptEpisodeOfATitle makes the request of episodes only with S02E02.
func adoptEpisodeOfATitle(t *testing.T, e *adoptEnv) store.Request {
	t.Helper()
	ctx := context.Background()
	pl := indexer.Payload{Torrent: torrentOf(titleEpisode2)}
	plan, err := e.titlePlan(t, episodeTitle(&pl, 2, 2))
	if err != nil {
		t.Fatal(err)
	}
	if plan.ForTitle == nil || plan.ForTitle.EpisodesOf != 2 || plan.ForTitle.SpecialsOnly || plan.Request.ID != 0 {
		t.Fatalf("plan = %+v", plan.ForTitle)
	}
	if _, err := e.svc.AdoptForTitle(ctx, plan); err != nil {
		t.Fatal(err)
	}
	req, err := e.st.RequestByTMDB(ctx, "tv", titleShowID)
	if err != nil {
		t.Fatalf("the request was not made: %v", err)
	}
	return req
}

// The request is made with the item of the episode only (no item of the
// season, not followed), season 2 saved from TMDB; the plan stores nothing.
func TestAdoptEpisodeForATitleMakesARequestOfEpisodesOnly(t *testing.T) {
	t.Parallel()
	e := episodeTitleEnv(t)
	ctx := context.Background()
	before := len(requestsOf(t, e.st))
	pl := indexer.Payload{Torrent: torrentOf(titleEpisode2)}
	plan, err := e.titlePlan(t, episodeTitle(&pl, 2, 2))
	if err != nil {
		t.Fatal(err)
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
		t.Fatal(err)
	}
	if req.Followed || req.SeenSeason != 0 {
		t.Errorf("request = %+v: not followed", req)
	}
	if got := itemKeys(t, e.st, req.ID); !slices.Equal(got, [][2]int{{2, 2}}) {
		t.Errorf("items = %v, want only the episode (2, 2): no item of the season", got)
	}
	if st := stateOf(t, e.st, req.ID, 2, 2); st != store.StateSent {
		t.Errorf("episode state = %q, want sent", st)
	}
	if res.Grab.RequestID != req.ID || res.Grab.Season != 2 || res.Grab.Episode != 2 {
		t.Errorf("grab = %+v", res.Grab)
	}
	if seasons, _ := e.st.Seasons(ctx, req.ID); len(seasons) != 1 || seasons[0].Season != 2 {
		t.Errorf("seasons = %+v, want season 2 saved", seasons)
	}
	if eps, _ := e.st.Episodes(ctx, req.ID); len(eps) != 4 || eps[1].Runtime != 30 {
		t.Errorf("episodes = %+v, want the four of TMDB", eps)
	}
}

// A second episode of the same season goes to the same request, from its page,
// and the season still has no item of its own.
func TestAdoptASecondEpisodeOfARequestOfEpisodesOnly(t *testing.T) {
	t.Parallel()
	e := episodeTitleEnv(t)
	ctx := context.Background()
	req := adoptEpisodeOfATitle(t, e)
	pl := indexer.Payload{Torrent: torrentOf("Altra.Serie.S02E03.1080p.WEB-DL.ITA.x264-GRP")}
	plan, err := e.svc.PlanAdopt(ctx, AdoptRequest{RequestID: req.ID, Payload: &pl, Target: &AdoptTarget{Season: 2, Episodes: []int{3}}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Adopt(ctx, plan); err != nil {
		t.Fatal(err)
	}
	if got := itemKeys(t, e.st, req.ID); !slices.Equal(got, [][2]int{{2, 2}, {2, 3}}) {
		t.Errorf("items = %v, want the two episodes and no item of the season", got)
	}
	// The whole season, or another one, is still not the request's.
	other := indexer.Payload{Torrent: torrentOf("Altra.Serie.S01E01.1080p.WEB-DL.ITA.x264-GRP")}
	if _, err := e.svc.PlanAdopt(ctx, AdoptRequest{RequestID: req.ID, Payload: &other, Target: &AdoptTarget{Season: 1, Episodes: []int{1}}}); !errors.Is(err, ErrAdoptBadTarget) {
		t.Errorf("an episode of another season: err = %v, want ErrAdoptBadTarget", err)
	}
	pack := indexer.Payload{Torrent: torrentOf("Altra.Serie.S02.1080p.WEB-DL.ITA.x264-GRP")}
	if _, err := e.svc.PlanAdopt(ctx, AdoptRequest{RequestID: req.ID, Payload: &pack, Target: &AdoptTarget{Season: 2}}); !errors.Is(err, ErrAdoptBadTarget) {
		t.Errorf("the whole season: err = %v, want ErrAdoptBadTarget", err)
	}
}

// Nothing is searched for the rest of the season, and the request is never
// done: no item of the season (the conditions of the request of episodes only).
func TestARequestOfEpisodesOnlyIsNeverDoneAndHasNoSeasonToSearch(t *testing.T) {
	t.Parallel()
	e := episodeTitleEnv(t)
	ctx := context.Background()
	req := adoptEpisodeOfATitle(t, e)
	if err := e.st.SetMeta(ctx, req.ID, "Ended", time.Time{}, e.now); err != nil {
		t.Fatal(err)
	}
	req, _ = e.st.Request(ctx, req.ID)
	if done, err := Done(ctx, e.st, req); err != nil || done {
		t.Errorf("Done = %v, %v: a request with no item of a season is never done", done, err)
	}
	for _, k := range itemKeys(t, e.st, req.ID) {
		if k[1] == 0 {
			t.Errorf("an item of the season %v appeared", k)
		}
	}
}

// What TMDB does not list, the season of the whole or the specials are refused,
// and nothing is made; the plan holds only episodes of its season.
func TestEpisodeForATitleRefusals(t *testing.T) {
	t.Parallel()
	e := episodeTitleEnv(t)
	ctx := context.Background()
	pl := indexer.Payload{Torrent: torrentOf(titleEpisode2)}
	if _, err := e.titlePlan(t, episodeTitle(&pl, 2, 9)); !errors.Is(err, ErrAdoptBadTarget) {
		t.Errorf("episode 9: err = %v, want ErrAdoptBadTarget", err)
	}
	if _, err := e.titlePlan(t, episodeTitle(&pl, 2)); err == nil {
		t.Error("the whole season for a title with no request was accepted")
	}
	two := episodeTitle(&pl, 2, 2)
	two.Title.Seasons = []int{2}
	if plan, err := e.titlePlan(t, two); err != nil || plan.ForTitle.EpisodesOf != 0 {
		t.Errorf("a title with a season asked for: err = %v, plan %+v: that is a request of the season", err, plan.ForTitle)
	}
	e.svc.TMDB.(*fakeTMDB).seasons = nil
	if _, err := e.titlePlan(t, episodeTitle(&pl, 2, 2)); err == nil || !IsUserError(err) {
		t.Errorf("season unreadable: err = %v, want a user error", err)
	}
	e.untouched(t)
	if _, err := e.st.RequestByTMDB(ctx, "tv", titleShowID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("the request exists: %v", err)
	}

	good := episodeTitleEnv(t)
	plan, err := good.titlePlan(t, episodeTitle(&pl, 2, 2))
	if err != nil {
		t.Fatal(err)
	}
	plan.Target = &AdoptTarget{Season: 3, Episodes: []int{2}}
	if _, err := good.svc.AdoptForTitle(ctx, plan); !errors.Is(err, ErrAdoptChanged) {
		t.Errorf("another season: err = %v, want ErrAdoptChanged", err)
	}
	plan.Target = &AdoptTarget{Episodes: []int{2}, Kind: TargetSpecial}
	if _, err := good.svc.AdoptForTitle(ctx, plan); !errors.Is(err, ErrAdoptChanged) {
		t.Errorf("a special: err = %v, want ErrAdoptChanged", err)
	}
	good.untouched(t)
}

// «Segui» on a request of episodes only is «Solo le nuove», as for specials:
// the episode it has is left alone (sent), and nothing is done by it. The
// season from which the show is followed, when it is the one of the episode, is
// then a season of the request like any other (it is the new ones).
func TestFollowOnlyTheNewOnesOnAnEpisodesOnlyRequest(t *testing.T) {
	t.Parallel()
	e := episodeTitleEnv(t)
	ctx := context.Background()
	f := e.svc.TMDB.(*fakeTMDB)
	past := day("2021-01-01")
	f.show.Status = "Returning Series"
	f.show.Seasons = []tmdb.SeasonSummary{{Number: 0}, {Number: 1, AirDate: past}, {Number: 2, AirDate: past.AddDate(1, 0, 0)}}
	f.seasons[1] = tmdb.Season{Number: 1, AirDate: past, Episodes: []tmdb.Episode{{Number: 1, AirDate: past}}}
	req := adoptEpisodeOfATitle(t, e)
	got, created, err := e.svc.Create(ctx, tmdb.KindShow, titleShowID, nil, Follow())
	if err != nil || created {
		t.Fatalf("Create = %+v, %v, %v: want the request that was there", got, created, err)
	}
	if got.ID != req.ID || !got.Followed {
		t.Errorf("request = %+v, want followed", got)
	}
	if keys := itemKeys(t, e.st, req.ID); !slices.Contains(keys, [2]int{2, 2}) || slices.Contains(keys, [2]int{1, 0}) {
		t.Errorf("items = %v: the episode stays, the seasons before the new ones are not asked for", keys)
	}
	if done, err := Done(ctx, e.st, got); err != nil || done {
		t.Errorf("Done = %v, %v: nothing else is sent", done, err)
	}
	if st := stateOf(t, e.st, req.ID, 2, 2); st != store.StateSent {
		t.Errorf("episode (2, 2) = %q, want it left alone (sent)", st)
	}
}

// «Elimina tutto…» of a request of episodes only goes by the plan of any
// request: its torrent decided by the one rule, the request and everything of
// it (items, the season saved) gone.
func TestDeleteARequestOfEpisodesOnly(t *testing.T) {
	t.Parallel()
	e := newDeleteEnv(t, downloadtest.Ours(download.Torrent{Hash: hash('a'), Name: "Altra.Serie.S02E02", ContentPath: savePath + "/Altra.Serie.S02E02"}))
	ctx := context.Background()
	r, _, err := e.st.AddRequest(ctx, store.Request{Kind: "tv", TMDBID: 8, Title: "Altra Serie"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.st.ReplaceSeason(ctx, r.ID, 2, time.Time{}, []store.Episode{{RequestID: r.ID, Season: 2, Episode: 2}}, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := e.st.SetItem(ctx, r.ID, 2, 2, store.StateSent, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := e.st.AddGrab(ctx, store.Grab{RequestID: r.ID, Season: 2, Episode: 2, ReleaseID: hash('a'), InfoHash: hash('a'), Title: "Altra.Serie.S02E02", Method: "torrent"}); err != nil {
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
