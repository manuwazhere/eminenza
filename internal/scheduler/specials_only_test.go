package scheduler

import (
	"testing"

	"github.com/manuwazhere/eminenza/internal/store"
)

// A request of specials only (made by adopting a torrent of a special for a
// show with no request) has no season: the scheduler reads its metadata,
// marks it read, and searches nothing, not even after the specials change on
// TMDB. It takes on no season, no item and no schedule row.
func TestRequestOfSpecialsOnlyIsReadAndSearchesNothing(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	r, _, err := e.st.AddRequest(ctx, store.Request{Kind: "tv", TMDBID: 7, Title: "Serie 7", CreatedAt: t0}, nil)
	if err != nil {
		t.Fatal(err)
	}
	e.tmdb.seasons[0] = season(3, day0(-400))
	e.tmdb.seasons[1] = season(2, day0(-60))
	if err := e.st.ReplaceSeason(ctx, r.ID, 0, day0(-400), []store.Episode{{RequestID: r.ID, Season: 0, Episode: 2}}, t0); err != nil {
		t.Fatal(err)
	}
	if err := e.st.SetItem(ctx, r.ID, 0, 2, store.StateSent, ""); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		e.tick(t)
		e.clock = e.clock.Add(25 * hour)
	}
	got := e.request(t, r.ID)
	if got.MetaCheckedAt.IsZero() {
		t.Error("metadata of the request of specials only never marked as read")
	}
	if got.Followed || got.SeenSeason != 0 || !got.CompletedAt.IsZero() {
		t.Errorf("request = %+v: not followed, from no season, never completed", got)
	}
	items, _ := e.st.Items(ctx, r.ID)
	if len(items) != 1 || items[0].Season != 0 || items[0].Episode != 2 || items[0].State != store.StateSent {
		t.Errorf("items = %+v, want only the special (0, 2) sent", items)
	}
	if rows, _ := e.st.Schedules(ctx, r.ID); len(rows) != 0 {
		t.Errorf("schedule rows = %+v, want none", rows)
	}
	if len(e.proc.calls) != 0 {
		t.Errorf("searches = %+v, want none", e.proc.calls)
	}
	// Season 0 is metadata like for any show: read again with the others of
	// TMDB. No other season is saved: the request has none.
	if seasons, _ := e.st.Seasons(ctx, r.ID); len(seasons) != 1 || seasons[0].Season != 0 {
		t.Errorf("seasons = %+v, want only season 0", seasons)
	}
	if evs, _ := e.st.Events(ctx, r.ID); len(evs) != 0 {
		t.Errorf("events = %+v, want none", evs)
	}
}
