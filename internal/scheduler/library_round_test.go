package scheduler

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/store"
)

// The library rows (D48): made by reconcile when AUTO_UPGRADE is on, searched
// again after the interval, and replaced.

const (
	weekly   = 7 * day
	title720 = "Film.1986.720p.BluRay.x264.ITA-OLD"
)

type closeCall struct{ request, grab int64 }

// upgProc is a Processor that is an Upgrader too: it records what it is asked.
type upgProc struct {
	*fakeProc
	upgrades []call
	closes   []closeCall
	upgrade  func(c call) (requests.UpgradeResult, error)
	closer   func(c closeCall) (bool, error)
}

func (u *upgProc) UpgradeItem(_ context.Context, id int64, season, episode int) (requests.UpgradeResult, error) {
	c := call{id, season, episode, *u.clock}
	u.upgrades = append(u.upgrades, c)
	if u.upgrade == nil {
		return requests.UpgradeResult{Status: requests.UpgradeNone, Note: "nessuna release migliore", Searched: true}, nil
	}
	return u.upgrade(c)
}

func (u *upgProc) CloseUpgrade(_ context.Context, requestID, grabID int64) (bool, error) {
	c := closeCall{requestID, grabID}
	u.closes = append(u.closes, c)
	if u.closer == nil {
		return true, nil
	}
	return u.closer(c)
}

// libraryEnv is an env with AUTO_UPGRADE on, a weekly interval and a processor that upgrades.
func libraryEnv(t *testing.T) (*env, *upgProc) {
	t.Helper()
	e := newEnv(t)
	e.sc.AutoUpgrade, e.sc.UpgradeEvery = true, weekly
	e.st.SetClock(func() time.Time { return e.clock })
	up := &upgProc{fakeProc: e.proc}
	e.sc.Items = up
	return e, up
}

var importSeq atomic.Int64

// imported puts an imported grab for an item of a request, with an imports row
// at the time of the env's clock.
func (e *env) imported(t *testing.T, id int64, season, episode int, title, method string, state store.GrabState) store.Grab {
	t.Helper()
	seq := importSeq.Add(1) // tests run in parallel: the counter is atomic
	g, err := e.st.AddGrab(ctx, store.Grab{RequestID: id, Season: season, Episode: episode, ReleaseID: "r-" + title, InfoHash: fmt.Sprintf("%040x", len(title)*1000+int(seq-1)), Title: title, Method: method, State: state})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.st.AddImport(ctx, store.Import{RequestID: id, GrabID: g.ID, Season: season, Episode: episode, Source: "/d/x", Dest: fmt.Sprintf("/lib/%d-%d-%d-%d.mkv", id, season, episode, seq), Method: "hardlink", Size: 1}); err != nil {
		t.Fatal(err)
	}
	return g
}

// libMovie is a movie already sent (and imported, see imported): no item to search.
func (e *env) libMovie(t *testing.T, tmdbID int) store.Request {
	t.Helper()
	m := e.movie(t, tmdbID, long)
	if err := e.st.SetItem(ctx, m.ID, 0, 0, store.StateSent, ""); err != nil {
		t.Fatal(err)
	}
	return m
}

func (e *env) libraryRowOf(t *testing.T, id int64, season, episode int) (store.Schedule, bool) {
	t.Helper()
	r, err := e.st.Schedule(ctx, id, season, episode)
	if errors.Is(err, store.ErrNotFound) {
		return store.Schedule{}, false
	}
	if err != nil {
		t.Fatal(err)
	}
	return r, r.Kind == store.ScheduleLibrary
}

// A row of the library for each imported item below 1080p with a known
// resolution, whatever the method of its grab; none for 1080p or more or for
// an unknown resolution. A new row is searched an interval after the import.
func TestReconcileMakesLibraryRows(t *testing.T) {
	t.Parallel()
	for _, method := range []string{"torrent", requests.MethodManual, requests.MethodAdopted, requests.MethodUpgrade} {
		t.Run(method, func(t *testing.T) {
			e, _ := libraryEnv(t)
			m := e.libMovie(t, 1)
			e.imported(t, m.ID, 0, 0, title720, method, store.GrabImported)
			e.clock = t0.Add(2 * day)
			rep := e.tick(t)
			row, ok := e.libraryRowOf(t, m.ID, 0, 0)
			if !ok || row.State != store.ScheduleActive || !row.LastAt.Equal(t0) || !row.NextAt.Equal(t0.Add(weekly)) {
				t.Fatalf("row = %+v (library %v), want one with last = the import and next a week after", row, ok)
			}
			if len(rep.Library) != 1 || !rep.Library[0].New || rep.Library[0].Due || len(rep.Entries) != 0 {
				t.Errorf("report = %+v, want one new library entry, not due, and no item entries", rep)
			}
		})
	}
	t.Run("no row for 1080p, 2160p, nor an unknown resolution", func(t *testing.T) {
		e, _ := libraryEnv(t)
		for i, title := range []string{"Film.1986.1080p.BluRay.x264.ITA-A", "Film.1986.2160p.WEB-DL.ITA-B", "Il nome della rosa ITA"} {
			m := e.libMovie(t, 10+i)
			e.imported(t, m.ID, 0, 0, title, "torrent", store.GrabImported)
		}
		e.tick(t)
		if rows, _ := e.st.Schedules(ctx, 0); len(rows) != 0 {
			t.Errorf("rows = %+v, want none", rows)
		}
	})
	t.Run("an episode, a pack, the key of a grab of several episodes", func(t *testing.T) {
		e, _ := libraryEnv(t)
		s := e.show(t, 5, false, store.StateSent, 1, 2, 4)
		e.imported(t, s.ID, 1, 3, "Serie.S01E03.720p.WEB-DL.ITA-A", "torrent", store.GrabImported)
		e.imported(t, s.ID, 2, 0, "Serie.S02.720p.WEB-DL.ITA-B", "torrent", store.GrabImported)
		e.imported(t, s.ID, 4, 1, "Serie.S04E01-E06.720p.WEB-DL.ITA-C", "torrent", store.GrabImported)
		e.tick(t)
		for _, k := range [][2]int{{1, 3}, {2, 0}, {4, 1}} {
			if _, ok := e.libraryRowOf(t, s.ID, k[0], k[1]); !ok {
				t.Errorf("no library row for %v", k)
			}
		}
		if rows, _ := e.st.Schedules(ctx, s.ID); len(rows) != 3 {
			t.Errorf("rows = %+v, want exactly the three (one for the grab of several episodes)", rows)
		}
	})
}

