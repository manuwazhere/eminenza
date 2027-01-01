package scheduler

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/config"
	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/schedule"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/store/storetest"
	"github.com/manuwazhere/eminenza/internal/tmdb"
)

const (
	hour = time.Hour
	day  = 24 * time.Hour
)

var (
	t0  = time.Date(2025, 6, 1, 12, 0, 0, 0, time.UTC)
	ctx = context.Background()
)

type call struct {
	id              int64
	season, episode int
	at              time.Time
}

// fakeProc answers ProcessItem with handle, and records the calls.
type fakeProc struct {
	clock   *time.Time
	calls   []call
	handle  func(c call) (requests.ItemResult, error)
	packs   []call // SendOverLimitPack calls
	packRes requests.ItemResult
	packErr error

	refreshes []refreshCall // RefreshBlocked calls
	refresh   func(c refreshCall) (requests.RefreshResult, error)
}

type refreshCall struct {
	request, grab int64
	at            time.Time
}

func (f *fakeProc) ProcessItem(_ context.Context, id int64, season, episode int, dry bool) (requests.ItemResult, error) {
	c := call{id, season, episode, *f.clock}
	f.calls = append(f.calls, c)
	return f.handle(c)
}

func (f *fakeProc) SendOverLimitPack(_ context.Context, id int64, season int) (requests.ItemResult, error) {
	f.packs = append(f.packs, call{id, season, 0, *f.clock})
	return f.packRes, f.packErr
}

func (f *fakeProc) RefreshBlocked(_ context.Context, requestID, grabID int64) (requests.RefreshResult, error) {
	c := refreshCall{requestID, grabID, *f.clock}
	f.refreshes = append(f.refreshes, c)
	if f.refresh == nil {
		return requests.RefreshResult{}, nil
	}
	return f.refresh(c)
}

func status(s requests.ItemStatus, note string) (requests.ItemResult, error) {
	return requests.ItemResult{Status: s, Note: note}, nil
}

func sent(title string) (requests.ItemResult, error) {
	return requests.ItemResult{Status: requests.ItemSent, Pick: &requests.Pick{Release: indexer.Release{Title: title}}}, nil
}

// fakeTMDB serves release dates of movies and seasons of one show.
type fakeTMDB struct {
	movies                 map[int]time.Time
	seasons                map[int]tmdb.Season
	status                 string // of the show; "Returning Series" when empty
	listed                 []int  // seasons the show lists; the keys of seasons when nil
	err                    error
	seasonErr              map[int]error
	calls                  int // every call
	showCalls, seasonCalls int
	onShow                 func() // called while the show is read
}

func (f *fakeTMDB) Movie(_ context.Context, id int) (tmdb.Movie, error) {
	f.calls++
	if f.err != nil {
		return tmdb.Movie{}, f.err
	}
	return tmdb.Movie{Details: tmdb.Details{ID: id, ReleaseDate: f.movies[id]}}, nil
}

func (f *fakeTMDB) Show(context.Context, int) (tmdb.Show, error) {
	f.calls++
	f.showCalls++
	if f.onShow != nil {
		f.onShow()
	}
	if f.err != nil {
		return tmdb.Show{}, f.err
	}
	sh := tmdb.Show{Status: f.status}
	if sh.Status == "" {
		sh.Status = "Returning Series"
	}
	nums := f.listed
	if nums == nil {
		for n := range f.seasons {
			nums = append(nums, n)
		}
	}
	for _, n := range nums {
		sh.Seasons = append(sh.Seasons, tmdb.SeasonSummary{Number: n})
	}
	return sh, nil
}

func (f *fakeTMDB) Season(_ context.Context, _, n int) (tmdb.Season, error) {
	f.calls++
	f.seasonCalls++
	if f.err != nil {
		return tmdb.Season{}, f.err
	}
	if err := f.seasonErr[n]; err != nil {
		return tmdb.Season{}, err
	}
	return f.seasons[n], nil
}

type env struct {
	st    *store.Store
	clock time.Time
	tmdb  *fakeTMDB
	proc  *fakeProc
	sc    *Scheduler
}

