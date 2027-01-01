package requests_test

import (
	"context"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/scheduler"
	"github.com/manuwazhere/eminenza/internal/store"
)

const day = 24 * time.Hour

// tick is a round of a new scheduler, as after a restart; AUTO_UPGRADE is off.
func tick(t *testing.T, r *requests.RetryWorld) scheduler.Report {
	t.Helper()
	s := &scheduler.Scheduler{Store: r.Store(), TMDB: r.Svc().TMDB, Items: r.Svc(), Episode: requests.WaitBands, Movie: requests.WaitBands,
		MetadataTTL: 1000 * time.Hour, MaxPerTick: 20, Now: r.Now, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	rep, err := s.Tick(context.Background(), false)
	if err != nil {
		t.Fatal(err)
	}
	return rep
}

// inLibrary is a world with the three episodes taken one by one with
// MagnetoDue silent (or not), and imported.
func inLibrary(t *testing.T, quality string, gib float64, silent bool) *requests.RetryWorld {
	t.Helper()
	r := requests.NewRetryWorld(t)
	r.Silent(silent)
	for e := 1; e <= 3; e++ {
		r.Finds(t, e, quality, "A", gib, false)
	}
	for range 4 {
		tick(t, r)
		r.Lands(t)
	}
	is(t, r, "there first", "1A 2A 3A")
	return r
}

func is(t *testing.T, r *requests.RetryWorld, when, library string) {
	t.Helper()
	if got := r.Library(t); got != library {
		t.Fatalf("%s: the library is %q, want %q (sent %q)", when, got, library, r.Sent(t))
	}
}

// What the first search again takes, and whether the item is still searched.
func TestATitleMarked2160IsSearchedAgain(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name    string
		quality string
		gib     float64
		first   bool // an indexer silent when the episodes were taken
		again   bool // and now
		act     func(t *testing.T, r *requests.RetryWorld)
		want    string // the library after a day of rounds
		rows    int    // still searched again
	}{
		{"lighter by a quarter", "2160p", 60, true, false, func(t *testing.T, r *requests.RetryWorld) { r.Finds(t, 1, "2160p", "B", 45, false) }, "1B 2A 3A", 0},
		{"lighter by less", "2160p", 60, true, false, func(t *testing.T, r *requests.RetryWorld) { r.Finds(t, 1, "2160p", "B", 46, false) }, "1A 2A 3A", 0},
		{"nothing, all answered", "2160p", 60, true, false, nil, "1A 2A 3A", 0},
		{"nothing, still silent", "2160p", 60, true, true, nil, "1A 2A 3A", 3},
		{"a 1080p within the limit", "2160p", 60, true, false, func(t *testing.T, r *requests.RetryWorld) { r.Finds(t, 1, "1080p", "B", 2, false) }, "1A 2A 3A", 0},
		{"all had answered at first", "2160p", 60, false, false, func(t *testing.T, r *requests.RetryWorld) { r.Finds(t, 1, "2160p", "B", 45, false) }, "1A 2A 3A", 0},
		{"no longer marked", "2160p", 60, true, true, func(t *testing.T, r *requests.RetryWorld) {
			r.Finds(t, 1, "2160p", "B", 45, false)
			r.Quality(t, 0)
		}, "1A 2A 3A", 0},
		{"no room", "2160p", 60, true, true, func(t *testing.T, r *requests.RetryWorld) {
			r.Finds(t, 1, "2160p", "B", 45, false)
			r.Free(144)
		}, "1A 2A 3A", 3},
		{"room for both", "2160p", 60, true, true, func(t *testing.T, r *requests.RetryWorld) {
			r.Finds(t, 1, "2160p", "B", 45, false)
			r.Free(146)
		}, "1B 2A 3A", 3},
		{"chosen by hand", "2160p", 60, true, true, func(t *testing.T, r *requests.RetryWorld) {
			r.Chooses(t, r.Finds(t, 1, "1080p", "H", 2, false), 1)
			for _, g := range must(r.Store().GrabsOfMethod(context.Background(), "torrent")) {
				if g.State == store.GrabReplaced && len(g.Silent) > 0 {
					t.Error("the one replaced by a person is still marked: back in its place it would be searched again")
				}
			}
			r.Lands(t)
			r.Finds(t, 1, "2160p", "B", 45, false)
		}, "1H 2A 3A", 2},
		{"below, the 2160p over the limit", "1080p", 2, true, false, func(t *testing.T, r *requests.RetryWorld) { r.Finds(t, 1, "2160p", "B", 60, false) }, "1B 2A 3A", 0},
		{"below, heavy and still silent", "1080p", 2, true, true, func(t *testing.T, r *requests.RetryWorld) { r.Finds(t, 1, "2160p", "B", 60, false) }, "1B 2A 3A", 3},
		{"below, all had answered at first", "1080p", 2, false, false, func(t *testing.T, r *requests.RetryWorld) { r.Finds(t, 1, "2160p", "B", 60, false) }, "1A 2A 3A", 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			r := inLibrary(t, c.quality, c.gib, c.first)
			r.Silent(c.again)
			if c.act != nil {
				c.act(t, r)
			}
			for range 6 { // under a day
				r.Forward(time.Hour)
				tick(t, r)
				r.Lands(t)
			}
			r.Restart()
			tick(t, r)
			is(t, r, "after the searches", c.want)
			if got := len(r.Rows(t)); got != c.rows {
				t.Errorf("%d rows still searched again, want %d: %+v", got, c.rows, r.Rows(t))
			}
		})
	}
}

