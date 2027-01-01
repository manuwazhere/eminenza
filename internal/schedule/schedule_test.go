package schedule

import (
	"testing"
	"time"
)

const (
	hour = time.Hour
	day  = 24 * time.Hour
)

var (
	policy = Policy{Delay: 12 * hour, Fast: 6 * hour, FastFor: 3 * day, DailyFor: 14 * day, GiveUp: 90 * day, Retry: 30 * time.Minute}
	t0     = time.Date(2026, 10, 26, 12, 0, 0, 0, time.UTC) // "today"
)

func TestReference(t *testing.T) {
	tests := []struct {
		name        string
		air, anchor time.Time
		want        time.Time
	}{
		{"aired yesterday, asked a month ago", t0.Add(-day), t0.Add(-30 * day), t0.Add(-day + 12*hour)},
		{"aired two years ago, asked today", t0.AddDate(-2, 0, 0), t0, t0},
		{"not released yet", t0.Add(30 * day), t0, t0.Add(30*day + 12*hour)},
		{"released just now, asked just before", t0, t0.Add(-hour), t0.Add(12 * hour)},
		{"delay passed exactly at the anchor", t0.Add(-12 * hour), t0, t0},
		{"unknown air date", time.Time{}, t0, t0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := policy.Reference(tt.air, tt.anchor); !got.Equal(tt.want) {
				t.Errorf("Reference = %s, want %s", got, tt.want)
			}
		})
	}
}

func TestNext(t *testing.T) {
	yesterday := t0.Add(-day)
	twoYears := t0.AddDate(-2, 0, 0)
	released := t0.Add(30 * day) // a movie not out yet
	ref := func(air, anchor time.Time) time.Time { return policy.Reference(air, anchor) }

	tests := []struct {
		name              string
		air, anchor, last time.Time
		want              time.Time
		suspended         bool
	}{
		// An episode that aired yesterday: first search 12 hours after the
		// air date, then every 6 hours.
		{"yesterday, never searched", yesterday, t0.Add(-30 * day), time.Time{}, yesterday.Add(12 * hour), false},
		{"yesterday, searched at the reference", yesterday, t0.Add(-30 * day), ref(yesterday, t0.Add(-30*day)), yesterday.Add(18 * hour), false},
		{"yesterday, asked today after the delay", yesterday, t0, time.Time{}, t0, false},

		// Aired two years ago and asked today: fast interval from today.
		{"two years ago, never searched", twoYears, t0, time.Time{}, t0, false},
		{"two years ago, searched on request", twoYears, t0, t0, t0.Add(6 * hour), false},
		{"two years ago, searched on day 4", twoYears, t0, t0.Add(4 * day), t0.Add(5 * day), false},
		{"two years ago, searched on day 20", twoYears, t0, t0.Add(20 * day), t0.Add(27 * day), false},

		// A movie not out yet: nothing before the release date plus the
		// delay, not even after a search by hand.
		{"not out, never searched", released, t0, time.Time{}, released.Add(12 * hour), false},
		{"not out, searched by hand", released, t0, t0, released.Add(12 * hour), false},
		{"not out, searched at the reference", released, t0, released.Add(12 * hour), released.Add(18 * hour), false},

		// The edges of each band, counted from the reference (= t0 here).
		{"fast band, just before its end", twoYears, t0, t0.Add(3*day - time.Second), t0.Add(3*day - time.Second + 6*hour), false},
		{"fast band ends: daily", twoYears, t0, t0.Add(3 * day), t0.Add(4 * day), false},
		{"daily band, just before its end", twoYears, t0, t0.Add(14*day - time.Second), t0.Add(15*day - time.Second), false},
		{"daily band ends: weekly", twoYears, t0, t0.Add(14 * day), t0.Add(21 * day), false},

		// The give-up limit (90 days): suspended when the next search falls at or after it.
		{"weekly, next search just before the limit", twoYears, t0, t0.Add(83*day - time.Second), t0.Add(90*day - time.Second), false},
		{"weekly, next search exactly at the limit", twoYears, t0, t0.Add(83 * day), t0.Add(90 * day), true},
		{"weekly, next search past the limit", twoYears, t0, t0.Add(88 * day), t0.Add(95 * day), true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := policy.Next(tt.air, tt.anchor, tt.last)
			if !got.Equal(tt.want) || ok == tt.suspended {
				t.Errorf("Next = %s, %v; want %s, ok=%v", got, ok, tt.want, !tt.suspended)
			}
		})
	}
}

