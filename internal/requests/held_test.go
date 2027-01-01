package requests

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/download/downloadtest"
	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/scoring"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/store/storetest"
	"github.com/manuwazhere/eminenza/internal/tmdb"
)

const (
	packName    = "Serie.Finta.S01.1080p.WEB-DL.x264.ITA-GRP"
	packAltName = "Serie.Finta.S01.720p.WEB-DL.x264.ITA-ALTRO"
)

// newPackEnv is a show request, season 1 of three episodes, whose pack was
// sent: a torrent in qBittorrent at 30%, a clock the test moves, and a last
// search with the pack only. Searches of the indexer find nothing new.
func newPackEnv(t *testing.T) *monitorEnv {
	t.Helper()
	return newPackEnvNamed(t, packName)
}

// newPackEnvNamed is newPackEnv with the pack named name.
func newPackEnvNamed(t *testing.T, packName string) *monitorEnv {
	t.Helper()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "eminenza.db")
	st := storetest.OpenAt(t, path)
	t.Cleanup(func() { st.Close() })
	f := newFakeClient()
	profile, err := scoring.Load("", 1)
	if err != nil {
		t.Fatal(err)
	}
	e := &monitorEnv{st: st, qbt: f, ix: &fakeIndexer{}, now: time.Now(), path: path}
	pack := rel(packName, 6*gib, 10)
	e.ix.search = func(indexer.Query) []indexer.Release { return []indexer.Release{pack} }
	sd := tmdb.Season{Number: 1}
	var eps []store.Episode
	for i := 1; i <= 3; i++ {
		air := e.now.AddDate(0, 0, -30+7*i)
		sd.Episodes = append(sd.Episodes, tmdb.Episode{Number: i, AirDate: air, Runtime: 50})
		eps = append(eps, store.Episode{Season: 1, Episode: i, AirDate: air})
	}
	e.svc = &Service{Store: st, Indexer: e.ix, Torrents: f, StallAfter: 6 * time.Hour, SavePath: "/downloads", Profile: profile,
		TMDB: &fakeTMDB{show: tmdb.Show{Details: tmdb.Details{ID: 300, Title: "Serie Finta", OriginalTitle: "Serie Finta", OriginalLanguage: "it", Year: 2026},
			EpisodeRuntime: 50, Seasons: []tmdb.SeasonSummary{{Number: 1}}}, seasons: map[int]tmdb.Season{1: sd}},
		Now: func() time.Time { return e.now }, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}

	e.req, _, err = st.AddRequest(ctx, store.Request{Kind: "tv", TMDBID: 300, Title: "Serie Finta", Year: 2026}, []store.Item{{Season: 1}})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.ReplaceSeason(ctx, e.req.ID, 1, eps[0].AirDate, eps, e.now); err != nil {
		t.Fatal(err)
	}
	e.found = []indexer.Release{pack}
	rows := []store.FoundRelease{{ReleaseID: pack.ID(), Status: store.FoundAccepted, Title: packName, Indexer: pack.Indexer,
		GUID: pack.GUID, InfoHash: pack.InfoHash, DownloadURL: pack.DownloadURL, Size: pack.Size, Score: 100, Quality: "WEBDL-1080p"}}
	if err := st.ReplaceFound(ctx, e.req.ID, 1, 0, rows); err != nil {
		t.Fatal(err)
	}
	e.grab, err = st.AddGrab(ctx, store.Grab{RequestID: e.req.ID, Season: 1, ReleaseID: pack.ID(), InfoHash: pack.InfoHash, Title: packName, Method: "torrent"})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetItem(ctx, e.req.ID, 1, 0, store.StateSent, ""); err != nil {
		t.Fatal(err)
	}
	f.Entries = []downloadtest.Entry{downloadtest.Ours(download.Torrent{Hash: pack.InfoHash, Name: packName, State: download.StateStalled, Progress: 0.3, Availability: 0.4,
		ContentPath: "/downloads/" + packName})}
	e.check(t) // starts the stall clock
	return e
}