// A download that gave only some episodes (partial) has the row of the first
// one it has, and is searched by it: never the one of its item, the season or
// an episode of another download. Two of a season have a row each, one whose
// files do not say their episodes none. Rounds do not make more of them.
func TestAPartialHasTheRowOfItsFirstEpisode(t *testing.T) {
	t.Parallel()
	e, up := libraryEnv(t)
	s := e.show(t, 5, false, store.StateSent, 1, 2)
	partial := func(season, episode int, title string, rows map[int]string) {
		t.Helper()
		g, err := e.st.AddGrab(ctx, store.Grab{RequestID: s.ID, Season: season, Episode: episode, ReleaseID: title, InfoHash: fmt.Sprintf("%040x", len(title)*7919+episode), Title: title, Method: "torrent", State: store.GrabPartial})
		if err != nil {
			t.Fatal(err)
		}
		for ep, name := range rows {
			if err := e.st.AddImport(ctx, store.Import{RequestID: s.ID, GrabID: g.ID, Season: season, Episode: ep, Source: "/d/" + name, Dest: "/lib/" + name, Method: "hardlink", Size: 1}); err != nil {
				t.Fatal(err)
			}
		}
	}
	partial(1, 0, "Serie.S01.720p.WEB-DL.ITA-A", map[int]string{3: "Serie - S01E03.mkv", 7: "Serie - S01E07-E08.mkv"})
	partial(1, 0, "Serie.S01.720p.WEB-DL.ITA-BB", map[int]string{5: "Serie - S01E05.mkv"})
	partial(1, 9, "Serie.S01E09-E12.720p.WEB-DL.ITA-C", map[int]string{11: "Serie - S01E11.mkv"})
	partial(2, 0, "Serie.S02.720p.WEB-DL.ITA-D", map[int]string{4: "la quarta.mkv"})
	partial(2, 0, "Serie.S02.1080p.WEB-DL.ITA-E", map[int]string{6: "Serie - S02E06.mkv"})
	want := []call{{s.ID, 1, 3, time.Time{}}, {s.ID, 1, 5, time.Time{}}, {s.ID, 1, 11, time.Time{}}}
	for week := range 3 {
		e.tick(t)
		rows, err := e.st.Schedules(ctx, s.ID)
		if err != nil {
			t.Fatal(err)
		}
		if len(rows) != len(want) {
			t.Fatalf("week %d: rows = %+v, want three", week, rows)
		}
		for i, r := range rows {
			if r.Season != want[i].season || r.Episode != want[i].episode || r.Kind != store.ScheduleLibrary {
				t.Errorf("week %d: row = %+v, want %+v", week, r, want[i])
			}
		}
		if len(up.upgrades) != week*len(want) {
			t.Fatalf("week %d: searches = %+v, want one a week for each", week, up.upgrades)
		}
		for i, c := range up.upgrades {
			if w := want[i%len(want)]; c.season != w.season || c.episode != w.episode {
				t.Errorf("search %d = %+v, want %+v", i, c, w)
			}
		}
		e.clock = e.clock.Add(weekly + hour)
	}
}

// An automatic replacement imported in place of the old download, that lacks
// an episode more (partial), does not stop the library rows of the season;
// one left halfway does (TestAnOpenReplacementOfOneItemDoesNotStopTheOther).
func TestAPartialReplacementImportedDoesNotStopTheOthers(t *testing.T) {
	t.Parallel()
	e, up := libraryEnv(t)
	s := e.show(t, 5, false, store.StateSent, 1)
	g := e.imported(t, s.ID, 1, 0, "Serie.S01.1080p.WEB-DL.ITA-UP", requests.MethodUpgrade, store.GrabPartial)
	g.Note = "3 file importati (3 hardlink)"
	if err := e.st.UpdateGrab(ctx, g); err != nil {
		t.Fatal(err)
	}
	e.imported(t, s.ID, 1, 4, "Serie.S01E04.720p.WEB-DL.ITA-OLD", "torrent", store.GrabImported)
	e.tick(t)
	e.clock = t0.Add(weekly + hour)
	e.tick(t)
	if len(up.upgrades) != 1 || up.upgrades[0].episode != 4 {
		t.Errorf("searches = %+v, want the one of E04", up.upgrades)
	}
}

