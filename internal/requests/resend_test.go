package requests

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/svcerr"
	"github.com/manuwazhere/eminenza/internal/tmdb"
)

var (
	qbtDown     = svcerr.New("qBittorrent", svcerr.Unreachable, errors.New("Get http://127.0.0.1:9/api/v2/torrents/info: connection refused"))
	qbtDenied   = svcerr.New("qBittorrent", svcerr.Rejected, errors.New("access denied"))
	qbtRejected = fmt.Errorf("add torrent: %w", download.ErrRejected)
)

const (
	movieA = "Il.Nome.Della.Rosa.1986.ITA.1080p.BluRay.x264-AAA"
	movieB = "Il.Nome.Della.Rosa.1986.ITA.1080p.BluRay.x264-BBB"
	movieC = "Il.Nome.Della.Rosa.1986.ITA.1080p.BluRay.x264-CCC"
)

type resendEnv struct {
	*env
	clock time.Time
	req   store.Request
}

func (e *resendEnv) searches() int {
	e.ix.mu.Lock()
	defer e.ix.mu.Unlock()
	return len(e.ix.queries)
}

func (e *resendEnv) advance(d time.Duration) { e.clock = e.clock.Add(d) }

// sync puts the clock of the test at the date of the saved search of an item.
// The store dates it with the real clock, in whole seconds rounded down: a
// clock of the test that is "now" can be less than a second behind that date,
// and the search then looks like it is from the future (age < 0) and is not
// used. With the clock at that date the age is exactly what the test adds.
func (e *resendEnv) sync(t *testing.T, season, episode int) {
	t.Helper()
	found, err := e.st.Found(ctx, e.req.ID, season, episode)
	if err != nil || len(found) == 0 {
		t.Fatalf("no saved search to take the clock from: %v", err)
	}
	e.clock = found[0].FoundAt
}

func (e *resendEnv) setRow(t *testing.T, season, episode int, result string) {
	t.Helper()
	now := e.clock
	if err := e.st.SaveSchedule(ctx, store.Schedule{RequestID: e.req.ID, Season: season, Episode: episode, AirAt: now.AddDate(-1, 0, 0), AnchorAt: now.AddDate(0, 0, -1),
		LastAt: now, NextAt: now, Attempts: 0, Failures: 1, State: store.ScheduleActive, LastResult: result}); err != nil {
		t.Fatal(err)
	}
}

// refusedMovie is a movie whose search found the titles and whose send was
// refused with err: the item is chosen, the row says "refused", the list is
// saved and fresh, and the searches counted so far are forgotten.
func refusedMovie(t *testing.T, err error, titles ...string) *resendEnv {
	t.Helper()
	e := &resendEnv{env: newEnv(t), clock: time.Now()}
	e.svc.Now = func() time.Time { return e.clock }
	e.svc.SendMaxAge = 6 * time.Hour
	e.ix.search = func(indexer.Query) []indexer.Release {
		var out []indexer.Release
		for i, title := range titles {
			out = append(out, rel(title, gibs(8), 9-i))
		}
		return out
	}
	e.qbt.addErr = err
	e.req = e.movieRequest(t)
	res, perr := e.svc.ProcessItem(ctx, e.req.ID, 0, 0, false)
	if perr != nil || res.Status != ItemChosen || res.Err == nil {
		t.Fatalf("setup: %+v, %v", res, perr)
	}
	e.sync(t, 0, 0)
	e.setRow(t, 0, 0, "refused")
	e.ix.queries = nil
	e.qbt.addCalls = 0
	return e
}

