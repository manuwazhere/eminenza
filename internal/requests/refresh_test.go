package requests

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/download/downloadtest"
	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/scoring"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/tmdb"
)

// blockedEnv is a monitorEnv whose only download is blocked (nothing else in
// the last search), with TMDB and a profile for new searches.
func blockedEnv(t *testing.T, state string) *monitorEnv {
	t.Helper()
	e := newMonitorEnv(t)
	profile, err := scoring.Load("", 1)
	if err != nil {
		t.Fatal(err)
	}
	e.svc.Profile = profile
	e.svc.TMDB = &fakeTMDB{movie: tmdb.Movie{Details: tmdb.Details{ID: 192, Title: "Il nome della rosa", OriginalTitle: "The Name of the Rose", OriginalLanguage: "en", Year: 1986}, Runtime: 131}}
	tr := e.torrent(e.grab.InfoHash)
	tell(tr, state)
	if state == "metaDL" {
		tr.Progress = 0
	}
	e.now = e.now.Add(7 * time.Hour)
	if g := e.check(t).Checks[0].Grab; g.State != store.GrabStalled {
		t.Fatalf("setup: grab = %+v", g)
	}
	e.untouched(t)
	return e
}

func (e *monitorEnv) refresh(t *testing.T) RefreshResult {
	t.Helper()
	res, err := e.svc.RefreshBlocked(context.Background(), e.req.ID, e.grab.ID)
	if err != nil {
		t.Fatalf("RefreshBlocked: %v", err)
	}
	return res
}

