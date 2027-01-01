package scheduler

import (
	"context"
	"testing"
)

type countMatcher struct{ n int }

func (c *countMatcher) MatchPending(context.Context) { c.n++ }

// A round matches the packs in absolute numbering waiting for it (G2-5); a
// dry run and the round of a single request do not.
func TestRoundMatchesAbsolutePacks(t *testing.T) {
	e := newEnv(t)
	m := &countMatcher{}
	e.sc.Absolute = m
	e.tick(t)
	if m.n != 1 {
		t.Fatalf("matched %d times after a round, want 1", m.n)
	}
	if _, err := e.sc.Tick(ctx, true); err != nil {
		t.Fatal(err)
	}
	r := e.movie(t, 11, e.clock.AddDate(0, -1, 0))
	if _, err := e.sc.TickRequest(ctx, r.ID); err != nil {
		t.Fatal(err)
	}
	if m.n != 1 {
		t.Errorf("matched %d times, want 1: a dry run or a round of one request matched", m.n)
	}
}
