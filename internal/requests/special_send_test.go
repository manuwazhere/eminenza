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

// specialShow is the show of the adoption tests with season 0 saved (episodes
// 1 to 6), as the reading of the metadata leaves it: no item of season 0.
func specialShow(t *testing.T) *adoptEnv {
	t.Helper()
	e := newAdoptEnv(t)
	var eps []store.Episode
	for i := 1; i <= 6; i++ {
		eps = append(eps, store.Episode{RequestID: e.show.ID, Season: 0, Episode: i})
	}
	if err := e.st.ReplaceSeason(context.Background(), e.show.ID, 0, time.Time{}, eps, e.now); err != nil {
		t.Fatal(err)
	}
	return e
}

// itemKeys lists the (season, episode) of the items of a request, sorted.
func itemKeys(t *testing.T, st *store.Store, id int64) [][2]int {
	t.Helper()
	items, err := st.Items(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	var out [][2]int
	for _, it := range items {
		out = append(out, [2]int{it.Season, it.Episode})
	}
	slices.SortFunc(out, func(a, b [2]int) int {
		if a[0] != b[0] {
			return a[0] - b[0]
		}
		return a[1] - b[1]
	})
	return out
}

func stateOf(t *testing.T, st *store.Store, id int64, season, episode int) store.State {
	t.Helper()
	items, err := st.Items(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range items {
		if it.Season == season && it.Episode == episode {
			return it.State
		}
	}
	return ""
}

// «Usa questa» on a special of the list found by hand: the plan is a special
// target, the confirmation sends the torrent, records the grab (0, 5) and
// marks only the item (0, 5) sent: no (0, 0), no season item for season 0, and
// the other seasons are as they were.
func TestChooseSendsASpecial(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e := specialShow(t)
	r5 := rel("Serie.Finta.S00E05.ITA.1080p.WEB-DL.x264-GRP", gibs(2), 10)
	f := store.FoundRelease{ReleaseID: r5.ID(), Status: store.FoundAccepted, Title: r5.Title, Indexer: "fake", InfoHash: r5.InfoHash, DownloadURL: r5.DownloadURL, Size: r5.Size, Score: 100, Quality: "1080p WEBDL"}
	if err := e.st.ReplaceFound(ctx, e.show.ID, 0, 5, []store.FoundRelease{f}); err != nil {
		t.Fatal(err)
	}
	e.svc.Indexer = &fakeIndexer{payloads: map[string]indexer.Payload{r5.Title: {Torrent: torrentOf(r5.Title)}}}
	before := itemKeys(t, e.st, e.show.ID)

	plan, err := e.svc.PlanChoose(ctx, ChooseRequest{RequestID: e.show.ID, Season: 0, Episode: 5, ReleaseID: f.ReleaseID})
	if err != nil {
		t.Fatal(err)
	}
	if tg := *plan.Target; !tg.IsSpecial() || tg.Season != 0 || !slices.Equal(tg.Episodes, []int{5}) || tg.Movie() || tg.Pack() {
		t.Fatalf("target = %+v, want the special 5", tg)
	}
	if len(e.qbt.added) != 0 || !slices.Equal(itemKeys(t, e.st, e.show.ID), before) {
		t.Fatal("the plan changed something")
	}
	res, err := e.svc.Adopt(ctx, plan)
	if err != nil {
		t.Fatal(err)
	}
	g := res.Grab
	if g.Season != 0 || g.Episode != 5 || g.Method != MethodManual || g.ReleaseID != f.ReleaseID {
		t.Errorf("grab = %+v", g)
	}
	if len(e.qbt.added) != 1 {
		t.Errorf("added = %v, want the torrent sent to the downloader", e.qbt.added)
	}
	if got := stateOf(t, e.st, e.show.ID, 0, 5); got != store.StateSent {
		t.Errorf("item (0,5) = %q, want sent", got)
	}
	// No season-level state for season 0, nothing for the others.
	want := slices.Concat([][2]int{{0, 5}}, before) // (0,5) sorts first
	if got := itemKeys(t, e.st, e.show.ID); !slices.Equal(got, want) {
		t.Errorf("items = %v, want %v", got, want)
	}
	for _, k := range itemKeys(t, e.st, e.show.ID) {
		if k[0] == 0 && k[1] == 0 {
			t.Errorf("an item (0,0) was made for a show")
		}
	}
	for _, n := range []int{1, 2} {
		if got := stateOf(t, e.st, e.show.ID, n, 0); got != store.StateRequested {
			t.Errorf("season %d = %q, want requested as before", n, got)
		}
	}
	if sc, _ := e.st.Schedules(ctx, e.show.ID); len(sc) != 0 {
		t.Errorf("schedule rows = %+v: specials are never in the schedule", sc)
	}
	if req, _ := e.st.Request(ctx, e.show.ID); !req.CompletedAt.IsZero() {
		t.Error("the request was completed by a special")
	}
	if done, err := Done(ctx, e.st, mustRequest(t, e.st, e.show.ID)); err != nil || done {
		t.Errorf("Done = %v, %v", done, err)
	}
}

func mustRequest(t *testing.T, st *store.Store, id int64) store.Request {
	t.Helper()
	r, err := st.Request(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// A special taken is «taken» for its own entry and for nothing else: not for
// the movie entry (0, 0), not for another special, not for the season.
func TestSpecialTakenOnlyForItself(t *testing.T) {
	t.Parallel()
	special := store.Grab{Season: 0, Episode: 5, State: store.GrabDownloading, Title: "Serie.Finta.S00E05.ITA"}
	film := store.Grab{Season: 0, Episode: 0, State: store.GrabDownloading, Title: "Il.Nome.Della.Rosa.1986"}
	pack1 := store.Grab{Season: 1, Episode: 0, State: store.GrabDownloading}

	sp := func(eps ...int) AdoptTarget { return targetOf(true, 0, eps) }
	for _, c := range []struct {
		name string
		g    store.Grab
		tg   AdoptTarget
		want bool
	}{
		{"special on its own", special, sp(5), true},
		{"special on another special", special, sp(6), false},
		{"special on a list with it", special, sp(4, 5), true},
		{"special on the movie", special, AdoptTarget{}, false},
		{"film on a special", film, sp(5), false},
		{"film on the movie", film, AdoptTarget{}, true},
		{"season pack on a special", pack1, sp(5), false},
		{"special on a season", special, AdoptTarget{Season: 1}, false},
	} {
		if got := covers(c.g, c.tg); got != c.want {
			t.Errorf("%s: covers = %v, want %v", c.name, got, c.want)
		}
		if got := coversGrab(c.g, nil, c.tg); got != c.want {
			t.Errorf("%s: coversGrab = %v, want %v", c.name, got, c.want)
		}
	}
	// A special that is not marked is not a special: it is neither of the two.
	if covers(special, AdoptTarget{Season: 0, Episodes: []int{5}}) {
		t.Error("a target with season 0 and episodes that does not say Special covers a special")
	}

	items := []store.Item{{Season: 0, Episode: 5, State: store.StateSent}}
	grabs := []store.Grab{special}
	if !EntryTaken(items, grabs, nil, 0, 5) {
		t.Error("EntryTaken(0,5) = false with its grab")
	}
	if EntryTaken(items, grabs, nil, 0, 6) {
		t.Error("EntryTaken(0,6) = true: another special")
	}
	if EntryTaken(nil, grabs, nil, 0, 0) {
		t.Error("EntryTaken(0,0) = true because of a special")
	}
	if EntryTaken([]store.Item{{Season: 0, Episode: 0, State: store.StateSent}}, nil, nil, 0, 5) {
		t.Error("EntryTaken(0,5) = true because of an item (0,0)")
	}
	if !EntryTaken(nil, []store.Grab{film}, nil, 0, 0) {
		t.Error("EntryTaken(0,0) = false with the movie grab")
	}
}

// The movie target has no special marker, and a release picked for the movie
// or for a special makes the right one.
func TestPickTargetKeepsTheMovieAMovie(t *testing.T) {
	t.Parallel()
	movie := pickTarget(&Pick{Season: 0, Episode: 0, Release: rel("Il.Nome.Della.Rosa.1986.1080p.BluRay.x264.ITA-GRP", gibs(4), 1)}, false)
	if movie.IsSpecial() || !movie.Movie() || movie.Season != 0 || len(movie.Episodes) != 0 || movie.String() != "film" || movie.AdoptFlags() != "" {
		t.Errorf("movie target = %+v", movie)
	}
	sp := pickTarget(&Pick{Season: 0, Episode: 5, Release: rel("Serie.Finta.S00E05E06.ITA.1080p.WEB-DL.x264-GRP", gibs(1), 1)}, true)
	if !sp.IsSpecial() || sp.Movie() || !slices.Equal(sp.Episodes, []int{5, 6}) {
		t.Errorf("special target = %+v", sp)
	}
	ep := pickTarget(&Pick{Season: 1, Episode: 3, Release: rel("Serie.Finta.S01E03.ITA.1080p.WEB-DL.x264-GRP", gibs(1), 1)}, true)
	if ep.IsSpecial() || ep.Season != 1 || !slices.Equal(ep.Episodes, []int{3}) {
		t.Errorf("episode target = %+v", ep)
	}
	pack := pickTarget(&Pick{Season: 2, Episode: 0, Release: rel("Serie.Finta.S02.ITA.1080p.WEB-DL.x264-GRP", gibs(1), 1)}, true)
	if pack.IsSpecial() || !pack.Pack() {
		t.Errorf("pack target = %+v", pack)
	}
}

// A movie never becomes a special: whatever its grab or pick says, season 0
// with episodes of a movie is no special target, and a show's is.
func TestAMovieIsNeverASpecial(t *testing.T) {
	t.Parallel()
	if tg := targetOf(false, 0, []int{5}); tg.IsSpecial() || tg.Kind != TargetUnset {
		t.Errorf("movie with season 0 and episodes: %+v", tg)
	}
	if tg := pickTarget(&Pick{Season: 0, Episode: 5, Release: rel("Il.Nome.Della.Rosa.S00E05.1986.ITA-GRP", gibs(1), 1)}, false); tg.IsSpecial() || tg.Movie() {
		t.Errorf("movie pick: %+v", tg)
	}
	if tg := reviveTarget(store.Grab{Season: 0, Episode: 5, Title: "Il.Nome.Della.Rosa.S00E05"}, false); tg.IsSpecial() {
		t.Errorf("movie grab: %+v", tg)
	}
	if tg := targetOf(false, 0, nil); tg.Kind != TargetMovie || !tg.Movie() {
		t.Errorf("movie: %+v", tg)
	}
	if tg := targetOf(true, 0, []int{5}); tg.Kind != TargetSpecial {
		t.Errorf("show special: %+v", tg)
	}
	if tg := targetOf(true, 2, nil); tg.Kind != TargetSeason || !tg.Pack() {
		t.Errorf("season: %+v", tg)
	}
	if tg := targetOf(true, 2, []int{1}); tg.Kind != TargetEpisodes || tg.Pack() {
		t.Errorf("episodes: %+v", tg)
	}
}

// A film chosen through the same code is as before: grab (0, 0), item (0, 0)
// sent, the target is the movie.
func TestChooseAMovieIsUnchanged(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e, fg, _ := chooseEnv(t)
	plan, err := e.svc.PlanChoose(ctx, ChooseRequest{RequestID: e.movie.ID, ReleaseID: fg.ReleaseID})
	if err != nil {
		t.Fatal(err)
	}
	if tg := *plan.Target; tg.IsSpecial() || !tg.Movie() || tg.String() != "film" {
		t.Errorf("target = %+v", tg)
	}
	res, err := e.svc.Adopt(ctx, plan)
	if err != nil {
		t.Fatal(err)
	}
	if res.Grab.Season != 0 || res.Grab.Episode != 0 || stateOf(t, e.st, e.movie.ID, 0, 0) != store.StateSent {
		t.Errorf("grab %+v, item %q", res.Grab, stateOf(t, e.st, e.movie.ID, 0, 0))
	}
	// A special asked of a movie is not an entry of it.
	_, err = e.svc.PlanChoose(ctx, ChooseRequest{RequestID: e.movie.ID, Season: 0, Episode: 5, ReleaseID: fg.ReleaseID})
	if err == nil {
		t.Error("a special of a movie was planned")
	}
}

// A special chosen twice: the second is covered, and replaces the first only
// when asked.
func TestChooseASpecialTwiceIsCovered(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e := specialShow(t)
	a := rel("Serie.Finta.S00E05.ITA.1080p.WEB-DL.x264-AAA", gibs(2), 10)
	b := rel("Serie.Finta.S00E05.ITA.720p.WEB-DL.x264-BBB", gibs(1), 10)
	var found []store.FoundRelease
	pay := map[string]indexer.Payload{}
	for _, r := range []indexer.Release{a, b} {
		found = append(found, store.FoundRelease{ReleaseID: r.ID(), Status: store.FoundAccepted, Title: r.Title, Indexer: "fake", InfoHash: r.InfoHash, DownloadURL: r.DownloadURL, Size: r.Size, Score: 100})
		pay[r.Title] = indexer.Payload{Torrent: torrentOf(r.Title)}
	}
	if err := e.st.ReplaceFound(ctx, e.show.ID, 0, 5, found); err != nil {
		t.Fatal(err)
	}
	e.svc.Indexer = &fakeIndexer{payloads: pay}

	plan, err := e.svc.PlanChoose(ctx, ChooseRequest{RequestID: e.show.ID, Season: 0, Episode: 5, ReleaseID: found[0].ReleaseID})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Adopt(ctx, plan); err != nil {
		t.Fatal(err)
	}
	_, err = e.svc.PlanChoose(ctx, ChooseRequest{RequestID: e.show.ID, Season: 0, Episode: 5, ReleaseID: found[1].ReleaseID})
	if !errors.Is(err, ErrAdoptCovered) {
		t.Fatalf("err = %v, want ErrAdoptCovered", err)
	}
	plan, err = e.svc.PlanChoose(ctx, ChooseRequest{RequestID: e.show.ID, Season: 0, Episode: 5, ReleaseID: found[1].ReleaseID, Replace: true})
	if err != nil || len(plan.Replaces) != 1 || plan.Replaces[0].Grab.Episode != 5 {
		t.Fatalf("plan = %+v, %v", plan.Replaces, err)
	}
	if _, err := e.svc.Adopt(ctx, plan); err != nil {
		t.Fatal(err)
	}
	var active []store.Grab
	for _, g := range grabsOf2(t, e.st, e.show.ID) {
		if g.State != store.GrabReplaced {
			active = append(active, g)
		}
	}
	if len(active) != 1 || active[0].ReleaseID != found[1].ReleaseID || active[0].Season != 0 || active[0].Episode != 5 {
		t.Errorf("active grabs = %+v", active)
	}
	if got := stateOf(t, e.st, e.show.ID, 0, 5); got != store.StateSent {
		t.Errorf("item (0,5) = %q", got)
	}
}

func grabsOf2(t *testing.T, st *store.Store, id int64) []store.Grab {
	t.Helper()
	gs, err := st.Grabs(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return gs
}
