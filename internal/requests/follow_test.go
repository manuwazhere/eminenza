package requests

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/download/downloadtest"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/tmdb"
)

// seasonsOfRequest lists the seasons a request asked for.
func seasonsOfRequest(t *testing.T, st *store.Store, id int64) []int {
	t.Helper()
	items, err := st.Items(context.Background(), id)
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

// fourSeasons makes the fake show have seasons 1-4, started 400, 300, 200
// and 20 days before today; the 4th has episodes aired and to come.
func (e *env) fourSeasons() {
	var ss []tmdb.SeasonSummary
	for n, ago := range map[int]int{1: 400, 2: 300, 3: 200, 4: 20} {
		ss = append(ss, tmdb.SeasonSummary{Number: n, AirDate: today.AddDate(0, 0, -ago), EpisodeCount: 6})
	}
	slices.SortFunc(ss, func(a, b tmdb.SeasonSummary) int { return a.Number - b.Number })
	e.tmdb.show.Seasons, e.tmdb.show.NumberOfSeasons = ss, 4
	e.tmdb.seasons[4] = season(4, 6, today.AddDate(0, 0, -20).Format(time.DateOnly)) // 3 aired, 3 to come
}

// followedSeasonEnv is newSeasonEnv with the show followed (seen up to the
// season seen), each season with a pack.
func followedSeasonEnv(t *testing.T, seen int) *seasonEnv {
	t.Helper()
	e := newSeasonEnv(t,
		downloadtest.Ours(download.Torrent{Hash: hash('a'), Name: "Show.S01", ContentPath: savePath + "/Show.S01", Progress: 1}),
		downloadtest.Ours(download.Torrent{Hash: hash('b'), Name: "Show.S02", ContentPath: savePath + "/Show.S02", Progress: 1}),
	)
	if err := e.st.SetFollowing(context.Background(), e.show.ID, true, seen); err != nil {
		t.Fatal(err)
	}
	e.grab(t, 1, 0, hash('a'))
	e.grab(t, 2, 0, hash('b'))
	return e
}

// Follow takes on the seasons to come: the request is followed with the last
// season TMDB lists as the one seen, whatever seasons it asks for; with none
// it waits (the button alone). Not followed it needs a season, and a movie
// cannot be followed.
func TestCreateFollowedSetsTheSeasonSeen(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e := newEnv(t)
	e.fourSeasons()
	r, _, err := e.svc.Create(ctx, tmdb.KindShow, 7, []int{2}, Follow())
	if err != nil || !r.Followed || r.SeenSeason != 4 {
		t.Fatalf("Create season 2 followed: %+v, %v, want seen 4", r, err)
	}
	if got := seasonsOfRequest(t, e.st, r.ID); !slices.Equal(got, []int{2}) {
		t.Errorf("seasons = %v, want only the 2 asked for", got)
	}

	e = newEnv(t)
	e.fourSeasons()
	r, _, err = e.svc.Create(ctx, tmdb.KindShow, 7, nil, Follow())
	if err != nil || !r.Followed || r.SeenSeason != 4 {
		t.Fatalf("the button alone: %+v, %v, want seen 4", r, err)
	}
	if got := seasonsOfRequest(t, e.st, r.ID); len(got) != 0 {
		t.Errorf("seasons = %v, want none: it waits for the 5th", got)
	}

	e = newEnv(t)
	e.fourSeasons()
	r, _, err = e.svc.Create(ctx, tmdb.KindShow, 7, []int{1, 2})
	if err != nil || r.Followed || r.SeenSeason != 0 {
		t.Fatalf("not followed: %+v, %v", r, err)
	}
	if _, _, err := e.svc.Create(ctx, tmdb.KindShow, 8, nil); err == nil {
		t.Error("no season and not followed: want an error")
	}
	if _, _, err := e.svc.Create(ctx, tmdb.KindMovie, 192, nil, Follow()); !errors.Is(err, ErrNotShow) {
		t.Errorf("a movie followed: %v, want ErrNotShow", err)
	}
}

// DefaultFollow: the button starts on when the last season that has come out
// is among those asked for; a season only announced does not count.
func TestDefaultFollow(t *testing.T) {
	t.Parallel()
	past := func(n, ago int) tmdb.SeasonSummary {
		return tmdb.SeasonSummary{Number: n, AirDate: today.AddDate(0, 0, -ago)}
	}
	announced := tmdb.SeasonSummary{Number: 5, AirDate: today.AddDate(0, 0, 30)}
	undated := tmdb.SeasonSummary{Number: 6}
	special := tmdb.SeasonSummary{Number: 0, AirDate: today.AddDate(0, 0, -900)}
	show := tmdb.Show{Seasons: []tmdb.SeasonSummary{special, past(1, 400), past(2, 200), past(3, 10), announced, undated}}
	for _, c := range []struct {
		name    string
		seasons []int
		want    bool
	}{
		{"the last out", []int{3}, true},
		{"the last out among others", []int{1, 2, 3}, true},
		{"not the last out", []int{1, 2}, false},
		{"only the announced one", []int{5}, false},
		{"none", nil, false},
	} {
		if got := DefaultFollow(show, c.seasons, today); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
	if got := LastAiredSeason(show, today); got != 3 {
		t.Errorf("last aired = %d, want 3", got)
	}
	if DefaultFollow(tmdb.Show{Seasons: []tmdb.SeasonSummary{announced}}, []int{5}, today) {
		t.Error("a show with no season out: want no follow")
	}
}

// A search by hand searches every season asked for, followed or not: the
// season before the one seen is no exception any more.
func TestSearchByHandSearchesEverySeasonAsked(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e := newEnv(t)
	e.tmdb.seasons[1] = season(1, 2, "2025-01-01")
	e.tmdb.seasons[2] = season(2, 2, "2025-03-01")
	r := e.showRequest(t, 1, 2)
	if err := e.st.SetFollowing(ctx, r.ID, true, 2); err != nil {
		t.Fatal(err)
	}
	res, err := e.svc.Process(ctx, r.ID, false)
	if err != nil {
		t.Fatal(err)
	}
	var seasons []int
	for _, o := range res.Outcomes {
		seasons = append(seasons, o.Season)
	}
	slices.Sort(seasons)
	if !slices.Equal(seasons, []int{1, 2}) {
		t.Errorf("seasons searched = %v, want 1 and 2", seasons)
	}
}

// «Elimina» of the last season asked for of a followed show: the plan asks;
// with no choice nothing is deleted; «continua» keeps it followed, «smetti»
// stops following, each with the season deleted, in the same transaction.
func TestDeleteTheLastSeasonOfAFollowedShow(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	for _, c := range []struct {
		name     string
		after    AfterSeason
		followed bool
		seen     int
		event    string
	}{
		{"stay followed", AfterContinue, true, 2, "; resta seguita"},
		{"stop following", AfterStop, false, 0, "; non più seguita"},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := followedSeasonEnv(t, 2)
			plan, err := e.d.PlanSeason(ctx, e.show.ID, 2, DBOnly)
			if err != nil {
				t.Fatal(err)
			}
			if !plan.AskFollow || plan.After != AfterNotChosen {
				t.Fatalf("plan = %+v, want it to ask", plan)
			}
			if _, err := e.d.Execute(ctx, plan); !errors.Is(err, ErrFollowNotChosen) || !IsUserError(err) {
				t.Fatalf("Execute with no choice = %v, want ErrFollowNotChosen", err)
			}
			if items, _, _ := e.seasonsOf(t); !slices.Equal(items, []int{1, 2}) {
				t.Fatalf("deleted with no choice: %v", items)
			}

			e.d.After = c.after
			if plan, err = e.d.PlanSeason(ctx, e.show.ID, 2, DBOnly); err != nil {
				t.Fatal(err)
			}
			if plan.After != c.after {
				t.Fatalf("plan = %+v, want the choice", plan)
			}
			if _, err := e.d.Execute(ctx, plan); err != nil {
				t.Fatalf("Execute: %v", err)
			}
			if items, _, _ := e.seasonsOf(t); !slices.Equal(items, []int{1}) {
				t.Errorf("seasons left = %v, want 1", items)
			}
			r, _ := e.st.Request(ctx, e.show.ID)
			if r.Followed != c.followed || r.SeenSeason != c.seen {
				t.Errorf("request = %+v, want followed %v seen %d", r, c.followed, c.seen)
			}
			evs, _ := e.st.Events(ctx, e.show.ID)
			if !slices.ContainsFunc(evs, func(ev store.Event) bool {
				return ev.Kind == EventSeasonDeleted && strings.HasSuffix(ev.Message, c.event)
			}) {
				t.Errorf("events = %+v, want the season deleted with %q", evs, c.event)
			}
		})
	}
}

