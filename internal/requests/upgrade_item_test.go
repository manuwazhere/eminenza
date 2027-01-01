package requests

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"slices"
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

// The automatic replacement of a library item below 1080p (D48): UpgradeItem.

const (
	upOld720   = "Il.Nome.Della.Rosa.1986.720p.BluRay.x264.ITA-OLD"
	upNew1080  = "Il.Nome.Della.Rosa.1986.1080p.BluRay.x264.ITA-NEW"
	upNew1080b = "Il.Nome.Della.Rosa.1986.1080p.WEB-DL.x264.ITA-NEW2"
	upNew720   = "Il.Nome.Della.Rosa.1986.720p.BluRay.x264.ITA-NEW3"
	upNewENG   = "Il.Nome.Della.Rosa.1986.1080p.BluRay.x264.ENG-NEW4" // not Italian: refused
)

type upgradeWorld struct {
	*swapEnv
	old     store.Grab
	results []indexer.Release
}

// newUpgradeWorld is an imported film below 1080p (its torrent complete, its
// video in the library), with a profile, TMDB and an indexer that finds results.
func newUpgradeWorld(t *testing.T) *upgradeWorld {
	t.Helper()
	return newUpgradeWorldWith(t, "torrent", upOld720)
}

// newUpgradeWorldWith is newUpgradeWorld with the method and the title of the
// old grab given.
func newUpgradeWorldWith(t *testing.T, method, title string) *upgradeWorld {
	t.Helper()
	w := newSwapEnv(t, false)
	w.downloads()
	if err := w.st.DeleteGrab(ctx, w.monitorEnv.grab.ID); err != nil {
		t.Fatal(err)
	}
	profile, err := scoring.Load("", 1)
	if err != nil {
		t.Fatal(err)
	}
	w.svc.Profile = profile
	w.svc.TMDB = &fakeTMDB{movie: tmdb.Movie{Details: tmdb.Details{ID: 192, Title: "Il nome della rosa", OriginalTitle: "The Name of the Rose", OriginalLanguage: "en", Year: 1986}, Runtime: 131}}
	uw := &upgradeWorld{swapEnv: w}
	w.ix.search = func(indexer.Query) []indexer.Release { return uw.results }
	var err2 error
	uw.old, err2 = w.st.AddGrab(ctx, store.Grab{RequestID: w.req.ID, ReleaseID: title, InfoHash: hashOf(title), Title: title, Method: method, State: store.GrabImported})
	if err2 != nil {
		t.Fatal(err2)
	}
	w.torrent(t, uw.old, map[string]string{title + "/old.mkv": "OLD-VIDEO"})
	w.oldFile(t, uw.old, filepath.Join(movieDir(w), "Il nome della rosa (1986).mkv"), "OLD-VIDEO", 0, 0)
	return uw
}

func (uw *upgradeWorld) offer(releases ...indexer.Release) { uw.results = releases }

func (uw *upgradeWorld) upgrade(t *testing.T) UpgradeResult {
	t.Helper()
	res, err := uw.svc.UpgradeItem(ctx, uw.req.ID, 0, 0)
	if err != nil {
		t.Fatalf("UpgradeItem: %v", err)
	}
	return res
}

func (uw *upgradeWorld) searches() int { return len(uw.ix.queries) }

// A 1080p release accepted and within the limit replaces the imported film:
// the swap of D36, with a grab of the method upgrade. Whatever method the old
// grab has (the search, a choice by hand, an adoption).
func TestUpgradeItemReplacesAnImportedMovie(t *testing.T) {
	t.Parallel()
	for _, method := range []string{"torrent", MethodManual, MethodAdopted, MethodUpgrade} {
		t.Run(method, func(t *testing.T) {
			uw := newUpgradeWorldWith(t, method, upOld720)
			uw.offer(rel(upNew720, 4*gib, 10), rel(upNew1080, 4*gib, 10))
			res := uw.upgrade(t)
			if res.Status != UpgradeSent || !res.Searched || res.Release != upNew1080 {
				t.Fatalf("result = %+v, want the 1080p sent", res)
			}
			grabs := uw.grabsOf(t)
			if len(grabs) != 2 {
				t.Fatalf("grabs = %+v", grabs)
			}
			n := grabs[1]
			if n.Method != MethodUpgrade || n.Title != upNew1080 || n.State != store.GrabDownloading {
				t.Errorf("new grab = %+v, want a downloading one of the method upgrade", n)
			}
			if o := grabs[0]; o.State != store.GrabReplaced || !o.RemovePending {
				t.Errorf("old grab = %+v, want replaced and waiting for the swap", o)
			}
			if !hasEvent(eventsOf(t, uw.st, uw.req.ID), EventUpgradeSent, upNew1080) {
				t.Errorf("events = %+v, want %s", eventsOf(t, uw.st, uw.req.ID), EventUpgradeSent)
			}
			// The side effect, chosen: the saved list is the one of this search.
			titles := uw.saved(t, 0)
			if !slices.Contains(titles, upNew1080) || !slices.Contains(titles, upNew720) {
				t.Errorf("saved search = %v, want the releases of this search", titles)
			}
		})
	}
}

func (uw *upgradeWorld) grabsOf(t *testing.T) []store.Grab {
	t.Helper()
	gs, err := uw.st.Grabs(ctx, uw.req.ID)
	if err != nil {
		t.Fatal(err)
	}
	return gs
}