// With the switch off there are no library rows: the ones that exist go.
func TestSwitchOffTakesAwayTheLibraryRows(t *testing.T) {
	t.Parallel()
	e, _ := libraryEnv(t)
	m := e.libMovie(t, 1)
	e.imported(t, m.ID, 0, 0, title720, "torrent", store.GrabImported)
	e.tick(t)
	if _, ok := e.libraryRowOf(t, m.ID, 0, 0); !ok {
		t.Fatal("setup: no library row")
	}
	e.sc.AutoUpgrade = false
	rep := e.tick(t)
	if _, err := e.st.Schedule(ctx, m.ID, 0, 0); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("the library row is still there: %v", err)
	}
	if len(rep.Library) != 0 {
		t.Errorf("library entries = %+v", rep.Library)
	}
	// A dry run of a switch that is off changes nothing either.
	e.sc.AutoUpgrade = true
	e.tick(t)
	e.sc.AutoUpgrade = false
	if _, err := e.sc.Tick(ctx, true); err != nil {
		t.Fatal(err)
	}
	if _, ok := e.libraryRowOf(t, m.ID, 0, 0); !ok {
		t.Error("a dry run took the library row away")
	}
}

// The row stays while the old grab waits for the swap (replaced and its mark),
// when its files are in the library; it goes when the item arrives at 1080p.
func TestLibraryRowWhileTheSwapWaits(t *testing.T) {
	t.Parallel()
	e, _ := libraryEnv(t)
	m := e.libMovie(t, 1)
	old := e.imported(t, m.ID, 0, 0, title720, "torrent", store.GrabImported)
	e.tick(t)
	if err := e.st.SetGrabState(ctx, old.ID, store.GrabReplaced); err != nil {
		t.Fatal(err)
	}
	if err := e.st.SetRemovePending(ctx, old.ID, true); err != nil {
		t.Fatal(err)
	}
	e.tick(t)
	if _, ok := e.libraryRowOf(t, m.ID, 0, 0); !ok {
		t.Fatal("the row went while the swap waits")
	}
	// The swap is done: the new grab is imported at 1080p, the old one is replaced with no mark.
	if err := e.st.SetRemovePending(ctx, old.ID, false); err != nil {
		t.Fatal(err)
	}
	e.imported(t, m.ID, 0, 0, "Film.1986.1080p.BluRay.x264.ITA-NEW", requests.MethodUpgrade, store.GrabImported)
	e.tick(t)
	if _, err := e.st.Schedule(ctx, m.ID, 0, 0); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("the item is at 1080p and its row is still there: %v", err)
	}
	// A replaced grab with a mark but no imports rows is not in the library.
	e2, _ := libraryEnv(t)
	m2 := e2.libMovie(t, 2)
	g, err := e2.st.AddGrab(ctx, store.Grab{RequestID: m2.ID, ReleaseID: "x", InfoHash: strings.Repeat("a", 40), Title: title720, Method: "torrent", State: store.GrabReplaced})
	if err != nil {
		t.Fatal(err)
	}
	e2.st.SetRemovePending(ctx, g.ID, true)
	e2.tick(t)
	if _, ok := e2.libraryRowOf(t, m2.ID, 0, 0); ok {
		t.Error("a replaced grab with no library files made a row")
	}
}

// A new interval moves the next search of a row that exists; reconcile saves it.
func TestANewIntervalMovesTheNextSearch(t *testing.T) {
	t.Parallel()
	e, _ := libraryEnv(t)
	m := e.libMovie(t, 1)
	e.imported(t, m.ID, 0, 0, title720, "torrent", store.GrabImported)
	e.tick(t)
	if row, _ := e.libraryRowOf(t, m.ID, 0, 0); !row.NextAt.Equal(t0.Add(weekly)) {
		t.Fatalf("next = %s", row.NextAt)
	}
	e.sc.UpgradeEvery = 30 * day
	rep := e.tick(t)
	row, _ := e.libraryRowOf(t, m.ID, 0, 0)
	if !row.NextAt.Equal(t0.Add(30*day)) || !row.LastAt.Equal(t0) {
		t.Errorf("row = %+v, want next = last + 30 days", row)
	}
	if !rep.Library[0].Row.NextAt.Equal(row.NextAt) {
		t.Errorf("report row = %+v, want the saved one", rep.Library[0].Row)
	}
	e.sc.UpgradeEvery = 24 * hour
	e.tick(t)
	if row, _ = e.libraryRowOf(t, m.ID, 0, 0); !row.NextAt.Equal(t0.Add(day)) {
		t.Errorf("next = %s, want a day after the import", row.NextAt)
	}
}