// blockedPackEnv is newPackEnv after STALL_HOURS: the pack is blocked.
func blockedPackEnv(t *testing.T) *monitorEnv {
	t.Helper()
	e := newPackEnv(t)
	e.now = e.now.Add(7 * time.Hour)
	if g := e.check(t).Checks[0].Grab; g.State != store.GrabStalled {
		t.Fatalf("setup: grab = %+v", g)
	}
	return e
}

func (e *monitorEnv) packGrab(t *testing.T) store.Grab {
	t.Helper()
	for _, g := range e.grabs(t) {
		if g.ID == e.grab.ID {
			return g
		}
	}
	t.Fatal("the pack grab is gone")
	return store.Grab{}
}

func (e *monitorEnv) seasonItem(t *testing.T) store.State {
	t.Helper()
	items, err := e.st.Items(context.Background(), e.req.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range items {
		if it.Season == 1 && it.Episode == 0 {
			return it.State
		}
	}
	t.Fatal("no item for the season")
	return ""
}

// withAlternative makes the next searches find a second pack.
func (e *monitorEnv) withAlternative() {
	e.ix.search = func(indexer.Query) []indexer.Release {
		return []indexer.Release{rel(packName, 6*gib, 10), rel(packAltName, 6*gib, 10)}
	}
}

// Three searches of a blocked pack without an alternative hold it: the
// torrent stays, the season goes from sent to chosen and its episodes are
// searched (D42). The first two only count.
func TestBlockedPackIsHeldAtTheThirdSearchWithoutAlternative(t *testing.T) {
	t.Parallel()
	e := blockedPackEnv(t)
	for n := 1; n <= 2; n++ {
		res := e.refresh(t)
		if res.Failed || res.Alternatives != 0 || res.Held || res.NoAltSearches != n {
			t.Fatalf("search %d: result = %+v", n, res)
		}
		if g := e.packGrab(t); g.State != store.GrabStalled || g.NoAltSearches != n {
			t.Fatalf("search %d: grab = %s, count %d", n, g.State, g.NoAltSearches)
		}
		if got := e.seasonItem(t); got != store.StateSent {
			t.Fatalf("search %d: season = %s, want it still sent", n, got)
		}
	}
	res := e.refresh(t)
	if !res.Held || res.Alternatives != 0 || res.Check != nil || !strings.Contains(res.Note, "3 ricerche") {
		t.Fatalf("third search: result = %+v", res)
	}
	g := e.packGrab(t)
	if g.State != store.GrabHeld || g.NoAltSearches != 0 || g.Note != heldNote {
		t.Errorf("grab = %s, count %d, note %q", g.State, g.NoAltSearches, g.Note)
	}
	if got := e.seasonItem(t); got != store.StateChosen {
		t.Errorf("season item = %s, want chosen: the episodes are searched", got)
	}
	if got := e.events(t); got != "stalled,"+EventHeld {
		t.Errorf("events = %s", got)
	}
	e.untouched(t)
	if e.torrent(e.grab.InfoHash) == nil {
		t.Error("the torrent of the held pack was removed")
	}
	// The monitor keeps it held: never rewritten blocked, never replaced.
	e.withAlternative()
	for i := 0; i < 2; i++ {
		e.now = e.now.Add(time.Hour)
		rep := e.check(t)
		if len(rep.Checks) != 1 || rep.Checks[0].Grab.State != store.GrabHeld {
			t.Fatalf("check %d: %+v", i, rep.Checks)
		}
	}
	if g := e.packGrab(t); g.State != store.GrabHeld {
		t.Errorf("after the monitor: %s", g.State)
	}
	e.untouched(t)
	// And the search of the blocked downloads leaves it alone.
	if _, err := e.svc.RefreshBlocked(context.Background(), e.req.ID, e.grab.ID); !errors.Is(err, ErrNotBlocked) {
		t.Errorf("RefreshBlocked of a held pack: %v", err)
	}
}

// A search with an alternative starts the count again, also when the
// monitor keeps the pack (here the alternative cannot be fetched).
func TestAlternativeSearchResetsTheNoAlternativeCount(t *testing.T) {
	t.Parallel()
	e := blockedPackEnv(t)
	e.refresh(t)
	e.refresh(t)
	if g := e.packGrab(t); g.NoAltSearches != 2 {
		t.Fatalf("count = %d, want 2", g.NoAltSearches)
	}
	e.withAlternative()
	e.ix.failTitle = map[string]bool{packAltName: true}
	res := e.refresh(t)
	if res.Alternatives != 1 || res.Check == nil || res.Check.Replacement != nil || res.Held {
		t.Fatalf("result = %+v", res)
	}
	if g := e.packGrab(t); g.State != store.GrabStalled || g.NoAltSearches != 0 {
		t.Errorf("grab = %s, count %d, want blocked and 0", g.State, g.NoAltSearches)
	}
	// Two more searches without an alternative do not hold it: the count started again.
	e.ix.search = func(indexer.Query) []indexer.Release { return []indexer.Release{rel(packName, 6*gib, 10)} }
	e.ix.failTitle = nil
	e.refresh(t)
	e.refresh(t)
	if g := e.packGrab(t); g.State != store.GrabStalled || g.NoAltSearches != 2 {
		t.Errorf("grab = %s, count %d, want blocked and 2", g.State, g.NoAltSearches)
	}
}

// The count is in the database: a restart does not forget it.
func TestNoAlternativeCountSurvivesARestart(t *testing.T) {
	t.Parallel()
	e := blockedPackEnv(t)
	e.refresh(t)
	e.refresh(t)
	again, err := store.Open(e.path) // another process on the same database
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { again.Close() })
	e.svc.Store = again
	gs, err := again.Grabs(context.Background(), e.req.ID)
	if err != nil || len(gs) != 1 || gs[0].NoAltSearches != 2 {
		t.Fatalf("grabs after the restart = %+v, %v", gs, err)
	}
	if res := e.refresh(t); !res.Held {
		t.Errorf("third search after the restart: %+v, want it held", res)
	}
}