func (uw *upgradeWorld) saved(t *testing.T, _ int64) []string {
	t.Helper()
	f, err := uw.st.Found(ctx, uw.req.ID, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, x := range f {
		out = append(out, x.Title)
	}
	return out
}

// Nothing better: a 720p, a release the scoring refuses, one over the size
// limit, one already tried. The result is none, nothing is sent.
func TestUpgradeItemNeedsABetterRelease(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name     string
		releases []indexer.Release
		tried    bool
	}{
		{"only 720p", []indexer.Release{rel(upNew720, 4*gib, 10)}, false},
		{"not Italian", []indexer.Release{rel(upNewENG, 4*gib, 10)}, false},
		{"over the size limit", []indexer.Release{rel(upNew1080, 60*gib, 10)}, false},
		{"nothing", nil, false},
		{"already tried", []indexer.Release{rel(upNew1080, 4*gib, 10)}, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			uw := newUpgradeWorld(t)
			if c.tried {
				r := rel(upNew1080, 4*gib, 10)
				if _, err := uw.st.AddGrab(ctx, store.Grab{RequestID: uw.req.ID, ReleaseID: r.ID(), InfoHash: r.InfoHash, Title: upNew1080, Method: MethodManual, State: store.GrabReplaced}); err != nil {
					t.Fatal(err)
				}
			}
			uw.offer(c.releases...)
			res := uw.upgrade(t)
			if res.Status != UpgradeNone || !res.Searched || res.Note != upgradeNotBetter {
				t.Errorf("result = %+v, want none with the note %q", res, upgradeNotBetter)
			}
			uw.untouched(t)
			if g := uw.grabNow(t, uw.old.ID); g.State != store.GrabImported {
				t.Errorf("old grab = %+v, want it as it was", g)
			}
		})
	}
}

// An item at 1080p or more, or of a resolution that is not known, is not
// searched; one that is not in the library is an error the round turns into
// the end of its row.
func TestUpgradeItemOnlyBelow1080WithAKnownResolution(t *testing.T) {
	t.Parallel()
	for _, title := range []string{"Il.Nome.Della.Rosa.1986.1080p.BluRay.x264.ITA-OLD", "Il.Nome.Della.Rosa.1986.2160p.WEB-DL.ITA-OLD", "Il nome della rosa 1986 ITA"} {
		uw := newUpgradeWorldWith(t, "torrent", title)
		uw.offer(rel(upNew1080, 4*gib, 10))
		if res := uw.upgrade(t); res.Status != UpgradeSkipped || res.Note != upgradeAlready1080 || uw.searches() != 0 {
			t.Errorf("%s: result = %+v, searches %d", title, res, uw.searches())
		}
	}
	uw := newUpgradeWorld(t)
	if _, err := uw.svc.UpgradeItem(ctx, uw.req.ID, 1, 2); !errors.Is(err, ErrNoSuchItem) {
		t.Errorf("an item not in the library: err = %v, want ErrNoSuchItem", err)
	}
}

// The guard of the space: the free space left after the new release must stay
// at the minimum; 0 reads nothing; unreadable puts it off.
func TestUpgradeItemSpaceGuard(t *testing.T) {
	t.Parallel()
	const min = 20
	for _, c := range []struct {
		name      string
		min       int64
		free      int64
		freeErr   error
		want      UpgradeStatus
		wantNote  string
		wantReads int
	}{
		{"above", min, 30 * gib, nil, UpgradeSent, "", 1},
		{"exactly the minimum", min, 24 * gib, nil, UpgradeSent, "", 1},
		{"below", min, 22 * gib, nil, UpgradePostponed,
			"sostituzione automatica rimandata: spazio libero 22,0 GiB; tolta la release (4,0 GiB) resterebbero meno dei 20,0 GiB richiesti", 1},
		{"zero is no guard", 0, 1 * gib, nil, UpgradeSent, "", 0},
		{"not readable", min, 0, errors.New("statfs: boom"), UpgradePostponed, "sostituzione automatica rimandata: spazio libero non leggibile (cartella dei download)", 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			uw := newUpgradeWorld(t)
			reads := 0
			uw.svc.UpgradeMinFree = c.min * gib
			uw.svc.FreeSpace = func(dir string) (int64, error) {
				reads++
				if dir != uw.svc.SavePath {
					t.Errorf("free space read of %q, want the folder of the downloads %q", dir, uw.svc.SavePath)
				}
				return c.free, c.freeErr
			}
			uw.offer(rel(upNew1080, 4*gib, 10))
			res := uw.upgrade(t)
			if res.Status != c.want || (c.wantNote != "" && res.Note != c.wantNote) || reads != c.wantReads {
				t.Errorf("result = %+v, reads %d; want %s %q, %d reads", res, reads, c.want, c.wantNote, c.wantReads)
			}
			if c.want != UpgradeSent {
				uw.untouched(t)
				if g := uw.grabNow(t, uw.old.ID); g.State != store.GrabImported {
					t.Errorf("old grab = %+v", g)
				}
			}
		})
	}
}

