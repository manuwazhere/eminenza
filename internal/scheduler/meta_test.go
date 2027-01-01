package scheduler

import (
	"bytes"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/store"
)

func (e *env) request(t *testing.T, id int64) store.Request {
	t.Helper()
	r, err := e.st.Request(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func (e *env) episodes(t *testing.T, id int64) string {
	t.Helper()
	eps, err := e.st.Episodes(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, ep := range eps {
		out = append(out, fmt.Sprintf("%d/%d@%s", ep.Season, ep.Episode, ep.AirDate.UTC().Format("01-02")))
	}
	return strings.Join(out, " ")
}

func (e *env) sendEpisodes(t *testing.T, id int64, season int, numbers ...int) {
	t.Helper()
	for _, n := range numbers {
		if err := e.st.SetItem(ctx, id, season, n, store.StateSent, ""); err != nil {
			t.Fatal(err)
		}
	}
}

// TMDB is read once per METADATA_REFRESH_HOURS, not at every round; each
// season is rewritten whole, and what TMDB dropped or moved follows.
func TestRefreshOncePerTTL(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	s := e.show(t, 7, true, store.StateRequested, 1)
	e.tmdb.seasons[1] = season(3, day0(-30)) // 30, 23 and 16 days ago
	e.tick(t)
	if e.tmdb.showCalls != 1 || e.tmdb.seasonCalls != 1 {
		t.Fatalf("calls: show %d, season %d", e.tmdb.showCalls, e.tmdb.seasonCalls)
	}
	r := e.request(t, s.ID)
	if !r.MetaCheckedAt.Equal(t0) || r.TMDBStatus != "Returning Series" {
		t.Errorf("request = %+v", r)
	}
	if got := e.episodes(t, s.ID); got != "1/1@05-02 1/2@05-09 1/3@05-16" {
		t.Errorf("episodes = %s", got)
	}
	if sn, _ := e.st.Seasons(ctx, s.ID); len(sn) != 1 || !sn[0].RefreshedAt.Equal(t0) {
		t.Errorf("seasons = %+v", sn)
	}

	for _, wait := range []time.Duration{time.Hour, 23 * hour} {
		e.clock = t0.Add(wait)
		e.tick(t)
	}
	if e.tmdb.showCalls != 1 || e.tmdb.seasonCalls != 1 {
		t.Fatalf("TMDB was read again before the time: show %d, season %d", e.tmdb.showCalls, e.tmdb.seasonCalls)
	}

	// A day later it is read again: episode 3 is gone, episode 1 moved.
	moved := season(2, day0(-30))
	moved.Episodes[0].AirDate = day0(-29)
	e.tmdb.seasons[1] = moved
	e.clock = t0.Add(24 * hour)
	e.tick(t)
	if e.tmdb.showCalls != 2 || e.tmdb.seasonCalls != 2 {
		t.Fatalf("calls: show %d, season %d", e.tmdb.showCalls, e.tmdb.seasonCalls)
	}
	if got := e.episodes(t, s.ID); got != "1/1@05-03 1/2@05-09" {
		t.Errorf("episodes after the rewrite = %s", got)
	}
	if _, err := e.st.Schedule(ctx, s.ID, 1, 3); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("the row of the dropped episode is still there: %v", err)
	}
	if row := e.row(t, s.ID, 1, 1); !row.AirAt.Equal(day0(-29)) {
		t.Errorf("the row did not follow the new date: %+v", row)
	}
}

// A TMDB that fails leaves the saved data alone, is asked again only after
// a while, and does not stop the searches: the plan is in the database.
func TestRefreshFailure(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	s := e.show(t, 7, true, store.StateRequested, 1)
	e.tmdb.seasons[1] = season(2, day0(-30))
	e.tick(t)
	before := e.episodes(t, s.ID)

	e.tmdb.seasonErr = map[int]error{1: errors.New("HTTP 503")}
	e.clock = t0.Add(24 * hour)
	e.tick(t)
	if e.tmdb.seasonCalls != 2 || e.episodes(t, s.ID) != before {
		t.Fatalf("season calls %d, episodes %s", e.tmdb.seasonCalls, e.episodes(t, s.ID))
	}
	if r := e.request(t, s.ID); !r.MetaCheckedAt.Equal(t0) {
		t.Errorf("a failed read counts as read: %s", r.MetaCheckedAt)
	}
	e.clock = t0.Add(24*hour + 10*time.Minute)
	e.tick(t)
	if e.tmdb.seasonCalls != 2 {
		t.Errorf("asked again after 10 minutes: %d calls", e.tmdb.seasonCalls)
	}
	e.tmdb.seasonErr = nil
	e.clock = t0.Add(24*hour + 30*time.Minute)
	e.tick(t)
	if e.tmdb.seasonCalls != 3 {
		t.Fatalf("season calls = %d, want a new try after 30 minutes", e.tmdb.seasonCalls)
	}
	if r := e.request(t, s.ID); !r.MetaCheckedAt.Equal(e.clock) {
		t.Errorf("checked at %s", r.MetaCheckedAt)
	}

	// TMDB off altogether: the due rows are still searched.
	e.tmdb.err = errors.New("tmdb down")
	e.clock = t0.Add(60 * hour)
	calls := len(e.proc.calls)
	rep := e.tick(t)
	if rep.Searches == 0 || len(e.proc.calls) == calls {
		t.Errorf("nothing searched with TMDB off: %+v", rep)
	}
}

// A followed show takes on the seasons that appear past the last one it has
// seen; one that has seen them all, or that is not followed, does not.
func TestNewSeason(t *testing.T) {
	t.Parallel()
	setup := func(t *testing.T, followed, all bool) (*env, store.Request) {
		e := newEnv(t)
		s := e.show(t, 7, followed, store.StateRequested, 1)
		if followed && !all {
			// It has seen the two seasons TMDB lists below.
			if err := e.st.SetFollowing(ctx, s.ID, true, 2); err != nil {
				t.Fatal(err)
			}
		}
		e.tmdb.seasons[0] = season(1, day0(-100)) // specials: never taken
		e.tmdb.seasons[1] = season(2, day0(-30))
		e.tmdb.seasons[2] = season(2, day0(-5))
		e.tmdb.listed = []int{0, 1, 2}
		e.tick(t)
		return e, s
	}
	items := func(e *env, id int64) string {
		its, _ := e.st.Items(ctx, id)
		var out []string
		for _, it := range its {
			if it.Episode == 0 {
				out = append(out, fmt.Sprintf("%d:%s", it.Season, it.State))
			}
		}
		return strings.Join(out, " ")
	}

	t.Run("followed, the season not seen", func(t *testing.T) {
		e, s := setup(t, true, true)
		if got := items(e, s.ID); got != "1:requested 2:requested" {
			t.Fatalf("items = %s", got)
		}
		its, _ := e.st.Items(ctx, s.ID)
		if its[1].Note != "nuova stagione" {
			t.Errorf("note = %q", its[1].Note)
		}
		evs, _ := e.st.Events(ctx, s.ID)
		if len(evs) != 1 || evs[0].Kind != EventNewSeason || !strings.Contains(evs[0].Message, "2") {
			t.Errorf("events = %+v", evs)
		}
		// Its episodes are read and scheduled in the same round.
		if !strings.Contains(e.episodes(t, s.ID), "2/1@05-27 2/2@06-03") {
			t.Errorf("episodes = %s", e.episodes(t, s.ID))
		}
		if _, err := e.st.Schedule(ctx, s.ID, 2, 1); err != nil {
			t.Errorf("no row for the new season: %v", err)
		}
	})
	t.Run("followed, every season seen", func(t *testing.T) {
		e, s := setup(t, true, false)
		if got := items(e, s.ID); got != "1:requested" {
			t.Errorf("items = %s", got)
		}
	})
	t.Run("not followed", func(t *testing.T) {
		e, s := setup(t, false, true)
		if got := items(e, s.ID); got != "1:requested" {
			t.Errorf("items = %s", got)
		}
	})
}

// An ended show with every season sent is completed, and left alone; it is
// reopened if TMDB says it is on again or a new season shows up.
func TestCompletionAndReopening(t *testing.T) {
	t.Parallel()
	setup := func(t *testing.T, status string) (*env, store.Request) {
		e := newEnv(t)
		s := e.show(t, 7, true, store.StateRequested, 1, 2)
		e.tmdb.status = status
		e.tmdb.seasons[1] = season(2, day0(-60))
		e.tmdb.seasons[2] = season(2, day0(-30))
		e.sc.MaxPerTick = 100
		e.tick(t) // reads the metadata
		return e, s
	}

	t.Run("ended, all sent", func(t *testing.T) {
		e, s := setup(t, "Ended")
		e.sendEpisodes(t, s.ID, 1, 1, 2)
		e.sendEpisodes(t, s.ID, 2, 1) // 2/2 not yet
		e.tick(t)
		if !e.request(t, s.ID).CompletedAt.IsZero() {
			t.Fatal("completed with an episode missing")
		}
		e.sendEpisodes(t, s.ID, 2, 2)
		e.clock = t0.Add(time.Hour)
		e.tick(t)
		r := e.request(t, s.ID)
		if !r.CompletedAt.Equal(e.clock) {
			t.Fatalf("completed at %s", r.CompletedAt)
		}
		evs, _ := e.st.Events(ctx, s.ID)
		if len(evs) != 1 || evs[0].Kind != EventDone || evs[0].Message != "ricerca conclusa: serie conclusa e tutte le stagioni inviate" {
			t.Errorf("events = %+v", evs)
		}
		if rows, _ := e.st.Schedules(ctx, s.ID); len(rows) != 0 {
			t.Errorf("rows of a completed request: %+v", rows)
		}
		// Left alone: later rounds read only the show, never its seasons.
		seasons := e.tmdb.seasonCalls
		e.clock = t0.Add(30 * hour)
		e.tick(t)
		if e.tmdb.seasonCalls != seasons || e.request(t, s.ID).CompletedAt.IsZero() {
			t.Errorf("season calls %d (was %d), request %+v", e.tmdb.seasonCalls, seasons, e.request(t, s.ID))
		}
		if e.tmdb.showCalls < 2 {
			t.Error("the status was not checked again")
		}

		// TMDB says it is on again: reopened, and its seasons read again.
		e.tmdb.status = "Returning Series"
		e.tmdb.seasons[2] = season(3, day0(-30))
		e.clock = t0.Add(60 * hour)
		e.tick(t)
		r = e.request(t, s.ID)
		if !r.CompletedAt.IsZero() || r.TMDBStatus != "Returning Series" {
			t.Fatalf("not reopened: %+v", r)
		}
		evs, _ = e.st.Events(ctx, s.ID)
		if len(evs) != 2 || evs[1].Kind != EventReopened || !strings.HasPrefix(evs[1].Message, "ricerca riaperta: ") || !strings.Contains(evs[1].Message, "Returning Series") {
			t.Errorf("events = %+v", evs)
		}
		if _, err := e.st.Schedule(ctx, s.ID, 2, 3); err != nil {
			t.Errorf("the new episode is not scheduled: %v", err)
		}
	})

	t.Run("not over", func(t *testing.T) {
		e, s := setup(t, "Returning Series")
		e.sendEpisodes(t, s.ID, 1, 1, 2)
		e.sendEpisodes(t, s.ID, 2, 1, 2)
		e.tick(t)
		if !e.request(t, s.ID).CompletedAt.IsZero() {
			t.Error("a show still on is not completed")
		}
	})

	t.Run("a season sent as a pack", func(t *testing.T) {
		e, s := setup(t, "Canceled")
		e.sendEpisodes(t, s.ID, 1, 1, 2)
		if _, err := e.st.AddGrab(ctx, store.Grab{RequestID: s.ID, Season: 2, Episode: 0, ReleaseID: "pack", InfoHash: "abc", Title: "Serie.S02", Method: "magnet"}); err != nil {
			t.Fatal(err)
		}
		e.tick(t)
		if e.request(t, s.ID).CompletedAt.IsZero() {
			t.Error("a canceled show with a pack and the episodes sent is completed")
		}
	})

	t.Run("a new season reopens it", func(t *testing.T) {
		e, s := setup(t, "Ended")
		e.sendEpisodes(t, s.ID, 1, 1, 2)
		e.sendEpisodes(t, s.ID, 2, 1, 2)
		e.tick(t)
		if e.request(t, s.ID).CompletedAt.IsZero() {
			t.Fatal("setup: not completed")
		}
		e.tmdb.seasons[3] = season(2, day0(-1)) // still "Ended" by mistake, but a season is there
		e.tmdb.listed = []int{1, 2, 3}
		e.clock = t0.Add(30 * hour)
		e.tick(t)
		if !e.request(t, s.ID).CompletedAt.IsZero() {
			t.Fatal("not reopened by the new season")
		}
		its, _ := e.st.Items(ctx, s.ID)
		if its[len(its)-1].Season != 3 {
			t.Errorf("items = %+v", its)
		}
		evs, _ := e.st.Events(ctx, s.ID)
		var kinds []string
		for _, ev := range evs {
			kinds = append(kinds, ev.Kind)
		}
		if fmt.Sprint(kinds) != fmt.Sprint([]string{EventDone, EventNewSeason, EventReopened}) {
			t.Errorf("events = %v", kinds)
		}
	})
}

// qBittorrent refusing the same item more than 10 times in a row is logged as
// an error, from the eleventh time; the retry stays every 30 minutes.
func TestRefusedManyTimes(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	var logs bytes.Buffer
	e.sc.Log = slog.New(slog.NewTextHandler(&logs, nil))
	m := e.movie(t, 1, long)
	e.proc.handle = func(call) (requests.ItemResult, error) {
		return requests.ItemResult{Status: requests.ItemChosen, Err: errors.New("qbittorrent down"), Note: "invio a qBittorrent non riuscito"}, nil
	}
	for i := 1; i <= 10; i++ {
		e.tick(t)
		e.clock = e.clock.Add(30 * time.Minute)
	}
	if strings.Contains(logs.String(), "keeps refusing") {
		t.Fatalf("logged before the eleventh time:\n%s", logs.String())
	}
	e.tick(t)
	row := e.row(t, m.ID, 0, 0)
	if row.Failures != 11 || row.LastResult != "refused" || !row.NextAt.Equal(e.clock.Add(30*time.Minute)) {
		t.Fatalf("row = %+v", row)
	}
	if !strings.Contains(logs.String(), "level=ERROR msg=\"the downloader keeps refusing the release of an item\"") || !strings.Contains(logs.String(), "times_in_a_row=11") {
		t.Errorf("no error logged:\n%s", logs.String())
	}
	logs.Reset()
	e.clock = e.clock.Add(30 * time.Minute)
	e.tick(t)
	if strings.Contains(logs.String(), "keeps refusing") {
		t.Error("logged again at the twelfth time")
	}
}

// A request that is not followed is complete when the backlog of the seasons
// asked for is sent, whatever TMDB says of the show.
func TestCompletionNotFollowed(t *testing.T) {
	t.Parallel()
	// Season 1: episodes 60, 30 and 10 days ago, one in 30 days; made 20 days ago.
	setup := func(t *testing.T, seasons ...int) (*env, store.Request) {
		e := newEnv(t)
		s := e.showAt(t, 7, false, day0(-20), store.StateRequested, seasons...)
		eps := season(4, day0(-60))
		eps.Episodes[1].AirDate, eps.Episodes[2].AirDate, eps.Episodes[3].AirDate = day0(-30), day0(-10), day0(30)
		e.tmdb.seasons[1] = eps
		e.tmdb.seasons[2] = season(2, day0(30)) // not aired at all
		e.sc.MaxPerTick = 100
		e.tick(t)
		return e, s
	}

	t.Run("backlog sent, show still on", func(t *testing.T) {
		e, s := setup(t, 1)
		e.sendEpisodes(t, s.ID, 1, 1)
		e.tick(t)
		if !e.request(t, s.ID).CompletedAt.IsZero() {
			t.Fatal("completed with a backlog episode missing")
		}
		e.sendEpisodes(t, s.ID, 1, 2)
		e.tick(t)
		r := e.request(t, s.ID)
		if r.CompletedAt.IsZero() || r.TMDBStatus != "Returning Series" {
			t.Fatalf("not completed: %+v (episode 3 aired after the request and 4 is not out: neither is owed)", r)
		}
		evs, _ := e.st.Events(ctx, s.ID)
		if len(evs) != 1 || evs[0].Kind != EventDone || !strings.HasPrefix(evs[0].Message, "ricerca conclusa: ") && strings.Contains(evs[0].Message, "arretrato") {
			t.Errorf("events = %+v", evs)
		}
		if rows, _ := e.st.Schedules(ctx, s.ID); len(rows) != 0 {
			t.Errorf("rows of a completed request: %+v", rows)
		}
	})

	t.Run("pack sent", func(t *testing.T) {
		e, s := setup(t, 1)
		if _, err := e.st.AddGrab(ctx, store.Grab{RequestID: s.ID, Season: 1, ReleaseID: "pack", InfoHash: "abc", Title: "Serie.S01", Method: "magnet"}); err != nil {
			t.Fatal(err)
		}
		e.tick(t)
		if e.request(t, s.ID).CompletedAt.IsZero() {
			t.Error("a season sent as a pack is done")
		}
	})

	t.Run("a season with nothing aired is not work", func(t *testing.T) {
		e, s := setup(t, 2)
		e.tick(t)
		if !e.request(t, s.ID).CompletedAt.IsZero() {
			t.Fatal("completed with nothing to send at all")
		}
		// Next to a season with a backlog, it does not hold the request back.
		both := e.showAt(t, 8, false, day0(-20), store.StateRequested, 1, 2)
		e.sendEpisodes(t, both.ID, 1, 1, 2)
		e.tick(t)
		if e.request(t, both.ID).CompletedAt.IsZero() {
			t.Error("a season not out held back a done request")
		}
	})

	t.Run("a season never read", func(t *testing.T) {
		e, s := setup(t, 1)
		e.sendEpisodes(t, s.ID, 1, 1, 2)
		e.tmdb.err = errors.New("tmdb down")
		if _, _, err := e.st.AddRequest(ctx, store.Request{Kind: "tv", TMDBID: 7}, []store.Item{{Season: 2}}); err != nil {
			t.Fatal(err)
		}
		e.tick(t)
		if !e.request(t, s.ID).CompletedAt.IsZero() {
			t.Error("completed with a season that was never read")
		}
	})

	t.Run("a season added reopens it", func(t *testing.T) {
		e, s := setup(t, 1)
		e.sendEpisodes(t, s.ID, 1, 1, 2)
		e.tick(t)
		if e.request(t, s.ID).CompletedAt.IsZero() {
			t.Fatal("setup: not completed")
		}
		if _, _, err := e.st.AddRequest(ctx, store.Request{Kind: "tv", TMDBID: 7}, []store.Item{{Season: 2}}); err != nil {
			t.Fatal(err)
		}
		e.tick(t)
		if !e.request(t, s.ID).CompletedAt.IsZero() {
			t.Error("not reopened by a new season asked for")
		}
		evs, _ := e.st.Events(ctx, s.ID)
		if len(evs) != 2 || evs[1].Kind != EventReopened {
			t.Errorf("events = %+v", evs)
		}
	})

	t.Run("following reopens it and wants what aired meanwhile", func(t *testing.T) {
		e, s := setup(t, 1)
		e.sendEpisodes(t, s.ID, 1, 1, 2)
		e.tick(t)
		if e.request(t, s.ID).CompletedAt.IsZero() {
			t.Fatal("setup: not completed")
		}
		if rows, _ := e.st.Schedules(ctx, s.ID); len(rows) != 0 {
			t.Fatalf("setup: rows %+v", rows)
		}
		if err := e.st.SetFollowing(ctx, s.ID, true, 0); err != nil {
			t.Fatal(err)
		}
		if !e.request(t, s.ID).CompletedAt.IsZero() {
			t.Fatal("following did not reopen the request")
		}
		e.tick(t)
		// Episode 3 aired 10 days ago, after the request: it is wanted now. The show is still on: not complete.
		if _, err := e.st.Schedule(ctx, s.ID, 1, 3); err != nil {
			t.Errorf("episode 3 aired meanwhile is not scheduled: %v", err)
		}
		if _, err := e.st.Schedule(ctx, s.ID, 1, 4); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("episode 4 is not out: %v", err)
		}
		if !e.request(t, s.ID).CompletedAt.IsZero() {
			t.Error("a followed show still on was completed")
		}
	})
}

// A followed show is complete only when it is over and everything is sent,
// the episodes that aired after the request included.
func TestCompletionFollowed(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	s := e.showAt(t, 7, true, day0(-20), store.StateRequested, 1)
	e.tmdb.status = "Ended"
	eps := season(3, day0(-60))
	eps.Episodes[2].AirDate = day0(-10) // after the request
	e.tmdb.seasons[1] = eps
	e.sc.MaxPerTick = 100
	e.tick(t)
	e.sendEpisodes(t, s.ID, 1, 1, 2) // the backlog
	e.tick(t)
	if !e.request(t, s.ID).CompletedAt.IsZero() {
		t.Fatal("completed without the episode that aired after the request")
	}
	e.sendEpisodes(t, s.ID, 1, 3)
	e.tick(t)
	if e.request(t, s.ID).CompletedAt.IsZero() {
		t.Error("an ended show with everything sent is not completed")
	}
}

// Everything not sent is scheduled, a release chosen but refused by
// qBittorrent included: the short retry is for these.
func TestChosenIsScheduled(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.sc.MaxPerTick = 100
	m := e.movie(t, 1, long)
	if err := e.st.SetItem(ctx, m.ID, 0, 0, store.StateChosen, "invio a qBittorrent non riuscito: down"); err != nil {
		t.Fatal(err)
	}
	s := e.show(t, 7, false, store.StateChosen, 1)
	e.tmdb.seasons[1] = season(2, day0(-30))
	e.proc.handle = func(call) (requests.ItemResult, error) {
		return requests.ItemResult{Status: requests.ItemChosen, Err: errors.New("qbittorrent down"), Note: "rifiutata"}, nil
	}
	e.tick(t)
	if _, err := e.st.Schedule(ctx, m.ID, 0, 0); err != nil {
		t.Errorf("movie chosen: %v", err)
	}
	for _, ep := range []int{0, 1, 2} {
		if _, err := e.st.Schedule(ctx, s.ID, 1, ep); err != nil {
			t.Errorf("season chosen, item %d: %v", ep, err)
		}
	}
	// qBittorrent refused it again: the retry is the short one.
	row := e.row(t, m.ID, 0, 0)
	if row.Failures != 1 || row.Attempts != 0 || !row.NextAt.Equal(t0.Add(30*time.Minute)) {
		t.Errorf("row = %+v", row)
	}
}

// A show whose downloads were imported before its search was over says it is
// "completata" when the search is concluded, once; reopened and finished
// again, it says it again.
func TestCompleteSaysFinished(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	s := e.show(t, 7, false, store.StateRequested, 1)
	eps := season(2, day0(-60))
	e.tmdb.seasons[1] = eps
	e.sc.MaxPerTick = 100
	e.tick(t)
	g, err := e.st.AddGrab(ctx, store.Grab{RequestID: s.ID, Season: 1, ReleaseID: "pack", InfoHash: strings.Repeat("a", 40), Title: "Serie.S01", Method: "magnet"})
	if err != nil {
		t.Fatal(err)
	}
	g.State = store.GrabImported
	if err := e.st.UpdateGrab(ctx, g); err != nil {
		t.Fatal(err)
	}

	kinds := func() string {
		evs, _ := e.st.Events(ctx, s.ID)
		var out []string
		for _, ev := range evs {
			out = append(out, ev.Kind)
		}
		return strings.Join(out, ",")
	}
	e.tick(t)
	if got := kinds(); got != EventDone+","+requests.EventFinished {
		t.Fatalf("events = %s, want the search concluded and then finished", got)
	}
	e.clock = e.clock.Add(time.Hour)
	e.tick(t)
	if got := kinds(); got != EventDone+","+requests.EventFinished {
		t.Errorf("said again: %s", got)
	}

	// A season is added: reopened. When it is sent and imported: finished again.
	if _, _, err := e.st.AddRequest(ctx, store.Request{Kind: "tv", TMDBID: 7}, []store.Item{{Season: 2}}); err != nil {
		t.Fatal(err)
	}
	e.tmdb.seasons[2] = season(1, day0(-30))
	e.clock = e.clock.Add(time.Hour)
	e.tick(t)
	if got := kinds(); got != EventDone+","+requests.EventFinished+","+EventReopened {
		t.Fatalf("events = %s", got)
	}
	g2, _ := e.st.AddGrab(ctx, store.Grab{RequestID: s.ID, Season: 2, ReleaseID: "pack2", InfoHash: strings.Repeat("b", 40), Title: "Serie.S02", Method: "magnet"})
	e.tick(t) // the pack covers season 2: the search is over, the download is not imported
	if strings.HasSuffix(kinds(), requests.EventFinished) {
		t.Fatalf("finished with a download running: %s", kinds())
	}
	g2.State = store.GrabImported
	e.st.UpdateGrab(ctx, g2)
	e.tick(t)
	if !strings.HasSuffix(kinds(), EventReopened+","+EventDone+","+requests.EventFinished) {
		t.Errorf("events = %s", kinds())
	}
}

// A completed request not followed reads only the seasons with nothing
// saved: one added to it whose episodes could not be read when it
// was added. Before, it read no season at all, and the table of the
// seasons said 0 for the new one for good.
func TestCompletedRequestReadsAnUnsavedSeason(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	s := e.show(t, 7, false, store.StateSent, 1) // done: it stays completed
	e.tmdb.seasons[1] = season(3, day0(-60))
	e.tmdb.seasons[2] = season(2, day0(-30))
	e.tick(t) // season 1 read
	if err := e.st.SetItem(ctx, s.ID, 2, 0, store.StateSent, "pacchetto stagione"); err != nil {
		t.Fatal(err)
	}
	for _, n := range []int{1, 2} { // both sent as packs: the request is done
		if _, err := e.st.AddGrab(ctx, store.Grab{RequestID: s.ID, Season: n, ReleaseID: fmt.Sprint("pack", n), InfoHash: fmt.Sprintf("%040d", n), Title: fmt.Sprintf("Serie.S%02d", n), Method: "magnet"}); err != nil {
			t.Fatal(err)
		}
	}
	if err := e.st.SetCompleted(ctx, s.ID, e.clock); err != nil {
		t.Fatal(err)
	}
	e.clock = e.clock.Add(25 * hour) // METADATA_REFRESH_HOURS gone
	e.tmdb.seasonCalls = 0
	e.tick(t)
	if e.tmdb.seasonCalls != 1 {
		t.Errorf("season calls = %d, want 1 (season 2 only)", e.tmdb.seasonCalls)
	}
	if got := e.episodes(t, s.ID); !strings.Contains(got, "2/1@") || !strings.Contains(got, "2/2@") {
		t.Errorf("episodes = %s, want season 2 saved", got)
	}
	if e.request(t, s.ID).CompletedAt.IsZero() {
		t.Fatal("reopened: the test wants a completed request")
	}
	e.clock = e.clock.Add(25 * hour)
	e.tmdb.seasonCalls = 0
	e.tick(t)
	if e.tmdb.seasonCalls != 0 {
		t.Errorf("season calls = %d once every season is saved, want 0", e.tmdb.seasonCalls)
	}
}

// With a pack sent, its season has no episode items left (requests drops
// those not sent) and nothing is searched; if the pack then fails (a send
// that failed after its grab: the item goes back to chosen and SendFailed
// is told, as the monitor does), the episodes are searched again as before
// the pack: the rows come from the episodes of TMDB, not from the items.
func TestEpisodesSearchedAgainWhenThePackFails(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	s := e.show(t, 7, false, store.StateSent, 1)
	e.tmdb.seasons[1] = season(3, day0(-60))
	e.tick(t)
	if rows, _ := e.st.Schedules(ctx, s.ID); len(rows) != 0 {
		t.Fatalf("rows under a pack sent: %+v", rows)
	}
	if err := e.st.SetItem(ctx, s.ID, 1, 0, store.StateChosen, "invio non riuscito"); err != nil {
		t.Fatal(err)
	}
	e.clock = e.clock.Add(time.Hour)
	e.sc.SendFailed(ctx, s.ID, 1, []int{0}, "invio non riuscito")
	for _, ep := range []int{0, 1, 2, 3} {
		if r := e.row(t, s.ID, 1, ep); r.State != store.ScheduleActive || !r.NextAt.Equal(e.clock.Add(30*time.Minute)) {
			t.Errorf("row %d = %+v, want it searched again after the retry time", ep, r)
		}
	}
}

// A followed show whose episodes TMDB lists as they come out: one added to a
// season already sent is searched when it airs, with the episodes taken one by
// one and with a pack imported before it, chosen by hand too (message 550).
// The round that reads the new episode fails, or is stopped, before the items are
// written: the season is not saved either, and the next round finds it new (571,
// 2.9; message 624, 5).
func TestAnEpisodeAddedIsNotLostHalfway(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	start := t0.AddDate(0, 0, -21)
	e.tmdb.seasons[1] = season(3, start)
	r := e.show(t, 1, true, store.StateSent, 1)
	g, err := e.st.AddGrab(ctx, store.Grab{RequestID: r.ID, Season: 1, ReleaseID: "P", InfoHash: fmt.Sprintf("%040d", 1), Title: "S.S01.1080p", Method: "torrent", State: store.GrabImported})
	if err != nil {
		t.Fatal(err)
	}
	for n := 1; n <= 3; n++ {
		if err := e.st.AddImport(ctx, store.Import{RequestID: r.ID, GrabID: g.ID, Season: 1, Episode: n, Source: "/x", Dest: fmt.Sprintf("/tv/S - S01E%02d.mkv", n), Method: "hardlink"}); err != nil {
			t.Fatal(err)
		}
	}
	e.proc.handle = func(call) (requests.ItemResult, error) { return status(requests.ItemNotFound, "") }
	e.tick(t)
	db, err := sql.Open("sqlite", "file:"+e.st.Path())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	exec := func(q string) {
		t.Helper()
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	exec(`CREATE TRIGGER down BEFORE UPDATE OF state ON grabs BEGIN SELECT RAISE(ABORT, 'stopped'); END`)
	e.tmdb.seasons[1] = season(4, start)
	e.clock = e.clock.Add(2 * day)
	req, err := e.st.Request(ctx, r.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.sc.refreshShow(ctx, req, e.clock); err == nil {
		t.Fatal("setup: the round did not fail")
	}
	if eps, err := e.st.Episodes(ctx, r.ID); err != nil || len(eps) != 3 {
		t.Errorf("saved by the round that failed: %d episodes, %v", len(eps), err)
	}
	exec(`DROP TRIGGER down`)
	for range 5 {
		e.clock = e.clock.Add(2 * day)
		e.tick(t)
	}
	if !slices.ContainsFunc(e.proc.calls, func(c call) bool { return c.episode == 4 }) {
		t.Errorf("the episode added was never searched: %+v", e.proc.calls)
	}
}

func TestAnEpisodeAddedToASeasonAlreadySentIsSearched(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name, method string
		episodes     bool
		want         int
	}{{"episodes", "torrent", true, 1}, {"pack", "torrent", false, 1}, {"pack by hand", requests.MethodManual, false, 1}} {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t)
			start := t0.AddDate(0, 0, -21)
			e.tmdb.seasons[1] = season(3, start)
			r := e.show(t, 1, true, store.StateSent, 1)
			add := func(episode int, title string, eps ...int) {
				g, err := e.st.AddGrab(ctx, store.Grab{RequestID: r.ID, Season: 1, Episode: episode, ReleaseID: title, InfoHash: fmt.Sprintf("%040d", episode+1), Title: title, Method: c.method, State: store.GrabImported})
				if err != nil {
					t.Fatal(err)
				}
				for _, n := range eps {
					if err := e.st.AddImport(ctx, store.Import{RequestID: r.ID, GrabID: g.ID, Season: 1, Episode: n, Source: "/x", Dest: fmt.Sprintf("/tv/S - S01E%02d.mkv", n), Method: "hardlink"}); err != nil {
						t.Fatal(err)
					}
				}
			}
			if c.episodes {
				for n := 1; n <= 3; n++ {
					add(n, fmt.Sprintf("S.S01E%02d.1080p", n), n)
					if err := e.st.SetItem(ctx, r.ID, 1, n, store.StateSent, ""); err != nil {
						t.Fatal(err)
					}
				}
			} else {
				add(0, "S.S01.1080p", 1, 2, 3)
			}
			e.proc.handle = func(call) (requests.ItemResult, error) { return status(requests.ItemNotFound, "") }
			e.tick(t)
			if len(e.proc.calls) != 0 {
				t.Fatalf("setup: calls = %+v", e.proc.calls)
			}
			e.tmdb.seasons[1] = season(4, start)
			for range 5 {
				e.clock = e.clock.Add(2 * day)
				e.tick(t)
			}
			got := 0
			for _, x := range e.proc.calls {
				switch x.episode {
				case 4:
					got = 1
				case 0: // the pack of a season over with something missing
				default:
					t.Errorf("episode %d searched", x.episode)
				}
			}
			if got != c.want {
				t.Errorf("episode 4 searched: %d, want %d; calls %+v", got, c.want, e.proc.calls)
			}
		})
	}
}
