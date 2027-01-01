package requests

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/tmdb"
)

var ctx = context.Background()

const (
	goodMovie = "Il.Nome.Della.Rosa.1986.ITA.1080p.BluRay.x264-GRP"
	badMovie  = "The.Name.of.the.Rose.1986.1080p.BluRay.x264-ENG" // not Italian: below MIN_SCORE
)

// seasonOf makes a show request whose season 1 has three aired episodes.
func (e *env) episodeRequest(t *testing.T) store.Request {
	t.Helper()
	e.tmdb.seasons[1] = season(1, 3, "2025-05-01")
	return e.showRequest(t, 1)
}

func goodEpisode(n int) indexer.Release { return ep(n, "ITA.1080p.WEB-DL.x264-GRP", gibs(3)) }

// remembered saves the releases of an earlier search for an item and returns
// how many there were.
func (e *env) remembered(t *testing.T, id int64, season, episode int) []store.FoundRelease {
	t.Helper()
	found, err := e.st.Found(ctx, id, season, episode)
	if err != nil {
		t.Fatal(err)
	}
	return found
}

// ItemSent: found and sent, a movie and an episode.
func TestProcessItemSent(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.ix.search = func(indexer.Query) []indexer.Release { return []indexer.Release{rel(goodMovie, gibs(8), 9)} }
	m := e.movieRequest(t)
	res, err := e.svc.ProcessItem(ctx, m.ID, 0, 0, false)
	if err != nil || res.Status != ItemSent || res.Pick == nil || res.Pick.Grab == nil || res.Err != nil {
		t.Fatalf("movie: %+v, %v", res, err)
	}
	if it := e.item(t, m.ID, 0, 0); it.State != store.StateSent {
		t.Errorf("movie state = %s", it.State)
	}
	if _, err := e.svc.ProcessItem(ctx, m.ID, 0, 0, false); !errors.Is(err, ErrAlreadySent) {
		t.Errorf("second time err = %v", err)
	}

	e.ix.search = func(q indexer.Query) []indexer.Release { return []indexer.Release{goodEpisode(q.Episode)} }
	r := e.episodeRequest(t)
	res, err = e.svc.ProcessItem(ctx, r.ID, 1, 2, false)
	if err != nil || res.Status != ItemSent || res.Season != 1 || res.Episode != 2 || res.Pick.Grab == nil {
		t.Fatalf("episode: %+v, %v", res, err)
	}
	// Same states as the episode loop of a season: the episode sent, the season partial.
	if it := e.item(t, r.ID, 1, 2); it.State != store.StateSent {
		t.Errorf("episode state = %s", it.State)
	}
	if it := e.item(t, r.ID, 1, 0); it.State != store.StatePartial || it.Note != "1 di 3 episodi inviati" {
		t.Errorf("season = %+v", it)
	}
	if q := e.ix.queries[len(e.ix.queries)-1]; q.Season != 1 || q.Episode != 2 || !q.TV {
		t.Errorf("query = %+v", q)
	}
	if _, err := e.svc.ProcessItem(ctx, r.ID, 1, 2, false); !errors.Is(err, ErrAlreadySent) {
		t.Errorf("episode second time err = %v", err)
	}
}

