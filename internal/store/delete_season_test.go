package store

import (
	"context"
	"errors"
	"testing"
	"time"
)

// DeleteSeason removes every row of one season of a request (items,
// episodes, reading, saved searches, schedule, grabs, imports) and nothing
// of the other seasons; the request, its events and its discarded releases
// stay.
func TestDeleteSeason(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	r, _, err := s.AddRequest(ctx, Request{Kind: "tv", TMDBID: 105, Title: "Show"}, []Item{{Season: 1}, {Season: 2}})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	for _, n := range []int{1, 2} {
		if err := s.ReplaceSeason(ctx, r.ID, n, now, []Episode{{RequestID: r.ID, Season: n, Episode: 1}}, now); err != nil {
			t.Fatal(err)
		}
		if err := s.ReplaceFound(ctx, r.ID, n, 0, []FoundRelease{{ReleaseID: "rel", Status: FoundAccepted, Title: "Show", FoundAt: now}}); err != nil {
			t.Fatal(err)
		}
		if err := s.SaveSchedule(ctx, Schedule{RequestID: r.ID, Season: n, AnchorAt: now, NextAt: now, State: ScheduleActive}); err != nil {
			t.Fatal(err)
		}
		g, err := s.AddGrab(ctx, Grab{RequestID: r.ID, Season: n, ReleaseID: "g" + string(rune('0'+n)), InfoHash: "h", Title: "Show", Method: "torrent"})
		if err != nil {
			t.Fatal(err)
		}
		if err := s.AddImport(ctx, Import{RequestID: r.ID, GrabID: g.ID, Season: n, Episode: 1, Source: "/s", Dest: "/d" + string(rune('0'+n)), Method: "hardlink"}); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.AddEvent(ctx, Event{RequestID: r.ID, Kind: "sent", Message: "inviata"}); err != nil {
		t.Fatal(err)
	}
	if err := s.Discard(ctx, r.ID, "bad", "Bad", "bloccata"); err != nil {
		t.Fatal(err)
	}

	if err := s.Tx(ctx, func(tx *Store) error { return tx.DeleteSeason(ctx, r.ID, 1) }); err != nil {
		t.Fatal(err)
	}

	seasonsIn := func(table string) []int {
		rows, err := s.q().QueryContext(ctx, `SELECT season FROM `+table+` WHERE request_id = ? ORDER BY season`, r.ID)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var out []int
		for rows.Next() {
			var n int
			rows.Scan(&n)
			out = append(out, n)
		}
		return out
	}
	for _, table := range []string{"request_items", "episodes", "seasons", "found_releases", "search_schedule", "grabs", "imports"} {
		if got := seasonsIn(table); len(got) != 1 || got[0] != 2 {
			t.Errorf("%s: seasons %v, want only 2", table, got)
		}
	}
	if _, err := s.Request(ctx, r.ID); err != nil {
		t.Errorf("request: %v", err)
	}
	if evs, _ := s.Events(ctx, r.ID); len(evs) != 1 {
		t.Errorf("events = %+v, want kept", evs)
	}
	if d, _ := s.Discarded(ctx, r.ID); len(d) != 1 {
		t.Errorf("discarded = %+v, want kept", d)
	}
	if err := s.Tx(ctx, func(tx *Store) error { return tx.DeleteSeason(ctx, r.ID, 1) }); !errors.Is(err, ErrNotFound) {
		t.Errorf("a season not asked for: %v, want ErrNotFound", err)
	}
}