// A dry run says what it would make and writes nothing.
func TestDryRunWritesNoLibraryRows(t *testing.T) {
	t.Parallel()
	e, _ := libraryEnv(t)
	m := e.libMovie(t, 1)
	e.imported(t, m.ID, 0, 0, title720, "torrent", store.GrabImported)
	e.sc.Store.DeleteSchedule(ctx, m.ID, 0, 0)
	rep, err := e.sc.Tick(ctx, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Library) != 1 || !rep.Library[0].New {
		t.Errorf("library entries = %+v, want one new", rep.Library)
	}
	if _, ok := e.libraryRowOf(t, m.ID, 0, 0); ok {
		t.Error("a dry run wrote a library row")
	}
}

// The round: the row due is searched, and the result decides what the row says.
func TestARoundSearchesADueLibraryRow(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name      string
		res       requests.UpgradeResult
		err       error
		wantNext  time.Duration // from the clock; 0: the row is untouched
		wantNote  string
		wantStop  bool
		attempts  int
		failures  int
		wantLast  string
		wantCount int // Searches of the report
	}{
		{"nothing better", requests.UpgradeResult{Status: requests.UpgradeNone, Note: "nessuna release migliore", Searched: true}, nil, weekly, "nessuna release migliore", false, 1, 0, ResultLibraryChecked, 1},
		{"put off by the space", requests.UpgradeResult{Status: requests.UpgradePostponed, Note: "sostituzione automatica rimandata: spazio libero 5,0 GiB", Searched: true}, nil, weekly, "sostituzione automatica rimandata: spazio libero 5,0 GiB", false, 1, 0, ResultLibraryChecked, 1},
		{"not applied", requests.UpgradeResult{Status: requests.UpgradeNotDone, Note: "sostituzione automatica non partita: x", Searched: true}, nil, weekly, "sostituzione automatica non partita: x", false, 1, 0, ResultLibraryChecked, 1},
		{"cannot start", requests.UpgradeResult{Status: requests.UpgradeSkipped, Note: "gli episodi non si leggono"}, nil, weekly, "gli episodi non si leggono", false, 1, 0, ResultLibraryChecked, 0},
		{"the search could not be done", requests.UpgradeResult{Status: requests.UpgradeFailed, Note: "ricerca non riuscita: Prowlarr non risponde", Err: errors.New("x")}, nil, 30 * time.Minute, "ricerca non riuscita: Prowlarr non risponde", true, 0, 1, ResultLibraryFailed, 1},
		{"waits", requests.UpgradeResult{Status: requests.UpgradeWaits, Note: "un'altra sostituzione automatica è in corso", Ceiling: true}, nil, 0, "", false, 0, 0, "", 0},
		{"sent", requests.UpgradeResult{Status: requests.UpgradeSent, Note: "sostituzione automatica partita: X", Searched: true}, nil, 0, "", false, 0, 0, "", 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			e, up := libraryEnv(t)
			m := e.libMovie(t, 1)
			e.imported(t, m.ID, 0, 0, title720, "torrent", store.GrabImported)
			e.tick(t)
			before, _ := e.libraryRowOf(t, m.ID, 0, 0)
			e.clock = t0.Add(weekly + hour)
			up.upgrade = func(call) (requests.UpgradeResult, error) { return c.res, c.err }
			rep := e.tick(t)
			if len(up.upgrades) != 1 || up.upgrades[0].id != m.ID || len(e.proc.calls) != 0 {
				t.Fatalf("upgrade calls %+v, item calls %+v, want one upgrade and no ProcessItem", up.upgrades, e.proc.calls)
			}
			if rep.Searches != c.wantCount {
				t.Errorf("searches = %d, want %d", rep.Searches, c.wantCount)
			}
			got, _ := e.libraryRowOf(t, m.ID, 0, 0)
			if c.wantNext == 0 {
				if got != before {
					t.Errorf("row = %+v, want it untouched %+v", got, before)
				}
				return
			}
			if !got.NextAt.Equal(e.clock.Add(c.wantNext)) || got.LastNote != c.wantNote || got.LastResult != c.wantLast || got.Attempts != c.attempts || got.Failures != c.failures || got.Kind != store.ScheduleLibrary {
				t.Errorf("row = %+v, want next in %s, note %q, result %q, attempts %d, failures %d", got, c.wantNext, c.wantNote, c.wantLast, c.attempts, c.failures)
			}
			if c.wantStop != (rep.Stopped == StoppedFailed) {
				t.Errorf("stopped = %q, want stop %v", rep.Stopped, c.wantStop)
			}
			if got.LastResult == "refused" {
				t.Error("a library row is never refused")
			}
		})
	}
}

// A row that is not due, one with the switch... is not searched; a processor
// that cannot upgrade leaves the rows alone.
func TestLibraryRowNotDueOrNotUpgrader(t *testing.T) {
	t.Parallel()
	e, up := libraryEnv(t)
	m := e.libMovie(t, 1)
	e.imported(t, m.ID, 0, 0, title720, "torrent", store.GrabImported)
	e.clock = t0.Add(weekly - time.Second)
	e.tick(t)
	if len(up.upgrades) != 0 {
		t.Fatalf("searched before its time: %+v", up.upgrades)
	}
	e.sc.Items = e.proc // no Upgrader
	e.clock = t0.Add(weekly + hour)
	rep := e.tick(t)
	if _, ok := e.libraryRowOf(t, m.ID, 0, 0); !ok || len(up.upgrades) != 0 || len(e.proc.calls) != 0 || rep.Searches != 0 {
		t.Errorf("a processor with no Upgrader: searches %d, calls %+v", rep.Searches, e.proc.calls)
	}
}

