package scheduler

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/store"
)

// blockedEnv is an env whose clock is the real one: the releases saved by a
// search carry the time of the store, which the test cannot set.
func blockedEnv(t *testing.T) *env {
	t.Helper()
	e := newEnv(t)
	e.clock = time.Now().Truncate(time.Second)
	e.sc.RefreshStalled = 24 * hour
	// A new search that works saves its releases, as the real one does.
	e.proc.refresh = func(c refreshCall) (requests.RefreshResult, error) {
		return e.saveSearch(t, c.request, c.grab), nil
	}
	return e
}

func (e *env) saveSearch(t *testing.T, requestID, grabID int64) requests.RefreshResult {
	t.Helper()
	grabs, _ := e.st.Grabs(ctx, requestID)
	for _, g := range grabs {
		if g.ID == grabID {
			rows := []store.FoundRelease{{ReleaseID: "x", Status: store.FoundAccepted, Title: "Film.ITA.1080p"}}
			if err := e.st.ReplaceFound(ctx, requestID, g.Season, g.Episode, rows); err != nil {
				t.Fatal(err)
			}
		}
	}
	return requests.RefreshResult{Found: 1, Note: "nessuna alternativa"}
}

// stalled adds a movie request, sent, with a blocked download.
func (e *env) stalled(t *testing.T, tmdbID int, state store.GrabState) (store.Request, store.Grab) {
	t.Helper()
	r, _, err := e.st.AddRequest(ctx, store.Request{Kind: "movie", TMDBID: tmdbID, Title: fmt.Sprint("Film ", tmdbID)}, []store.Item{{}})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.st.SetItem(ctx, r.ID, 0, 0, store.StateSent, ""); err != nil {
		t.Fatal(err)
	}
	g, err := e.st.AddGrab(ctx, store.Grab{RequestID: r.ID, ReleaseID: fmt.Sprint("blocked-", tmdbID), InfoHash: strings.Repeat("a", 39) + fmt.Sprint(tmdbID%10), Title: "Film.1080p", Method: "magnet"})
	if err != nil {
		t.Fatal(err)
	}
	g.State = state
	if err := e.st.UpdateGrab(ctx, g); err != nil {
		t.Fatal(err)
	}
	return r, g
}

// A blocked download has its search done again, at most once every
// REFRESH_STALLED_HOURS, and the other states are left alone.
func TestBlockedRefreshedOncePerPeriod(t *testing.T) {
	t.Parallel()
	e := blockedEnv(t)
	r, g := e.stalled(t, 1, store.GrabStalled)
	for i, state := range []store.GrabState{store.GrabDownloading, store.GrabCompleted, store.GrabReplaced, store.GrabMissing, store.GrabImported} {
		e.stalled(t, 10+i, state)
	}

	rep := e.tick(t)
	if len(e.proc.refreshes) != 1 || e.proc.refreshes[0].grab != g.ID || e.proc.refreshes[0].request != r.ID || rep.Searches != 1 {
		t.Fatalf("refreshes = %+v, searches %d", e.proc.refreshes, rep.Searches)
	}
	if len(rep.Blocked) != 1 || !rep.Blocked[0].Searched || rep.Blocked[0].Action != "nessuna alternativa, il torrent resta bloccato" {
		t.Errorf("blocked = %+v", rep.Blocked)
	}

	e.tick(t) // right after
	e.clock = e.clock.Add(23 * hour)
	e.tick(t)
	if len(e.proc.refreshes) != 1 {
		t.Fatalf("searched again before the period: %+v", e.proc.refreshes)
	}
	e.clock = e.clock.Add(2 * hour)
	e.tick(t)
	if len(e.proc.refreshes) != 2 {
		t.Errorf("refreshes after 25 hours = %d, want 2", len(e.proc.refreshes))
	}
}

func TestBlockedRefreshOff(t *testing.T) {
	t.Parallel()
	e := blockedEnv(t)
	e.sc.RefreshStalled = 0
	e.stalled(t, 1, store.GrabStalled)
	if rep := e.tick(t); len(e.proc.refreshes) != 0 || len(rep.Blocked) != 0 {
		t.Errorf("refreshes %+v, blocked %+v", e.proc.refreshes, rep.Blocked)
	}
}