// The ceilings are counted from the database: one replacement under way, any
// request's, and two sent in the last 24 hours. Nothing is searched while
// they are full; they hold in another process (a restart).
func TestUpgradeItemCeilings(t *testing.T) {
	t.Parallel()
	other := func(uw *upgradeWorld, name string, state store.GrabState) {
		t.Helper()
		r := rel(name, 4*gib, 10)
		if _, err := uw.st.AddGrab(ctx, store.Grab{RequestID: uw.req.ID, Season: 3, Episode: 3, ReleaseID: r.ID(), InfoHash: r.InfoHash, Title: name, Method: MethodUpgrade, State: state}); err != nil {
			t.Fatal(err)
		}
	}
	t.Run("one under way", func(t *testing.T) {
		for _, st := range []store.GrabState{store.GrabReserved, store.GrabDownloading, store.GrabCompleted} {
			uw := newUpgradeWorld(t)
			other(uw, "Altro.Film.2001.1080p.ITA-A", st)
			uw.offer(rel(upNew1080, 4*gib, 10))
			res := uw.upgrade(t)
			if res.Status != UpgradeWaits || !res.Ceiling || res.Note != upgradeBusyOne || uw.searches() != 0 {
				t.Errorf("%s: result = %+v, searches %d, want waiting with no search", st, res, uw.searches())
			}
		}
	})
	t.Run("not under way, they free the place", func(t *testing.T) {
		for _, st := range []store.GrabState{store.GrabStalled, store.GrabHeld, store.GrabPartial, store.GrabMissing, store.GrabImportFailed, store.GrabReplaced, store.GrabImported} {
			uw := newUpgradeWorld(t)
			other(uw, "Altro.Film.2001.1080p.ITA-A", st)
			uw.offer(rel(upNew1080, 4*gib, 10))
			if res := uw.upgrade(t); res.Status != UpgradeSent {
				t.Errorf("%s: result = %+v, want sent: one grab does not fill the ceiling", st, res)
			}
		}
	})
	t.Run("two in 24 hours, sliding", func(t *testing.T) {
		uw := newUpgradeWorld(t)
		other(uw, "Altro.Film.2001.1080p.ITA-A", store.GrabImported)
		other(uw, "Altro.Film.2002.1080p.ITA-B", store.GrabImported)
		uw.offer(rel(upNew1080, 4*gib, 10))
		uw.svc.Now = func() time.Time { return time.Now() }
		res := uw.upgrade(t)
		if res.Status != UpgradeWaits || !res.Ceiling || res.Note != upgradeBusyDay || uw.searches() != 0 {
			t.Fatalf("result = %+v, searches %d, want waiting with no search", res, uw.searches())
		}
		// A restart: another process on the same database counts the same.
		st2, err := store.Open(uw.path)
		if err != nil {
			t.Fatal(err)
		}
		defer st2.Close()
		again := uw.fresh()
		again.Store, again.Profile, again.TMDB, again.Now = st2, uw.svc.Profile, uw.svc.TMDB, uw.svc.Now
		if res, err := again.UpgradeItem(ctx, uw.req.ID, 0, 0); err != nil || res.Status != UpgradeWaits || res.Note != upgradeBusyDay {
			t.Errorf("after a restart: %+v, %v, want the same ceiling", res, err)
		}
		// 25 hours later the two are out of the window.
		uw.svc.Now = func() time.Time { return time.Now().Add(25 * time.Hour) }
		if res := uw.upgrade(t); res.Status != UpgradeSent {
			t.Errorf("25 hours later: %+v, want sent", res)
		}
	})
}

// A replacement of the same item that is open (not closed: imported, replaced
// or import_failed) stops a new one on that item. A replaced one is closed.
func TestUpgradeItemWaitsForTheOpenOneOfTheSameItem(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		state store.GrabState
		waits bool
	}{
		{store.GrabStalled, true}, {store.GrabHeld, true}, {store.GrabPartial, true}, {store.GrabMissing, true},
		{store.GrabReserved, true}, {store.GrabDownloading, true}, {store.GrabCompleted, true},
		{store.GrabReplaced, false},
	} {
		t.Run(string(c.state), func(t *testing.T) {
			uw := newUpgradeWorld(t)
			r := rel(upNew1080b, 4*gib, 10)
			if _, err := uw.st.AddGrab(ctx, store.Grab{RequestID: uw.req.ID, ReleaseID: r.ID(), InfoHash: r.InfoHash, Title: upNew1080b, Method: MethodUpgrade, State: c.state}); err != nil {
				t.Fatal(err)
			}
			uw.offer(rel(upNew1080, 4*gib, 10))
			res := uw.upgrade(t)
			if c.waits && (res.Status != UpgradeWaits || res.Note != upgradeBusySame && res.Note != upgradeBusyOne || uw.searches() != 0) {
				t.Errorf("result = %+v, searches %d, want waiting with no search", res, uw.searches())
			}
			if !c.waits && res.Status != UpgradeSent {
				t.Errorf("result = %+v, want sent: that one is closed", res)
			}
		})
	}
}

// One whose import failed is closed too, but the swap would replace it with the
// old grab, and it is not in the library: nothing starts, and the note says why.
func TestUpgradeItemNotWhileAnImportFailedOneCoversTheItem(t *testing.T) {
	t.Parallel()
	uw := newUpgradeWorld(t)
	r := rel(upNew1080b, 4*gib, 10)
	if _, err := uw.st.AddGrab(ctx, store.Grab{RequestID: uw.req.ID, ReleaseID: r.ID(), InfoHash: r.InfoHash, Title: upNew1080b, Method: MethodUpgrade, State: store.GrabImportFailed}); err != nil {
		t.Fatal(err)
	}
	uw.offer(rel(upNew1080, 4*gib, 10))
	res := uw.upgrade(t)
	if res.Status != UpgradeNotDone || res.Note != upgradeNotImported {
		t.Errorf("result = %+v, want not done: %q", res, upgradeNotImported)
	}
	uw.untouched(t)
}