func (e *env) newScheduler() *Scheduler {
	pol := schedule.Policy{Delay: 12 * hour, Fast: 6 * hour, FastFor: 3 * day, DailyFor: 14 * day, GiveUp: 90 * day, Retry: 30 * time.Minute}
	mv := pol
	mv.GiveUp = 180 * day
	return &Scheduler{
		Store: e.st, TMDB: e.tmdb, Items: e.proc, Episode: pol, Movie: mv,
		MaxPerTick: 3, MetadataTTL: 24 * hour,
		Now: func() time.Time { return e.clock },
		Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
}

func newEnv(t *testing.T) *env {
	t.Helper()
	st := storetest.Open(t)
	t.Cleanup(func() { st.Close() })
	e := &env{st: st, clock: t0, tmdb: &fakeTMDB{movies: map[int]time.Time{}, seasons: map[int]tmdb.Season{}}}
	e.proc = &fakeProc{clock: &e.clock, handle: func(call) (requests.ItemResult, error) {
		return status(requests.ItemNotFound, "nessuna release accettata")
	}}
	e.sc = e.newScheduler()
	return e
}

// movie adds a movie request with no release found, released at air.
func (e *env) movie(t *testing.T, tmdbID int, air time.Time) store.Request {
	t.Helper()
	r, _, err := e.st.AddRequest(ctx, store.Request{Kind: "movie", TMDBID: tmdbID, Title: fmt.Sprint("Film ", tmdbID)}, []store.Item{{}})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.st.SetItem(ctx, r.ID, 0, 0, store.StateNotFound, "nessuna release accettata"); err != nil {
		t.Fatal(err)
	}
	e.tmdb.movies[tmdbID] = air
	return r
}

// show adds a show request for the given seasons, in the given state.
func (e *env) show(t *testing.T, tmdbID int, followed bool, state store.State, seasons ...int) store.Request {
	t.Helper()
	return e.showAt(t, tmdbID, followed, t0, state, seasons...)
}

// showAt is show for a request made at the given time.
func (e *env) showAt(t *testing.T, tmdbID int, followed bool, created time.Time, state store.State, seasons ...int) store.Request {
	t.Helper()
	var items []store.Item
	for _, n := range seasons {
		items = append(items, store.Item{Season: n})
	}
	r, _, err := e.st.AddRequest(ctx, store.Request{Kind: "tv", TMDBID: tmdbID, Title: fmt.Sprint("Serie ", tmdbID), Followed: followed, CreatedAt: created}, items)
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range seasons {
		if err := e.st.SetItem(ctx, r.ID, n, 0, state, ""); err != nil {
			t.Fatal(err)
		}
	}
	return r
}

// season has n episodes aired weekly from start.
func season(n int, start time.Time) tmdb.Season {
	s := tmdb.Season{}
	for i := 1; i <= n; i++ {
		s.Episodes = append(s.Episodes, tmdb.Episode{Number: i, AirDate: start.AddDate(0, 0, 7*(i-1)), Runtime: 50})
	}
	return s
}

func (e *env) row(t *testing.T, id int64, season, episode int) store.Schedule {
	t.Helper()
	r, err := e.st.Schedule(ctx, id, season, episode)
	if err != nil {
		t.Fatalf("schedule %d/%d/%d: %v", id, season, episode, err)
	}
	return r
}

func (e *env) tick(t *testing.T) Report {
	t.Helper()
	rep, err := e.sc.Tick(ctx, false)
	if err != nil {
		t.Fatalf("Tick: %v", err)
	}
	return rep
}

var long = time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC) // released long ago

// A movie with no release found is searched at once, and again when its
// next time comes; not before.
func TestMovieDueAndNotYetDue(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	m := e.movie(t, 1, long)

	rep := e.tick(t)
	if rep.Searches != 1 || len(e.proc.calls) != 1 || e.proc.calls[0].id != m.ID || e.proc.calls[0].season != 0 || e.proc.calls[0].episode != 0 {
		t.Fatalf("first round: %+v, calls %+v", rep, e.proc.calls)
	}
	row := e.row(t, m.ID, 0, 0)
	if row.Attempts != 1 || row.Failures != 0 || !row.LastAt.Equal(t0) || !row.NextAt.Equal(t0.Add(6*hour)) || row.LastResult != "not_found" || row.State != store.ScheduleActive {
		t.Errorf("row = %+v", row)
	}
	if !row.AnchorAt.Equal(t0) || !row.AirAt.Equal(long) {
		t.Errorf("anchor %s, air %s", row.AnchorAt, row.AirAt)
	}

	e.tick(t) // same moment: not due
	e.clock = t0.Add(6*hour - time.Second)
	e.tick(t)
	if len(e.proc.calls) != 1 {
		t.Fatalf("searched before its time: %+v", e.proc.calls)
	}
	e.clock = t0.Add(6 * hour)
	e.tick(t)
	if len(e.proc.calls) != 2 || e.row(t, m.ID, 0, 0).Attempts != 2 {
		t.Errorf("calls %+v, row %+v", e.proc.calls, e.row(t, m.ID, 0, 0))
	}
}