// The new searches of blocked downloads use the same budget as the others:
// MaxPerTick in all, the blocked ones first.
func TestBlockedSharesTheBudget(t *testing.T) {
	t.Parallel()
	e := blockedEnv(t)
	r1, _ := e.stalled(t, 1, store.GrabStalled)
	r2, _ := e.stalled(t, 2, store.GrabStalled)
	for i := 3; i <= 5; i++ {
		e.movie(t, i, long)
	}
	rep := e.tick(t)
	if rep.Searches != 3 || len(e.proc.refreshes) != 2 || len(e.proc.calls) != 1 {
		t.Fatalf("searches %d, refreshes %+v, calls %+v", rep.Searches, e.proc.refreshes, e.proc.calls)
	}
	if e.proc.refreshes[0].request != r1.ID || e.proc.refreshes[1].request != r2.ID {
		t.Errorf("refreshes = %+v", e.proc.refreshes)
	}
	var selected int
	for _, en := range rep.Entries {
		if en.Selected {
			selected++
		}
	}
	if selected != 1 {
		t.Errorf("rows selected = %d, want the one left in the budget", selected)
	}
	// The blocked ones are not due again: the next round goes on with the rows.
	rep = e.tick(t)
	if len(e.proc.refreshes) != 2 || rep.Searches != 2 || len(e.proc.calls) != 3 {
		t.Errorf("second round: searches %d, refreshes %d, calls %d; want the 2 rows left", rep.Searches, len(e.proc.refreshes), len(e.proc.calls))
	}
}

// A search that could not be done ends the round, leaves the releases saved
// and is tried again after the short wait, not at every round.
func TestBlockedRefreshFailed(t *testing.T) {
	t.Parallel()
	e := blockedEnv(t)
	_, g := e.stalled(t, 1, store.GrabStalled)
	m := e.movie(t, 2, long)
	failing := true
	e.proc.refresh = func(c refreshCall) (requests.RefreshResult, error) {
		if failing {
			return requests.RefreshResult{Failed: true, Err: errors.New("every indexer failed")}, nil
		}
		return e.saveSearch(t, c.request, c.grab), nil
	}
	rep := e.tick(t)
	if len(e.proc.refreshes) != 1 || len(e.proc.calls) != 0 || rep.Stopped == "" {
		t.Fatalf("refreshes %+v, calls %+v, stopped %q: the round should end at the failure", e.proc.refreshes, e.proc.calls, rep.Stopped)
	}
	if found, _ := e.st.Found(ctx, g.RequestID, 0, 0); len(found) != 0 {
		t.Errorf("found = %+v", found)
	}
	if row := e.row(t, m.ID, 0, 0); row.Attempts != 0 {
		t.Errorf("the row was searched: %+v", row)
	}

	e.clock = e.clock.Add(10 * time.Minute)
	e.tick(t) // the movie goes, the blocked download waits
	if len(e.proc.refreshes) != 1 || len(e.proc.calls) != 1 {
		t.Fatalf("after 10 minutes: refreshes %d, calls %d", len(e.proc.refreshes), len(e.proc.calls))
	}
	failing = false
	e.clock = e.clock.Add(25 * time.Minute)
	e.tick(t)
	if len(e.proc.refreshes) != 2 {
		t.Errorf("not tried again after the wait: %+v", e.proc.refreshes)
	}
}

// An alternative that was applied is reported, and counts as a search.
func TestBlockedReplaced(t *testing.T) {
	t.Parallel()
	e := blockedEnv(t)
	e.stalled(t, 1, store.GrabStalled)
	e.proc.refresh = func(c refreshCall) (requests.RefreshResult, error) {
		return requests.RefreshResult{Found: 4, Alternatives: 1, Check: &requests.Check{Replacement: &store.Grab{Title: "Film.720p.ITA"}}}, nil
	}
	rep := e.tick(t)
	if len(rep.Blocked) != 1 || rep.Blocked[0].Action != "sostituito da Film.720p.ITA" || rep.Searches != 1 {
		t.Errorf("report = %+v", rep.Blocked)
	}
}

