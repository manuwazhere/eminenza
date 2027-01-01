package store

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

// The migrations to 24 give every request the season it has seen: 0 for what
// is not followed and for a movie; for a followed show the most of «from
// season - 1» and the highest season it asked for. The five forms of D43 are
// each a row, with the expectation written by hand.
func TestMigrationSeenSeason(t *testing.T) {
	path := filepath.Join(t.TempDir(), "eminenza.db")
	atVersion(t, path, 22)
	if _, err := OpenExisting(path); !errors.Is(err, ErrSchemaBehind) || !strings.Contains(err.Error(), "versione 22") {
		t.Fatalf("OpenExisting at 22: %v, want ErrSchemaBehind", err)
	}
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	type row struct {
		id       int64
		kind     string
		followed int
		from     int
		seasons  []int
		want     int
	}
	rows := []row{
		{1, "tv", 0, 0, []int{1, 2}, 0},    // not followed
		{2, "tv", 0, 1, []int{1, 2, 3}, 0}, // asked for with every season, not followed
		{3, "tv", 1, 1, []int{1, 2, 3}, 3}, // «Tutte»
		{4, "tv", 1, 3, []int{3, 4}, 4},    // «Dalla stagione 3»
		{5, "tv", 1, 3, []int{1, 2}, 2},    // from 3 with the seasons before it asked for and paused: max(2, 2)
		{6, "tv", 1, 6, nil, 5},            // «Solo le nuove»: waits for the season 6, nothing asked for
		{7, "tv", 1, 5, []int{1, 2, 3}, 4}, // «Solo le nuove» with the seasons before it
		{8, "tv", 1, 0, []int{1, 2, 3}, 3}, // followed with no rule: the seasons asked for
		{9, "tv", 1, 0, nil, 0},            // followed, no season, no rule
		{10, "movie", 0, 0, nil, 0},
	}
	for _, r := range rows {
		if _, err := db.Exec(`INSERT INTO requests (id, kind, tmdb_id, title, followed, from_season, created_at, updated_at) VALUES (?, ?, ?, 'T', ?, ?, 1, 1)`,
			r.id, r.kind, 100+r.id, r.followed, r.from); err != nil {
			t.Fatal(err)
		}
		for _, n := range r.seasons {
			if _, err := db.Exec(`INSERT INTO request_items (request_id, season, episode, state, updated_at) VALUES (?, ?, 0, 'requested', 1)`, r.id, n); err != nil {
				t.Fatal(err)
			}
		}
		// the episodes of a season are not seasons asked for
		if _, err := db.Exec(`INSERT INTO request_items (request_id, season, episode, state, updated_at) VALUES (?, 9, 1, 'requested', 1)`, r.id); err != nil {
			t.Fatal(err)
		}
	}
	db.Close()
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	// 024 drops the columns of D43 that nothing reads any more.
	for _, col := range []string{"from_season", "all_seasons"} {
		if _, err := s.db.Exec(`SELECT ` + col + ` FROM requests`); err == nil {
			t.Errorf("requests.%s is still there after 024", col)
		}
	}
	for _, r := range rows {
		got, err := s.Request(context.Background(), r.id)
		if err != nil || got.SeenSeason != r.want {
			t.Errorf("request %d (%s followed %d from %d, seasons %v): seen = %d, %v, want %d", r.id, r.kind, r.followed, r.from, r.seasons, got.SeenSeason, err, r.want)
		}
	}
}

// SetFollowing turns the following on with a season seen that only goes up,
// and off with 0; RaiseSeen never lowers it; asking again for a show never
// lowers it either.
func TestSeenSeasonOnlyGoesUp(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	r, _, err := s.AddRequest(ctx, Request{Kind: "tv", TMDBID: 7, Title: "Serie"}, []Item{{Season: 1}})
	if err != nil || r.Followed || r.SeenSeason != 0 {
		t.Fatalf("new: %+v, %v", r, err)
	}
	seen := func(want int, why string) {
		t.Helper()
		got, err := s.Request(ctx, r.ID)
		if err != nil || got.SeenSeason != want {
			t.Fatalf("%s: seen = %d, %v, want %d", why, got.SeenSeason, err, want)
		}
	}
	steps := []struct {
		do   func() error
		want int
		why  string
	}{
		{func() error { return s.SetFollowing(ctx, r.ID, true, 4) }, 4, "followed at 4"},
		{func() error { return s.SetFollowing(ctx, r.ID, true, 2) }, 4, "followed again at 2: not lowered"},
		{func() error { return s.RaiseSeen(ctx, r.ID, 6) }, 6, "season 6 taken on"},
		{func() error { return s.RaiseSeen(ctx, r.ID, 5) }, 6, "5 does not lower it"},
		{func() error {
			_, _, err := s.AddRequest(ctx, Request{Kind: "tv", TMDBID: 7, Followed: true, SeenSeason: 3}, nil)
			return err
		}, 6, "asked again at 3"},
		{func() error {
			_, _, err := s.AddRequest(ctx, Request{Kind: "tv", TMDBID: 7, Followed: true, SeenSeason: 8}, nil)
			return err
		}, 8, "asked again at 8"},
		{func() error { return s.SetFollowing(ctx, r.ID, false, 9) }, 0, "unfollowed: back to 0"},
		{func() error {
			_, _, err := s.AddRequest(ctx, Request{Kind: "tv", TMDBID: 7, SeenSeason: 9}, nil)
			return err
		}, 0, "asked again not followed: stays 0"},
	}
	for _, st := range steps {
		if err := st.do(); err != nil {
			t.Fatal(st.why, err)
		}
		seen(st.want, st.why)
	}
	if err := s.SetFollowing(ctx, 999, true, 1); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown request: %v", err)
	}
	if err := s.RaiseSeen(ctx, 999, 1); !errors.Is(err, ErrNotFound) {
		t.Errorf("raise on an unknown request: %v", err)
	}
	// not followed (it was unfollowed above): raising leaves it at 0
	if err := s.RaiseSeen(ctx, r.ID, 5); err != nil {
		t.Fatal(err)
	}
	seen(0, "raised while not followed")
	// a new request that is not followed has seen nothing, whatever it says
	n, _, err := s.AddRequest(ctx, Request{Kind: "tv", TMDBID: 8, Title: "Altra", SeenSeason: 4}, []Item{{Season: 1}})
	if err != nil || n.SeenSeason != 0 {
		t.Errorf("new, not followed, seen 4: %+v, %v", n, err)
	}
}