// A movie is not searched before its release date plus the delay.
func TestMovieNotReleasedYet(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	air := t0.Add(30 * day)
	m := e.movie(t, 1, air)
	e.tick(t)
	e.clock = air.Add(12*hour - time.Second)
	e.tick(t)
	if len(e.proc.calls) != 0 {
		t.Fatalf("searched before the release: %+v", e.proc.calls)
	}
	if row := e.row(t, m.ID, 0, 0); !row.NextAt.Equal(air.Add(12 * hour)) {
		t.Errorf("next = %s", row.NextAt)
	}
	e.clock = air.Add(12 * hour)
	e.tick(t)
	if len(e.proc.calls) != 1 {
		t.Errorf("calls = %+v", e.proc.calls)
	}
}

// At most SEARCH_MAX_PER_TICK searches per round, oldest first. The pause
// between two searches is not the round's but the one pace of every search
// of the app (requests.Pacer, tested there): the round does not wait.
func TestMaxPerTick(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	for i := 1; i <= 5; i++ {
		e.movie(t, i, long)
	}
	rep := e.tick(t)
	if rep.Searches != 3 || len(e.proc.calls) != 3 {
		t.Fatalf("searches = %d, calls %+v", rep.Searches, e.proc.calls)
	}
	var selected, due int
	for _, en := range rep.Entries {
		if en.Selected {
			selected++
		}
		if en.Due {
			due++
		}
	}
	if selected != 3 || due != 5 {
		t.Errorf("selected %d, due %d; want 3 and 5", selected, due)
	}

	// The two left over go in the next round; the others are not due yet.
	rep = e.tick(t)
	if rep.Searches != 2 {
		t.Errorf("second round searches = %d, want 2", rep.Searches)
	}
	ids := map[int64]bool{}
	for _, c := range e.proc.calls {
		ids[c.id] = true
	}
	if len(ids) != 5 {
		t.Errorf("movies searched: %v", ids)
	}
}

// A night with Prowlarr off: the round ends at the first failed search, the
// item is retried every 30 minutes, nothing counts as an attempt, and after
// the night it is still in the fast band.
func TestNightWithProwlarrDown(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	a := e.movie(t, 1, long)
	b := e.movie(t, 2, long)
	down := true
	e.proc.handle = func(call) (requests.ItemResult, error) {
		if down {
			return requests.ItemResult{Status: requests.ItemFailed, Err: errors.New("connection refused"), Note: "ricerca non riuscita"}, nil
		}
		return status(requests.ItemNotFound, "nessuna release accettata")
	}
	rep := e.tick(t)
	if len(e.proc.calls) != 1 || rep.Stopped == "" {
		t.Fatalf("calls %+v, stopped %q: the round should end at the first failure", e.proc.calls, rep.Stopped)
	}
	row := e.row(t, a.ID, 0, 0)
	if row.Failures != 1 || row.Attempts != 0 || !row.LastAt.IsZero() || !row.NextAt.Equal(t0.Add(30*time.Minute)) || row.LastResult != "failed" {
		t.Fatalf("row after one failure = %+v", row)
	}

	for i := 2; i <= 16; i++ { // eight hours in all
		e.clock = e.clock.Add(30 * time.Minute)
		e.tick(t)
	}
	// The round ends at each failure and the one that waited longest goes
	// next, so the two movies take turns: 16 failures, 8 each.
	for _, id := range []int64{a.ID, b.ID} {
		if row := e.row(t, id, 0, 0); row.Failures != 8 || row.Attempts != 0 || !row.LastAt.IsZero() {
			t.Fatalf("after the night: %+v", row)
		}
	}

	down = false
	e.clock = e.clock.Add(30 * time.Minute)
	rep = e.tick(t)
	if rep.Searches != 2 {
		t.Fatalf("searches = %d", rep.Searches)
	}
	row = e.row(t, a.ID, 0, 0)
	if row.Attempts != 1 || row.Failures != 0 || row.NextAt.Sub(row.LastAt) != 6*hour {
		t.Errorf("after the night, the first search that works: %+v (next should be 6h on, not a week)", row)
	}
}