// A second film A, with a replacement left blocked, does not stop the
// replacement of the film B: the place is free (stalled is not under way).
func TestAStalledUpgradeOfOneItemDoesNotStopAnother(t *testing.T) {
	t.Parallel()
	uw := newUpgradeWorld(t)
	// B: another film, with its own imported grab below 1080p.
	b, _, err := uw.st.AddRequest(ctx, store.Request{Kind: "movie", TMDBID: 193, Title: "Altro Film", Year: 1990}, []store.Item{{}})
	if err != nil {
		t.Fatal(err)
	}
	bOld, err := uw.st.AddGrab(ctx, store.Grab{RequestID: b.ID, ReleaseID: "b-old", InfoHash: hashOf("b-old"), Title: "Altro.Film.1990.720p.BluRay.x264.ITA-OLD", Method: "torrent", State: store.GrabImported})
	if err != nil {
		t.Fatal(err)
	}
	_ = bOld
	// A has its replacement stalled.
	r := rel(upNew1080b, 4*gib, 10)
	if _, err := uw.st.AddGrab(ctx, store.Grab{RequestID: uw.req.ID, ReleaseID: r.ID(), InfoHash: r.InfoHash, Title: upNew1080b, Method: MethodUpgrade, State: store.GrabStalled}); err != nil {
		t.Fatal(err)
	}
	uw.offer(rel(upNew1080, 4*gib, 10))
	if res := uw.upgrade(t); res.Status != UpgradeWaits || res.Note != upgradeBusySame {
		t.Fatalf("A: %+v, want waiting for its open replacement", res)
	}
	// B passes the ceiling and the same-item rule: it is searched.
	uw.svc.TMDB = &movies{a: uw.svc.TMDB.(*fakeTMDB), b: tmdb.Movie{Details: tmdb.Details{ID: 193, Title: "Altro Film", OriginalTitle: "Altro Film", OriginalLanguage: "it", Year: 1990}, Runtime: 100}}
	uw.offer(rel("Altro.Film.1990.1080p.BluRay.x264.ITA-NEW", 4*gib, 10))
	res, err := uw.svc.UpgradeItem(ctx, b.ID, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if res.Searched != true || res.Status == UpgradeWaits {
		t.Errorf("B: %+v, want searched: the stalled replacement of A holds no place", res)
	}
}

// movies serves two films.
type movies struct {
	a *fakeTMDB
	b tmdb.Movie
}

func (m *movies) Movie(ctx context.Context, id int) (tmdb.Movie, error) {
	if id == m.b.ID {
		return m.b, nil
	}
	return m.a.Movie(ctx, id)
}
func (m *movies) Show(ctx context.Context, id int) (tmdb.Show, error) { return m.a.Show(ctx, id) }
func (m *movies) Season(ctx context.Context, id, n int) (tmdb.Season, error) {
	return m.a.Season(ctx, id, n)
}

// --- shows: the old grab holds several episodes (Black Mirror S04) ---

const (
	upShowOld    = "Serie.Finta.S01E01-E06.720p.WEB-DL.x264.ITA-OLD"
	upShowE01    = "Serie.Finta.S01E01.1080p.WEB-DL.x264.ITA-GRP"
	upShowRange  = "Serie.Finta.S01E01-E06.1080p.WEB-DL.x264.ITA-GRP"
	upShowPack   = "Serie.Finta.S01.1080p.WEB-DL.x264.ITA-GRP"
	upShowRange5 = "Serie.Finta.S01E01-E05.1080p.WEB-DL.x264.ITA-GRP"
)

// showWorld is a show of six episodes whose old grab has the key (1,1), a
// title the test sets, and imports rows the test sets.
type showWorld struct {
	*swapEnv
	old     store.Grab
	results []indexer.Release
}

func newShowWorld(t *testing.T, title string, dests map[string]int) *showWorld {
	t.Helper()
	return newShowWorldAt(t, title, dests, 1)
}

// newShowWorldAt is newShowWorld with the old grab under the key (1, episode):
// episode 0 is a pack of the whole season.
func newShowWorldAt(t *testing.T, title string, dests map[string]int, episode int) *showWorld {
	t.Helper()
	w := newSwapEnv(t, true)
	w.downloads()
	profile, err := scoring.Load("", 1)
	if err != nil {
		t.Fatal(err)
	}
	w.svc.Profile = profile
	sd := tmdb.Season{Number: 1}
	for i := 1; i <= 6; i++ {
		sd.Episodes = append(sd.Episodes, tmdb.Episode{Number: i, AirDate: w.now.AddDate(0, 0, -100+i), Runtime: 50})
	}
	w.svc.TMDB = &fakeTMDB{show: tmdb.Show{Details: tmdb.Details{ID: 7, Title: "Serie Finta", OriginalTitle: "Serie Finta", OriginalLanguage: "it", Year: 2025},
		EpisodeRuntime: 50, Seasons: []tmdb.SeasonSummary{{Number: 1}}}, seasons: map[int]tmdb.Season{1: sd}}
	sw := &showWorld{swapEnv: w}
	w.ix.search = func(indexer.Query) []indexer.Release { return sw.results }
	sw.old = w.grab(t, 1, episode, title, store.GrabImported)
	w.torrent(t, sw.old, map[string]string{title + "/old.mkv": "OLD"})
	for dest, ep := range dests {
		w.oldFile(t, sw.old, filepath.Join(w.im.TVDir, "Serie Finta (2025)", "Season 01", dest), "OLD-"+dest, 1, ep)
	}
	if err := w.st.SetItem(ctx, w.req.ID, 1, 0, store.StateSent, ""); err != nil {
		t.Fatal(err)
	}
	return sw
}

func (sw *showWorld) upgrade(t *testing.T) UpgradeResult {
	t.Helper()
	res, err := sw.svc.UpgradeItem(ctx, sw.req.ID, 1, 1)
	if err != nil {
		t.Fatalf("UpgradeItem: %v", err)
	}
	return res
}

var sixInOne = map[string]int{"Serie Finta - S01E01-E06.mkv": 1, "Serie Finta - S01E01-E06.it.srt": 1}

// A grab with key (1,1) and the imports of the episodes 1-6 is not replaced by
// the release of the episode 1 alone, nor by one that misses an episode; it
// is by the range 1-6 and by the pack of the season. The old grab covers what
// its imports say, whatever its title says (here the title does not say).
func TestUpgradeItemOfAGrabOfSeveralEpisodes(t *testing.T) {
	t.Parallel()
	for _, title := range []string{upShowOld, "Serie Finta 720p stagione uno"} { // the title reads, or it does not
		for _, c := range []struct {
			name     string
			releases []indexer.Release
			want     UpgradeStatus
			release  string
			target   string // the key of the new grab
		}{
			{"the first episode alone", []indexer.Release{rel(upShowE01, gib, 10)}, UpgradeNone, "", ""},
			{"a range that misses one", []indexer.Release{rel(upShowRange5, 5*gib, 10)}, UpgradeNone, "", ""},
			{"the range 1-6", []indexer.Release{rel(upShowE01, gib, 10), rel(upShowRange, 6*gib, 10)}, UpgradeSent, upShowRange, "1/1"},
			{"the pack of the season", []indexer.Release{rel(upShowE01, gib, 10), rel(upShowPack, 6*gib, 10)}, UpgradeSent, upShowPack, "1/0"},
		} {
			t.Run(title+"/"+c.name, func(t *testing.T) {
				sw := newShowWorld(t, title, sixInOne)
				sw.results = c.releases
				res := sw.upgrade(t)
				if res.Status != c.want {
					t.Fatalf("result = %+v, want %s", res, c.want)
				}
				if c.want == UpgradeNone {
					if !strings.Contains(res.Note, "copre tutti gli episodi importati (1-6)") && res.Note != upgradeNotBetter {
						t.Errorf("note = %q", res.Note)
					}
					sw.untouched(t)
					return
				}
				gs, _ := sw.st.Grabs(ctx, sw.req.ID)
				n := gs[len(gs)-1]
				if n.Title != c.release || n.Method != MethodUpgrade || n.State != store.GrabDownloading {
					t.Errorf("new grab = %+v", n)
				}
				if got := fmt.Sprintf("%d/%d", n.Season, n.Episode); got != c.target {
					t.Errorf("key of the new grab = %s, want %s", got, c.target)
				}
				if o := sw.grabNow(t, sw.old.ID); o.State != store.GrabReplaced || !o.RemovePending {
					t.Errorf("old grab = %+v", o)
				}
			})
		}
	}
}

// The only episode of the first release of a one-episode grab: a release of
// that episode replaces it (the ordinary case).
func TestUpgradeItemOfASingleEpisode(t *testing.T) {
	t.Parallel()
	sw := newShowWorld(t, "Serie.Finta.S01E01.720p.WEB-DL.x264.ITA-OLD", map[string]int{"Serie Finta - S01E01.mkv": 1})
	sw.results = []indexer.Release{rel(upShowE01, gib, 10)}
	if res := sw.upgrade(t); res.Status != UpgradeSent || res.Release != upShowE01 {
		t.Fatalf("result = %+v", res)
	}
}

// If the episodes the old grab put in the library cannot be read from its
// imports, nothing is searched and nothing is replaced: no rows, a name that
// does not say the episodes, a row that says another episode than the name.
func TestUpgradeItemCoverageNotReadable(t *testing.T) {
	t.Parallel()
	for name, dests := range map[string]map[string]int{
		"no imports":            {},
		"a name with no number": {"Serie Finta - la prima.mkv": 1},
		"a number of another season": {
			"Serie Finta - S02E01-E06.mkv": 1},
		"the row says another first episode": {"Serie Finta - S01E02-E06.mkv": 1},
		"one readable, one not":              {"Serie Finta - S01E01-E06.mkv": 1, "extra.mkv": 1},
	} {
		t.Run(name, func(t *testing.T) {
			sw := newShowWorld(t, upShowOld, dests)
			sw.results = []indexer.Release{rel(upShowRange, 6*gib, 10), rel(upShowPack, 6*gib, 10)}
			res := sw.upgrade(t)
			if res.Status != UpgradeSkipped || res.Note != upgradeCoverageUnreadable || res.Searched {
				t.Errorf("result = %+v, want skipped with the note and no search", res)
			}
			if len(sw.ix.queries) != 0 {
				t.Errorf("searched: %d queries", len(sw.ix.queries))
			}
			sw.untouched(t)
		})
	}
}

// A pack of the season replaces only the grab of the row: with another grab
// in the season it would replace that too, and the replacement does not take it.
func TestUpgradeItemPackNeverTakesOtherGrabs(t *testing.T) {
	t.Parallel()
	sw := newShowWorld(t, "Serie.Finta.S01E01.720p.WEB-DL.x264.ITA-OLD", map[string]int{"Serie Finta - S01E01.mkv": 1})
	g2 := sw.grab(t, 1, 2, "Serie.Finta.S01E02.1080p.WEB-DL.x264.ITA-OTHER", store.GrabImported)
	_ = g2
	sw.results = []indexer.Release{rel(upShowPack, 6*gib, 10)}
	res := sw.upgrade(t)
	if res.Status != UpgradeNone {
		t.Errorf("result = %+v, want none: the pack is not taken with another grab in the season", res)
	}
	sw.untouched(t)
}

// importedCoverage reads the names written by the import, never the title.
func TestImportedCoverage(t *testing.T) {
	t.Parallel()
	im := func(grab int64, dest string, season, episode int) store.Import {
		return store.Import{GrabID: grab, Dest: "/tv/Serie/Serie Finta - " + dest, Season: season, Episode: episode}
	}
	for _, c := range []struct {
		name string
		rows []store.Import
		want []int
		ok   bool
	}{
		{"a range", []store.Import{im(1, "S04E01-E06.mkv", 4, 1)}, []int{1, 2, 3, 4, 5, 6}, true},
		{"video and subtitle", []store.Import{im(1, "S04E01-E06.mkv", 4, 1), im(1, "S04E01-E06.it.srt", 4, 1)}, []int{1, 2, 3, 4, 5, 6}, true},
		{"one episode", []store.Import{im(1, "S04E03.mkv", 4, 3)}, []int{3}, true},
		{"two files", []store.Import{im(1, "S04E01.mkv", 4, 1), im(1, "S04E02.mkv", 4, 2)}, []int{1, 2}, true},
		{"another grab is not read", []store.Import{im(2, "S04E01-E06.mkv", 4, 1), im(1, "S04E01.mkv", 4, 1)}, []int{1}, true},
		{"no rows of the grab", []store.Import{im(2, "S04E01.mkv", 4, 1)}, nil, false},
		{"no episode in the name", []store.Import{im(1, "Show - Episodio 3.mkv", 4, 3)}, nil, false},
		{"a name of another season", []store.Import{im(1, "S05E01.mkv", 4, 1)}, nil, false},
		{"the row says another first episode", []store.Import{im(1, "S04E02-E03.mkv", 4, 1)}, nil, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			got, ok := importedCoverage(c.rows, 1)
			if ok != c.ok || !slices.Equal(got, c.want) {
				t.Errorf("importedCoverage = %v, %v; want %v, %v", got, ok, c.want, c.ok)
			}
		})
	}
}

