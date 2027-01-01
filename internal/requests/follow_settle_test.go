package requests

import (
	"context"
	"testing"
	"time"
)

// D53: «Segui la serie» on a show that is over, with every season sent,
// does not open it: by the rule of the scheduler it is done, and it stays
// completed, with no event of a reopening. A show that is on is opened, as
// before.
func TestFollowingAShowOverAndWholeKeepsItCompleted(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	for _, c := range []struct {
		status string
		open   bool
	}{{"Ended", false}, {"Canceled", false}, {"Returning Series", true}} {
		t.Run(c.status, func(t *testing.T) {
			e := newEnv(t)
			r := sentShow(t, e.st, c.status)
			before := today.Add(-time.Hour)
			if _, err := SettleCompleted(ctx, e.st, nil, r, before); err != nil {
				t.Fatal(err)
			}
			got, err := e.svc.SetFollowed(ctx, r.ID, true)
			if err != nil {
				t.Fatal(err)
			}
			if !got.Followed || got.CompletedAt.IsZero() != c.open {
				t.Errorf("after «Segui la serie»: followed %v, completed at %v; want open %v", got.Followed, got.CompletedAt, c.open)
			}
			if !c.open && !got.CompletedAt.Equal(before) {
				t.Errorf("completed at %v, want %v as before", got.CompletedAt, before)
			}
			want := []string{EventFollowed}
			if c.open {
				want = []string{EventFollowed, EventReopened}
			}
			if k := lastEvents(t, e.st, r.ID, len(want)); len(k) != len(want) || k[0] != want[0] || len(want) == 2 && k[1] != want[1] {
				t.Errorf("last events = %v, want %v", k, want)
			}
		})
	}
}

// D53: the form of the seasons (Create on a request that was there) settles
// at once too: a show over and whole, followed, stays completed.
func TestTheFormKeepsAShowOverAndWholeCompleted(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e := newEnv(t)
	e.tmdb.show.Status = "Ended"
	e.tmdb.show.Seasons = e.tmdb.show.Seasons[:2] // specials and the 1st
	r := sentShow(t, e.st, "Ended")
	if _, err := SettleCompleted(ctx, e.st, nil, r, today); err != nil {
		t.Fatal(err)
	}
	got, _, err := e.svc.Create(ctx, "tv", 7, nil, Follow())
	if err != nil {
		t.Fatal(err)
	}
	if !got.Followed || got.CompletedAt.IsZero() {
		t.Errorf("after the form: followed %v, completed at %v; want followed and completed", got.Followed, got.CompletedAt)
	}
}

// D53: «Sì, continua a seguirla» of the delete of the last season of a show
// over and whole leaves it completed, at the time it was.
func TestStayFollowedWhenDeletingASeasonKeepsItCompleted(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e := followedSeasonEnv(t, 2)
	if err := e.st.SetMeta(ctx, e.show.ID, "Ended", time.Time{}, today); err != nil {
		t.Fatal(err)
	}
	r, _ := e.st.Request(ctx, e.show.ID)
	before := today.Add(-time.Hour)
	if done, err := SettleCompleted(ctx, e.st, nil, r, before); err != nil || !done {
		t.Fatalf("not completed before the test: %v, %v", done, err)
	}
	e.d.Now = func() time.Time { return today }
	e.d.After = AfterContinue
	plan, err := e.d.PlanSeason(ctx, e.show.ID, 2, DBOnly)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.d.Execute(ctx, plan); err != nil {
		t.Fatalf("Execute: %v", err)
	}
	got, _ := e.st.Request(ctx, e.show.ID)
	if !got.Followed || got.SeenSeason != 2 || !got.CompletedAt.Equal(before) {
		t.Errorf("request = followed %v seen %d, completed at %v; want followed, seen 2, completed at %v", got.Followed, got.SeenSeason, got.CompletedAt, before)
	}
	if k := lastEvents(t, e.st, e.show.ID, 1); len(k) != 1 || k[0] != EventSeasonDeleted {
		t.Errorf("last event = %v, want %s alone", k, EventSeasonDeleted)
	}
}