// Another season of a followed show, or any season of one not followed: no
// question, the following stays as it is.
func TestDeleteAnotherSeasonAsksNothing(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e := followedSeasonEnv(t, 2)
	plan, err := e.d.PlanSeason(ctx, e.show.ID, 1, DBOnly)
	if err != nil || plan.AskFollow {
		t.Fatalf("plan = %+v, %v, want no question", plan, err)
	}
	if _, err := e.d.Execute(ctx, plan); err != nil {
		t.Fatal(err)
	}
	if r, _ := e.st.Request(ctx, e.show.ID); !r.Followed || r.SeenSeason != 2 {
		t.Errorf("request = %+v, want still followed, seen 2", r)
	}

	e = followedSeasonEnv(t, 2)
	if err := e.st.SetFollowing(ctx, e.show.ID, false, 0); err != nil {
		t.Fatal(err)
	}
	if plan, err := e.d.PlanSeason(ctx, e.show.ID, 2, DBOnly); err != nil || plan.AskFollow {
		t.Fatalf("not followed: plan = %+v, %v, want no question", plan, err)
	}
}

// A season deleted by hand stays seen, followed show or not asked about: the
// scheduler must not take it on again. Seen goes up to it in the same
// transaction as the delete, whether the plan asks about the following (the
// last season asked for) or not.
func TestADeletedSeasonStaysSeen(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	for _, c := range []struct {
		name   string
		season int
		after  AfterSeason
		seen   int
	}{
		{"the last season, stay followed", 2, AfterContinue, 2},
		{"the last season, stop", 2, AfterStop, 0},
		{"a season in the middle", 2, AfterNotChosen, 2},
		{"a season already seen", 1, AfterNotChosen, 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := followedSeasonEnv(t, 1)
			if err := e.st.SetItem(ctx, e.show.ID, 3, 0, store.StateRequested, ""); err != nil {
				t.Fatal(err)
			}
			if c.season == 2 && c.after == AfterNotChosen {
				// season 2 is in the middle: 3 is the last asked for
			} else if c.season == 2 {
				if err := e.st.DeleteSeason(ctx, e.show.ID, 3); err != nil {
					t.Fatal(err)
				}
			}
			e.d.After = c.after
			plan, err := e.d.PlanSeason(ctx, e.show.ID, c.season, DBOnly)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := e.d.Execute(ctx, plan); err != nil {
				t.Fatalf("Execute: %v", err)
			}
			if r, _ := e.st.Request(ctx, e.show.ID); r.SeenSeason != c.seen {
				t.Errorf("seen = %d, want %d", r.SeenSeason, c.seen)
			}
		})
	}
}