// ItemChosen: found but not sent. A dry run, a refusal by qBittorrent, and
// releases whose files cannot be fetched.
func TestProcessItemChosen(t *testing.T) {
	t.Parallel()
	t.Run("dry run", func(t *testing.T) {
		e := newEnv(t)
		e.ix.search = func(indexer.Query) []indexer.Release { return []indexer.Release{rel(goodMovie, gibs(8), 9)} }
		m := e.movieRequest(t)
		res, err := e.svc.ProcessItem(ctx, m.ID, 0, 0, true)
		if err != nil || res.Status != ItemChosen || res.Pick == nil || res.Pick.Grab != nil || res.Err != nil {
			t.Fatalf("%+v, %v", res, err)
		}
		if it := e.item(t, m.ID, 0, 0); it.State != store.StateRequested || len(e.qbt.added) != 0 {
			t.Errorf("a dry run changes nothing: %+v, %d added", it, len(e.qbt.added))
		}
	})

	t.Run("qbittorrent refuses", func(t *testing.T) {
		e := newEnv(t)
		e.ix.search = func(q indexer.Query) []indexer.Release { return []indexer.Release{goodEpisode(q.Episode)} }
		e.qbt.addErr = errors.New("qbittorrent down")
		r := e.episodeRequest(t)
		res, err := e.svc.ProcessItem(ctx, r.ID, 1, 1, false)
		if err != nil || res.Status != ItemChosen || res.Pick == nil || res.Pick.Grab != nil || res.Err == nil || !strings.Contains(res.Err.Error(), "qbittorrent down") {
			t.Fatalf("%+v, %v", res, err)
		}
		if grabs := grabsOf(t, e, r.ID); len(grabs) != 0 {
			t.Errorf("grabs = %+v", grabs)
		}
		// Still wanted: sent once qBittorrent is back.
		e.qbt.addErr = nil
		if res, err := e.svc.ProcessItem(ctx, r.ID, 1, 1, false); err != nil || res.Status != ItemSent {
			t.Errorf("retry: %+v, %v", res, err)
		}
	})

	t.Run("files cannot be fetched", func(t *testing.T) {
		e := newEnv(t)
		bad := rel(goodMovie, gibs(8), 9)
		e.ix.search = func(indexer.Query) []indexer.Release { return []indexer.Release{bad} }
		e.ix.failTitle = map[string]bool{bad.Title: true}
		m := e.movieRequest(t)
		res, err := e.svc.ProcessItem(ctx, m.ID, 0, 0, false)
		if err != nil || res.Status != ItemChosen || !errors.Is(res.Err, ErrNotFetched) || res.Pick != nil {
			t.Fatalf("%+v, %v", res, err)
		}
		// Saved as Process always did: a search that found nothing usable.
		if it := e.item(t, m.ID, 0, 0); it.State != store.StateNotFound {
			t.Errorf("state = %s", it.State)
		}
	})
}

// ItemNotFound: the search worked, nothing accepted. An ordinary attempt.
func TestProcessItemNotFound(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.ix.search = func(indexer.Query) []indexer.Release { return []indexer.Release{rel(badMovie, gibs(10), 900)} }
	m := e.movieRequest(t)
	res, err := e.svc.ProcessItem(ctx, m.ID, 0, 0, false)
	if err != nil || res.Status != ItemNotFound || res.Pick != nil || res.Err != nil || !strings.Contains(res.Note, "nessuna release accettata (1 trovate, 1 dopo i filtri, 0 accettate)") {
		t.Fatalf("%+v, %v", res, err)
	}
	if it := e.item(t, m.ID, 0, 0); it.State != store.StateNotFound || it.Note != res.Note {
		t.Errorf("item = %+v", it)
	}
	if found := e.remembered(t, m.ID, 0, 0); len(found) != 1 {
		t.Errorf("the search is saved: %+v", found)
	}

	// An episode: not found, and the season says so.
	e.ix.search = func(indexer.Query) []indexer.Release { return nil }
	r := e.episodeRequest(t)
	res, err = e.svc.ProcessItem(ctx, r.ID, 1, 3, false)
	if err != nil || res.Status != ItemNotFound {
		t.Fatalf("episode: %+v, %v", res, err)
	}
	if it := e.item(t, r.ID, 1, 3); it.State != store.StateNotFound {
		t.Errorf("episode state = %s", it.State)
	}
}