// The first search is SEARCH_RETRY_MINUTES after the send, the others in the
// bands counted from it, never after 14 days: also for the lighter one taken
// meanwhile.
func TestTheSearchesAgainFollowTheBandsAndEnd(t *testing.T) {
	t.Parallel()
	r := inLibrary(t, "2160p", 60, true)
	sent := r.Now()
	tick(t, r)
	row := r.Rows(t)[1]
	if want := sent.Add(30 * time.Minute); !row.NextAt.Equal(want) {
		t.Fatalf("first search again at %s, want %s", row.NextAt, want)
	}
	if want := "In libreria in 2160p, 60,0 GiB. MagnetoDue non aveva risposto: cerco una versione più leggera"; row.LastNote != want {
		t.Errorf("note %q, want %q", row.LastNote, want)
	}
	r.Forward(30 * time.Minute)
	tick(t, r)
	if at := r.Rows(t)[1].NextAt; !at.Equal(r.Now().Add(6 * time.Hour)) {
		t.Errorf("then at %s, want in 6 hours from %s", at, r.Now())
	}
	r.Forward(4 * day)
	r.Finds(t, 1, "2160p", "B", 40, false)
	tick(t, r)
	r.Lands(t)
	tick(t, r)
	is(t, r, "after four days", "1B 2A 3A")
	if at := r.Rows(t)[1].NextAt; !at.Equal(r.Now().Add(day)) {
		t.Errorf("the lighter one is searched at %s, want a day after %s", at, r.Now())
	}
	r.Forward(10 * day)
	r.Finds(t, 1, "2160p", "C", 20, false)
	n := r.Searches()
	tick(t, r)
	if len(r.Rows(t)) != 0 || r.Searches() != n {
		t.Errorf("after 14 days: %d rows, %d searches more", len(r.Rows(t)), r.Searches()-n)
	}
	is(t, r, "at the end", "1B 2A 3A")
}