// Voce A with a replacement left open, voce B without: on A nothing is
// searched while it is open or cannot be closed; on B the search is done.
func TestAnOpenReplacementOfOneItemDoesNotStopTheOther(t *testing.T) {
	t.Parallel()
	setup := func(t *testing.T, state store.GrabState) (*env, *upgProc, store.Request, store.Request, store.Grab) {
		e, up := libraryEnv(t)
		a, b := e.libMovie(t, 1), e.libMovie(t, 2)
		e.imported(t, a.ID, 0, 0, title720, "torrent", store.GrabImported)
		e.imported(t, b.ID, 0, 0, "Altro.1990.720p.BluRay.x264.ITA-OLD", "torrent", store.GrabImported)
		g, err := e.st.AddGrab(ctx, store.Grab{RequestID: a.ID, ReleaseID: "up", InfoHash: strings.Repeat("c", 40), Title: "Film.1986.1080p.BluRay.x264.ITA-UP", Method: requests.MethodUpgrade, State: state})
		if err != nil {
			t.Fatal(err)
		}
		e.tick(t)
		e.clock = t0.Add(weekly + hour)
		return e, up, a, b, g
	}
	upgraded := func(up *upgProc) (a, b int) {
		for _, c := range up.upgrades {
			if c.id == 1 {
				a++
			} else {
				b++
			}
		}
		return
	}
	t.Run("blocked and closed: A is searched after the close", func(t *testing.T) {
		for _, state := range []store.GrabState{store.GrabStalled, store.GrabHeld, store.GrabMissing} {
			e, up, a, _, g := setup(t, state)
			rep := e.tick(t)
			na, nb := upgraded(up)
			if len(up.closes) != 1 || up.closes[0] != (closeCall{a.ID, g.ID}) || na != 1 || nb != 1 {
				t.Errorf("%s: closes %+v, upgrades of A %d, of B %d; want one close, A searched after it, B searched", state, up.closes, na, nb)
			}
			if len(rep.Library) != 2 || rep.Searches != 2 {
				t.Errorf("%s: report %+v", state, rep)
			}
			// The close comes before the search of the item.
			if len(up.upgrades) == 2 && up.upgrades[0].id != a.ID && up.upgrades[1].id != a.ID {
				t.Errorf("A not searched: %+v", up.upgrades)
			}
		}
	})
	t.Run("not closed: A is not searched in that round", func(t *testing.T) {
		e, up, a, _, g := setup(t, store.GrabStalled)
		up.closer = func(closeCall) (bool, error) { return false, nil }
		rep := e.tick(t)
		na, nb := upgraded(up)
		if len(up.closes) != 1 || na != 0 || nb != 1 {
			t.Errorf("closes %+v, upgrades of A %d, of B %d; want a close that fails, A not searched, B searched", up.closes, na, nb)
		}
		var ea *LibraryEntry
		for i := range rep.Library {
			if rep.Library[i].Request.ID == a.ID {
				ea = &rep.Library[i]
			}
		}
		if ea == nil || ea.Action != actionLibraryNotClosed || ea.Searched {
			t.Errorf("entry of A = %+v, want the action %q", ea, actionLibraryNotClosed)
		}
		if row, _ := e.libraryRowOf(t, a.ID, 0, 0); !row.NextAt.Before(e.clock) {
			t.Errorf("row of A = %+v, want it still due", row)
		}
		// And a close that is an error of the torrent being checked: the same.
		e2, up2, _, _, _ := setup(t, store.GrabStalled)
		up2.closer = func(closeCall) (bool, error) { return false, requests.ErrTorrentChecking }
		e2.tick(t)
		if na, nb := upgraded(up2); na != 0 || nb != 1 {
			t.Errorf("a close in error: A %d, B %d", na, nb)
		}
		_ = g
	})
	t.Run("partial: not closed, not searched, and it says so", func(t *testing.T) {
		e, up, a, _, _ := setup(t, store.GrabPartial)
		rep := e.tick(t)
		na, nb := upgraded(up)
		if len(up.closes) != 0 || na != 0 || nb != 1 {
			t.Errorf("closes %+v, A %d, B %d; want no close, A not searched", up.closes, na, nb)
		}
		for _, le := range rep.Library {
			if le.Request.ID == a.ID && le.Action != ActionLibraryOpenPartial {
				t.Errorf("action = %q", le.Action)
			}
		}
	})
	t.Run("under way: neither closed nor searched, and the ceiling is full", func(t *testing.T) {
		for _, state := range []store.GrabState{store.GrabReserved, store.GrabDownloading, store.GrabCompleted} {
			e, up, _, _, _ := setup(t, state)
			e.tick(t)
			na, nb := upgraded(up)
			if len(up.closes) != 0 || na != 0 {
				t.Errorf("%s: closes %+v, A %d", state, up.closes, na)
			}
			_ = nb
		}
	})
	t.Run("closed ones do not stop A", func(t *testing.T) {
		for _, state := range []store.GrabState{store.GrabReplaced, store.GrabImportFailed} {
			e, up, _, _, _ := setup(t, state)
			e.tick(t)
			if na, _ := upgraded(up); len(up.closes) != 0 || na != 1 {
				t.Errorf("%s: closes %+v, A %d, want A searched with no close", state, up.closes, na)
			}
		}
	})
}