// ItemFailed: the search could not be done. Nothing is changed, and the
// releases of the last search are kept.
func TestProcessItemFailed(t *testing.T) {
	t.Parallel()
	timeout := indexer.Status{Indexer: "a", Planned: 1, Timeout: time.Minute}
	broken := indexer.Status{Indexer: "b", Planned: 1, Errors: []error{errors.New("HTTP 500")}}
	disabled := indexer.Status{Indexer: "c", Planned: 1, Disabled: "Indexer is disabled till 2025-06-01 18:00 due to recent failures."}

	// Searched once with Prowlarr up, so the item has releases saved.
	setup := func(t *testing.T) (*env, store.Request) {
		e := newEnv(t)
		e.ix.search = func(indexer.Query) []indexer.Release { return []indexer.Release{rel(badMovie, gibs(10), 9)} }
		m := e.movieRequest(t)
		if res, err := e.svc.ProcessItem(ctx, m.ID, 0, 0, false); err != nil || res.Status != ItemNotFound {
			t.Fatalf("setup: %+v, %v", res, err)
		}
		return e, m
	}
	failed := func(t *testing.T, e *env, m store.Request) ItemResult {
		t.Helper()
		before := e.item(t, m.ID, 0, 0)
		res, err := e.svc.ProcessItem(ctx, m.ID, 0, 0, false)
		if err != nil || res.Status != ItemFailed || res.Err == nil || res.Pick != nil {
			t.Fatalf("%+v, %v", res, err)
		}
		if it := e.item(t, m.ID, 0, 0); it.State != before.State || it.Note != before.Note || !it.UpdatedAt.Equal(before.UpdatedAt) {
			t.Errorf("the item changed: %+v, was %+v", it, before)
		}
		if found := e.remembered(t, m.ID, 0, 0); len(found) != 1 {
			t.Errorf("the releases of the last search were lost: %+v", found)
		}
		return res
	}

	t.Run("prowlarr unreachable", func(t *testing.T) {
		e, m := setup(t)
		e.ix.err = errors.New("connection refused")
		res := failed(t, e, m)
		if !strings.Contains(res.Err.Error(), "connection refused") {
			t.Errorf("err = %v", res.Err)
		}
	})
	t.Run("every indexer fails", func(t *testing.T) {
		e, m := setup(t)
		e.ix.statuses = []indexer.Status{timeout, broken, disabled}
		res := failed(t, e, m)
		if res.Search.Indexers != 3 || res.Search.Disabled != 1 || len(res.Search.Problems) != 3 {
			t.Errorf("search = %+v", res.Search)
		}
	})
	t.Run("every indexer disabled", func(t *testing.T) {
		e, m := setup(t)
		e.ix.statuses = []indexer.Status{disabled, {Indexer: "e", Planned: 1, Disabled: "disabled"}}
		res := failed(t, e, m)
		if res.Search.Disabled != 2 || res.Search.Problems[0].Kind != "disabled" || !strings.Contains(res.Search.Problems[0].Detail, "due to recent failures") {
			t.Errorf("search = %+v", res.Search)
		}
	})
	t.Run("tmdb unreachable", func(t *testing.T) {
		e, m := setup(t)
		e.tmdb.err = errors.New("tmdb: connection reset")
		failed(t, e, m)
	})
	t.Run("tmdb unreachable for an episode", func(t *testing.T) {
		e := newEnv(t)
		r := e.episodeRequest(t)
		e.tmdb.err = &tmdb.APIError{Status: 503}
		res, err := e.svc.ProcessItem(ctx, r.ID, 1, 1, false)
		if err != nil || res.Status != ItemFailed {
			t.Fatalf("%+v, %v", res, err)
		}
		if it := e.item(t, r.ID, 1, 0); it.State != store.StateRequested {
			t.Errorf("season state = %s", it.State)
		}
		if items, _ := e.st.Items(ctx, r.ID); len(items) != 1 {
			t.Errorf("a failed search adds no episode: %+v", items)
		}
	})
}