// A download that is not blocked any more when its turn comes is skipped.
func TestBlockedNoLongerBlocked(t *testing.T) {
	t.Parallel()
	e := blockedEnv(t)
	e.stalled(t, 1, store.GrabStalled)
	_, g2 := e.stalled(t, 2, store.GrabStalled)
	e.proc.refresh = func(c refreshCall) (requests.RefreshResult, error) {
		// While the first is searched the second starts moving again.
		g2.State = store.GrabDownloading
		if err := e.st.UpdateGrab(ctx, g2); err != nil {
			t.Fatal(err)
		}
		return e.saveSearch(t, c.request, c.grab), nil
	}
	rep := e.tick(t)
	if len(e.proc.refreshes) != 1 || rep.Searches != 1 {
		t.Errorf("refreshes %+v, searches %d", e.proc.refreshes, rep.Searches)
	}
	if rep.Blocked[1].Action != "non più bloccato" {
		t.Errorf("action = %q", rep.Blocked[1].Action)
	}
}

// A dry run says which blocked downloads would be searched and does nothing.
func TestBlockedDryRun(t *testing.T) {
	t.Parallel()
	e := blockedEnv(t)
	e.stalled(t, 1, store.GrabStalled)
	e.stalled(t, 2, store.GrabStalled)
	e.stalled(t, 3, store.GrabStalled)
	e.stalled(t, 4, store.GrabStalled)
	rep, err := e.sc.Tick(ctx, true)
	if err != nil || len(rep.Blocked) != 4 {
		t.Fatalf("%+v, %v", rep, err)
	}
	var due, selected int
	for _, b := range rep.Blocked {
		if b.Due {
			due++
		}
		if b.Selected {
			selected++
		}
	}
	if due != 4 || selected != 3 || len(e.proc.refreshes) != 0 {
		t.Errorf("due %d, selected %d, refreshes %d", due, selected, len(e.proc.refreshes))
	}
}

// Shutting down between two searches stops the round.
func TestBlockedShutdown(t *testing.T) {
	t.Parallel()
	e := blockedEnv(t)
	e.stalled(t, 1, store.GrabStalled)
	e.stalled(t, 2, store.GrabStalled)
	c, cancel := context.WithCancel(ctx)
	defer cancel()
	e.proc.refresh = func(refreshCall) (requests.RefreshResult, error) { cancel(); return requests.RefreshResult{}, nil }
	rep, err := e.sc.Tick(c, false)
	if !errors.Is(err, context.Canceled) || len(e.proc.refreshes) != 1 || rep.Searches != 1 {
		t.Errorf("err %v, refreshes %+v, searches %d", err, e.proc.refreshes, rep.Searches)
	}
}

// A blocked download adopted by hand is never replaced, so no search is
// made for it.
func TestAdoptedBlockedIsNotSearched(t *testing.T) {
	t.Parallel()
	e := blockedEnv(t)
	_, g := e.stalled(t, 1, store.GrabStalled)
	g2, err := e.st.AddGrab(ctx, store.Grab{RequestID: g.RequestID, Season: 0, ReleaseID: "adopted:x", InfoHash: strings.Repeat("b", 40), Title: "Film.1080p", Method: requests.MethodAdopted})
	if err != nil {
		t.Fatal(err)
	}
	g2.State = store.GrabStalled
	e.st.UpdateGrab(ctx, g2)
	e.st.Discard(ctx, g.RequestID, "blocked-1", "x", "x") // only the adopted one is left blocked
	g.State = store.GrabReplaced
	e.st.UpdateGrab(ctx, g)

	rep := e.tick(t)
	if len(e.proc.refreshes) != 0 || len(rep.Blocked) != 0 {
		t.Errorf("refreshes = %+v, blocked = %+v, want none for an adopted torrent", e.proc.refreshes, rep.Blocked)
	}
}

// An alternative found for a download whose torrent is gone from the client
// by then: there is no check to tell of, and the round goes on.
func TestBlockedAlternativeWithTheTorrentGone(t *testing.T) {
	t.Parallel()
	e := blockedEnv(t)
	e.stalled(t, 1, store.GrabStalled)
	e.proc.refresh = func(refreshCall) (requests.RefreshResult, error) {
		return requests.RefreshResult{Found: 2, Alternatives: 1, Note: "il torrent non è più fra i download"}, nil
	}
	rep := e.tick(t)
	if len(rep.Blocked) != 1 || rep.Blocked[0].Action != "alternativa trovata ma non applicata: il torrent non è più fra i download" {
		t.Errorf("blocked = %+v", rep.Blocked)
	}
}