// The count goes back to 0 when the torrent moves again.
func TestNoAlternativeCountGoesBackWhenTheTorrentMoves(t *testing.T) {
	t.Parallel()
	e := blockedPackEnv(t)
	e.refresh(t)
	e.refresh(t)
	if g := e.packGrab(t); g.NoAltSearches != 2 {
		t.Fatalf("count = %d, want 2", g.NoAltSearches)
	}
	e.torrent(e.grab.InfoHash).Progress = 0.6
	e.torrent(e.grab.InfoHash).State = download.StateActive
	e.now = e.now.Add(time.Minute)
	if g := e.check(t).Checks[0].Grab; g.State != store.GrabDownloading {
		t.Fatalf("grab = %+v", g)
	}
	if g := e.packGrab(t); g.NoAltSearches != 0 {
		t.Errorf("count = %d, want 0 once the torrent moves", g.NoAltSearches)
	}
}

// A pack whose torrent is gone is searched too, and every search counts,
// with or without a release found; the third discards it, with no file
// removed, and the season is searched as usual. It never replaces it.
func TestMissingPackIsDiscardedAtTheThirdSearch(t *testing.T) {
	t.Parallel()
	e := newPackEnv(t)
	e.qbt.Entries = nil
	if g := e.check(t).Checks[0].Grab; g.State != store.GrabMissing {
		t.Fatalf("setup: grab = %+v", g)
	}
	e.withAlternative() // an alternative is found, and is not used
	for n := 1; n <= 2; n++ {
		res := e.refresh(t)
		if !res.Gone || res.Discarded || res.NoAltSearches != n || res.Check != nil {
			t.Fatalf("search %d: result = %+v", n, res)
		}
		if g := e.packGrab(t); g.State != store.GrabMissing || g.NoAltSearches != n {
			t.Fatalf("search %d: grab = %s, count %d", n, g.State, g.NoAltSearches)
		}
	}
	res := e.refresh(t)
	if !res.Discarded || !strings.Contains(res.Note, "file parziali") {
		t.Fatalf("third search: result = %+v", res)
	}
	g := e.packGrab(t)
	if g.State != store.GrabReplaced || !strings.Contains(g.Note, "file parziali restano nei download") {
		t.Errorf("grab = %s %q", g.State, g.Note)
	}
	if d, _ := e.st.Discarded(context.Background(), e.req.ID); !d[g.ReleaseID] {
		t.Errorf("discarded = %v, want the pack", d)
	}
	if got := e.seasonItem(t); got != store.StateChosen {
		t.Errorf("season item = %s, want chosen", got)
	}
	if got := e.events(t); got != "missing,"+EventMissingDiscarded {
		t.Errorf("events = %s", got)
	}
	e.untouched(t)
}