// What a round does for an item whose replacement was left blocked: closes it
// (the release discarded for good, its torrent removed by the one decision,
// the library untouched) and searches the item again, which then takes
// another release, never the discarded one.
func TestACloseThenASearchOfTheSameItem(t *testing.T) {
	t.Parallel()
	uw := newUpgradeWorld(t)
	blockedRel := rel(upNew1080, 4*gib, 10)
	up, err := uw.st.AddGrab(ctx, store.Grab{RequestID: uw.req.ID, ReleaseID: blockedRel.ID(), InfoHash: blockedRel.InfoHash, Title: upNew1080, Method: MethodUpgrade, State: store.GrabStalled})
	if err != nil {
		t.Fatal(err)
	}
	save := uw.downloads()
	uw.qbt.Entries = append(uw.qbt.Entries, downloadtest.Ours(download.Torrent{Hash: blockedRel.InfoHash, Name: upNew1080, State: download.StateStalled, Progress: 0.4,
		SavePath: save, ContentPath: filepath.Join(save, upNew1080)}))
	uw.replaced(t, uw.old) // waits for the import of the blocked one
	uw.offer(blockedRel, rel(upNew1080b, 4*gib, 10))
	before := uw.snap(t)

	if res, err := uw.svc.UpgradeItem(ctx, uw.req.ID, 0, 0); err != nil || res.Status != UpgradeWaits {
		t.Fatalf("while it is open: %+v, %v, want waiting", res, err)
	}
	closed, err := uw.svc.CloseUpgrade(ctx, uw.req.ID, up.ID)
	if err != nil || !closed {
		t.Fatalf("CloseUpgrade = %v, %v", closed, err)
	}
	if g := uw.grabNow(t, up.ID); g.State != store.GrabReplaced || !strings.Contains(g.Note, "sostituzione automatica chiusa") {
		t.Errorf("closed grab = %+v", g)
	}
	if disc, _ := uw.st.Discarded(ctx, uw.req.ID); !disc[blockedRel.ID()] {
		t.Errorf("discarded = %v, want the blocked release", disc)
	}
	if want := []string{blockedRel.InfoHash + " true"}; !slices.Equal(uw.qbt.deletes, want) {
		t.Errorf("deletes = %v, want the blocked torrent with its partial files", uw.qbt.deletes)
	}
	if !before.sameLibrary(uw.snap(t)) {
		t.Error("the library changed")
	}
	res, err := uw.svc.UpgradeItem(ctx, uw.req.ID, 0, 0)
	if err != nil || res.Status != UpgradeSent || res.Release != upNew1080b {
		t.Fatalf("after the close: %+v, %v, want the other release sent", res, err)
	}
}