// The retry sends from the saved list: no search while the list is young,
// whatever the failures meanwhile; qBittorrent back, the release goes.
func TestResendFromSavedList(t *testing.T) {
	t.Parallel()
	e := refusedMovie(t, qbtDown, movieA)
	e.qbt.listErr = qbtDown
	for i := 0; i < 3; i++ {
		res, err := e.svc.ProcessItem(ctx, e.req.ID, 0, 0, false)
		if err != nil || res.Status != ItemChosen || res.Err == nil || res.Note != "qBittorrent non risponde: riprova più tardi." {
			t.Fatalf("round %d: %+v, %v", i, res, err)
		}
	}
	if n := e.searches(); n != 0 {
		t.Errorf("%d searches while qBittorrent was down", n)
	}
	if g, _ := e.st.ReservedGrabs(ctx); len(g) != 0 {
		t.Errorf("reservations left: %+v", g)
	}
	if grabs := grabsOf(t, e.env, e.req.ID); len(grabs) != 0 {
		t.Errorf("grabs = %+v", grabs)
	}

	e.qbt.listErr, e.qbt.addErr = nil, nil
	res, err := e.svc.ProcessItem(ctx, e.req.ID, 0, 0, false)
	if err != nil || res.Status != ItemSent || res.Pick == nil || res.Pick.Grab == nil {
		t.Fatalf("after the recovery: %+v, %v", res, err)
	}
	if n := e.searches(); n != 0 {
		t.Errorf("%d searches to send from the saved list", n)
	}
	if it := e.item(t, e.req.ID, 0, 0); it.State != store.StateSent {
		t.Errorf("state = %s", it.State)
	}
}

// An old list, or a row that is not a refused send, means a search; so does a
// search by hand.
func TestResendNeedsFreshListAndRefusedRow(t *testing.T) {
	t.Parallel()
	t.Run("old list", func(t *testing.T) {
		e := refusedMovie(t, qbtDown, movieA)
		e.qbt.addErr = nil
		e.advance(7 * time.Hour)
		if res, err := e.svc.ProcessItem(ctx, e.req.ID, 0, 0, false); err != nil || res.Status != ItemSent {
			t.Fatalf("%+v, %v", res, err)
		}
		if e.searches() != 1 {
			t.Errorf("searches = %d, want 1", e.searches())
		}
	})
	t.Run("just under the limit", func(t *testing.T) {
		e := refusedMovie(t, qbtDown, movieA)
		e.qbt.addErr = nil
		e.advance(5*time.Hour + 59*time.Minute)
		e.svc.ProcessItem(ctx, e.req.ID, 0, 0, false)
		if e.searches() != 0 {
			t.Errorf("searches = %d, want 0", e.searches())
		}
	})
	t.Run("the row is not a refused send", func(t *testing.T) {
		e := refusedMovie(t, qbtDown, movieA)
		e.qbt.addErr = nil
		e.setRow(t, 0, 0, "not_found")
		e.svc.ProcessItem(ctx, e.req.ID, 0, 0, false)
		if e.searches() != 1 {
			t.Errorf("searches = %d, want 1", e.searches())
		}
	})
	t.Run("disabled with 0", func(t *testing.T) {
		e := refusedMovie(t, qbtDown, movieA)
		e.qbt.addErr = nil
		e.svc.SendMaxAge = 0
		e.svc.ProcessItem(ctx, e.req.ID, 0, 0, false)
		if e.searches() != 1 {
			t.Errorf("searches = %d, want 1", e.searches())
		}
	})
	t.Run("a search by hand always searches", func(t *testing.T) {
		e := refusedMovie(t, qbtDown, movieA)
		e.qbt.addErr = nil
		if _, err := e.svc.Process(ctx, e.req.ID, false); err != nil {
			t.Fatal(err)
		}
		if e.searches() != 1 {
			t.Errorf("searches = %d, want 1", e.searches())
		}
	})
}