// A pack that was gone and is back counts from 0 again.
func TestMissingPackCountGoesBackWhenTheTorrentReturns(t *testing.T) {
	t.Parallel()
	e := newPackEnv(t)
	back := e.qbt.Entries[0]
	e.qbt.Entries = nil
	e.check(t)
	e.refresh(t)
	e.refresh(t)
	if g := e.packGrab(t); g.NoAltSearches != 2 {
		t.Fatalf("count = %d, want 2", g.NoAltSearches)
	}
	back.State, back.Progress = download.StateActive, 0.5
	e.qbt.Entries = []downloadtest.Entry{back}
	if g := e.check(t).Checks[0].Grab; g.State != store.GrabDownloading {
		t.Fatalf("grab = %+v", g)
	}
	if g := e.packGrab(t); g.NoAltSearches != 0 {
		t.Errorf("count = %d, want 0", g.NoAltSearches)
	}
}

// A movie or an episode whose torrent is gone is not searched again, and an
// adopted pack never.
func TestRefreshBlockedTakesOnlyBlockedAndMissingPacks(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e := newPackEnv(t)
	for i, c := range []struct {
		name            string
		season, episode int
		method          string
	}{
		{"an episode", 1, 2, "torrent"},
		{"a movie", 0, 0, "torrent"},
		{"an adopted pack", 1, 0, MethodAdopted},
	} {
		name := c.name
		g, err := e.st.AddGrab(ctx, store.Grab{RequestID: e.req.ID, Season: c.season, Episode: c.episode, ReleaseID: "x:" + name, InfoHash: fmt.Sprintf("%040d", i+1), Title: "X.S01E02", Method: c.method})
		if err != nil {
			t.Fatal(err)
		}
		g.State = store.GrabMissing
		if err := e.st.UpdateGrab(ctx, g); err != nil {
			t.Fatal(err)
		}
		if _, err := e.svc.RefreshBlocked(ctx, e.req.ID, g.ID); !errors.Is(err, ErrNotBlocked) {
			t.Errorf("%s gone: err = %v, want ErrNotBlocked", name, err)
		}
	}
	if len(e.ix.queries) != 0 {
		t.Errorf("searched: %+v", e.ix.queries)
	}
}