// Past the give-up limit the row is suspended with the note, the item says
// so, and a search by hand starts it over.
func TestGiveUpAndRestart(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	m := e.movie(t, 1, long)
	e.tick(t) // enrolled and searched: the reference is today
	row := e.row(t, m.ID, 0, 0)
	row.LastAt, row.NextAt, row.Attempts = t0.Add(174*day), t0.Add(175*day), 40
	if err := e.st.SaveSchedule(ctx, row); err != nil {
		t.Fatal(err)
	}

	e.clock = t0.Add(175 * day)
	e.tick(t)
	row = e.row(t, m.ID, 0, 0)
	if row.State != store.ScheduleSuspended || row.LastNote != NoteSuspended || row.Attempts != 41 {
		t.Fatalf("row = %+v", row)
	}
	if items, _ := e.st.Items(ctx, m.ID); !strings.Contains(items[0].Note, NoteSuspended) || items[0].State != store.StateNotFound {
		t.Errorf("item = %+v", items[0])
	}
	calls := len(e.proc.calls)
	e.clock = e.clock.Add(30 * day)
	e.tick(t)
	if len(e.proc.calls) != calls {
		t.Fatal("a suspended row was searched")
	}
	if row := e.row(t, m.ID, 0, 0); row.State != store.ScheduleSuspended {
		t.Errorf("reconcile must keep a suspension: %+v", row)
	}

	// A search by hand: the reference restarts from that moment.
	if err := e.sc.Restart(ctx, m.ID); err != nil {
		t.Fatal(err)
	}
	row = e.row(t, m.ID, 0, 0)
	if row.State != store.ScheduleActive || row.Attempts != 0 || !row.AnchorAt.Equal(e.clock) || !row.LastAt.Equal(e.clock) || !row.NextAt.Equal(e.clock.Add(6*hour)) {
		t.Fatalf("restarted: %+v", row)
	}
	e.clock = e.clock.Add(6 * hour)
	e.tick(t)
	if len(e.proc.calls) != calls+1 {
		t.Error("the restarted row was not searched")
	}
}

// The give-up limit comes from the configuration: 90 days for episodes and
// 180 for movies, nothing else differs.
func TestPoliciesFromConfig(t *testing.T) {
	t.Parallel()
	cfg, err := config.Load(func(string) string { return "" })
	if err != nil {
		t.Fatal(err)
	}
	ep, mv := Policies(cfg)
	if ep.GiveUp != 90*day || mv.GiveUp != 180*day {
		t.Errorf("give up: episodes %s, movies %s", ep.GiveUp, mv.GiveUp)
	}
	mv.GiveUp = ep.GiveUp
	want := schedule.Policy{Delay: 12 * hour, Fast: 6 * hour, FastFor: 3 * day, DailyFor: 14 * day, GiveUp: 90 * day, Retry: 30 * time.Minute}
	if ep != want || mv != want {
		t.Errorf("episode %+v, movie %+v, want %+v", ep, mv, want)
	}
}

// What the DB holds survives a restart: a new scheduler on the same
// database goes on from the same row.
func TestRestartKeepsStateInDB(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	m := e.movie(t, 1, long)
	e.tick(t)
	e.clock = t0.Add(6 * hour)
	e.tick(t)
	if row := e.row(t, m.ID, 0, 0); row.Attempts != 2 {
		t.Fatalf("setup: %+v", row)
	}

	e.sc = e.newScheduler() // the process restarted
	e.clock = t0.Add(7 * hour)
	e.tick(t)
	if len(e.proc.calls) != 2 {
		t.Fatalf("searched again right after the restart: %+v", e.proc.calls)
	}
	e.clock = t0.Add(12 * hour)
	e.tick(t)
	row := e.row(t, m.ID, 0, 0)
	if len(e.proc.calls) != 3 || row.Attempts != 3 || !row.AnchorAt.Equal(t0) {
		t.Errorf("calls %d, row %+v", len(e.proc.calls), row)
	}
}

// Shutting down in the middle of a round: what was searched stays, the
// search in progress is canceled and its row left alone, the rest is not
// searched. (The pause between searches, where a shutdown also lands, is the
// service's: requests.Pacer.)
func TestShutdownMidRound(t *testing.T) {
	t.Parallel()
	t.Run("after a search", func(t *testing.T) {
		e := newEnv(t)
		var rows []store.Request
		for i := 1; i <= 3; i++ {
			rows = append(rows, e.movie(t, i, long))
		}
		c, cancel := context.WithCancel(ctx)
		defer cancel()
		e.proc.handle = func(call) (requests.ItemResult, error) {
			if len(e.proc.calls) == 2 { // the second search: shut down while it runs
				cancel()
				return requests.ItemResult{}, c.Err()
			}
			return status(requests.ItemNotFound, "")
		}
		rep, err := e.sc.Tick(c, false)
		if !errors.Is(err, context.Canceled) || len(e.proc.calls) != 2 {
			t.Fatalf("err %v, report %+v, calls %+v", err, rep, e.proc.calls)
		}
		if e.row(t, rows[0].ID, 0, 0).Attempts != 1 || e.row(t, rows[1].ID, 0, 0).Attempts != 0 || e.row(t, rows[2].ID, 0, 0).Attempts != 0 {
			t.Error("only the first search should be recorded")
		}
	})
	t.Run("during a search", func(t *testing.T) {
		e := newEnv(t)
		m := e.movie(t, 1, long)
		c, cancel := context.WithCancel(ctx)
		defer cancel()
		e.proc.handle = func(call) (requests.ItemResult, error) {
			cancel()
			return requests.ItemResult{}, c.Err()
		}
		_, err := e.sc.Tick(c, false)
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v", err)
		}
		row := e.row(t, m.ID, 0, 0)
		if row.Attempts != 0 || row.Failures != 0 || !row.LastAt.IsZero() || row.State != store.ScheduleActive || !row.NextAt.Equal(t0) {
			t.Errorf("the canceled search left a mark: %+v", row)
		}
	})
}