// With no limit (0) an entry is searched for ever, once a week at the end.
func TestNextNoGiveUp(t *testing.T) {
	p := policy
	p.GiveUp = 0
	for _, age := range []time.Duration{90 * day, 365 * day, 3650 * day} {
		last := t0.Add(age)
		got, ok := p.Next(t0, t0, last)
		if !ok || !got.Equal(last.Add(7*day)) {
			t.Errorf("age %s: Next = %s, %v; want %s, true", age, got, ok, last.Add(7*day))
		}
	}
}

// A suspended entry is brought back by a search by hand: the reference
// restarts at that moment, with the fast interval and a new give-up limit.
func TestNextRestartedByHand(t *testing.T) {
	air := t0.AddDate(-1, 0, 0)
	anchor := t0.Add(-200 * day)
	last := anchor.Add(88 * day)
	if _, ok := policy.Next(air, anchor, last); ok {
		t.Fatal("setup: the entry should be suspended")
	}

	manual := t0
	at, ok := policy.Next(air, manual, manual) // the search by hand is the anchor and the last search
	if !ok || !at.Equal(manual.Add(6*hour)) {
		t.Fatalf("after the manual search: %s, %v; want %s, true", at, ok, manual.Add(6*hour))
	}
	// The new limit counts from the manual search.
	if _, ok := policy.Next(air, manual, manual.Add(83*day-time.Second)); !ok {
		t.Error("just before the new limit: suspended")
	}
	if _, ok := policy.Next(air, manual, manual.Add(83*day)); ok {
		t.Error("at the new limit: not suspended")
	}
}

// A search that could not be done is retried soon and moves nothing: the
// time of the last search is not touched, so Next gives the same answer
// after a night of failures as before it, from the same last search.
func TestNextAfterFailure(t *testing.T) {
	air := t0.AddDate(-2, 0, 0)
	last := t0.Add(2 * day) // last search that worked, in the fast band
	nextBefore, _ := policy.Next(air, t0, last)

	now := t0.Add(2*day + 8*hour)
	for i := 0; i < 16; i++ { // a night of failures
		at, ok := policy.NextAfterFailure(air, t0, now)
		if !ok || !at.Equal(now.Add(30*time.Minute)) {
			t.Fatalf("failure %d: %s, %v; want %s, true", i, at, ok, now.Add(30*time.Minute))
		}
		now = at
	}
	if after, _ := policy.Next(air, t0, last); !after.Equal(nextBefore) {
		t.Errorf("Next moved from %s to %s", nextBefore, after)
	}
	// The first search that works after the night is still in the fast band
	// (age 2 days 16 hours): the next one is 6 hours away, not a week.
	if at, _ := policy.Next(air, t0, now); !at.Equal(now.Add(6 * hour)) {
		t.Errorf("after the night: next at %s, want %s", at, now.Add(6*hour))
	}

	// Not before the release date, and suspended past the give-up limit.
	released := t0.Add(30 * day)
	if at, _ := policy.NextAfterFailure(released, t0, t0); !at.Equal(released.Add(12 * hour)) {
		t.Errorf("movie not out: retry at %s, want the reference time", at)
	}
	if _, ok := policy.NextAfterFailure(air, t0, t0.Add(90*day-29*time.Minute)); ok {
		t.Error("retry past the give-up limit: not suspended")
	}
	if _, ok := policy.NextAfterFailure(air, t0, t0.Add(90*day-31*time.Minute)); !ok {
		t.Error("retry just before the give-up limit: suspended")
	}
}