// A held pack gone from the client is discarded at once: no three searches,
// no file removed, and the grab is never a missing torrent. With dry nothing
// is written.
func TestHeldPackGoneFromTheClientIsDiscardedAtOnce(t *testing.T) {
	t.Parallel()
	e := blockedPackEnv(t)
	for i := 0; i < 3; i++ {
		e.refresh(t)
	}
	if g := e.packGrab(t); g.State != store.GrabHeld {
		t.Fatalf("setup: %s", g.State)
	}
	e.qbt.Entries = nil
	before := e.packGrab(t)
	eventsBefore := e.events(t)

	rep, err := e.svc.Check(context.Background(), true)
	if err != nil || len(rep.Checks) != 1 || rep.Checks[0].Grab.State != store.GrabHeld {
		t.Fatalf("dry check: %+v, %v", rep.Checks, err)
	}
	if after := e.packGrab(t); !reflect.DeepEqual(after, before) || e.events(t) != eventsBefore {
		t.Errorf("a dry check changed the grab: %+v, was %+v; events %s", after, before, e.events(t))
	}

	if g := e.check(t).Checks[0].Grab; g.State != store.GrabReplaced {
		t.Fatalf("check: %+v", g)
	}
	g := e.packGrab(t)
	if g.State != store.GrabReplaced || !strings.Contains(g.Note, "file parziali restano nei download") {
		t.Errorf("grab = %s %q", g.State, g.Note)
	}
	if d, _ := e.st.Discarded(context.Background(), e.req.ID); !d[g.ReleaseID] {
		t.Errorf("discarded = %v, want the pack", d)
	}
	if got := e.events(t); got != "stalled,"+EventHeld+","+EventHeldGone {
		t.Errorf("events = %s", got)
	}
	if got := e.seasonItem(t); got != store.StateChosen {
		t.Errorf("season item = %s, want chosen", got)
	}
	e.untouched(t)
}

// With dry a held pack present is not saved either.
func TestHeldPackDryCheckSavesNothing(t *testing.T) {
	t.Parallel()
	e := blockedPackEnv(t)
	for i := 0; i < 3; i++ {
		e.refresh(t)
	}
	e.torrent(e.grab.InfoHash).Progress = 0.9
	before := e.packGrab(t)
	e.now = e.now.Add(time.Hour)
	if _, err := e.svc.Check(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	if after := e.packGrab(t); !reflect.DeepEqual(after, before) {
		t.Errorf("a dry check changed the grab: %+v, was %+v", after, before)
	}
	e.check(t)
	if g := e.packGrab(t); g.State != store.GrabHeld || g.Progress != 0.9 {
		t.Errorf("after a real check: %s %.2f, want it held and followed", g.State, g.Progress)
	}
}

// The fast polling of the monitor does not hold on to a held pack.
func TestActiveIgnoresAHeldPack(t *testing.T) {
	t.Parallel()
	tr := &download.Torrent{Progress: 0.4, State: download.StateActive}
	if !Active(CheckReport{Checks: []Check{{Torrent: tr, Grab: store.Grab{State: store.GrabCompleted}}}}) {
		t.Fatal("a download in progress is active")
	}
	if Active(CheckReport{Checks: []Check{{Torrent: tr, Grab: store.Grab{State: store.GrabHeld}}}}) {
		t.Error("a held pack makes the monitor poll fast")
	}
}

// With a held pack an episode is searched and sent; a pack is not, whatever
// the search finds (the whole path of the search, not only the reservation).
func TestEpisodeIsSentOverAHeldPackAndAPackIsNot(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e := blockedPackEnv(t)
	for i := 0; i < 3; i++ {
		e.refresh(t)
	}
	e.ix.search = func(q indexer.Query) []indexer.Release {
		if q.Episode == 0 {
			return []indexer.Release{rel(packAltName, 6*gib, 10)}
		}
		return []indexer.Release{rel(fmt.Sprintf("Serie.Finta.S01E%02d.1080p.WEB-DL.x264.ITA-GRP", q.Episode), gib, 10)}
	}
	res, err := e.svc.ProcessItem(ctx, e.req.ID, 1, 0, false)
	if !errors.Is(err, ErrItemCovered) && !errors.Is(res.Err, ErrItemCovered) || len(e.qbt.added) != 0 {
		t.Errorf("a pack over a held pack: %+v, %v, added %v; want ErrItemCovered and nothing sent", res, err, e.qbt.added)
	}
	res, err = e.svc.ProcessItem(ctx, e.req.ID, 1, 2, false)
	if err != nil || res.Status != ItemSent || len(e.qbt.added) != 1 {
		t.Fatalf("episode over a held pack: %+v, %v, added %v", res, err, e.qbt.added)
	}
	if g := e.packGrab(t); g.State != store.GrabHeld {
		t.Errorf("the held pack is %s", g.State)
	}
}