// A release sent ends the row; a pack sent ends the rows of its season, and
// the episodes in the same round are not searched.
func TestSentEndsTheRows(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	m := e.movie(t, 1, long)
	e.proc.handle = func(call) (requests.ItemResult, error) { return sent("Film.ITA") }
	rep := e.tick(t)
	if rep.Searches != 1 {
		t.Fatalf("searches = %d", rep.Searches)
	}
	if err := e.st.SetItem(ctx, m.ID, 0, 0, store.StateSent, ""); err != nil { // what ProcessItem does
		t.Fatal(err)
	}
	if _, err := e.st.Schedule(ctx, m.ID, 0, 0); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("row after a send: %v", err)
	}

	s := e.show(t, 7, false, store.StateNotFound, 1)
	e.tmdb.seasons[1] = season(3, day0(-60))
	e.proc.calls = nil
	e.proc.handle = func(c call) (requests.ItemResult, error) {
		if c.episode == 0 {
			return sent("Serie.S01.ITA")
		}
		return status(requests.ItemNotFound, "")
	}
	e.tick(t)
	if len(e.proc.calls) != 1 || e.proc.calls[0].episode != 0 {
		t.Errorf("calls = %+v: the pack goes first and covers the episodes", e.proc.calls)
	}
	if rows, _ := e.st.Schedules(ctx, s.ID); len(rows) != 0 {
		t.Errorf("rows left after the pack: %+v", rows)
	}
}

// day0 is a date relative to today, at midnight.
func day0(days int) time.Time {
	return time.Date(2025, 6, 1, 0, 0, 0, 0, time.UTC).AddDate(0, 0, days)
}

// What enters the schedule, and what leaves it: every request retries its
// backlog (what had aired when it was made); a followed show goes on with
// what airs after.
func TestEnrollment(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.sc.MaxPerTick = 100
	e.proc.handle = func(call) (requests.ItemResult, error) { return status(requests.ItemNotFound, "") }

	// Followed: season 1 over with episode 2 sent, season 2 half aired.
	f := e.show(t, 10, true, store.StatePartial, 1, 2)
	e.tmdb.seasons[1] = season(3, day0(-60)) // episodes 60, 53 and 46 days ago
	e.tmdb.seasons[2] = season(3, day0(-7))  // 7 days ago, today, in 7 days
	if err := e.st.SetItem(ctx, f.ID, 1, 2, store.StateSent, ""); err != nil {
		t.Fatal(err)
	}
	// Not followed, made today: all of season 1 is backlog, the pack too.
	nf := e.show(t, 11, false, store.StateNotFound, 1)
	// Not followed, partial, made 50 days ago: the backlog is the first two episodes.
	np := e.showAt(t, 12, false, day0(-50), store.StatePartial, 1)
	// A movie asked for and never searched.
	mv, _, _ := e.st.AddRequest(ctx, store.Request{Kind: "movie", TMDBID: 99, Title: "Film"}, []store.Item{{}})
	e.tmdb.movies[99] = long

	e.tick(t)
	got := func(id int64) string {
		rows, _ := e.st.Schedules(ctx, id)
		var out []string
		for _, r := range rows {
			out = append(out, fmt.Sprintf("%d/%d", r.Season, r.Episode))
		}
		return fmt.Sprint(out)
	}
	for _, c := range []struct {
		name string
		id   int64
		want string
	}{
		{"followed", f.ID, "[1/0 1/1 1/3 2/1 2/2]"}, // the pack too (message 540, 4: something is missing), 2/3 not aired
		{"not followed, made today", nf.ID, "[1/0 1/1 1/2 1/3]"},
		{"not followed, backlog only", np.ID, "[1/1 1/2]"},
		{"movie never searched", mv.ID, "[0/0]"},
	} {
		if g := got(c.id); g != c.want {
			t.Errorf("%s: rows %s, want %s", c.name, g, c.want)
		}
	}
	if r := e.row(t, nf.ID, 1, 0); !r.AirAt.Equal(day0(-46)) { // the last episode of season 1
		t.Errorf("the pack's air date = %s", r.AirAt)
	}
	// The first search comes by itself at the reference time.
	if r := e.row(t, mv.ID, 0, 0); !r.AnchorAt.Equal(t0) || !r.AirAt.Equal(long) || r.Attempts != 1 {
		t.Errorf("movie row = %+v: searched once, at once", r)
	}

	// The last episode of season 2 airs: after the next read of TMDB its row appears, due 12 hours on.
	e.clock = day0(7).Add(time.Hour)
	e.tick(t)
	r := e.row(t, f.ID, 2, 3)
	if !r.AirAt.Equal(day0(7)) || !r.NextAt.Equal(day0(7).Add(12*hour)) {
		t.Errorf("episode 2/3 = %+v", r)
	}

	// Unfollowed, only the backlog stays; a sent episode goes, and the pack
	// stays while something is missing.
	if err := e.st.SetFollowing(ctx, f.ID, false, 0); err != nil {
		t.Fatal(err)
	}
	if err := e.st.SetItem(ctx, nf.ID, 1, 1, store.StateSent, ""); err != nil {
		t.Fatal(err)
	}
	e.tick(t)
	if g := got(f.ID); g != "[1/0 1/1 1/3 2/1 2/2]" {
		t.Errorf("unfollowed: %s", g)
	}
	if g := got(nf.ID); g != "[1/0 1/2 1/3]" {
		t.Errorf("after episode 1 was sent: %s", g)
	}
}

