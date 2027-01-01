package requests

import (
	"context"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/tmdb"
)

// showIndexer answers a season search with the packs and an episode search
// with the episodes of that number.
func showIndexer(packs []indexer.Release, episodes map[int][]indexer.Release) func(q indexer.Query) []indexer.Release {
	return func(q indexer.Query) []indexer.Release {
		if q.Episode == 0 {
			return packs
		}
		return episodes[q.Episode]
	}
}

func ep(n int, tags string, size int64) indexer.Release {
	return rel(strings.ReplaceAll("Fake.Show.S01E0"+string(rune('0'+n))+"."+tags, " ", "."), size, 10)
}

func pack(tags string, size int64) indexer.Release { return rel("Fake.Show.S01."+tags, size, 10) }

func grabsOf(t *testing.T, e *env, id int64) []store.Grab {
	t.Helper()
	g, err := e.st.Grabs(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return g
}

// A finished season is downloaded as a pack when one within the size limit
// exists: 10 episodes of 50 minutes, 1080p H.264 up to 6.7 GiB each.
func TestSeasonPack(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.tmdb.seasons[1] = season(1, 10, "2025-01-01")
	p := pack("ITA.1080p.WEB-DL.x264-GRP", gibs(40)) // 4 GiB per episode
	e.ix.search = showIndexer([]indexer.Release{p}, nil)
	req := e.showRequest(t, 1)

	res, err := e.svc.Process(context.Background(), req.ID, false)
	if err != nil {
		t.Fatal(err)
	}
	o := res.Outcomes[0]
	if o.Season != 1 || o.State != store.StateSent || len(o.Picks) != 1 || o.Picks[0].Episode != 0 {
		t.Fatalf("outcome = %+v", o)
	}
	if len(e.ix.queries) != 1 || e.ix.queries[0].Episode != 0 || e.ix.queries[0].Season != 1 || !e.ix.queries[0].TV {
		t.Errorf("queries = %+v, want a single season search", e.ix.queries)
	}
	if g := grabsOf(t, e, req.ID); len(g) != 1 || g[0].Season != 1 || g[0].Episode != 0 {
		t.Errorf("grabs = %+v", g)
	}
	if it := e.item(t, req.ID, 1, 0); it.State != store.StateSent {
		t.Errorf("season state = %s", it.State)
	}
	// Sent: a second run does not search again.
	if res, _ := e.svc.Process(context.Background(), req.ID, false); len(res.Outcomes) != 0 || len(e.ix.queries) != 1 {
		t.Errorf("second run: %+v, %d searches", res.Outcomes, len(e.ix.queries))
	}
}

// A pack over its size limit loses to the episodes within theirs.
func TestSeasonPackOverLimitFallsBackToEpisodes(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.tmdb.seasons[1] = season(1, 3, "2025-01-01")
	big := pack("ITA.1080p.WEB-DL.x264-BIG", gibs(30)) // 10 GiB per episode, limit 6.7
	eps := map[int][]indexer.Release{}
	for n := 1; n <= 3; n++ {
		eps[n] = []indexer.Release{ep(n, "ITA.1080p.WEB-DL.x264-GRP", gibs(3))}
	}
	e.ix.search = showIndexer([]indexer.Release{big}, eps)
	req := e.showRequest(t, 1)

	res, err := e.svc.Process(context.Background(), req.ID, false)
	if err != nil {
		t.Fatal(err)
	}
	o := res.Outcomes[0]
	if o.State != store.StateSent || len(o.Picks) != 3 || o.Note != "tutti gli episodi inviati" {
		t.Fatalf("outcome = %+v", o)
	}
	for n := 1; n <= 3; n++ {
		if it := e.item(t, req.ID, 1, n); it.State != store.StateSent {
			t.Errorf("episode %d = %s", n, it.State)
		}
	}
	if g := grabsOf(t, e, req.ID); len(g) != 3 {
		t.Errorf("grabs = %+v", g)
	}
	// The pack stays in the list of the season search, marked over the limit.
	found, _ := e.st.Found(context.Background(), req.ID, 1, 0)
	if len(found) != 1 || !found[0].OverLimit || !strings.Contains(found[0].Note, "sopra il limite") {
		t.Errorf("season search = %+v", found)
	}
}

// The over-limit pack is chosen when no episode is found at all.
func TestSeasonOverLimitPackWhenNoEpisodes(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.tmdb.seasons[1] = season(1, 3, "2025-01-01")
	big := pack("ITA.1080p.WEB-DL.x264-BIG", gibs(30))
	e.ix.search = showIndexer([]indexer.Release{big}, nil)
	req := e.showRequest(t, 1)

	res, err := e.svc.Process(context.Background(), req.ID, false)
	if err != nil {
		t.Fatal(err)
	}
	o := res.Outcomes[0]
	if o.State != store.StateSent || len(o.Picks) != 1 || o.Picks[0].Episode != 0 || !strings.Contains(o.Note, "sopra il limite") {
		t.Errorf("outcome = %+v", o)
	}
	if g := grabsOf(t, e, req.ID); len(g) != 1 || g[0].Episode != 0 {
		t.Errorf("grabs = %+v", g)
	}
}

// A season still airing is never a pack: only the aired episodes are
// searched, and the season is partial.
func TestSeasonInProgress(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	// Weekly from 2025-05-11: episodes 1-4 aired by 2025-06-01, 5 and 6 not yet.
	e.tmdb.seasons[1] = season(1, 6, "2025-05-11")
	eps := map[int][]indexer.Release{
		1: {ep(1, "ITA.1080p.WEB-DL.x264-GRP", gibs(3))},
		2: {ep(2, "ITA.1080p.WEB-DL.x264-GRP", gibs(3))},
		4: {ep(4, "ITA.1080p.WEB-DL.x264-GRP", gibs(3))}, // episode 3 is missing
	}
	partial := rel("Fake.Show.S01E01-E04.ITA.1080p.WEB-DL.x264-GRP", gibs(12), 50)
	e.ix.search = func(q indexer.Query) []indexer.Release {
		if q.Episode == 0 {
			return []indexer.Release{partial}
		}
		return eps[q.Episode]
	}
	req := e.showRequest(t, 1)

	res, err := e.svc.Process(context.Background(), req.ID, false)
	if err != nil {
		t.Fatal(err)
	}
	o := res.Outcomes[0]
	if o.State != store.StatePartial || len(o.Picks) != 3 || o.Note != "3 di 6 episodi inviati" {
		t.Fatalf("outcome = %+v", o)
	}
	var searched []int
	for _, q := range e.ix.queries {
		searched = append(searched, q.Episode)
	}
	if got := searched; len(got) != 4 || got[0] != 1 || got[3] != 4 {
		t.Errorf("episodes searched = %v, want 1-4 (5 and 6 are not aired)", got)
	}
	states := map[int]store.State{}
	items, _ := e.st.Items(context.Background(), req.ID)
	for _, it := range items {
		states[it.Episode] = it.State
	}
	if states[1] != store.StateSent || states[2] != store.StateSent || states[3] != store.StateNotFound || states[4] != store.StateSent || states[0] != store.StatePartial {
		t.Errorf("states = %v", states)
	}

	// Run again once episode 3 is out: only the missing ones are searched.
	eps[3] = []indexer.Release{ep(3, "ITA.1080p.WEB-DL.x264-GRP", gibs(3))}
	e.ix.queries = nil
	if res, err = e.svc.Process(context.Background(), req.ID, false); err != nil {
		t.Fatal(err)
	}
	if len(e.ix.queries) != 1 || e.ix.queries[0].Episode != 3 {
		t.Errorf("second run searched %+v, want only episode 3", e.ix.queries)
	}
	if res.Outcomes[0].State != store.StatePartial || res.Outcomes[0].Note != "4 di 6 episodi inviati" {
		t.Errorf("second outcome = %+v", res.Outcomes[0])
	}
}

// The search for a whole season shows a partial pack as rejected, with the
// reason, and never picks it.
func TestSeasonPartialPackIsListedNotChosen(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.tmdb.seasons[1] = season(1, 10, "2025-01-01")
	partial := rel("Fake.Show.S01E01-E06.ITA.1080p.WEB-DL.x264-GRP", gibs(24), 99)
	e.ix.search = func(q indexer.Query) []indexer.Release {
		if q.Episode == 0 {
			return []indexer.Release{partial}
		}
		return nil
	}
	req := e.showRequest(t, 1)
	res, err := e.svc.Process(context.Background(), req.ID, false)
	if err != nil {
		t.Fatal(err)
	}
	if o := res.Outcomes[0]; o.State != store.StateNotFound || len(o.Picks) != 0 {
		t.Errorf("outcome = %+v", o)
	}
	found, _ := e.st.Found(context.Background(), req.ID, 1, 0)
	if len(found) != 1 || found[0].Status != store.FoundFiltered || found[0].Reason != "pacchetto parziale (6 di 10 episodi)" {
		t.Errorf("found = %+v", found)
	}
	if len(e.qbt.added) != 0 {
		t.Error("nothing should have been added")
	}
}

// S01E01E02 holds two episodes: both are done, and episode 2 is not searched.
func TestSeasonMultiEpisodeRelease(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.tmdb.seasons[1] = season(1, 3, "2025-05-18") // weekly: all three aired by 2025-06-01
	double := rel("Fake.Show.S01E01E02.ITA.1080p.WEB-DL.x264-GRP", gibs(6), 10)
	e.ix.search = func(q indexer.Query) []indexer.Release {
		switch q.Episode {
		case 1, 2:
			return []indexer.Release{double}
		case 3:
			return []indexer.Release{ep(3, "ITA.1080p.WEB-DL.x264-GRP", gibs(3))}
		}
		return nil
	}
	req := e.showRequest(t, 1)
	res, err := e.svc.Process(context.Background(), req.ID, false)
	if err != nil {
		t.Fatal(err)
	}
	if o := res.Outcomes[0]; o.State != store.StateSent || len(o.Picks) != 2 {
		t.Errorf("outcome = %+v", o)
	}
	var searched []int
	for _, q := range e.ix.queries {
		searched = append(searched, q.Episode)
	}
	if len(searched) != 3 || searched[0] != 0 || searched[1] != 1 || searched[2] != 3 {
		t.Errorf("searched %v, want the season (0), then episodes 1 and 3", searched)
	}
	if it := e.item(t, req.ID, 1, 2); it.State != store.StateSent {
		t.Errorf("episode 2 = %s", it.State)
	}
}

func TestSeasonNotAiredYet(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.tmdb.seasons[2] = season(2, 8, "2025-09-01")
	req := e.showRequest(t, 2)
	res, err := e.svc.Process(context.Background(), req.ID, false)
	if err != nil {
		t.Fatal(err)
	}
	if o := res.Outcomes[0]; o.State != store.StateRequested || o.Note != "nessun episodio ancora uscito" {
		t.Errorf("outcome = %+v", o)
	}
	if len(e.ix.queries) != 0 {
		t.Errorf("searched %d times, want none", len(e.ix.queries))
	}
}

// Seasons are independent: one request, a state for each.
func TestSeveralSeasons(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.tmdb.seasons[1] = season(1, 3, "2025-01-01")
	e.tmdb.seasons[2] = season(2, 3, "2025-03-01")
	p1 := pack("ITA.1080p.WEB-DL.x264-GRP", gibs(12))
	e.ix.search = func(q indexer.Query) []indexer.Release {
		if q.Season == 1 && q.Episode == 0 {
			return []indexer.Release{p1}
		}
		return nil
	}
	req := e.showRequest(t, 1, 2)
	res, err := e.svc.Process(context.Background(), req.ID, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Outcomes) != 2 || res.Outcomes[0].State != store.StateSent || res.Outcomes[1].State != store.StateNotFound {
		t.Errorf("outcomes = %+v", res.Outcomes)
	}

	// Season 2 is searched again on the next run; season 1 is not.
	e.ix.queries = nil
	if _, err := e.svc.Process(context.Background(), req.ID, false); err != nil {
		t.Fatal(err)
	}
	for _, q := range e.ix.queries {
		if q.Season != 2 {
			t.Errorf("searched season %d again", q.Season)
		}
	}
}

func TestSeasonDryRunChangesNothing(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.tmdb.seasons[1] = season(1, 3, "2025-01-01")
	e.ix.search = showIndexer([]indexer.Release{pack("ITA.1080p.WEB-DL.x264-GRP", gibs(12))}, nil)
	req := e.showRequest(t, 1)
	res, err := e.svc.Process(context.Background(), req.ID, true)
	if err != nil {
		t.Fatal(err)
	}
	if o := res.Outcomes[0]; o.State != store.StateChosen || len(o.Picks) != 1 || o.Picks[0].Grab != nil {
		t.Errorf("outcome = %+v", o)
	}
	if it := e.item(t, req.ID, 1, 0); it.State != store.StateRequested {
		t.Errorf("state = %s", it.State)
	}
	if len(e.qbt.added) != 0 || len(grabsOf(t, e, req.ID)) != 0 {
		t.Error("a dry run must not send anything")
	}
}

// A show of animation (TMDB genre 16) has the limit of an episode halved by
// the default profile (message 466): 50 minutes of 1080p H.264 give 3.3 GiB,
// so the pack of 4 GiB an episode, within the 6.7 of a show not of
// animation, goes over it and the episodes of 3 GiB are sent.
func TestSeasonOfAnimationHasTheReducedLimit(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.tmdb.show.GenreList = []tmdb.Genre{{ID: 10765, Name: "Sci-Fi & Fantasy"}, {ID: tmdb.GenreAnimation, Name: "Animazione"}}
	e.tmdb.seasons[1] = season(1, 3, "2025-01-01")
	p := pack("ITA.1080p.WEB-DL.x264-GRP", gibs(12)) // 4 GiB per episode
	eps := map[int][]indexer.Release{}
	for n := 1; n <= 3; n++ {
		eps[n] = []indexer.Release{ep(n, "ITA.1080p.WEB-DL.x264-GRP", gibs(2))}
	}
	e.ix.search = showIndexer([]indexer.Release{p}, eps)
	req := e.showRequest(t, 1)

	res, err := e.svc.Process(context.Background(), req.ID, false)
	if err != nil {
		t.Fatal(err)
	}
	if o := res.Outcomes[0]; o.State != store.StateSent || len(o.Picks) != 3 {
		t.Fatalf("outcome = %+v, want the 3 episodes", o)
	}
	found, _ := e.st.Found(context.Background(), req.ID, 1, 0)
	if len(found) != 1 || !found[0].OverLimit || !strings.HasSuffix(found[0].Note, "contro 2.1 GiB (animazione)") {
		t.Errorf("season search = %+v", found)
	}
}
