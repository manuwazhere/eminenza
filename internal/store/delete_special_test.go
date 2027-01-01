package store

import (
	"context"
	"slices"
	"testing"
	"time"
)

// DeleteSpecial removes the item, the saved searches and the schedule row of
// one special, and the grabs and imports it is given; everything of the other
// specials and of the seasons stays, and so do the saved episodes of season 0,
// the events and the request. A grab or an import it is not given stays too,
// and one of another season is never removed even when it is given.
func TestDeleteSpecial(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	r, _, err := s.AddRequest(ctx, Request{Kind: "tv", TMDBID: 105, Title: "Show"}, []Item{{Season: 1}})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	if err := s.ReplaceSeason(ctx, r.ID, 0, now, []Episode{{RequestID: r.ID, Season: 0, Episode: 5}, {RequestID: r.ID, Season: 0, Episode: 6}}, now); err != nil {
		t.Fatal(err)
	}
	grabs := map[string]Grab{}
	for i, c := range []struct{ season, episode int }{{0, 5}, {0, 6}, {0, 5}, {1, 0}} {
		key := string(rune('a' + i))
		if c.season == 0 {
			if err := s.SetItem(ctx, r.ID, c.season, c.episode, StateSent, ""); err != nil {
				t.Fatal(err)
			}
			if err := s.ReplaceFound(ctx, r.ID, c.season, c.episode, []FoundRelease{{ReleaseID: "rel" + key, Status: FoundAccepted, Title: "Show", FoundAt: now}}); err != nil {
				t.Fatal(err)
			}
			if err := s.SaveSchedule(ctx, Schedule{RequestID: r.ID, Season: c.season, Episode: c.episode, AnchorAt: now, NextAt: now, State: ScheduleActive}); err != nil {
				t.Fatal(err)
			}
		}
		g, err := s.AddGrab(ctx, Grab{RequestID: r.ID, Season: c.season, Episode: c.episode, ReleaseID: "g" + key, InfoHash: key, Title: "Show", Method: "torrent"})
		if err != nil {
			t.Fatal(err)
		}
		grabs[key] = g
		if err := s.AddImport(ctx, Import{RequestID: r.ID, GrabID: g.ID, Season: c.season, Episode: c.episode, Source: "/s" + key, Dest: "/d" + key, Method: "hardlink"}); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.AddEvent(ctx, Event{RequestID: r.ID, Kind: "sent", Message: "inviata"}); err != nil {
		t.Fatal(err)
	}
	imports, _ := s.Imports(ctx, r.ID)
	importOf := func(dest string) int64 {
		for _, im := range imports {
			if im.Dest == dest {
				return im.ID
			}
		}
		t.Fatalf("no import %s", dest)
		return 0
	}

	// The grab «a» and its import go; «c» is of the same special but is not
	// given, and «d» (season 1) is given by mistake: both stay.
	err = s.Tx(ctx, func(tx *Store) error {
		return tx.DeleteSpecial(ctx, r.ID, 5, []int64{grabs["a"].ID, grabs["d"].ID}, []int64{importOf("/da"), importOf("/dd")})
	})
	if err != nil {
		t.Fatal(err)
	}
	rows := func(table string) (out []int) {
		q, err := s.q().QueryContext(ctx, `SELECT season*100+episode FROM `+table+` WHERE request_id = ? ORDER BY 1`, r.ID)
		if err != nil {
			t.Fatal(err)
		}
		defer q.Close()
		for q.Next() {
			var n int
			q.Scan(&n)
			out = append(out, n)
		}
		return out
	}
	if got := rows("episodes"); !slices.Equal(got, []int{5, 6}) {
		t.Errorf("episodes = %v, want both saved", got)
	}
	for table, want := range map[string][]int{
		"request_items":   {6, 100}, // (1,0) is the item of season 1, made with the request
		"found_releases":  {6},
		"search_schedule": {6},
	} {
		if got := rows(table); !slices.Equal(got, want) {
			t.Errorf("%s = %v, want %v", table, got, want)
		}
	}
	if got := rows("grabs"); !slices.Equal(got, []int{5, 6, 100}) {
		t.Errorf("grabs = %v, want a gone, c (not given), b and d (season 1) kept", got)
	}
	if got := rows("imports"); !slices.Equal(got, []int{5, 6, 100}) {
		t.Errorf("imports = %v, want da gone, dc, db and dd kept", got)
	}
	if _, err := s.Request(ctx, r.ID); err != nil {
		t.Errorf("request: %v", err)
	}
	if evs, _ := s.Events(ctx, r.ID); len(evs) != 1 {
		t.Errorf("events = %+v, want kept", evs)
	}
	if err := s.DeleteSpecial(ctx, r.ID, 0, nil, nil); err == nil {
		t.Error("episode 0 is no special")
	}
}