// When TMDB cannot be read the rows of a request stay as they are.
func TestTMDBDownKeepsRows(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	m := e.movie(t, 1, long)
	e.tick(t)
	before := e.row(t, m.ID, 0, 0)

	e.tmdb.err = errors.New("tmdb down")
	e.clock = t0.Add(time.Hour)
	e.tick(t)
	if after := e.row(t, m.ID, 0, 0); after != before {
		t.Errorf("row changed: %+v, was %+v", after, before)
	}
	e.clock = t0.Add(7 * hour)
	if rep := e.tick(t); rep.Searches != 1 || e.row(t, m.ID, 0, 0).Attempts != 2 {
		t.Errorf("the row is still searched when due: %d searches", rep.Searches)
	}
}

// A release whose files cannot be fetched is an ordinary attempt with its
// note; one qBittorrent refused is a temporary failure.
func TestChosenResults(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	m := e.movie(t, 1, long)
	e.proc.handle = func(call) (requests.ItemResult, error) {
		return requests.ItemResult{Status: requests.ItemChosen, Err: requests.ErrNotFetched, Note: "nessuna release scaricabile"}, nil
	}
	e.tick(t)
	row := e.row(t, m.ID, 0, 0)
	if row.Attempts != 1 || row.Failures != 0 || row.LastNote != "nessuna release scaricabile" || !row.NextAt.Equal(t0.Add(6*hour)) {
		t.Errorf("not fetched: %+v", row)
	}

	e.proc.handle = func(call) (requests.ItemResult, error) {
		return requests.ItemResult{Status: requests.ItemChosen, Err: errors.New("qbittorrent down"), Note: "invio a qBittorrent non riuscito"}, nil
	}
	e.clock = t0.Add(6 * hour)
	rep := e.tick(t)
	row = e.row(t, m.ID, 0, 0)
	if row.Attempts != 1 || row.Failures != 1 || !row.LastAt.Equal(t0) || !row.NextAt.Equal(e.clock.Add(30*time.Minute)) || rep.Stopped == "" {
		t.Errorf("refused: %+v", row)
	}
}

// A row that no longer matches the request is dropped, not retried.
func TestStaleRowIsDropped(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	m := e.movie(t, 1, long)
	e.proc.handle = func(call) (requests.ItemResult, error) { return requests.ItemResult{}, requests.ErrAlreadySent }
	e.tick(t)
	if _, err := e.st.Schedule(ctx, m.ID, 0, 0); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("row = %v", err)
	}
}

// The pack over the size limit goes only when every episode of the finished
// season has been searched without success.
func TestOverLimitPackAfterEveryEpisode(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.sc.MaxPerTick = 2
	s := e.show(t, 7, true, store.StateRequested, 1)
	e.tmdb.seasons[1] = season(3, day0(-60))
	e.proc.packRes = requests.ItemResult{Status: requests.ItemSent, Pick: &requests.Pick{Release: indexer.Release{Title: "Serie.S01.BIG"}}}

	e.tick(t) // the pack and episode 1
	if len(e.proc.packs) != 0 || len(e.proc.calls) != 2 {
		t.Fatalf("after 2 searches: packs %+v, calls %+v", e.proc.packs, e.proc.calls)
	}
	if e.proc.calls[0].episode != 0 {
		t.Errorf("the pack goes first: %+v", e.proc.calls)
	}
	e.tick(t) // episodes 2 and 3
	if len(e.proc.packs) != 1 || e.proc.packs[0].season != 1 {
		t.Fatalf("packs = %+v", e.proc.packs)
	}
	if rows, _ := e.st.Schedules(ctx, s.ID); len(rows) != 0 {
		t.Errorf("rows left: %+v", rows)
	}

	// An episode found: the pack over the limit is never sent.
	e2 := newEnv(t)
	e2.show(t, 7, true, store.StateRequested, 1)
	e2.tmdb.seasons[1] = season(3, day0(-60))
	e2.proc.handle = func(c call) (requests.ItemResult, error) {
		if c.episode == 2 {
			return sent("Serie.S01E02.ITA")
		}
		return status(requests.ItemNotFound, "")
	}
	e2.tick(t)
	if len(e2.proc.packs) != 0 {
		t.Errorf("packs = %+v", e2.proc.packs)
	}
}

