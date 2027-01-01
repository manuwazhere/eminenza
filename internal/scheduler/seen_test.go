package scheduler

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/store"
)

// seasonItems lists the seasons of a request with their state.
func (e *env) seasonItems(t *testing.T, id int64) string {
	t.Helper()
	its, err := e.st.Items(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, it := range its {
		if it.Episode == 0 {
			out = append(out, fmt.Sprintf("%d:%s", it.Season, it.State))
		}
	}
	return strings.Join(out, " ")
}

// searched lists the seasons searched since the call n.
func (e *env) searchedSince(n int) map[int]int {
	out := map[int]int{}
	for _, c := range e.proc.calls[n:] {
		out[c.season]++
	}
	return out
}

// followedSeen adds a followed show request for the given seasons, with the
// seasons up to seen already seen.
func (e *env) followedSeen(t *testing.T, seen int, seasons ...int) store.Request {
	t.Helper()
	s := e.show(t, 7, true, store.StateRequested, seasons...)
	if err := e.st.SetFollowing(ctx, s.ID, true, seen); err != nil {
		t.Fatal(err)
	}
	return e.request(t, s.ID)
}

// A followed show takes on the seasons TMDB lists past the last one it has
// seen, and only those; every season listed is seen from then on. A show
// not followed takes on none.
func TestNewSeasonsPastTheSeasonSeen(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	s := e.followedSeen(t, 3, 3)
	for n := 1; n <= 4; n++ {
		e.tmdb.seasons[n] = season(2, day0(-100+20*n))
	}
	e.tick(t)
	if got := e.seasonItems(t, s.ID); got != "3:requested 4:requested" {
		t.Errorf("items = %s, want 3 and the new 4 only (not 1 and 2, seen already)", got)
	}
	if r := e.request(t, s.ID); r.SeenSeason != 4 {
		t.Errorf("seen = %d, want 4", r.SeenSeason)
	}
	if evs, _ := e.st.Events(ctx, s.ID); !slices.ContainsFunc(evs, func(ev store.Event) bool { return ev.Kind == EventNewSeason && strings.Contains(ev.Message, "4") }) {
		t.Errorf("events = %+v, want the new season 4 taken on", evs)
	}

	// Not followed: none.
	e2 := newEnv(t)
	s2 := e2.show(t, 7, false, store.StateRequested, 3)
	for n := 1; n <= 4; n++ {
		e2.tmdb.seasons[n] = season(2, day0(-100+20*n))
	}
	e2.tick(t)
	if got := e2.seasonItems(t, s2.ID); got != "3:requested" {
		t.Errorf("items of a show not followed = %s, want 3 only", got)
	}
}

// Unfollowed while TMDB is read (the page or a command does not wait for a
// round): the season that came out is not taken on, and no event says so
// (review of message 548, 6).
func TestAShowUnfollowedWhileItIsReadTakesOnNothing(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	s := e.followedSeen(t, 2, 2)
	for n := 1; n <= 3; n++ {
		e.tmdb.seasons[n] = season(2, day0(-100+20*n))
	}
	e.tmdb.onShow = func() {
		if err := e.st.SetFollowing(ctx, s.ID, false, 0); err != nil {
			t.Error(err)
		}
	}
	e.tick(t)
	if got := e.seasonItems(t, s.ID); got != "2:requested" {
		t.Errorf("items = %s, want 2 only", got)
	}
	if r := e.request(t, s.ID); r.Followed || r.SeenSeason != 0 {
		t.Errorf("request = followed %v, seen %d; want as it was left", r.Followed, r.SeenSeason)
	}
	if evs, _ := e.st.Events(ctx, s.ID); slices.ContainsFunc(evs, func(ev store.Event) bool { return ev.Kind == EventNewSeason }) {
		t.Errorf("events = %+v, want no new season", evs)
	}
}

// A season deleted by hand from a followed show does not come back (the show
// has seen it), and a season that comes out later is still taken on.
func TestADeletedSeasonDoesNotComeBack(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	s := e.followedSeen(t, 3, 1, 2, 3)
	for n := 1; n <= 4; n++ {
		e.tmdb.seasons[n] = season(2, day0(-100+20*n))
	}
	e.tick(t)
	if err := e.st.DeleteSeason(ctx, s.ID, 2); err != nil {
		t.Fatal(err)
	}
	e.clock = e.clock.Add(25 * hour) // TMDB is read again
	e.tick(t)
	if got := e.seasonItems(t, s.ID); got != "1:requested 3:requested 4:requested" {
		t.Errorf("items = %s, want 2 gone for good and the new 4 taken on", got)
	}
}

// Rows suspended by the rule of D43 (a season before the one the show was
// followed from), left by a database from before, are searched again: every
// season asked for is searched now, and a search by hand wakes them too.
func TestRowsOfTheOldRuleAreSearchedAgain(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.sc.MaxPerTick = 100
	s := e.followedSeen(t, 2, 1, 2)
	e.tmdb.seasons[1] = season(2, day0(-60))
	e.tmdb.seasons[2] = season(2, day0(-30))
	e.tick(t)
	row := e.row(t, s.ID, 1, 1)
	row.State, row.LastResult, row.LastNote = store.ScheduleSuspended, ResultBeforeFrom, "prima della stagione 2: non si cerca"
	if err := e.st.SaveSchedule(ctx, row); err != nil {
		t.Fatal(err)
	}
	calls := len(e.proc.calls)
	e.clock = e.clock.Add(day)
	e.tick(t)
	r := e.row(t, s.ID, 1, 1)
	if r.State != store.ScheduleActive || r.LastResult == ResultBeforeFrom || !r.AnchorAt.Equal(e.clock) {
		t.Errorf("row 1/1 of the old rule: %+v, want scheduled again from now", r)
	}
	e.clock = e.clock.Add(day)
	e.tick(t)
	if got := e.searchedSince(calls); got[1] == 0 {
		t.Errorf("searches by season = %v, want season 1 searched", got)
	}

	// A search by hand does not leave one of them out.
	row = e.row(t, s.ID, 1, 2)
	row.State, row.LastResult = store.ScheduleSuspended, ResultBeforeFrom
	if err := e.st.SaveSchedule(ctx, row); err != nil {
		t.Fatal(err)
	}
	if err := e.sc.Restart(ctx, s.ID); err != nil {
		t.Fatal(err)
	}
	if r := e.row(t, s.ID, 1, 2); r.LastResult == ResultBeforeFrom {
		t.Errorf("row 1/2 after a search by hand: %+v, want it woken", r)
	}
}

// «Completata» counts every season asked for: a season with nothing sent
// keeps the show open, whatever the season seen.
func TestCompletionCountsEverySeasonAsked(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.sc.MaxPerTick = 100
	s := e.followedSeen(t, 2, 1, 2)
	e.tmdb.status = "Ended"
	e.tmdb.seasons[1] = season(2, day0(-90))
	e.tmdb.seasons[2] = season(2, day0(-60))
	e.tick(t)
	e.sendEpisodes(t, s.ID, 2, 1, 2)
	e.tick(t)
	if done := !e.request(t, s.ID).CompletedAt.IsZero(); done {
		t.Error("completed, but season 1 has nothing sent")
	}
	e.sendEpisodes(t, s.ID, 1, 1, 2)
	e.tick(t)
	if done := e.request(t, s.ID).CompletedAt.IsZero(); done {
		t.Error("not completed with every season sent")
	}
}

// Following does not make Prowlarr busy (block 1b): a followed show with
// everything out sent has nothing to search, round after round; a new season
// taken on has nothing to search until an episode of it airs, and then only
// that season is searched.
func TestFollowedShowSearchesOnlyWhatIsOutAndMissing(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.sc.MaxPerTick = 100
	s := e.followedSeen(t, 1, 1)
	e.tmdb.seasons[1] = season(2, day0(-60))
	e.tick(t)
	e.sendEpisodes(t, s.ID, 1, 1, 2)
	calls := len(e.proc.calls)
	for range 5 {
		e.clock = e.clock.Add(25 * hour)
		e.tick(t)
	}
	if n := len(e.proc.calls) - calls; n != 0 {
		t.Errorf("searches of a followed show with everything sent = %d, want 0", n)
	}

	// Season 2 appears, its first episode in 30 days: taken on, nothing out yet.
	e.tmdb.seasons[2] = season(2, e.clock.AddDate(0, 0, 30))
	calls = len(e.proc.calls)
	for range 3 {
		e.clock = e.clock.Add(25 * hour)
		e.tick(t)
	}
	if got := e.seasonItems(t, s.ID); got != "1:sent 2:requested" && got != "1:requested 2:requested" {
		t.Fatalf("items = %s, want season 2 taken on", got)
	}
	if n := len(e.proc.calls) - calls; n != 0 {
		t.Errorf("searches of a season with no episode out = %d, want 0", n)
	}

	// The first episode airs: only season 2 is searched.
	e.clock = e.clock.AddDate(0, 0, 31)
	calls = len(e.proc.calls)
	e.tick(t)
	e.clock = e.clock.Add(day)
	e.tick(t)
	got := e.searchedSince(calls)
	if got[2] == 0 || got[1] != 0 {
		t.Errorf("searches by season = %v, want only season 2", got)
	}
}