// The following changed between the plan and its confirmation (the
// question, or its answer, would be another): nothing deleted.
func TestDeleteASeasonFollowingChangedMeanwhile(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e := followedSeasonEnv(t, 2)
	e.d.After = AfterContinue
	plan, err := e.d.PlanSeason(ctx, e.show.ID, 2, DBOnly)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.st.SetFollowing(ctx, e.show.ID, true, 5); err != nil {
		t.Fatal(err)
	}
	if _, err := e.d.Execute(ctx, plan); !errors.Is(err, ErrDeleteChanged) {
		t.Fatalf("Execute = %v, want ErrDeleteChanged", err)
	}
	if items, _, _ := e.seasonsOf(t); !slices.Equal(items, []int{1, 2}) {
		t.Errorf("seasons = %v, want both: nothing deleted", items)
	}
}

// «Non seguire più» and «Segui le future stagioni» leave an event and a line
// in the log: following says the season seen, stopping forgets it. The
// request given back is the one stored.
func TestSetFollowedHasItsEventAndItsLine(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.fourSeasons()
	var log bytes.Buffer
	e.svc.Log = slog.New(slog.NewTextHandler(&log, nil))
	r, _, err := e.svc.Create(ctx, tmdb.KindShow, 7, []int{3})
	if err != nil {
		t.Fatal(err)
	}
	last := func() store.Event {
		t.Helper()
		evs, err := e.st.Events(ctx, r.ID)
		if err != nil || len(evs) == 0 {
			t.Fatalf("events: %v, %v", evs, err)
		}
		return evs[len(evs)-1]
	}

	got, err := e.svc.SetFollowed(ctx, r.ID, true)
	if err != nil || !got.Followed || got.SeenSeason != 4 {
		t.Fatalf("follow: %+v, %v, want seen 4", got, err)
	}
	if ev := last(); ev.Kind != EventFollowed || ev.Message != "seguita: le stagioni che usciranno si aggiungono da sole" {
		t.Errorf("event of the follow = %+v", ev)
	}
	if !strings.Contains(log.String(), `msg="request followed" request=`+fmt.Sprint(r.ID)) || !strings.Contains(log.String(), "seen_season=4 was_followed=false") {
		t.Errorf("log of the follow: %q", log.String())
	}

	log.Reset()
	got, err = e.svc.SetFollowed(ctx, r.ID, false)
	if err != nil || got.Followed || got.SeenSeason != 0 {
		t.Fatalf("unfollow: %+v, %v", got, err)
	}
	if ev := last(); ev.Kind != EventUnfollowed || ev.Message != "non più seguita" {
		t.Errorf("event of the unfollow = %+v", ev)
	}
	if !strings.Contains(log.String(), `msg="request unfollowed" request=`+fmt.Sprint(r.ID)) || !strings.Contains(log.String(), "was_followed=true") {
		t.Errorf("log of the unfollow: %q", log.String())
	}

	// A movie: refused, nothing written.
	m, _, err := e.svc.Create(ctx, tmdb.KindMovie, 192, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.SetFollowed(ctx, m.ID, true); !errors.Is(err, ErrNotShow) {
		t.Errorf("movie: %v", err)
	}
	if evs, _ := e.st.Events(ctx, m.ID); len(evs) != 0 {
		t.Errorf("events of a movie refused: %+v", evs)
	}
}

// Following from the form of a title (Create with Follow) leaves the event
// and the line of «Segui»; the same form again, with nothing changed in the
// following, leaves none.
func TestFollowingFromTheFormLeavesItsEvent(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.fourSeasons()
	var log bytes.Buffer
	e.svc.Log = slog.New(slog.NewTextHandler(&log, nil))
	followed := func(id int64) []store.Event {
		t.Helper()
		evs, err := e.st.Events(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		var out []store.Event
		for _, ev := range evs {
			if ev.Kind == EventFollowed {
				out = append(out, ev)
			}
		}
		return out
	}
	r, _, err := e.svc.Create(ctx, tmdb.KindShow, 7, []int{3}, Follow())
	if err != nil {
		t.Fatal(err)
	}
	if evs := followed(r.ID); len(evs) != 1 || evs[0].Message != "seguita: le stagioni che usciranno si aggiungono da sole" {
		t.Errorf("events of a new request followed from the form: %+v", evs)
	}
	if !strings.Contains(log.String(), `msg="request followed" request=`+fmt.Sprint(r.ID)) || !strings.Contains(log.String(), "seen_season=4 was_followed=false") {
		t.Errorf("log: %q", log.String())
	}
	log.Reset()
	if _, _, err := e.svc.Create(ctx, tmdb.KindShow, 7, []int{3}, Follow()); err != nil {
		t.Fatal(err)
	}
	if evs := followed(r.ID); len(evs) != 1 || strings.Contains(log.String(), `msg="request followed"`) {
		t.Errorf("the same form again: events %+v, log %q", evs, log.String())
	}
	// Not followed any more, then the form again: followed again, one more event.
	if _, err := e.svc.SetFollowed(ctx, r.ID, false); err != nil {
		t.Fatal(err)
	}
	log.Reset()
	if _, _, err := e.svc.Create(ctx, tmdb.KindShow, 7, nil, Follow()); err != nil {
		t.Fatal(err)
	}
	if evs := followed(r.ID); len(evs) != 2 {
		t.Errorf("events after following again: %+v", evs)
	}
}

// ListedSeasons is «every season» of the command line: the seasons TMDB
// lists, the specials left out.
func TestListedSeasons(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.fourSeasons()
	got, err := e.svc.ListedSeasons(ctx, 7)
	if err != nil || !slices.Equal(got, []int{1, 2, 3, 4}) {
		t.Errorf("ListedSeasons = %v, %v, want 1-4", got, err)
	}
}

// A season that TMDB lists but has not aired is not seen yet: following a
// show with the 5th only announced leaves the 5th to come, and one not
// started at all has nothing seen. A listing with no seasons falls back to
// the number of seasons.
func TestFollowSeesOnlyTheSeasonsThatAired(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	announced := func(e *env) {
		e.fourSeasons()
		e.tmdb.show.Seasons = append(e.tmdb.show.Seasons, tmdb.SeasonSummary{Number: 5, AirDate: today.AddDate(0, 0, 40)})
		e.tmdb.show.NumberOfSeasons = 5
	}
	notStarted := func(e *env) {
		e.tmdb.show.Seasons = []tmdb.SeasonSummary{{Number: 1, AirDate: today.AddDate(0, 0, 40)}}
		e.tmdb.show.NumberOfSeasons = 1
	}
	noListing := func(e *env) {
		e.tmdb.show.Seasons = nil
		e.tmdb.show.NumberOfSeasons = 3
	}
	for _, c := range []struct {
		name  string
		setup func(*env)
		seen  int
	}{
		{"fifth announced", announced, 4},
		{"not started", notStarted, 0},
		{"no listing", noListing, 3},
	} {
		t.Run(c.name+", the form", func(t *testing.T) {
			e := newEnv(t)
			c.setup(e)
			r, _, err := e.svc.Create(ctx, tmdb.KindShow, 7, nil, Follow())
			if err != nil || !r.Followed || r.SeenSeason != c.seen {
				t.Fatalf("Create followed: %+v, %v, want seen %d", r, err, c.seen)
			}
		})
		t.Run(c.name+", the button", func(t *testing.T) {
			e := newEnv(t)
			c.setup(e)
			e.tmdb.seasons[1] = season(1, 2, "2025-01-01")
			r := e.showRequest(t, 1)
			got, err := e.svc.SetFollowed(ctx, r.ID, true)
			if err != nil || got.SeenSeason != c.seen {
				t.Fatalf("SetFollowed: %+v, %v, want seen %d", got, err, c.seen)
			}
		})
	}
}