// A dry run says what would be searched and saves nothing.
func TestDryRun(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.proc = nil
	e.sc.Items = nil
	for i := 1; i <= 4; i++ {
		m := e.movie(t, i, long)
		if err := e.st.SetMeta(ctx, m.ID, "", long, t0); err != nil { // metadata read earlier
			t.Fatal(err)
		}
	}
	rep, err := e.sc.Tick(ctx, true)
	if err != nil || len(rep.Entries) != 4 || rep.Searches != 0 {
		t.Fatalf("%+v, %v", rep, err)
	}
	var selected, due int
	for _, en := range rep.Entries {
		if en.Selected {
			selected++
		}
		if en.Due {
			due++
		}
		if !en.Row.NextAt.Equal(t0) {
			t.Errorf("next = %s", en.Row.NextAt)
		}
	}
	if selected != 3 || due != 4 {
		t.Errorf("selected %d, due %d", selected, due)
	}
	if rows, _ := e.st.Schedules(ctx, 0); len(rows) != 0 {
		t.Errorf("a dry run saved rows: %+v", rows)
	}
	if e.tmdb.calls != 0 {
		t.Errorf("a dry run called TMDB %d times", e.tmdb.calls)
	}
	// Without a way to search a real round is an error, not a silent nothing.
	if _, err := e.sc.Tick(ctx, false); err == nil {
		t.Error("Tick without Items: want an error")
	}
}

// A dry run previews what the first real round would add: requests whose TMDB
// data was never read are listed as such, and the ones with data show when
// their first search would be. Nothing is saved and no service is called.
func TestDryRunPreview(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.proc = nil
	e.sc.Items = nil
	fresh := e.movie(t, 1, long)          // just made: no metadata yet
	read := e.movie(t, 2, t0.Add(30*day)) // metadata read: not out for 30 days
	done := e.movie(t, 3, long)           // sent: nothing to plan
	if err := e.st.SetItem(ctx, done.ID, 0, 0, store.StateSent, ""); err != nil {
		t.Fatal(err)
	}
	if err := e.st.SetMeta(ctx, read.ID, "", t0.Add(30*day), t0); err != nil {
		t.Fatal(err)
	}
	show := e.show(t, 7, true, store.StateRequested, 1) // a show with no metadata yet

	rep, err := e.sc.Tick(ctx, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Unread) != 2 || rep.Unread[0].ID != fresh.ID || rep.Unread[1].ID != show.ID {
		t.Errorf("unread = %+v, want the new movie and the new show", rep.Unread)
	}
	if len(rep.Entries) != 1 || rep.Entries[0].Request.ID != read.ID || !rep.Entries[0].New {
		t.Fatalf("entries = %+v", rep.Entries)
	}
	if en := rep.Entries[0]; !en.Row.NextAt.Equal(t0.Add(30*day+12*hour)) || en.Due || en.Selected {
		t.Errorf("the preview of the movie not out yet: %+v", en)
	}
	if rows, _ := e.st.Schedules(ctx, 0); len(rows) != 0 {
		t.Errorf("a dry run saved rows: %+v", rows)
	}
	if e.tmdb.calls != 0 {
		t.Errorf("a dry run called TMDB %d times", e.tmdb.calls)
	}
	if r := e.request(t, fresh.ID); !r.MetaCheckedAt.IsZero() {
		t.Error("a dry run read the metadata")
	}

	// A row that exists is not "new".
	if err := e.st.SaveSchedule(ctx, store.Schedule{RequestID: read.ID, AirAt: t0.Add(30 * day), AnchorAt: t0, NextAt: t0.Add(30*day + 12*hour)}); err != nil {
		t.Fatal(err)
	}
	if rep, _ = e.sc.Tick(ctx, true); len(rep.Entries) != 1 || rep.Entries[0].New {
		t.Errorf("entries = %+v", rep.Entries)
	}
}

