package scheduler

import (
	"fmt"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/tmdb"
)

// showGrab adds a show request with one grab in the given state.
func (e *env) showGrab(t *testing.T, tmdbID, season, episode int, state store.GrabState, method string) (store.Request, store.Grab) {
	t.Helper()
	r := e.show(t, tmdbID, false, store.StateSent, 1)
	e.tmdb.seasons[1] = season3(e)
	g, err := e.st.AddGrab(ctx, store.Grab{RequestID: r.ID, Season: season, Episode: episode, ReleaseID: fmt.Sprint("g-", tmdbID),
		InfoHash: fmt.Sprintf("%040d", tmdbID), Title: "Serie.S01.1080p", Method: method})
	if err != nil {
		t.Fatal(err)
	}
	g.State = state
	if err := e.st.UpdateGrab(ctx, g); err != nil {
		t.Fatal(err)
	}
	return r, g
}

func season3(e *env) tmdb.Season { return season(3, e.clock.AddDate(0, 0, -60)) }

// The search of the blocked downloads takes a blocked grab and a season pack
// whose torrent is gone (D42); never a held pack, an adopted one, an episode
// gone or a movie gone.
func TestBlockedTakesBlockedAndMissingPacksOnly(t *testing.T) {
	t.Parallel()
	e := blockedEnv(t)
	r1, g1 := e.showGrab(t, 1, 1, 0, store.GrabMissing, "torrent")
	r2, g2 := e.showGrab(t, 2, 1, 0, store.GrabStalled, "torrent")
	e.showGrab(t, 3, 1, 0, store.GrabHeld, "torrent")
	e.showGrab(t, 4, 1, 2, store.GrabMissing, "torrent")
	e.showGrab(t, 5, 1, 0, store.GrabMissing, requests.MethodAdopted)
	e.showGrab(t, 6, 1, 0, store.GrabStalled, requests.MethodAdopted)
	e.showGrab(t, 7, 1, 0, store.GrabPartial, "torrent")
	e.stalled(t, 8, store.GrabMissing) // a movie gone: as before

	rep := e.tick(t)
	got := map[int64]bool{}
	for _, c := range e.proc.refreshes {
		got[c.grab] = true
	}
	if len(e.proc.refreshes) != 2 || !got[g1.ID] || !got[g2.ID] {
		t.Fatalf("refreshes = %+v, want the missing pack (request %d) and the blocked one (request %d)", e.proc.refreshes, r1.ID, r2.ID)
	}
	if len(rep.Blocked) != 2 {
		t.Errorf("blocked = %+v", rep.Blocked)
	}
}

// With a held pack in a season, its episodes are searched and the pack is
// not: no row for it, or its search would end in ErrAlreadySent and the row
// would vanish at every round. Without a held pack the season has both.
func TestHeldPackSeasonHasRowsForEpisodesNotForThePack(t *testing.T) {
	t.Parallel()
	for _, held := range []bool{true, false} {
		t.Run(fmt.Sprint("held ", held), func(t *testing.T) {
			e := newEnv(t)
			r, g := e.showGrab(t, 7, 1, 0, store.GrabHeld, "torrent")
			if !held {
				if err := e.st.DeleteGrab(ctx, g.ID); err != nil {
					t.Fatal(err)
				}
			}
			if err := e.st.SetItem(ctx, r.ID, 1, 0, store.StateChosen, ""); err != nil {
				t.Fatal(err)
			}
			e.tick(t)
			rows, err := e.st.Schedules(ctx, r.ID)
			if err != nil {
				t.Fatal(err)
			}
			var pack, episodes int
			for _, row := range rows {
				if row.Episode == 0 {
					pack++
				} else {
					episodes++
				}
			}
			if episodes != 3 || (pack == 1) != !held {
				t.Errorf("rows = %+v: %d episodes, %d pack rows, want 3 episodes and a pack row only without a held pack", rows, episodes, pack)
			}
		})
	}
}

// A show that was done with its pack sent (a request completed) and whose
// pack is then held (D42) is not done any more: the next round opens it
// again and its episodes are searched.
func TestHeldPackOfACompletedRequestReopensItAndSearchesTheEpisodes(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	r, g := e.showGrab(t, 7, 1, 0, store.GrabStalled, "torrent")
	e.tick(t)
	if e.request(t, r.ID).CompletedAt.IsZero() {
		t.Fatal("setup: the request with its pack sent is not completed")
	}
	g.State, g.Note = store.GrabHeld, "pacchetto bloccato senza alternative dopo 3 ricerche: cerco le puntate, il pacchetto resta"
	if err := e.st.UpdateGrab(ctx, g); err != nil {
		t.Fatal(err)
	}
	if err := e.st.SetItem(ctx, r.ID, 1, 0, store.StateChosen, ""); err != nil {
		t.Fatal(err)
	}
	e.clock = e.clock.Add(time.Hour)
	e.tick(t)
	if e.request(t, r.ID).CompletedAt.IsZero() == false {
		t.Error("the request is still completed")
	}
	for _, ep := range []int{1, 2, 3} {
		e.row(t, r.ID, 1, ep)
	}
	if _, err := e.st.Schedule(ctx, r.ID, 1, 0); err == nil {
		t.Error("a row for the pack of a season with a held pack")
	}
}

// A pack on its way whose files lack an episode is as a held one: the episode
// has a row, those the pack has do not, and the season is not searched again as
// a pack. The request, completed under it, is not done until it is found.
func TestPackThatLacksAnEpisodeHasARowForThatOneOnly(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	r, g := e.showGrab(t, 7, 1, 0, store.GrabDownloading, "torrent")
	e.tick(t)
	if rows, _ := e.st.Schedules(ctx, r.ID); len(rows) != 0 {
		t.Fatalf("setup: rows = %+v", rows)
	}
	if req, _ := e.st.Request(ctx, r.ID); req.CompletedAt.IsZero() {
		t.Fatal("setup: the request is not completed under the pack")
	}
	if err := e.st.SetGrabGives(ctx, g.ID, []int{1, 2}); err != nil {
		t.Fatal(err)
	}
	for episode, state := range []store.State{store.StatePartial, store.StateSent, store.StateSent, store.StateRequested} {
		if err := e.st.SetItem(ctx, r.ID, 1, episode, state, ""); err != nil {
			t.Fatal(err)
		}
	}
	e.proc.handle = func(call) (requests.ItemResult, error) { return status(requests.ItemNotFound, "") }
	e.tick(t)
	e.tick(t)
	rows, err := e.st.Schedules(ctx, r.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].Episode != 3 {
		t.Errorf("rows = %+v, want one for the episode 3", rows)
	}
	if req, _ := e.st.Request(ctx, r.ID); !req.CompletedAt.IsZero() {
		t.Error("the request is completed with an episode to search")
	}
}