// A dead link is the release's fault: the next one goes, without a search.
// When every release is dead, the search is done.
func TestResendDeadLinks(t *testing.T) {
	t.Parallel()
	e := refusedMovie(t, qbtDown, movieA, movieB)
	e.qbt.addErr = nil
	e.ix.failTitle = map[string]bool{movieA: true}
	res, err := e.svc.ProcessItem(ctx, e.req.ID, 0, 0, false)
	if err != nil || res.Status != ItemSent || res.Pick.Release.Title != movieB {
		t.Fatalf("%+v, %v", res, err)
	}
	if e.searches() != 0 {
		t.Errorf("searches = %d", e.searches())
	}

	e = refusedMovie(t, qbtDown, movieA, movieB)
	e.qbt.addErr = nil
	e.ix.failTitle = map[string]bool{movieA: true, movieB: true}
	e.ix.search = func(indexer.Query) []indexer.Release { return []indexer.Release{rel(movieC, gibs(8), 9)} }
	res, err = e.svc.ProcessItem(ctx, e.req.ID, 0, 0, false)
	if err != nil || res.Status != ItemSent || res.Pick.Release.Title != movieC {
		t.Fatalf("%+v, %v", res, err)
	}
	if e.searches() != 1 {
		t.Errorf("searches = %d, want the full search", e.searches())
	}
}

// qBittorrent refusing the access is not the release's fault: one try only.
func TestResendAccessDeniedStops(t *testing.T) {
	t.Parallel()
	e := refusedMovie(t, qbtDown, movieA, movieB, movieC)
	e.qbt.addErr = qbtDenied
	res, err := e.svc.ProcessItem(ctx, e.req.ID, 0, 0, false)
	if err != nil || res.Status != ItemChosen || res.Err == nil {
		t.Fatalf("%+v, %v", res, err)
	}
	if e.qbt.addCalls != 1 || e.searches() != 0 {
		t.Errorf("sends = %d, searches = %d", e.qbt.addCalls, e.searches())
	}
}

// One refusal of the torrent may be the release's: the next is tried. Two in
// a row on different releases are qBittorrent's problem: stop, no third try,
// no search.
func TestResendTwoRejectionsStop(t *testing.T) {
	t.Parallel()
	e := refusedMovie(t, qbtDown, movieA, movieB, movieC)
	e.qbt.addErr = qbtRejected
	res, err := e.svc.ProcessItem(ctx, e.req.ID, 0, 0, false)
	if err != nil || res.Status != ItemChosen || res.Err == nil || res.Note != "invio rifiutato: il torrent non è stato accettato" {
		t.Fatalf("%+v, %v", res, err)
	}
	if e.qbt.addCalls != 2 {
		t.Errorf("sends = %d, want 2 (never a third)", e.qbt.addCalls)
	}
	if e.searches() != 0 {
		t.Errorf("searches = %d", e.searches())
	}
	if g, _ := e.st.ReservedGrabs(ctx); len(g) != 0 {
		t.Errorf("reservations left: %+v", g)
	}

	// A refusal followed by a success: the first release was the problem.
	e = refusedMovie(t, qbtDown, movieA, movieB)
	calls := 0
	e.qbt.addErr = qbtRejected
	e.qbt.onAdd = func() error {
		if calls++; calls == 1 {
			return qbtRejected
		}
		return nil
	}
	e.qbt.addErr = nil
	res, err = e.svc.ProcessItem(ctx, e.req.ID, 0, 0, false)
	if err != nil || res.Status != ItemSent || res.Pick.Release.Title != movieB || e.searches() != 0 {
		t.Fatalf("%+v, %v, searches %d", res, err, e.searches())
	}
}

// An adoption by hand while the retries go on wins: the item is covered.
func TestResendAdoptedMeanwhile(t *testing.T) {
	t.Parallel()
	e := refusedMovie(t, qbtDown, movieA)
	e.qbt.addErr = nil
	if _, err := e.st.AddGrab(ctx, store.Grab{RequestID: e.req.ID, ReleaseID: "adopted:abc", InfoHash: "abc", Title: "manual", Method: MethodAdopted}); err != nil {
		t.Fatal(err)
	}
	_, err := e.svc.ProcessItem(ctx, e.req.ID, 0, 0, false)
	if !errors.Is(err, ErrItemCovered) || !errors.Is(err, ErrAlreadySent) {
		t.Fatalf("err = %v", err)
	}
	if e.qbt.addCalls != 0 || e.searches() != 0 {
		t.Errorf("sends = %d, searches = %d", e.qbt.addCalls, e.searches())
	}
}