// A request just made is searched at once, within the budget of a round (the
// pause between searches is the one pace of the app, requests.Pacer), and
// the others are left alone.
func TestTickRequestSearchesOnlyThatRequest(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	other := e.movie(t, 1, long)
	mine := e.show(t, 2, false, store.StateRequested, 1)
	e.tmdb.seasons[1] = season(8, long) // eight episodes, all out
	e.tmdb.seasons[2] = season(8, long)
	rep, err := e.sc.TickRequest(ctx, mine.ID)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Searches != 3 || len(e.proc.calls) != 3 {
		t.Fatalf("searches %d, calls %+v: the budget of a round is 3", rep.Searches, e.proc.calls)
	}
	for _, c := range e.proc.calls {
		if c.id != mine.ID {
			t.Errorf("another request was searched: %+v", c)
		}
	}
	if _, err := e.st.Schedule(ctx, other.ID, 0, 0); err != nil {
		t.Errorf("the other request was not enrolled: %v", err)
	}
	if row := e.row(t, other.ID, 0, 0); row.Attempts != 0 || !row.LastAt.IsZero() {
		t.Errorf("the other request was searched: %+v", row)
	}
	// The rest of the request, and the other one, go with the next round, as always.
	e.proc.calls = nil
	rep = e.tick(t)
	if rep.Searches != 3 {
		t.Errorf("next round searches = %d, want 3", rep.Searches)
	}
	seen := map[int64]bool{}
	for _, c := range e.proc.calls {
		seen[c.id] = true
	}
	if !seen[other.ID] && !seen[mine.ID] {
		t.Errorf("the next round searched nothing of them: %+v", e.proc.calls)
	}
}

func TestTickRequestOfAMovieNotOutYetDoesNothing(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	future := t0.Add(10 * 24 * time.Hour)
	m := e.movie(t, 3, future)
	rep, err := e.sc.TickRequest(ctx, m.ID)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Searches != 0 || len(e.proc.calls) != 0 {
		t.Errorf("a movie that is not out was searched: %+v", e.proc.calls)
	}
	// And one that is out, with the delay passed, is searched alone.
	out := e.movie(t, 4, long)
	rep, err = e.sc.TickRequest(ctx, out.ID)
	if err != nil || rep.Searches != 1 || e.proc.calls[0].id != out.ID {
		t.Errorf("searches %d, calls %+v, err %v", rep.Searches, e.proc.calls, err)
	}
}

func TestTickRequestLeavesBlockedDownloadsToTheRounds(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	r := e.movie(t, 5, long)
	rep, err := e.sc.TickRequest(ctx, r.ID)
	if err != nil || len(rep.Blocked) != 0 && rep.Blocked[0].Searched {
		t.Errorf("blocked = %+v, err %v", rep.Blocked, err)
	}
}

// A search of an episode that sends the pack of its season takes away the
// rows of the whole season (message 540, 1).
func TestAPackSentForAnEpisodeEndsTheSearchesOfItsSeason(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.tmdb.seasons[1] = season(3, day0(-60))
	e.show(t, 100, false, store.StateRequested, 1)
	e.proc.handle = func(c call) (requests.ItemResult, error) {
		if c.episode == 0 {
			return status(requests.ItemNotFound, "")
		}
		return requests.ItemResult{Status: requests.ItemSent, Pick: &requests.Pick{Season: c.season, For: c.episode, Release: indexer.Release{Title: "Serie.S01"}}}, nil
	}
	e.tick(t)
	n := 0
	for _, c := range e.proc.calls {
		if c.episode > 0 {
			n++
		}
	}
	if n != 1 {
		t.Errorf("calls = %+v, want one episode searched", e.proc.calls)
	}
}

// In a round the pack of a season is searched before its episodes, also when
// one of them was due before it (message 540, 4).
func TestThePackIsSearchedBeforeTheEpisodesOfItsSeason(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.tmdb.seasons[1] = season(3, day0(-60))
	r := e.show(t, 100, false, store.StateRequested, 1)
	e.proc.handle = func(c call) (requests.ItemResult, error) { return status(requests.ItemNotFound, "") }
	e.tick(t)
	row := e.row(t, r.ID, 1, 2)
	row.NextAt = e.clock.Add(-time.Hour)
	if err := e.st.SaveSchedule(ctx, row); err != nil {
		t.Fatal(err)
	}
	row = e.row(t, r.ID, 1, 0)
	row.NextAt = e.clock
	if err := e.st.SaveSchedule(ctx, row); err != nil {
		t.Fatal(err)
	}
	e.proc.calls = nil
	e.tick(t)
	if len(e.proc.calls) < 2 || e.proc.calls[0].episode != 0 || e.proc.calls[1].episode != 2 {
		t.Errorf("calls = %+v, want the pack, then the episode that was due first", e.proc.calls)
	}
}