// A ceiling that is full ends the library rows of the round: the others would
// find the same; the rows stay due.
func TestAFullCeilingStopsTheLibraryRowsOfTheRound(t *testing.T) {
	t.Parallel()
	e, up := libraryEnv(t)
	for i := 1; i <= 3; i++ {
		m := e.libMovie(t, i)
		e.imported(t, m.ID, 0, 0, fmt.Sprintf("Film%d.1986.720p.BluRay.x264.ITA-OLD", i), "torrent", store.GrabImported)
	}
	e.tick(t)
	e.clock = t0.Add(weekly + hour)
	up.upgrade = func(call) (requests.UpgradeResult, error) {
		return requests.UpgradeResult{Status: requests.UpgradeWaits, Note: "già due sostituzioni automatiche nelle ultime 24 ore: la voce si cerca più tardi", Ceiling: true}, nil
	}
	e.sc.MaxPerTick = 10
	rep := e.tick(t)
	if len(up.upgrades) != 1 || rep.Searches != 0 {
		t.Errorf("upgrade calls %+v, searches %d, want one call and no search", up.upgrades, rep.Searches)
	}
	due := 0
	for _, le := range rep.Library {
		if le.Due {
			due++
		}
	}
	if due != 3 {
		t.Errorf("%d due library rows, want the three left due", due)
	}
}

// The library rows come after the items to find and share the budget of the round.
func TestLibraryRowsAreSearchedAfterTheItems(t *testing.T) {
	t.Parallel()
	e, up := libraryEnv(t)
	e.sc.MaxPerTick = 2
	lib := e.libMovie(t, 1)
	e.imported(t, lib.ID, 0, 0, title720, "torrent", store.GrabImported)
	e.tick(t)
	e.clock = t0.Add(weekly + hour)
	e.movie(t, 2, long)
	e.movie(t, 3, long)
	rep := e.tick(t)
	if len(e.proc.calls) != 2 || len(up.upgrades) != 0 || rep.Searches != 2 {
		t.Errorf("items %+v, upgrades %+v, searches %d; want the two items first and the library row left", e.proc.calls, up.upgrades, rep.Searches)
	}
	if le := rep.Library[0]; !le.Due || le.Selected {
		t.Errorf("library entry = %+v, want due and not selected", le)
	}
}

// --- the other readers of the rows of the schedule leave a library row alone ---

func (e *env) putLibraryRow(t *testing.T, id int64, season, episode int) store.Schedule {
	t.Helper()
	sc := store.Schedule{RequestID: id, Season: season, Episode: episode, AnchorAt: t0, LastAt: t0, NextAt: t0.Add(weekly), State: store.ScheduleActive, Kind: store.ScheduleLibrary}
	if err := e.st.SaveSchedule(ctx, sc); err != nil {
		t.Fatal(err)
	}
	return e.row(t, id, season, episode)
}

// PackNotFetched, SendFailed and the pack over the limit take the row of an
// item by its key; the row of a library item with the same key is not it.
func TestTheReadersOfTheScheduleLeaveALibraryRowAlone(t *testing.T) {
	t.Parallel()
	t.Run("PackNotFetched", func(t *testing.T) {
		e := newEnv(t)
		s := e.show(t, 7, false, store.StateSent, 1)
		e.tmdb.seasons[1] = season(3, day0(-60))
		e.tick(t)
		lib := e.putLibraryRow(t, s.ID, 1, 0)
		if _, retrying := e.sc.PackNotFetched(ctx, s.ID, 1, "pacchetto non scaricabile"); retrying {
			t.Error("a library row was taken as the row of a pack")
		}
		if got := e.row(t, s.ID, 1, 0); got != lib {
			t.Errorf("row = %+v, want %+v untouched", got, lib)
		}
		// And it does not make the episodes wait for a pack.
		row := store.Schedule{RequestID: s.ID, Season: 1, Episode: 1}
		if waits, err := e.sc.waitsForPack(ctx, row); err != nil || waits {
			t.Errorf("waitsForPack = %v, %v", waits, err)
		}
	})
	t.Run("SendFailed", func(t *testing.T) {
		e := newEnv(t)
		s := e.show(t, 7, false, store.StateNotFound, 1)
		e.tmdb.seasons[1] = season(3, day0(-60))
		e.tick(t)
		lib := e.putLibraryRow(t, s.ID, 1, 2)
		e.clock = t0.Add(time.Hour)
		e.sc.SendFailed(ctx, s.ID, 1, []int{2}, "invio non riuscito")
		if got := e.row(t, s.ID, 1, 2); got != lib {
			t.Errorf("row = %+v, want %+v untouched", got, lib)
		}
	})
	t.Run("a pack over the limit", func(t *testing.T) {
		e := newEnv(t)
		e.sc.MaxPerTick = 10
		s := e.show(t, 7, true, store.StateRequested, 1)
		e.tmdb.seasons[1] = season(2, day0(-60))
		e.proc.packRes = requests.ItemResult{Status: requests.ItemSent, Pick: &requests.Pick{}}
		e.tick(t) // the pack and the two episodes searched: no row left but the one of the library
		e.putLibraryRow(t, s.ID, 1, 3)
		// The rows of the episodes were searched; the pack row is still there.
		if err := e.st.SaveSchedule(ctx, store.Schedule{RequestID: s.ID, Season: 1, AnchorAt: t0, NextAt: t0.Add(day), State: store.ScheduleActive}); err != nil {
			t.Fatal(err)
		}
		if !e.sc.overLimitPack(ctx, store.Request{ID: s.ID}, 1, e.sc.log()) {
			t.Error("the library row of the season counted as an episode not searched yet")
		}
	})
	t.Run("the round of a row that became a library row", func(t *testing.T) {
		e := newEnv(t)
		m := e.movie(t, 1, long)
		e.tick(t)
		e.clock = t0.Add(day)
		row := e.row(t, m.ID, 0, 0)
		// Between the start of the round and the search the row is taken over.
		if err := e.st.SaveSchedule(ctx, store.Schedule{RequestID: m.ID, AnchorAt: t0, LastAt: t0, NextAt: t0, State: store.ScheduleActive, Kind: store.ScheduleLibrary}); err != nil {
			t.Fatal(err)
		}
		e2 := &Entry{Request: m, Row: row}
		if ready, err := e.sc.stillDue(ctx, e2, e.clock); err != nil || ready {
			t.Errorf("stillDue = %v, %v, want false for a library row", ready, err)
		}
	})
}