func (e *monitorEnv) saved(t *testing.T) []store.FoundRelease {
	t.Helper()
	f, err := e.st.Found(context.Background(), e.req.ID, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

// A new search finds an alternative that the last one did not have: the
// blocked torrent goes with its partial files, its release is discarded and
// the alternative is sent. Other categories are not touched.
func TestRefreshBlockedFindsAlternative(t *testing.T) {
	t.Parallel()
	for _, state := range []string{"stalledDL", "metaDL"} { // a magnet that never got its metadata counts too
		t.Run(state, func(t *testing.T) {
			e := blockedEnv(t, state)
			other := downloadtest.Theirs(download.Torrent{Hash: strings.Repeat("e", 40), Name: "Other", State: download.StateStalled})
			e.qbt.Entries = append(e.qbt.Entries, other)
			blocked := e.found[0]
			alt := rel(alt720, 4*gib, 10)
			e.ix.search = func(indexer.Query) []indexer.Release { return []indexer.Release{rel(blockedName, 4*gib, 10), alt} }

			res := e.refresh(t)
			if res.Failed || res.Alternatives != 1 || res.Check == nil || res.Check.Replacement == nil || res.Check.Replacement.Title != alt720 {
				t.Fatalf("result = %+v", res)
			}
			if want := blocked.InfoHash + " true"; len(e.qbt.deletes) != 1 || e.qbt.deletes[0] != want {
				t.Errorf("deletes = %v, want the blocked torrent with its files", e.qbt.deletes)
			}
			if len(e.qbt.added) != 1 || e.qbt.added[0] != alt.InfoHash {
				t.Errorf("added = %v", e.qbt.added)
			}
			if e.torrent(other.Hash) == nil {
				t.Error("a torrent of another category was touched")
			}
			if d, _ := e.st.Discarded(context.Background(), e.req.ID); !d[blocked.ID()] || len(d) != 1 {
				t.Errorf("discarded = %v", d)
			}
			gs := e.grabs(t)
			if len(gs) != 2 || gs[0].State != store.GrabReplaced || gs[1].State != store.GrabDownloading {
				t.Errorf("grabs = %+v", gs)
			}
			if got := e.events(t); got != "stalled,replaced,sent" {
				t.Errorf("events = %s", got)
			}
			// The new search is the one saved.
			var titles []string
			for _, f := range e.saved(t) {
				titles = append(titles, f.Title)
			}
			if !strings.Contains(strings.Join(titles, " "), alt720) {
				t.Errorf("saved search = %v", titles)
			}
		})
	}
}

// A torrent refused by the engine (invalid), blocked with no alternative,
// taken up by the search of the blocked downloads: the new search finds
// one, and the invalid torrent goes never with its files (first review of
// 17 November, opus-4, note 4a: refresh reads the torrent as the
// downloader shows it now, Invalid included).
func TestRefreshBlockedInvalidGoesWithoutFiles(t *testing.T) {
	t.Parallel()
	e := newMonitorEnv(t)
	profile, err := scoring.Load("", 1)
	if err != nil {
		t.Fatal(err)
	}
	e.svc.Profile = profile
	e.svc.TMDB = &fakeTMDB{movie: tmdb.Movie{Details: tmdb.Details{ID: 192, Title: "Il nome della rosa", OriginalTitle: "The Name of the Rose", OriginalLanguage: "en", Year: 1986}, Runtime: 131}}
	e.svc.Torrents = invalidTorrents{Torrents: e.svc.Torrents, hash: e.grab.InfoHash}
	if g := e.check(t).Checks[0].Grab; g.State != store.GrabStalled || !strings.Contains(g.Note, invalidNote) {
		t.Fatalf("setup: grab = %s %q", g.State, g.Note)
	}
	blocked := e.found[0]
	alt := rel(alt720, 4*gib, 10)
	e.ix.search = func(indexer.Query) []indexer.Release { return []indexer.Release{rel(blockedName, 4*gib, 10), alt} }

	res := e.refresh(t)
	if res.Failed || res.Check == nil || res.Check.Replacement == nil || res.Check.Replacement.Title != alt720 {
		t.Fatalf("result = %+v", res)
	}
	if want := blocked.InfoHash + " false"; len(e.qbt.deletes) != 1 || e.qbt.deletes[0] != want {
		t.Errorf("deletes = %v, want the invalid torrent without its files", e.qbt.deletes)
	}
	if len(e.qbt.added) != 1 || e.qbt.added[0] != alt.InfoHash {
		t.Errorf("added = %v, want the alternative", e.qbt.added)
	}
}

// Nothing new: the torrent stays, blocked, and the new search is saved.
func TestRefreshBlockedNothingFound(t *testing.T) {
	t.Parallel()
	e := blockedEnv(t, "stalledDL")
	// The new search finds the blocked release only (grabbed already) and a
	// release that is not Italian (below MIN_SCORE).
	e.ix.search = func(indexer.Query) []indexer.Release {
		return []indexer.Release{rel(blockedName, 4*gib, 10), rel("The.Name.of.the.Rose.1986.720p.BluRay.x264-ENG", 4*gib, 50)}
	}
	res := e.refresh(t)
	if res.Failed || res.Alternatives != 0 || res.Check != nil || res.Found != 2 || !strings.Contains(res.Note, "nessuna alternativa accettata") {
		t.Fatalf("result = %+v", res)
	}
	e.untouched(t)
	if e.torrent(e.grab.InfoHash) == nil {
		t.Error("the blocked torrent was removed")
	}
	if gs := e.grabs(t); len(gs) != 1 || gs[0].State != store.GrabStalled {
		t.Errorf("grabs = %+v", gs)
	}
	if got := len(e.saved(t)); got != 2 {
		t.Errorf("the new search was not saved: %d rows", got)
	}
}

// A search that could not be done never replaces the saved releases.
func TestRefreshBlockedFailedKeepsSavedReleases(t *testing.T) {
	t.Parallel()
	down := []indexer.Status{{Indexer: "a", Planned: 1, Timeout: time.Minute}, {Indexer: "b", Planned: 1, Disabled: "disabled"}}
	for name, fail := range map[string]func(e *monitorEnv){
		"every indexer fails": func(e *monitorEnv) { e.ix.statuses = down },
		"prowlarr down":       func(e *monitorEnv) { e.ix.err = errors.New("connection refused") },
		"tmdb down":           func(e *monitorEnv) { e.svc.TMDB.(*fakeTMDB).err = errors.New("tmdb down") },
	} {
		t.Run(name, func(t *testing.T) {
			e := blockedEnv(t, "stalledDL")
			e.ix.search = func(indexer.Query) []indexer.Release { return []indexer.Release{rel(alt720, 4*gib, 10)} }
			before := e.saved(t)
			fail(e)
			res := e.refresh(t)
			if !res.Failed || res.Err == nil || res.Check != nil {
				t.Fatalf("result = %+v", res)
			}
			after := e.saved(t)
			if len(after) != len(before) || after[0].Title != before[0].Title {
				t.Errorf("saved releases changed: %+v, was %+v", after, before)
			}
			e.untouched(t)
		})
	}
}

func TestRefreshBlockedNotBlocked(t *testing.T) {
	t.Parallel()
	e := newMonitorEnv(t) // downloading
	if _, err := e.svc.RefreshBlocked(context.Background(), e.req.ID, e.grab.ID); !errors.Is(err, ErrNotBlocked) {
		t.Errorf("downloading grab err = %v", err)
	}
	if _, err := e.svc.RefreshBlocked(context.Background(), e.req.ID, 99); !errors.Is(err, ErrNoSuchItem) {
		t.Errorf("unknown grab err = %v", err)
	}
	if len(e.ix.queries) != 0 {
		t.Errorf("searched: %+v", e.ix.queries)
	}
}
