package requests

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/store"
)

// seedSchedule saves a row of the automatic searches for an item, to prove
// that D51 leaves it alone, and returns all the rows of the request.
func (e *env) seedSchedule(t *testing.T, id int64, season, episode int) []store.Schedule {
	t.Helper()
	at := today.Add(-time.Hour)
	err := e.st.SaveSchedule(ctx, store.Schedule{RequestID: id, Season: season, Episode: episode, AnchorAt: at, LastAt: at, NextAt: today.Add(5 * time.Hour),
		Attempts: 2, State: store.ScheduleActive, LastResult: "not_found", LastNote: "seed"})
	if err != nil {
		t.Fatal(err)
	}
	return e.schedules(t, id)
}

func (e *env) schedules(t *testing.T, id int64) []store.Schedule {
	t.Helper()
	s, err := e.st.Schedules(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func titlesOf(found []store.FoundRelease) []string {
	var out []string
	for _, f := range found {
		out = append(out, f.Title)
	}
	slices.Sort(out)
	return out
}

// D51: an entry with a release already taken has only its list updated by
// «Rifai la ricerca»: the new list is saved, nothing is sent or replaced, and
// the schedule of the automatic searches (D48's last_at, next_at) is untouched.
func TestResearchTakenEntryUpdatesOnlyTheList(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.ix.search = func(indexer.Query) []indexer.Release { return []indexer.Release{rel(goodMovie, gibs(8), 9)} }
	m := e.movieRequest(t)
	if _, err := e.svc.Process(ctx, m.ID, false); err != nil {
		t.Fatal(err)
	}
	if len(e.qbt.added) != 1 {
		t.Fatalf("setup: added = %d", len(e.qbt.added))
	}
	before := e.seedSchedule(t, m.ID, 0, 0)
	grabsBefore := grabsOf(t, e, m.ID)

	better := "Il.Nome.Della.Rosa.1986.ITA.2160p.BluRay.x265-NEW"
	e.ix.search = func(indexer.Query) []indexer.Release {
		return []indexer.Release{rel(goodMovie, gibs(8), 9), rel(better, gibs(20), 30), rel(badMovie, gibs(8), 5)}
	}
	res, err := e.svc.ResearchItem(ctx, m.ID, 0, 0)
	if err != nil || !res.ListOnly || !res.Searched || res.Found != 3 || len(res.Outcomes) != 0 {
		t.Fatalf("result = %+v, %v", res, err)
	}
	if len(e.qbt.added) != 1 || e.qbt.addCalls != 1 {
		t.Errorf("a taken entry sent something: added %d, calls %d", len(e.qbt.added), e.qbt.addCalls)
	}
	if got := grabsOf(t, e, m.ID); len(got) != len(grabsBefore) || got[0].ID != grabsBefore[0].ID || got[0].State != grabsBefore[0].State || got[0].ReleaseID != grabsBefore[0].ReleaseID {
		t.Errorf("grabs changed: %+v -> %+v", grabsBefore, got)
	}
	if it := e.item(t, m.ID, 0, 0); it.State != store.StateSent {
		t.Errorf("item state = %s", it.State)
	}
	if got := titlesOf(e.remembered(t, m.ID, 0, 0)); !slices.Contains(got, better) || len(got) != 3 {
		t.Errorf("saved list = %v, want the three of the new search", got)
	}
	if after := e.schedules(t, m.ID); !slices.EqualFunc(before, after, func(a, b store.Schedule) bool { return a == b }) {
		t.Errorf("the schedule changed:\n%+v\n%+v", before, after)
	}
}

// An entry never sent (here a movie not found) is searched and its best
// release sent, as «Cerca ora» does, still without touching the schedule.
func TestResearchEntryNeverSentSendsTheBest(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.ix.search = func(indexer.Query) []indexer.Release { return []indexer.Release{rel(badMovie, gibs(8), 9)} }
	m := e.movieRequest(t)
	if _, err := e.svc.Process(ctx, m.ID, false); err != nil {
		t.Fatal(err)
	}
	if it := e.item(t, m.ID, 0, 0); it.State != store.StateNotFound || len(e.qbt.added) != 0 {
		t.Fatalf("setup: %+v, added %d", it, len(e.qbt.added))
	}
	before := e.seedSchedule(t, m.ID, 0, 0)

	e.ix.search = func(indexer.Query) []indexer.Release {
		return []indexer.Release{rel(badMovie, gibs(8), 9), rel(goodMovie, gibs(8), 9)}
	}
	res, err := e.svc.ResearchItem(ctx, m.ID, 0, 0)
	if err != nil || res.ListOnly || !res.Searched || len(res.Outcomes) != 1 || len(res.Outcomes[0].Picks) != 1 || res.Outcomes[0].Picks[0].Grab == nil {
		t.Fatalf("result = %+v, %v", res, err)
	}
	if len(e.qbt.added) != 1 {
		t.Errorf("added = %d, want the best one", len(e.qbt.added))
	}
	if it := e.item(t, m.ID, 0, 0); it.State != store.StateSent {
		t.Errorf("item state = %s", it.State)
	}
	if g := grabsOf(t, e, m.ID); len(g) != 1 || g[0].Title != goodMovie {
		t.Errorf("grabs = %+v", g)
	}
	if after := e.schedules(t, m.ID); !slices.EqualFunc(before, after, func(a, b store.Schedule) bool { return a == b }) {
		t.Errorf("the schedule changed:\n%+v\n%+v", before, after)
	}
}

// A finished season never sent is searched as «Cerca ora» does: the pack
// within the limit is sent. If its file cannot be fetched, the schedule is not
// told (D51 does not write it): the episodes are searched instead.
func TestResearchSeasonNeverSentSendsThePack(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.tmdb.seasons[1] = season(1, 10, "2025-01-01")
	p := pack("ITA.1080p.WEB-DL.x264-GRP", gibs(40))
	e.ix.search = showIndexer([]indexer.Release{p}, nil)
	r := e.showRequest(t, 1)
	told := false
	e.svc.PackNotFetched = func(context.Context, int64, int, string) (time.Time, bool) {
		told = true
		return today.Add(time.Hour), true
	}
	before := e.seedSchedule(t, r.ID, 1, 0)

	res, err := e.svc.ResearchItem(ctx, r.ID, 1, 0)
	if err != nil || res.ListOnly || len(res.Outcomes) != 1 || res.Outcomes[0].State != store.StateSent || len(res.Outcomes[0].Picks) != 1 || res.Outcomes[0].Picks[0].Episode != 0 {
		t.Fatalf("result = %+v, %v", res, err)
	}
	if it := e.item(t, r.ID, 1, 0); it.State != store.StateSent || it.Note != "pacchetto stagione" {
		t.Errorf("season = %+v", it)
	}
	if q := e.ix.queries; len(q) != 1 || q[0].Season != 1 || q[0].Episode != 0 {
		t.Errorf("queries = %+v", q)
	}
	if after := e.schedules(t, r.ID); !slices.EqualFunc(before, after, func(a, b store.Schedule) bool { return a == b }) {
		t.Errorf("the schedule changed:\n%+v\n%+v", before, after)
	}

	// The pack cannot be fetched (its indexer does not give the file): the episodes are searched, the schedule not told.
	p = pack("ITA.1080p.WEB-DL.x264-GRP", gibs(12)) // within the limit of three episodes
	p.Indexer = "MagnetoDue"
	e2 := newEnv(t)
	e2.tmdb.seasons[1] = season(1, 3, "2025-01-01")
	e2.ix.failTitle = map[string]bool{p.Title: true}
	e2.ix.search = showIndexer([]indexer.Release{p}, map[int][]indexer.Release{1: {goodEpisode(1)}, 2: {goodEpisode(2)}, 3: {goodEpisode(3)}})
	r2 := e2.showRequest(t, 1)
	e2.svc.PackNotFetched = func(context.Context, int64, int, string) (time.Time, bool) {
		told = true
		return today.Add(time.Hour), true
	}
	told = false
	res, err = e2.svc.ResearchItem(ctx, r2.ID, 1, 0)
	if err != nil || told || len(e2.qbt.added) != 3 {
		t.Fatalf("pack not fetched: told %v, added %d, %+v, %v", told, len(e2.qbt.added), res, err)
	}
}

// An episode never sent is searched alone, and nothing of its season besides.
func TestResearchEpisodeNeverSentSendsOnlyIt(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	r := e.episodeRequest(t)
	if err := e.st.SetItem(ctx, r.ID, 1, 2, store.StateNotFound, "nessuna release accettata"); err != nil {
		t.Fatal(err)
	}
	e.ix.search = func(q indexer.Query) []indexer.Release { return []indexer.Release{goodEpisode(q.Episode)} }
	res, err := e.svc.ResearchItem(ctx, r.ID, 1, 2)
	if err != nil || res.ListOnly || len(res.Outcomes) != 1 || res.Outcomes[0].State != store.StateSent {
		t.Fatalf("result = %+v, %v", res, err)
	}
	if q := e.ix.queries; len(q) != 1 || q[0].Episode != 2 {
		t.Errorf("queries = %+v, want only episode 2", q)
	}
	if len(e.qbt.added) != 1 {
		t.Errorf("added = %d", len(e.qbt.added))
	}
	if it := e.item(t, r.ID, 1, 2); it.State != store.StateSent {
		t.Errorf("episode = %+v", it)
	}
}

// With every indexer down the saved list stays the one before and the search
// says it could not be done, for an entry taken or never sent, and nothing is sent.
func TestResearchAllIndexersDownKeepsTheList(t *testing.T) {
	t.Parallel()
	down := []indexer.Status{{Indexer: "a", Planned: 1, Timeout: time.Minute}, {Indexer: "b", Planned: 1, Errors: []error{errors.New("HTTP 500")}}}
	for _, name := range []string{"taken", "never sent"} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			e.ix.search = func(indexer.Query) []indexer.Release { return []indexer.Release{rel(badMovie, gibs(8), 9)} }
			m := e.movieRequest(t)
			if _, err := e.svc.Process(ctx, m.ID, false); err != nil {
				t.Fatal(err)
			}
			if name == "taken" {
				e.ix.search = func(indexer.Query) []indexer.Release { return []indexer.Release{rel(goodMovie, gibs(8), 9)} }
				if _, err := e.svc.Process(ctx, m.ID, false); err != nil {
					t.Fatal(err)
				}
			}
			added := len(e.qbt.added)
			saved := titlesOf(e.remembered(t, m.ID, 0, 0))
			e.ix.statuses = down
			e.ix.search = func(indexer.Query) []indexer.Release {
				return []indexer.Release{rel("Altro.Film.2001.ITA.1080p-X", gibs(8), 9)}
			}
			res, err := e.svc.ResearchItem(ctx, m.ID, 0, 0)
			if err == nil || res.Searched || len(res.Outcomes) != 0 {
				t.Fatalf("result = %+v, %v", res, err)
			}
			if got := titlesOf(e.remembered(t, m.ID, 0, 0)); !slices.Equal(got, saved) {
				t.Errorf("the list changed: %v -> %v", saved, got)
			}
			if len(e.qbt.added) != added {
				t.Errorf("sent something: %d -> %d", added, len(e.qbt.added))
			}
		})
	}
}

