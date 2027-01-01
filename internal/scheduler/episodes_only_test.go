package scheduler

import (
	"testing"

	"github.com/manuwazhere/eminenza/internal/store"
)

// A request of episodes only (made by adopting a torrent of an episode for a
// show with no request) has the item of the episode and none of its season:
// the scheduler reads its metadata (the season of the episode is refreshed, the
// item stays), marks it read, completes nothing, and searches nothing, not the
// rest of the season. It takes on no season item and no schedule row.
func TestRequestOfEpisodesOnlyIsReadAndSearchesNothing(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	r, _, err := e.st.AddRequest(ctx, store.Request{Kind: "tv", TMDBID: 7, Title: "Serie 7", CreatedAt: t0}, nil)
	if err != nil {
		t.Fatal(err)
	}
	e.tmdb.seasons[2] = season(3, day0(-400))
	e.tmdb.seasons[1] = season(2, day0(-60))
	if err := e.st.ReplaceSeason(ctx, r.ID, 2, day0(-400), []store.Episode{{RequestID: r.ID, Season: 2, Episode: 2, AirDate: day0(-390)}}, t0); err != nil {
		t.Fatal(err)
	}
	if err := e.st.SetItem(ctx, r.ID, 2, 2, store.StateSent, ""); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		e.tick(t)
		e.clock = e.clock.Add(25 * hour)
	}
	got := e.request(t, r.ID)
	if got.MetaCheckedAt.IsZero() {
		t.Error("metadata of the request of episodes only never marked as read")
	}
	if got.Followed || got.SeenSeason != 0 || !got.CompletedAt.IsZero() {
		t.Errorf("request = %+v: not followed, from no season, never completed", got)
	}
	items, _ := e.st.Items(ctx, r.ID)
	if len(items) != 1 || items[0].Season != 2 || items[0].Episode != 2 || items[0].State != store.StateSent {
		t.Errorf("items = %+v, want only the episode (2, 2) sent", items)
	}
	if rows, _ := e.st.Schedules(ctx, r.ID); len(rows) != 0 {
		t.Errorf("schedule rows = %+v, want none: the rest of the season is not searched", rows)
	}
	if len(e.proc.calls) != 0 {
		t.Errorf("searches = %+v, want none", e.proc.calls)
	}
	// The season of the episode is read again with the others of TMDB (three
	// episodes now, not the one saved); no other season is saved.
	if seasons, _ := e.st.Seasons(ctx, r.ID); len(seasons) != 1 || seasons[0].Season != 2 {
		t.Errorf("seasons = %+v, want only season 2", seasons)
	}
	if eps, _ := e.st.Episodes(ctx, r.ID); len(eps) != 3 {
		t.Errorf("episodes = %+v, want the three of TMDB", eps)
	}
}