// A library row with no imported grab below 1080p behind it is deleted by
// reconcile with the switch on; with the switch off every library row is.
func TestAnOrphanLibraryRowIsDeletedByReconcile(t *testing.T) {
	t.Parallel()
	e, _ := libraryEnv(t)
	m := e.libMovie(t, 1)
	e.imported(t, m.ID, 0, 0, title720, "torrent", store.GrabImported)
	e.putLibraryRow(t, m.ID, 0, 0)
	e.putLibraryRow(t, m.ID, 3, 4) // no grab behind it
	e.tick(t)
	if _, ok := e.libraryRowOf(t, m.ID, 3, 4); ok {
		t.Error("the orphan library row survived")
	}
	if _, ok := e.libraryRowOf(t, m.ID, 0, 0); !ok {
		t.Error("the legitimate library row was deleted")
	}
	e.sc.AutoUpgrade = false
	e.tick(t)
	if rows, _ := e.st.Schedules(ctx, m.ID); len(rows) != 0 {
		t.Errorf("rows with the switch off = %+v, want none", rows)
	}
}

// waitsForPack: the row of the pack (s,0) that makes the episodes wait is an
// item row; a library row at (s,0) is not the pack, whatever it says.
func TestAPackWaitsOnlyForAnItemRow(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	s := e.show(t, 7, false, store.StateSent, 1)
	pack := store.Schedule{RequestID: s.ID, Season: 1, AnchorAt: t0, NextAt: t0, State: store.ScheduleActive, LastResult: requests.ResultNotFetched}
	ep := store.Schedule{RequestID: s.ID, Season: 1, Episode: 1}
	pack.Kind = store.ScheduleItem
	if err := e.st.SaveSchedule(ctx, pack); err != nil {
		t.Fatal(err)
	}
	if waits, err := e.sc.waitsForPack(ctx, ep); err != nil || !waits {
		t.Fatalf("item pack row: waits = %v, %v, want true", waits, err)
	}
	pack.Kind = store.ScheduleLibrary
	if err := e.st.SaveSchedule(ctx, pack); err != nil {
		t.Fatal(err)
	}
	if waits, err := e.sc.waitsForPack(ctx, ep); err != nil || waits {
		t.Errorf("library pack row: waits = %v, %v, want false", waits, err)
	}
}

// A dry run: a library row at a key that is wanted as an item is not an item
// entry at all (reconcile leaves it to the library), so it is never «new»; an
// item wanted with no row is. The filter of `before` by kind therefore changes
// nothing observable (a library key never becomes an Entry): this pins the
// report instead.
func TestDryRunWithALibraryRowAtAWantedKey(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	a := e.movie(t, 1, long) // wanted at 0/0, not sent
	b := e.movie(t, 2, long)
	for _, m := range []store.Request{a, b} {
		if err := e.st.SetMeta(ctx, m.ID, "", long, t0); err != nil {
			t.Fatal(err)
		}
	}
	if err := e.st.DeleteSchedule(ctx, a.ID, 0, 0); err != nil {
		t.Fatal(err)
	}
	if err := e.st.DeleteSchedule(ctx, b.ID, 0, 0); err != nil {
		t.Fatal(err)
	}
	lib := e.putLibraryRow(t, a.ID, 0, 0)
	rep, err := e.sc.Tick(ctx, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Entries) != 1 || rep.Entries[0].Request.ID != b.ID || !rep.Entries[0].New {
		t.Errorf("entries = %+v, want only the item of B, new", rep.Entries)
	}
	if got := e.row(t, a.ID, 0, 0); got != lib {
		t.Errorf("library row = %+v, want it untouched", got)
	}
}