// What counts as a release taken, state by state (EntryTaken).
func TestEntryTakenByState(t *testing.T) {
	t.Parallel()
	item := func(s, ep int, st store.State) []store.Item { return []store.Item{{Season: s, Episode: ep, State: st}} }
	grab := func(s, ep int, st store.GrabState) []store.Grab {
		return []store.Grab{{ReleaseID: "x", Season: s, Episode: ep, State: st, InfoHash: "h"}}
	}
	for _, st := range []store.State{store.StateRequested, store.StateChosen, store.StateNotFound} {
		if EntryTaken(item(0, 0, st), nil, nil, 0, 0) {
			t.Errorf("item %s counts as taken", st)
		}
	}
	for _, st := range []store.State{store.StateSent, store.StatePartial} {
		if !EntryTaken(item(1, 0, st), nil, nil, 1, 0) {
			t.Errorf("item %s does not count as taken", st)
		}
	}
	for _, st := range []store.GrabState{store.GrabReserved, store.GrabDownloading, store.GrabStalled, store.GrabCompleted, store.GrabImported,
		store.GrabImportFailed, store.GrabReplaced, store.GrabMissing, store.GrabHeld} {
		if !EntryTaken(item(0, 0, store.StateRequested), grab(0, 0, st), nil, 0, 0) {
			t.Errorf("movie with a %s grab does not count as taken", st)
		}
		if !EntryTaken(item(1, 0, store.StateRequested), grab(1, 0, st), nil, 1, 0) {
			t.Errorf("season with a %s pack does not count as taken", st)
		}
	}
	// A pack covers its episodes (not a held one: its episodes are searched);
	// an episode grab covers its own episode only; another season is not it.
	if !EntryTaken(item(1, 2, store.StateNotFound), grab(1, 0, store.GrabImported), nil, 1, 2) {
		t.Error("an episode under an imported pack is not taken")
	}
	if EntryTaken(item(1, 2, store.StateNotFound), grab(1, 0, store.GrabHeld), nil, 1, 2) {
		t.Error("an episode under a held pack is taken")
	}
	if EntryTaken(item(1, 2, store.StateNotFound), grab(1, 3, store.GrabImported), nil, 1, 2) {
		t.Error("episode 2 is taken by the grab of episode 3")
	}
	if EntryTaken(item(2, 0, store.StateRequested), grab(1, 0, store.GrabImported), nil, 2, 0) {
		t.Error("season 2 is taken by a grab of season 1")
	}
}