// The row of a library item (D48) is not the row of a send refused: the retry
// from the saved list is for item rows only.
func TestResendIgnoresALibraryRow(t *testing.T) {
	t.Parallel()
	e := refusedMovie(t, qbtDown, movieA)
	e.qbt.addErr = nil
	// The same row, the same result, but of a library item.
	row, err := e.st.Schedule(ctx, e.req.ID, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	row.Kind = store.ScheduleLibrary
	if err := e.st.SaveSchedule(ctx, row); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.ProcessItem(ctx, e.req.ID, 0, 0, false); err != nil {
		t.Fatal(err)
	}
	if n := e.searches(); n != 1 {
		t.Errorf("%d searches, want the one of a search: no retry from the saved list for a library row", n)
	}
}

// The log line of a replacement put off by the space says what the page of the
// logs needs to find it: the item, the release, its size, the space, the minimum.
func TestUpgradePostponedLogLine(t *testing.T) {
	t.Parallel()
	uw := newUpgradeWorld(t)
	var buf bytes.Buffer
	uw.svc.Log = slog.New(slog.NewTextHandler(&buf, nil))
	uw.svc.UpgradeMinFree = 20 * gib
	uw.svc.FreeSpace = func(string) (int64, error) { return 22 * gib, nil }
	uw.offer(rel(upNew1080, 4*gib, 10))
	uw.upgrade(t)
	line := ""
	for _, l := range strings.Split(buf.String(), "\n") {
		if strings.Contains(l, "library upgrade postponed: not enough free space") {
			line = l
		}
	}
	if line == "" || !strings.Contains(line, "level=INFO") {
		t.Fatalf("no INFO line in the log:\n%s", buf.String())
	}
	for _, want := range []string{"request=", "season=0", "episode=0", " release=" + upNew1080, "size=" + fmt.Sprint(4*gib), "free=" + fmt.Sprint(22*gib), "min_free_gb=20"} {
		if !strings.Contains(line, want) {
			t.Errorf("the line lacks %q: %s", want, line)
		}
	}
	if strings.Count(line, " release=") != 1 {
		t.Errorf("release twice in the line: %s", line)
	}
}

// byQuery serves the results for the search of the episode (q.Episode > 0)
// and for the one of the season (q.Episode == 0), and can fail either.
type byQuery struct {
	*fakeIndexer
	episode, season     []indexer.Release
	failEpisode, failSn bool
}

func (b *byQuery) Search(ctx context.Context, q indexer.Query) ([]indexer.Release, []indexer.Status, error) {
	b.mu.Lock()
	b.queries = append(b.queries, q)
	b.mu.Unlock()
	if (q.Episode > 0 && b.failEpisode) || (q.Episode == 0 && b.failSn) {
		return nil, nil, errors.New("indexer down")
	}
	res := b.season
	if q.Episode > 0 {
		res = b.episode
	}
	return res, []indexer.Status{{Indexer: "fake", Planned: 1, Done: 1}}, nil
}

func (sw *showWorld) twoSearches() *byQuery {
	b := &byQuery{fakeIndexer: sw.ix}
	sw.svc.Indexer = b
	return b
}

// A grab of several episodes is searched twice, by its first episode and by
// the season, and the releases of both are looked at: a range found by only
// one of them counts; the first episode alone never replaces the grab.
func TestUpgradeItemOfSeveralEpisodesSearchesTwice(t *testing.T) {
	t.Parallel()
	rng, e01, pack := rel(upShowRange, 6*gib, 10), rel(upShowE01, gib, 10), rel(upShowPack, 6*gib, 10)
	for _, c := range []struct {
		name            string
		episode, season []indexer.Release
		want            UpgradeStatus
		release         string
	}{
		{"range only from the search of the episode", []indexer.Release{e01, rng}, nil, UpgradeSent, upShowRange},
		{"range only from the search of the season", []indexer.Release{e01}, []indexer.Release{rng}, UpgradeSent, upShowRange},
		{"the pack from the season only", nil, []indexer.Release{pack}, UpgradeSent, upShowPack},
		{"the first episode alone, from the episode search", []indexer.Release{e01}, nil, UpgradeNone, ""},
		{"the first episode alone, from the season search", nil, []indexer.Release{e01}, UpgradeNone, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			sw := newShowWorld(t, upShowOld, sixInOne)
			b := sw.twoSearches()
			b.episode, b.season = c.episode, c.season
			res := sw.upgrade(t)
			if res.Status != c.want || res.Release != c.release && c.want == UpgradeSent {
				t.Fatalf("result = %+v, want %s %q", res, c.want, c.release)
			}
			// With the first episode found alone the second is searched too,
			// for a group (message 540, 6): not found, no other is.
			q := b.queries
			if c.name == "the first episode alone, from the episode search" && len(q) == 3 && q[2].Episode == 2 {
				q = q[:2]
			}
			if len(q) != 2 || (q[0].Episode == 0) == (q[1].Episode == 0) {
				t.Errorf("queries = %+v, want one of the episode and one of the season", b.queries)
			}
			if c.want == UpgradeNone {
				sw.untouched(t)
			}
		})
	}
	t.Run("a single episode or a pack has one search", func(t *testing.T) {
		sw := newShowWorld(t, "Serie.Finta.S01E01.720p.WEB-DL.x264.ITA-OLD", map[string]int{"Serie Finta - S01E01.mkv": 1})
		b := sw.twoSearches()
		b.episode = []indexer.Release{e01}
		sw.upgrade(t)
		if len(b.queries) != 1 || b.queries[0].Episode != 1 {
			t.Errorf("queries = %+v, want the one of the episode", b.queries)
		}
	})
}