// One indexer disabled among others that answer is an ordinary search; the
// count and the reason stay in the result and in the log.
func TestProcessItemSomeIndexersDisabled(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	var logs bytes.Buffer
	e.svc.Log = slog.New(slog.NewTextHandler(&logs, nil))
	disabled := indexer.Status{Indexer: "tracker", Planned: 1, Disabled: "Indexer is disabled till 2025-06-01 18:00 due to recent failures."}
	e.ix.statuses = []indexer.Status{{Indexer: "fake", Planned: 1, Done: 1}, disabled}
	e.ix.search = func(indexer.Query) []indexer.Release { return []indexer.Release{rel(goodMovie, gibs(8), 9)} }
	m := e.movieRequest(t)

	res, err := e.svc.ProcessItem(ctx, m.ID, 0, 0, false)
	if err != nil || res.Status != ItemSent {
		t.Fatalf("%+v, %v", res, err)
	}
	if res.Search.Indexers != 2 || res.Search.Disabled != 1 || len(res.Search.Problems) != 1 || res.Search.Problems[0].Indexer != "tracker" {
		t.Errorf("search = %+v", res.Search)
	}
	for _, want := range []string{"indexers=2", "disabled=1", "indexer disabled by prowlarr", "tracker", "due to recent failures"} {
		if !strings.Contains(logs.String(), want) {
			t.Errorf("log lacks %q:\n%s", want, logs.String())
		}
	}

	// Nothing found with one indexer out is a normal "not found" that names the indexer.
	e2 := newEnv(t)
	e2.ix.statuses = []indexer.Status{{Indexer: "fake", Planned: 1, Done: 1}, disabled}
	m2 := e2.movieRequest(t)
	res, err = e2.svc.ProcessItem(ctx, m2.ID, 0, 0, false)
	if err != nil || res.Status != ItemNotFound || !strings.Contains(res.Note, "tracker disabilitato") {
		t.Errorf("%+v, %v", res, err)
	}
}

// An indexer that answered some of its searches before failing still counts
// as having answered.
func TestProcessItemPartialAnswerIsNotAFailure(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.ix.statuses = []indexer.Status{{Indexer: "a", Planned: 2, Done: 1, Errors: []error{errors.New("HTTP 500")}}}
	m := e.movieRequest(t)
	if res, err := e.svc.ProcessItem(ctx, m.ID, 0, 0, false); err != nil || res.Status != ItemNotFound {
		t.Errorf("%+v, %v", res, err)
	}
}

// What will not fix itself is an error, not a failed search.
func TestProcessItemErrors(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	m := e.movieRequest(t)
	r := e.episodeRequest(t)

	if _, err := e.svc.ProcessItem(ctx, 99, 0, 0, false); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("unknown request err = %v", err)
	}
	for _, c := range []struct {
		name            string
		id              int64
		season, episode int
	}{
		{"movie as an episode", m.ID, 1, 1},
		{"show as a movie", r.ID, 0, 0},
		{"season that is not on the request", r.ID, 2, 0},
		{"episode TMDB does not list", r.ID, 1, 9},
	} {
		if res, err := e.svc.ProcessItem(ctx, c.id, c.season, c.episode, false); !errors.Is(err, ErrNoSuchItem) {
			t.Errorf("%s: %+v, %v", c.name, res, err)
		}
	}
	if len(e.ix.queries) != 0 {
		t.Errorf("nothing should have been searched: %+v", e.ix.queries)
	}

	e.tmdb.err = tmdb.ErrUnauthorized
	if res, err := e.svc.ProcessItem(ctx, m.ID, 0, 0, false); !errors.Is(err, tmdb.ErrUnauthorized) {
		t.Errorf("refused token: %+v, %v", res, err)
	}
	e.tmdb.err = nil

	canceled, cancel := context.WithCancel(ctx)
	cancel()
	e.ix.err = canceled.Err()
	if res, err := e.svc.ProcessItem(canceled, m.ID, 0, 0, false); !errors.Is(err, context.Canceled) {
		t.Errorf("canceled: %+v, %v", res, err)
	}
}

