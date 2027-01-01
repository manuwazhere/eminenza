package scheduler

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/store"
)

// The specials (season 0) are read from TMDB when the show lists them, into
// the seasons and episodes tables, so that the page can count and list them.
// They are metadata only: no item, no schedule row, no weight in the
// completion of the request.
func TestSpecialsAreSavedAsMetadataOnly(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	s := e.show(t, 7, false, store.StateSent, 1)
	e.tmdb.seasons[0] = season(3, day0(-400))
	e.tmdb.seasons[1] = season(2, day0(-60))
	if _, err := e.st.AddGrab(ctx, store.Grab{RequestID: s.ID, Season: 1, ReleaseID: "pack1", InfoHash: fmt.Sprintf("%040d", 1), Title: "Serie.S01", Method: "magnet"}); err != nil {
		t.Fatal(err)
	}
	e.tick(t)

	if got := e.episodes(t, s.ID); !strings.Contains(got, "0/1@") || !strings.Contains(got, "0/3@") || !strings.Contains(got, "1/2@") {
		t.Errorf("episodes = %s, want season 0 and season 1 saved", got)
	}
	seasons, err := e.st.Seasons(ctx, s.ID)
	if err != nil || len(seasons) != 2 || seasons[0].Season != 0 || seasons[1].Season != 1 {
		t.Errorf("seasons = %+v, %v", seasons, err)
	}
	items, err := e.st.Items(ctx, s.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range items {
		if it.Season != 1 {
			t.Errorf("item %+v: season 0 must have no item", it)
		}
	}
	rows, _ := e.st.Schedules(ctx, s.ID)
	for _, r := range rows {
		if r.Season == 0 {
			t.Errorf("schedule row %+v for the specials", r)
		}
	}
	// Season 1 is all sent and the specials are not: the request is done all
	// the same, the specials do not count.
	if e.request(t, s.ID).CompletedAt.IsZero() {
		t.Error("request not completed: the specials weigh on its completion")
	}
	if e.request(t, s.ID).MetaCheckedAt.IsZero() {
		t.Error("metadata not marked as read")
	}
}

// A followed show that is read again with new specials rewrites season 0 and
// still takes on no item for it, not even for «new season».
func TestSpecialsAreNotANewSeason(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	s := e.followedSeen(t, 0, 1)
	e.tmdb.seasons[0] = season(2, day0(-400))
	e.tmdb.seasons[1] = season(2, day0(-60))
	e.tick(t)
	e.tmdb.seasons[0] = season(4, day0(-400))
	e.clock = e.clock.Add(25 * hour)
	e.tick(t)
	if got := e.episodes(t, s.ID); !strings.Contains(got, "0/4@") {
		t.Errorf("episodes = %s, want the four specials", got)
	}
	items, _ := e.st.Items(ctx, s.ID)
	for _, it := range items {
		if it.Season == 0 {
			t.Errorf("item %+v for the specials", it)
		}
	}
	if evs, _ := e.st.Events(ctx, s.ID); len(evs) > 0 {
		for _, ev := range evs {
			if ev.Kind == EventNewSeason {
				t.Errorf("event %+v: the specials are not a new season", ev)
			}
		}
	}
}

// The specials are optional: a failure reading them does not make the
// reading of the show fail, nor stops the other seasons from being saved.
func TestSpecialsFailureDoesNotFailTheRefresh(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	s := e.show(t, 7, true, store.StateRequested, 1)
	e.tmdb.seasons[0] = season(2, day0(-400))
	e.tmdb.seasons[1] = season(2, day0(-60))
	e.tmdb.seasonErr = map[int]error{0: errors.New("tmdb down")}
	e.tick(t)
	if got := e.episodes(t, s.ID); strings.Contains(got, "0/") || !strings.Contains(got, "1/2@") {
		t.Errorf("episodes = %s", got)
	}
	if !e.request(t, s.ID).MetaCheckedAt.Equal(t0) {
		t.Error("the reading is marked as failed because of the specials")
	}
}

// A completed request that is not followed reads its specials once, when
// they were never saved, and then no more (as it does for an unsaved season).
func TestCompletedRequestReadsSpecialsOnce(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	s := e.show(t, 7, false, store.StateSent, 1)
	e.tmdb.seasons[1] = season(3, day0(-60))
	e.tick(t) // season 1 read, no specials listed yet
	if _, err := e.st.AddGrab(ctx, store.Grab{RequestID: s.ID, Season: 1, ReleaseID: "pack1", InfoHash: fmt.Sprintf("%040d", 1), Title: "Serie.S01", Method: "magnet"}); err != nil {
		t.Fatal(err)
	}
	if err := e.st.SetCompleted(ctx, s.ID, e.clock); err != nil {
		t.Fatal(err)
	}
	e.tmdb.seasons[0] = season(2, day0(-400)) // now listed
	e.clock = e.clock.Add(25 * hour)
	e.tick(t)
	if got := e.episodes(t, s.ID); !strings.Contains(got, "0/2@") {
		t.Errorf("episodes = %s, want the specials saved", got)
	}
	if e.request(t, s.ID).CompletedAt.IsZero() {
		t.Fatal("reopened by the specials")
	}
	e.clock = e.clock.Add(25 * hour)
	e.tmdb.seasonCalls = 0
	e.tick(t)
	if e.tmdb.seasonCalls != 0 {
		t.Errorf("season calls = %d once the specials are saved, want 0", e.tmdb.seasonCalls)
	}
}

// A special that was searched by hand is an item (0, N) of the request. The
// scheduler never enrolls it, never searches it, and does not let it hold
// the request open: only the seasons are its items.
func TestSpecialItemIsNeverEnrolledNorSearched(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	s := e.show(t, 7, true, store.StateRequested, 1)
	e.tmdb.seasons[0] = season(3, day0(-400))
	e.tmdb.seasons[1] = season(2, day0(-60))
	for _, state := range []store.State{store.StateRequested, store.StateNotFound, store.StateChosen} {
		if err := e.st.SetItem(ctx, s.ID, 0, 2, state, ""); err != nil {
			t.Fatal(err)
		}
		for range 3 {
			e.tick(t)
			e.clock = e.clock.Add(25 * hour)
		}
	}
	rows, err := e.st.Schedules(ctx, s.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range rows {
		if r.Season == 0 {
			t.Errorf("schedule row %+v for a special", r)
		}
	}
	if len(rows) == 0 {
		t.Error("no row at all: the test proves nothing about the enrollment")
	}
	for _, c := range e.proc.calls {
		if c.season == 0 {
			t.Errorf("a special was searched: %+v", c)
		}
	}
	if e.item(t, s.ID, 0, 2).State != store.StateChosen {
		t.Error("the state of a special was changed by the scheduler")
	}
}

// An imported special below 1080p gets no library row: the automatic
// replacement never takes a special, which is searched by hand only; an
// episode of a season and the movie do.
func TestNoLibraryRowForASpecial(t *testing.T) {
	t.Parallel()
	e, _ := libraryEnv(t)
	s := e.show(t, 5, false, store.StateSent, 1)
	e.imported(t, s.ID, 0, 5, "Serie.S00E05.720p.WEB-DL.ITA-A", "torrent", store.GrabImported)
	e.imported(t, s.ID, 1, 3, "Serie.S01E03.720p.WEB-DL.ITA-B", "torrent", store.GrabImported)
	m := e.libMovie(t, 6)
	e.imported(t, m.ID, 0, 0, title720, "torrent", store.GrabImported)
	e.tick(t)
	if _, ok := e.libraryRowOf(t, s.ID, 0, 5); ok {
		t.Error("a library row for a special")
	}
	if _, ok := e.libraryRowOf(t, s.ID, 1, 3); !ok {
		t.Error("no library row for the episode of season 1")
	}
	if _, ok := e.libraryRowOf(t, m.ID, 0, 0); !ok {
		t.Error("no library row for the movie")
	}
}