// An old grab that is already a pack of the season (key 1/0) has one search:
// the search by the season is the search by its key, and a second one would be
// the same query again. The replacement happens as with two searches.
func TestUpgradeItemOfASeasonPackSearchesOnce(t *testing.T) {
	t.Parallel()
	sw := newShowWorldAt(t, "Serie.Finta.S01.720p.WEB-DL.x264.ITA-OLD", sixInOne, 0)
	var logged bytes.Buffer
	sw.svc.Log = slog.New(slog.NewTextHandler(&logged, &slog.HandlerOptions{Level: slog.LevelInfo}))
	b := sw.twoSearches()
	b.season = []indexer.Release{rel(upShowPack, 6*gib, 10)}
	res, err := sw.svc.UpgradeItem(ctx, sw.req.ID, 1, 0)
	if err != nil {
		t.Fatalf("UpgradeItem: %v", err)
	}
	if res.Status != UpgradeSent || res.Release != upShowPack {
		t.Fatalf("result = %+v, want %s %q", res, UpgradeSent, upShowPack)
	}
	if len(b.queries) != 1 || b.queries[0].Episode != 0 {
		t.Errorf("queries = %+v, want one, of the season", b.queries)
	}
	if strings.Contains(logged.String(), "pass=") {
		t.Errorf("a single search names a pass:\n%s", logged.String())
	}
}

// The two searches of a grab of several episodes say their pass in the log.
func TestUpgradeItemPassesAreLogged(t *testing.T) {
	t.Parallel()
	sw := newShowWorld(t, upShowOld, sixInOne)
	var logged bytes.Buffer
	sw.svc.Log = slog.New(slog.NewTextHandler(&logged, &slog.HandlerOptions{Level: slog.LevelInfo}))
	sw.twoSearches()
	sw.upgrade(t)
	for _, want := range []string{`msg=searching`, `msg="search done"`} {
		for _, pass := range []string{"episode", "season"} {
			ok := false
			for _, line := range strings.Split(logged.String(), "\n") {
				if strings.Contains(line, want) && strings.Contains(line, "pass="+pass) {
					ok = true
				}
			}
			if !ok {
				t.Errorf("no %s line with pass=%s in:\n%s", want, pass, logged.String())
			}
		}
	}
}