// Discarded releases are not sent again from the list.
func TestResendSkipsDiscarded(t *testing.T) {
	t.Parallel()
	e := refusedMovie(t, qbtDown, movieA, movieB)
	e.qbt.addErr = nil
	found := e.remembered(t, e.req.ID, 0, 0)
	if err := e.st.Discard(ctx, e.req.ID, found[0].ReleaseID, found[0].Title, "test"); err != nil {
		t.Fatal(err)
	}
	res, err := e.svc.ProcessItem(ctx, e.req.ID, 0, 0, false)
	if err != nil || res.Status != ItemSent || res.Pick.Release.Title != found[1].Title || e.searches() != 0 {
		t.Fatalf("%+v, %v", res, err)
	}
}

// refusedEpisode is refusedMovie for the first episode of a show.
func refusedEpisode(t *testing.T, inDB bool) *resendEnv {
	t.Helper()
	e := &resendEnv{env: newEnv(t), clock: time.Now()}
	e.svc.Now = func() time.Time { return e.clock }
	e.svc.SendMaxAge = 6 * time.Hour
	e.ix.search = func(q indexer.Query) []indexer.Release {
		return []indexer.Release{goodEpisode(q.Episode)}
	}
	e.qbt.addErr = qbtDown
	e.req = e.episodeRequest(t)
	if inDB {
		var eps []store.Episode
		for _, x := range e.tmdb.seasons[1].Episodes {
			eps = append(eps, store.Episode{RequestID: e.req.ID, Season: 1, Episode: x.Number, AirDate: x.AirDate, Runtime: x.Runtime})
		}
		if err := e.st.ReplaceSeason(ctx, e.req.ID, 1, day("2025-05-01"), eps, e.clock); err != nil {
			t.Fatal(err)
		}
	}
	res, err := e.svc.ProcessItem(ctx, e.req.ID, 1, 1, false)
	if err != nil || res.Status != ItemChosen {
		t.Fatalf("setup: %+v, %v", res, err)
	}
	e.sync(t, 1, 1)
	e.setRow(t, 1, 1, "refused")
	e.ix.queries = nil
	e.qbt.addCalls = 0
	return e
}

// With the episodes in the database, TMDB down does not matter: the saved
// list is sent and neither Prowlarr nor TMDB is asked.
func TestResendEpisodeWithTMDBDown(t *testing.T) {
	t.Parallel()
	e := refusedEpisode(t, true)
	e.qbt.addErr = nil
	e.tmdb.err = errors.New("tmdb down")
	res, err := e.svc.ProcessItem(ctx, e.req.ID, 1, 1, false)
	if err != nil || res.Status != ItemSent || res.Pick == nil || res.Pick.Grab == nil {
		t.Fatalf("%+v, %v", res, err)
	}
	if e.searches() != 0 {
		t.Errorf("searches = %d", e.searches())
	}
	if it := e.item(t, e.req.ID, 1, 1); it.State != store.StateSent {
		t.Errorf("episode state = %s", it.State)
	}
}

// Without the episodes in the database and with TMDB down, the usual error
// and no search on Prowlarr.
func TestResendEpisodeWithoutDataTMDBDown(t *testing.T) {
	t.Parallel()
	e := refusedEpisode(t, false)
	e.qbt.addErr = nil
	e.tmdb.err = &tmdbDown{}
	res, err := e.svc.ProcessItem(ctx, e.req.ID, 1, 1, false)
	if err != nil || res.Status != ItemFailed || res.Note != "ricerca non riuscita: TMDB non risponde" {
		t.Fatalf("%+v, %v", res, err)
	}
	if e.searches() != 0 || e.qbt.addCalls != 0 {
		t.Errorf("searches = %d, sends = %d", e.searches(), e.qbt.addCalls)
	}
}

type tmdbDown struct{}

func (*tmdbDown) Error() string { return "tmdb: connection refused" }

var _ = tmdb.ErrNotFound