// A 2160p pack takes the place of all the episodes, in one download and before
// any of them alone, when none is of a person or on its way.
func TestAPack2160TakesThePlaceOfAllTheEpisodes(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name    string
		quality string
		gib     float64
		act     func(t *testing.T, r *requests.RetryWorld)
		want    string
		one     bool // sent as one download
	}{
		{"all below", "1080p", 2, func(t *testing.T, r *requests.RetryWorld) {
			r.Finds(t, 1, "2160p", "B", 20, false)
			r.Finds(t, 0, "2160p", "P", 60, false)
		}, "1P 2P 3P", true},
		{"one by hand", "1080p", 2, func(t *testing.T, r *requests.RetryWorld) {
			r.Chooses(t, r.Finds(t, 2, "1080p", "H", 2, false), 2)
			r.Lands(t)
			r.Finds(t, 0, "2160p", "P", 60, false)
		}, "1A 2H 3A", false},
		{"one on its way", "1080p", 2, func(t *testing.T, r *requests.RetryWorld) {
			r.Chooses(t, r.Finds(t, 2, "1080p", "H", 2, false), 2)
			r.Finds(t, 0, "2160p", "P", 60, false)
			r.Forward(time.Hour)
			tick(t, r)
			if got := r.Sent(t); strings.Contains(got, "P") {
				t.Errorf("sent %q with one on its way", got)
			}
		}, "1A 2H 3A", false},
		{"one missing in its files", "1080p", 2, func(t *testing.T, r *requests.RetryWorld) { r.Finds(t, 0, "2160p", "P", 60, false, 2) }, "1A 2A 3A", false},
		{"one missing, told by the magnet", "1080p", 2, func(t *testing.T, r *requests.RetryWorld) { r.Finds(t, 0, "2160p", "P", 60, true, 2) }, "1A 2A 3A", true},
		{"heavier than those in 2160p", "2160p", 60, func(t *testing.T, r *requests.RetryWorld) { r.Finds(t, 0, "2160p", "P", 46, false) }, "1A 2A 3A", false},
		{"lighter than those in 2160p", "2160p", 60, func(t *testing.T, r *requests.RetryWorld) { r.Finds(t, 0, "2160p", "P", 45, false) }, "1P 2P 3P", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			r := inLibrary(t, c.quality, c.gib, true)
			before := r.Sent(t)
			c.act(t, r)
			for range 3 {
				r.Forward(time.Hour)
				tick(t, r)
				r.Lands(t)
			}
			is(t, r, "after the searches", c.want)
			if got := strings.TrimPrefix(r.Sent(t), before); (len(strings.Fields(got)) > 0 && !strings.Contains(got, "B") && !strings.Contains(got, "H")) != c.one {
				t.Errorf("sent then %q, one pack alone %v", got, c.one)
			}
			for _, g := range must(r.Store().ActiveGrabs(context.Background())) {
				if g.Season == 1 && g.State != store.GrabImported {
					t.Errorf("%s is left %s %q", g.Title, g.State, g.Note)
				}
			}
		})
	}
}

func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}

// With a download of the season still on its way nothing is searched, and the
// search that every indexer answers is not used up: the pack goes at the end.
func TestTheSeasonWaitsForItsDownloads(t *testing.T) {
	t.Parallel()
	start := func(t *testing.T) *requests.RetryWorld {
		r := requests.NewRetryWorld(t)
		r.Silent(true)
		for e := 1; e <= 3; e++ {
			r.Finds(t, e, "1080p", "A", 2, false)
		}
		tick(t, r)
		r.Holds(t, 3, true)
		r.Lands(t)
		is(t, r, "one on its way", "1A 2A")
		r.Silent(false)
		return r
	}
	waits := func(t *testing.T, r *requests.RetryWorld) {
		t.Helper()
		n := r.Searches()
		tick(t, r)
		if rows := r.Rows(t); r.Searches() != n || len(rows) != 2 || rows[1].NextAt.After(r.Now()) {
			t.Fatalf("%d searches with one on its way, rows %+v", r.Searches()-n, rows)
		}
	}
	t.Run("the last one ends", func(t *testing.T) {
		t.Parallel()
		r := start(t)
		r.Finds(t, 0, "2160p", "P", 60, false)
		r.Forward(time.Hour)
		waits(t, r)
		r.Holds(t, 3, false)
		r.Lands(t)
		tick(t, r)
		r.Lands(t)
		is(t, r, "after the last import", "1P 2P 3P")
	})
	t.Run("the last one is blocked", func(t *testing.T) {
		t.Parallel()
		r := start(t)
		r.Finds(t, 1, "2160p", "B", 60, false)
		r.Blocks(t, 3)
		r.Forward(23 * time.Hour)
		waits(t, r)
		r.Forward(2 * time.Hour)
		tick(t, r)
		r.Lands(t)
		is(t, r, "after a day", "1B 2A")
	})
}

// The 14 days count from the last send of the season.
func TestTheEndCountsFromTheLastSendOfTheSeason(t *testing.T) {
	t.Parallel()
	r := requests.NewRetryWorld(t)
	r.Silent(true)
	r.Finds(t, 1, "1080p", "A", 2, false)
	tick(t, r)
	r.Lands(t)
	r.Forward(10 * day)
	r.Finds(t, 2, "1080p", "A", 2, false)
	tick(t, r)
	r.Lands(t)
	is(t, r, "after ten days", "1A 2A")
	r.Forward(5 * day)
	tick(t, r)
	if n := len(r.Rows(t)); n != 2 {
		t.Errorf("15 days after the first send, 5 after the last: %d rows, want 2", n)
	}
	r.Forward(9 * day)
	tick(t, r)
	if n := len(r.Rows(t)); n != 0 {
		t.Errorf("14 days after the last send: %d rows, want none", n)
	}
}