// A finished season with nothing sent is searched as a pack, and a pack
// within the size limit is sent.
func TestProcessItemPack(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.tmdb.seasons[1] = season(1, 10, "2025-01-01")
	p := pack("ITA.1080p.WEB-DL.x264-GRP", gibs(40)) // 4 GiB per episode
	e.ix.search = showIndexer([]indexer.Release{p}, nil)
	r := e.showRequest(t, 1)

	res, err := e.svc.ProcessItem(ctx, r.ID, 1, 0, false)
	if err != nil || res.Status != ItemSent || res.Pick == nil || res.Pick.Grab == nil || res.Pick.Episode != 0 {
		t.Fatalf("%+v, %v", res, err)
	}
	if it := e.item(t, r.ID, 1, 0); it.State != store.StateSent || it.Note != "pacchetto stagione" {
		t.Errorf("season = %+v", it)
	}
	if q := e.ix.queries; len(q) != 1 || q[0].Season != 1 || q[0].Episode != 0 {
		t.Errorf("queries = %+v", q)
	}
	if _, err := e.svc.ProcessItem(ctx, r.ID, 1, 0, false); !errors.Is(err, ErrAlreadySent) {
		t.Errorf("second time err = %v", err)
	}
}

func TestProcessItemPackRefusals(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	// Season 1 is over; season 2 has aired two of its three episodes.
	e.tmdb.seasons[1] = season(1, 3, "2025-01-01")
	e.tmdb.seasons[2] = season(2, 3, "2025-05-25")
	e.ix.search = func(q indexer.Query) []indexer.Release {
		return []indexer.Release{pack("ITA.1080p.WEB-DL.x264-GRP", gibs(10))}
	}
	r := e.showRequest(t, 1, 2)
	if _, err := e.svc.ProcessItem(ctx, r.ID, 2, 0, false); !errors.Is(err, ErrNotPackable) {
		t.Errorf("season not over err = %v", err)
	}
	// Every episode of season 1 already sent: no pack (with one missing there
	// is, message 540, 4).
	e.ix.search = func(q indexer.Query) []indexer.Release {
		if q.Episode == 0 {
			return []indexer.Release{pack("ITA.1080p.WEB-DL.x264-GRP", gibs(10))}
		}
		return []indexer.Release{ep(q.Episode, "ITA.1080p.WEB-DL.x264-GRP", gibs(3))}
	}
	for n := 1; n <= 3; n++ {
		if res, err := e.svc.ProcessItem(ctx, r.ID, 1, n, false); err != nil || res.Status != ItemSent {
			t.Fatalf("episode %d: %+v, %v", n, res, err)
		}
	}
	if _, err := e.svc.ProcessItem(ctx, r.ID, 1, 0, false); !errors.Is(err, ErrAlreadySent) {
		t.Errorf("episodes sent err = %v", err)
	}
	if len(e.ix.queries) != 3 {
		t.Errorf("refusals must not search: %+v", e.ix.queries)
	}
}

// A pack over the limit is not sent: ItemNotFound with the reason, and it
// stays among the saved releases for SendOverLimitPack. A partial pack is
// filtered with its reason.
func TestProcessItemPackOverLimitAndPartial(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.tmdb.seasons[1] = season(1, 10, "2025-01-01")
	big := pack("ITA.1080p.WEB-DL.x264-BIG", gibs(100)) // 10 GiB per episode, limit 6.7
	partial := rel("Fake.Show.S01E01-E06.ITA.1080p.WEB-DL.x264-PART", gibs(20), 10)
	e.ix.search = showIndexer([]indexer.Release{big, partial}, nil)
	r := e.showRequest(t, 1)

	res, err := e.svc.ProcessItem(ctx, r.ID, 1, 0, false)
	if err != nil || res.Status != ItemNotFound || res.Pick != nil || !strings.Contains(res.Note, "pacchetto sopra il limite") {
		t.Fatalf("%+v, %v", res, err)
	}
	if len(e.qbt.added) != 0 {
		t.Error("an over-limit pack must not be sent")
	}
	if it := e.item(t, r.ID, 1, 0); it.State != store.StateRequested {
		t.Errorf("season state = %s", it.State)
	}
	var sawOver, sawPartial bool
	for _, f := range e.remembered(t, r.ID, 1, 0) {
		sawOver = sawOver || f.Title == big.Title && f.Status == store.FoundAccepted && f.OverLimit
		sawPartial = sawPartial || f.Title == partial.Title && f.Status == store.FoundFiltered && strings.Contains(f.Reason, "pacchetto parziale (6 di 10 episodi)")
	}
	if !sawOver || !sawPartial {
		t.Errorf("saved = %+v", e.remembered(t, r.ID, 1, 0))
	}

	// No episode turned up: the pack over the limit is sent.
	res, err = e.svc.SendOverLimitPack(ctx, r.ID, 1)
	if err != nil || res.Status != ItemSent || res.Pick == nil || res.Pick.Release.Title != big.Title {
		t.Fatalf("SendOverLimitPack: %+v, %v", res, err)
	}
	if it := e.item(t, r.ID, 1, 0); it.State != store.StateSent || !strings.Contains(it.Note, "sopra il limite") {
		t.Errorf("season = %+v", it)
	}
	if _, err := e.svc.SendOverLimitPack(ctx, r.ID, 1); !errors.Is(err, ErrNoSuchItem) {
		t.Errorf("nothing left err = %v", err) // the pack is grabbed now
	}
}

