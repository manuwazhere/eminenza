package requests

import (
	"context"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/store"
)

// sentShow adds a show request of season 1 whose two episodes, aired in
// 2020, are sent, with its metadata read (status on TMDB) and not
// completed yet: Done for a show not followed, whatever the status.
func sentShow(t *testing.T, st *store.Store, status string) store.Request {
	t.Helper()
	ctx := context.Background()
	r, _, err := st.AddRequest(ctx, store.Request{Kind: "tv", TMDBID: 7, Title: "Serie Finta", Year: 2020}, []store.Item{{Season: 1}})
	if err != nil {
		t.Fatal(err)
	}
	air := time.Date(2020, 3, 1, 0, 0, 0, 0, time.UTC)
	eps := []store.Episode{{RequestID: r.ID, Season: 1, Episode: 1, AirDate: air}, {RequestID: r.ID, Season: 1, Episode: 2, AirDate: air.AddDate(0, 0, 7)}}
	if err := st.ReplaceSeason(ctx, r.ID, 1, air, eps, today); err != nil {
		t.Fatal(err)
	}
	for _, n := range []int{1, 2} {
		if err := st.SetItem(ctx, r.ID, 1, n, store.StateSent, ""); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.SetMeta(ctx, r.ID, status, time.Time{}, today); err != nil {
		t.Fatal(err)
	}
	r, err = st.Request(ctx, r.ID)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// lastEvents is the kinds of the last n events of a request.
func lastEvents(t *testing.T, st *store.Store, id int64, n int) []string {
	t.Helper()
	evs, err := st.Events(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	var kinds []string
	for _, ev := range evs {
		kinds = append(kinds, ev.Kind)
	}
	if len(kinds) > n {
		kinds = kinds[len(kinds)-n:]
	}
	return kinds
}

// R20h: «Non seguire più» settles the request at once, by the rule of the
// scheduler: a show whose backlog is sent is completed, with its event,
// in the same operation.
func TestUnfollowSettlesTheRequestAtOnce(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ctx := context.Background()
	r := sentShow(t, e.st, "Returning Series")
	if _, err := e.svc.SetFollowed(ctx, r.ID, true); err != nil {
		t.Fatal(err)
	}
	if got, _ := e.st.Request(ctx, r.ID); !got.CompletedAt.IsZero() {
		t.Fatal("a followed show that is on is completed")
	}
	got, err := e.svc.SetFollowed(ctx, r.ID, false)
	if err != nil {
		t.Fatal(err)
	}
	if !got.CompletedAt.Equal(today) {
		t.Errorf("returned request completed at %v, want %v", got.CompletedAt, today)
	}
	if saved, _ := e.st.Request(ctx, r.ID); !saved.CompletedAt.Equal(today) {
		t.Errorf("saved request completed at %v, want %v", saved.CompletedAt, today)
	}
	if k := lastEvents(t, e.st, r.ID, 2); len(k) != 2 || k[0] != EventUnfollowed || k[1] != EventDone {
		t.Errorf("last events = %v, want unfollowed then %s", k, EventDone)
	}
	// Nothing to settle: no second event.
	if _, err := e.svc.SetFollowed(ctx, r.ID, false); err != nil {
		t.Fatal(err)
	}
	if k := lastEvents(t, e.st, r.ID, 2); k[0] != EventDone || k[1] != EventUnfollowed {
		t.Errorf("last events = %v, want no second %s", k, EventDone)
	}
}

// R20h: «Smetti di seguire» of the delete of the last season settles the request
// at once too: the season left has its pack sent.
func TestStopFollowingWhenDeletingASeasonSettlesAtOnce(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e := followedSeasonEnv(t, 2)
	if err := e.st.SetMeta(ctx, e.show.ID, "Returning Series", time.Time{}, today); err != nil {
		t.Fatal(err)
	}
	e.d.Now = func() time.Time { return today }
	e.d.After = AfterStop
	plan, err := e.d.PlanSeason(ctx, e.show.ID, 2, DBOnly)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.d.Execute(ctx, plan); err != nil {
		t.Fatalf("Execute: %v", err)
	}
	r, _ := e.st.Request(ctx, e.show.ID)
	if r.Followed || !r.CompletedAt.Equal(today) {
		t.Errorf("request = followed %v, completed at %v; want not followed, completed at %v", r.Followed, r.CompletedAt, today)
	}
	if k := lastEvents(t, e.st, e.show.ID, 2); len(k) != 2 || k[0] != EventSeasonDeleted || k[1] != EventDone {
		t.Errorf("last events = %v, want %s then %s", k, EventSeasonDeleted, EventDone)
	}
}