// D55: after a replacement of the automatic kind cancelled by hand, the
// library row of the item starts again from now (requests.PostponeLibraryRow,
// written by the cancel): the round does not search it at once, but an
// interval after the cancel. The same row left as the round made it again
// (its last search the import of the old grab) is searched at once.
func TestACancelledReplacementIsSearchedAnIntervalLater(t *testing.T) {
	t.Parallel()
	e, up := libraryEnv(t)
	m := e.libMovie(t, 1)
	e.imported(t, m.ID, 0, 0, title720, "torrent", store.GrabImported)
	other := e.libMovie(t, 2)
	e.imported(t, other.ID, 0, 0, title720, "torrent", store.GrabImported)
	e.tick(t)
	e.clock = t0.Add(30 * day)
	if err := requests.PostponeLibraryRow(ctx, e.st, m.ID, 0, 0, e.clock); err != nil {
		t.Fatal(err)
	}
	e.tick(t)
	for _, c := range up.upgrades {
		if c.id == m.ID {
			t.Errorf("the item of the cancel was searched at once: %+v", up.upgrades)
		}
	}
	if !slices.ContainsFunc(up.upgrades, func(c call) bool { return c.id == other.ID }) {
		t.Errorf("upgrades = %+v, want the row not postponed searched (the control)", up.upgrades)
	}
	row, ok := e.libraryRowOf(t, m.ID, 0, 0)
	if !ok || !row.LastAt.Equal(e.clock) || !row.NextAt.Equal(e.clock.Add(weekly)) {
		t.Errorf("row = %+v, want last = the cancel and next an interval after", row)
	}

	// No row yet (the round had not made it again): the one the cancel
	// makes is taken by the round, with its interval.
	e2, up2 := libraryEnv(t)
	m2 := e2.libMovie(t, 3)
	e2.imported(t, m2.ID, 0, 0, title720, "torrent", store.GrabImported)
	e2.clock = t0.Add(30 * day)
	if err := requests.PostponeLibraryRow(ctx, e2.st, m2.ID, 0, 0, e2.clock); err != nil {
		t.Fatal(err)
	}
	e2.tick(t)
	if len(up2.upgrades) != 0 {
		t.Errorf("upgrades = %+v, want none", up2.upgrades)
	}
	if row, ok := e2.libraryRowOf(t, m2.ID, 0, 0); !ok || !row.NextAt.Equal(e2.clock.Add(weekly)) {
		t.Errorf("row = %+v, want next an interval after the cancel", row)
	}
}

// D48: the round and a library row that a replacement under way has put off.
// The row is written here with requests.PostponeLibraryRow, as the adoption
// writes it: this test is about the round, which must not find that row due
// (nor full) while the new torrent comes, whatever the age of the import of
// the old grab. That the adoption writes the row is not proved here: it is
// TestARealRangeToPackUpgradeLeavesTheNextRoundAlone in internal/requests,
// which runs a real UpgradeItem and then a real round.
func TestTheRoundLeavesALibraryRowPutOffByAReplacementNotDue(t *testing.T) {
	t.Parallel()
	e, up := libraryEnv(t)
	m := e.libMovie(t, 1)
	old := e.imported(t, m.ID, 0, 0, title720, "torrent", store.GrabImported)
	e.tick(t)
	e.clock = t0.Add(30 * day)
	// The send of the replacement: the old grab is replaced and waits to be
	// removed, the new one downloads; the row is the one the adoption wrote.
	if err := e.st.SetGrabState(ctx, old.ID, store.GrabReplaced); err != nil {
		t.Fatal(err)
	}
	if err := e.st.SetRemovePending(ctx, old.ID, true); err != nil {
		t.Fatal(err)
	}
	if _, err := e.st.AddGrab(ctx, store.Grab{RequestID: m.ID, ReleaseID: "r-new", InfoHash: strings.Repeat("b", 40), Title: "Film.1986.1080p.BluRay.x264.ITA-NEW", Method: requests.MethodUpgrade, State: store.GrabDownloading}); err != nil {
		t.Fatal(err)
	}
	if err := e.st.DeleteSchedule(ctx, m.ID, 0, 0); err != nil {
		t.Fatal(err)
	}
	if err := requests.PostponeLibraryRow(ctx, e.st, m.ID, 0, 0, e.clock); err != nil {
		t.Fatal(err)
	}
	rep := e.tick(t)
	row, ok := e.libraryRowOf(t, m.ID, 0, 0)
	if !ok || !row.NextAt.After(e.clock) || !row.LastAt.Equal(e.clock) {
		t.Errorf("row = %+v (%v), want last = now and next in the future", row, ok)
	}
	for _, le := range rep.Library {
		if le.Request.ID == m.ID && (le.Due || le.Full) {
			t.Errorf("entry = %+v, want not due and not full", le)
		}
	}
	if len(up.upgrades) != 0 {
		t.Errorf("upgrades = %+v, want none", up.upgrades)
	}
}