// A blocked download whose alternative is being fetched is not due, takes no
// place of the round, and is due again when that is over; one that comes to be
// fetched during the round counts neither as a search nor as an error.
func TestNoSearchForABlockedDownloadWhoseAlternativeIsOnItsWay(t *testing.T) {
	t.Parallel()
	e := blockedEnv(t)
	e.sc.MaxPerTick = 1
	_, one := e.stalled(t, 1, store.GrabStalled)
	_, two := e.stalled(t, 2, store.GrabStalled)
	seeking := map[int64]bool{one.ID: true}
	e.sc.Seeking = func(id int64) bool { return seeking[id] }
	rep := e.tick(t)
	if len(e.proc.refreshes) != 1 || e.proc.refreshes[0].grab != two.ID || rep.Searches != 1 {
		t.Fatalf("searched %+v (%d), want only grab %d", e.proc.refreshes, rep.Searches, two.ID)
	}
	for _, b := range rep.Blocked {
		if b.Grab.ID == one.ID && (b.Due || b.Action != actionSeeking) {
			t.Errorf("entry = %+v, want not due, %q", b, actionSeeking)
		}
	}

	// The service finds it out: no search, no wait of an error.
	delete(seeking, one.ID)
	works := e.proc.refresh
	e.proc.refresh = func(refreshCall) (requests.RefreshResult, error) { return requests.RefreshResult{Seeking: true}, nil }
	rep = e.tick(t)
	if len(e.proc.refreshes) != 2 || rep.Searches != 0 || rep.Stopped != "" {
		t.Fatalf("refreshes %+v, %d searches, stopped %q; want one refused, no search counted", e.proc.refreshes, rep.Searches, rep.Stopped)
	}
	e.proc.refresh = works
	if rep = e.tick(t); len(e.proc.refreshes) != 3 || e.proc.refreshes[2].grab != one.ID || rep.Searches != 1 {
		t.Errorf("refreshes %+v, %d searches; want grab %d searched at the next round", e.proc.refreshes, rep.Searches, one.ID)
	}
}

// A blocked release of two episodes is searched again for the one that is missing:
// it is the search of that one which says when it is due, or it would be searched
// at every round (finding 1.16 of review 571).
func TestABlockedRangeIsDueByTheSearchOfItsMissingEpisode(t *testing.T) {
	t.Parallel()
	for _, held := range []int{0, 1, 2} {
		t.Run(fmt.Sprint("another download has the episode ", held), func(t *testing.T) {
			t.Parallel()
			e := blockedEnv(t)
			r, _, err := e.st.AddRequest(ctx, store.Request{Kind: "tv", TMDBID: 9, Title: "Serie"}, []store.Item{{Season: 1, Episode: 1}, {Season: 1, Episode: 2}})
			if err != nil {
				t.Fatal(err)
			}
			m, err := e.st.AddGrab(ctx, store.Grab{RequestID: r.ID, Season: 1, Episode: 1, ReleaseID: "m", InfoHash: strings.Repeat("a", 40), Title: "Serie.S01E01-E02.1080p.ITA-M", Method: "magnet"})
			if err != nil {
				t.Fatal(err)
			}
			m.State = store.GrabStalled
			if err := e.st.UpdateGrab(ctx, m); err != nil {
				t.Fatal(err)
			}
			if held > 0 {
				if _, err := e.st.AddGrab(ctx, store.Grab{RequestID: r.ID, Season: 1, Episode: held, ReleaseID: "o", InfoHash: strings.Repeat("b", 40), Title: fmt.Sprintf("Serie.S01E%02d.1080p.ITA-O", held), Method: "magnet"}); err != nil {
					t.Fatal(err)
				}
			}
			missing := 1
			if held == 1 {
				missing = 2
			}
			for _, searched := range []int{3 - missing, missing} {
				if err := e.st.ReplaceFound(ctx, r.ID, 1, searched, []store.FoundRelease{{ReleaseID: "x", Status: store.FoundAccepted, Title: "Serie"}}); err != nil {
					t.Fatal(err)
				}
				rows, err := e.sc.blocked(ctx, e.clock, map[int64]store.Request{r.ID: r})
				if err != nil || len(rows) != 1 {
					t.Fatalf("%+v %v", rows, err)
				}
				if due := searched != missing; rows[0].Due != due {
					t.Errorf("the episode %d is missing, searched now the %d: due %v, want %v", missing, searched, rows[0].Due, due)
				}
			}
		})
	}
}