// The saved list of the item is the union of the two searches, with no
// duplicate; if one search fails the other is used and saved; if both fail
// the saved list is as it was.
func TestUpgradeItemOfSeveralEpisodesSavesTheUnion(t *testing.T) {
	t.Parallel()
	rng, e01, pack := rel(upShowRange, 6*gib, 10), rel(upShowE01, gib, 10), rel(upShowPack, 6*gib, 10)
	saved := func(sw *showWorld) []string {
		f, err := sw.st.Found(ctx, sw.req.ID, 1, 1)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, x := range f {
			out = append(out, x.Title)
		}
		slices.Sort(out)
		return out
	}
	t.Run("union without duplicates", func(t *testing.T) {
		sw := newShowWorld(t, upShowOld, sixInOne)
		b := sw.twoSearches()
		b.episode, b.season = []indexer.Release{e01, rng}, []indexer.Release{rng, pack}
		// The saved list of the season pack (1,0) is another list: untouched.
		if err := sw.st.ReplaceFound(ctx, sw.req.ID, 1, 0, []store.FoundRelease{{ReleaseID: "pack-before", Status: store.FoundAccepted, Title: "Pacchetto prima"}}); err != nil {
			t.Fatal(err)
		}
		sw.upgrade(t)
		want := []string{upShowE01, upShowPack, upShowRange}
		slices.Sort(want)
		if got := saved(sw); !slices.Equal(got, want) {
			t.Errorf("saved = %v, want %v", got, want)
		}
		if f, err := sw.st.Found(ctx, sw.req.ID, 1, 0); err != nil || len(f) != 1 || f[0].Title != "Pacchetto prima" {
			t.Errorf("list of the pack (1,0) = %+v, %v, want it untouched", f, err)
		}
	})
	seed := func(sw *showWorld) {
		if err := sw.st.ReplaceFound(ctx, sw.req.ID, 1, 1, []store.FoundRelease{{ReleaseID: "before", Status: store.FoundAccepted, Title: "Prima"}}); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct {
		name                string
		failEpisode, failSn bool
		want                []string
		status              UpgradeStatus
	}{
		{"the search of the episode fails", true, false, []string{upShowPack, upShowRange}, UpgradeSent},
		{"the search of the season fails", false, true, []string{upShowE01, upShowRange}, UpgradeSent},
		{"both fail", true, true, []string{"Prima"}, UpgradeFailed},
	} {
		t.Run(c.name, func(t *testing.T) {
			sw := newShowWorld(t, upShowOld, sixInOne)
			seed(sw)
			b := sw.twoSearches()
			b.failEpisode, b.failSn = c.failEpisode, c.failSn
			b.episode, b.season = []indexer.Release{e01, rng}, []indexer.Release{rng, pack}
			if c.failEpisode {
				b.season = []indexer.Release{pack, rng}
			}
			if c.failSn {
				b.episode = []indexer.Release{e01, rng}
			}
			res := sw.upgrade(t)
			if res.Status != c.status {
				t.Errorf("status = %s (%s), want %s", res.Status, res.Note, c.status)
			}
			slices.Sort(c.want)
			if got := saved(sw); !slices.Equal(got, c.want) {
				t.Errorf("saved = %v, want %v", got, c.want)
			}
		})
	}
}

// The note of the space says free, size and minimum with SizeText (2^30), as
// «Release trovate» does.
func TestSpaceNoteUsesSizeText(t *testing.T) {
	t.Parallel()
	if got, want := upgradePostponedText(gibs(14.2), gibs(8.4), 20*gib),
		"sostituzione automatica rimandata: spazio libero 14,2 GiB; tolta la release (8,4 GiB) resterebbero meno dei 20,0 GiB richiesti"; got != want {
		t.Errorf("note = %q, want %q", got, want)
	}
}

// D48: the send of an automatic replacement drops the library row of the item
// (markAdopted) and writes it again from now, with a note that says the
// replacement started: the round must not find it due while the new torrent
// downloads.
func TestAnUpgradeSentStartsTheLibraryRowFromNow(t *testing.T) {
	t.Parallel()
	uw := newUpgradeWorld(t)
	t0 := time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC)
	uw.now = t0
	past := t0.Add(-30 * 24 * time.Hour)
	if err := uw.st.SaveSchedule(ctx, store.Schedule{RequestID: uw.req.ID, AnchorAt: past, LastAt: past, NextAt: past.Add(7 * 24 * time.Hour),
		Attempts: 3, LastResult: "library_checked", LastNote: "vecchia nota", State: store.ScheduleActive, Kind: store.ScheduleLibrary}); err != nil {
		t.Fatal(err)
	}
	uw.offer(rel(upNew1080, 4*gib, 10))
	if res := uw.upgrade(t); res.Status != UpgradeSent {
		t.Fatalf("upgrade = %+v", res)
	}
	row, err := uw.st.Schedule(ctx, uw.req.ID, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	wantNote := "sostituzione avviata il " + t0.In(time.Local).Format("02/01") + " alle " + t0.In(time.Local).Format("15:04")
	if row.Kind != store.ScheduleLibrary || row.LastAt.Unix() != t0.Unix() || row.NextAt.Unix() != t0.Add(upgradeIntervalMin).Unix() ||
		row.LastResult != ResultLibraryReplacing || row.LastNote != wantNote {
		t.Errorf("row = %+v, want last = now, next an interval after, note %q", row, wantNote)
	}
}

// D48: the library row that starts from now is the one of the OLD grab that
// was replaced (its own key), not the one of the new torrent: the round makes
// the row again from the import of the old grab, under the key of that grab.
// Whatever the shape of the new release, no row of another key appears.
func TestAnUpgradeSentOfAShowStartsOnlyTheRowOfTheOldGrab(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name    string
		episode int // the key of the old grab: 1 = range 1-6, 0 = pack
		title   string
		release string
		rowKey  int
	}{
		{"range replaced by a pack", 1, upShowOld, upShowPack, 1},
		{"range replaced by a range", 1, upShowOld, upShowRange, 1},
		{"pack replaced by a pack", 0, "Serie.Finta.S01.720p.WEB-DL.x264.ITA-OLD", upShowPack, 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			sw := newShowWorldAt(t, c.title, sixInOne, c.episode)
			t0 := time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC)
			sw.now = t0
			past := t0.Add(-30 * 24 * time.Hour)
			if err := sw.st.SaveSchedule(ctx, store.Schedule{RequestID: sw.req.ID, Season: 1, Episode: c.rowKey, AnchorAt: past, LastAt: past, NextAt: past.Add(7 * 24 * time.Hour),
				Attempts: 3, LastResult: "library_checked", LastNote: "vecchia nota", State: store.ScheduleActive, Kind: store.ScheduleLibrary}); err != nil {
				t.Fatal(err)
			}
			sw.results = []indexer.Release{rel(c.release, 6*gib, 10)}
			res, err := sw.svc.UpgradeItem(ctx, sw.req.ID, 1, c.episode)
			if err != nil || res.Status != UpgradeSent {
				t.Fatalf("upgrade = %+v, %v", res, err)
			}
			rows, err := sw.st.Schedules(ctx, sw.req.ID)
			if err != nil {
				t.Fatal(err)
			}
			wantNote := "sostituzione avviata il " + t0.In(time.Local).Format("02/01") + " alle " + t0.In(time.Local).Format("15:04")
			if len(rows) != 1 {
				t.Fatalf("rows = %+v, want only the row of the old grab", rows)
			}
			row := rows[0]
			if row.Season != 1 || row.Episode != c.rowKey || row.Kind != store.ScheduleLibrary ||
				row.LastAt.Unix() != t0.Unix() || row.NextAt.Unix() != t0.Add(upgradeIntervalMin).Unix() ||
				row.LastResult != ResultLibraryReplacing || row.LastNote != wantNote {
				t.Errorf("row = %+v, want 1/%d, last = now, next an interval after, note %q", row, c.rowKey, wantNote)
			}
		})
	}
}