func TestSendOverLimitPackRefusals(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.tmdb.seasons[1] = season(1, 3, "2025-01-01")
	e.ix.search = func(q indexer.Query) []indexer.Release {
		if q.Episode == 0 {
			return []indexer.Release{pack("ITA.1080p.WEB-DL.x264-BIG", gibs(100))}
		}
		return []indexer.Release{ep(q.Episode, "ITA.1080p.WEB-DL.x264-GRP", gibs(3))}
	}
	r := e.showRequest(t, 1)
	if _, err := e.svc.SendOverLimitPack(ctx, r.ID, 1); !errors.Is(err, ErrNoSuchItem) {
		t.Errorf("no search saved err = %v", err)
	}
	e.svc.ProcessItem(ctx, r.ID, 1, 0, false) // saves the pack
	e.svc.ProcessItem(ctx, r.ID, 1, 1, false) // an episode is sent
	if _, err := e.svc.SendOverLimitPack(ctx, r.ID, 1); !errors.Is(err, ErrNotPackable) {
		t.Errorf("episodes sent err = %v", err)
	}
	m := e.movieRequest(t)
	if _, err := e.svc.SendOverLimitPack(ctx, m.ID, 1); !errors.Is(err, ErrNoSuchItem) {
		t.Errorf("movie err = %v", err)
	}
}

// A search where every indexer failed never overwrites the releases saved by
// the last one, whether the scheduler or a person asked for it.
func TestFailedSearchKeepsSavedReleases(t *testing.T) {
	t.Parallel()
	down := []indexer.Status{{Indexer: "a", Planned: 1, Timeout: time.Minute}, {Indexer: "b", Planned: 1, Errors: []error{errors.New("HTTP 500")}}}
	for _, name := range []string{"scheduler", "by hand"} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			e.ix.search = func(indexer.Query) []indexer.Release { return []indexer.Release{rel(badMovie, gibs(10), 9)} }
			m := e.movieRequest(t)
			if _, err := e.svc.Process(ctx, m.ID, false); err != nil {
				t.Fatal(err)
			}
			if len(e.remembered(t, m.ID, 0, 0)) != 1 {
				t.Fatal("setup: nothing saved")
			}
			e.ix.statuses = down
			if name == "scheduler" {
				if res, err := e.svc.ProcessItem(ctx, m.ID, 0, 0, false); err != nil || res.Status != ItemFailed {
					t.Fatalf("%+v, %v", res, err)
				}
			} else if res, err := e.svc.Process(ctx, m.ID, false); err == nil || res.Searched || len(res.Outcomes) != 0 {
				t.Fatalf("a search where every indexer failed: %+v, %v", res, err)
			}
			if found := e.remembered(t, m.ID, 0, 0); len(found) != 1 || found[0].Title != badMovie {
				t.Errorf("the saved releases were overwritten: %+v", found)
			}
		})
	}
}
