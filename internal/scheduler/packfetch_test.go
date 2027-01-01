package scheduler

import (
	"strings"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/store"
)

const packNote = "2 pacchetti trovati, ma MagnetoDue non ha dato il file del torrent"

// packNotFetchedEnv is a season over (3 episodes aired) whose pack is found
// and not fetched; the episodes would be found nowhere.
func packNotFetchedEnv(t *testing.T) (*env, store.Request) {
	t.Helper()
	e := newEnv(t)
	s := e.show(t, 7, false, store.StateRequested, 1)
	e.tmdb.seasons[1] = season(3, day0(-60))
	e.sc.MaxPerTick = 100
	e.proc.handle = func(c call) (requests.ItemResult, error) {
		if c.episode == 0 {
			return requests.ItemResult{Status: requests.ItemChosen, Err: requests.ErrNotFetched, Note: packNote}, nil
		}
		return status(requests.ItemNotFound, "nessuna release accettata")
	}
	return e, s
}

func (e *env) item(t *testing.T, id int64, season, episode int) store.Item {
	t.Helper()
	items, err := e.st.Items(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range items {
		if it.Season == season && it.Episode == episode {
			return it
		}
	}
	t.Fatalf("no item %d/%d", season, episode)
	return store.Item{}
}

func (e *env) episodeCalls() int {
	n := 0
	for _, c := range e.proc.calls {
		if c.episode > 0 {
			n++
		}
	}
	return n
}

// A pack found and not fetched is tried again after 10, 20, 30 minutes and
// an hour, and the episodes of its season wait meanwhile; after the last
// try they are searched. Before, the not fetched pack was an ordinary
// attempt (next in 6 hours) and the episodes were searched in the same
// round (8 searches, 12 minutes).
func TestPackNotFetchedIsTriedAgainAndTheEpisodesWait(t *testing.T) {
	t.Parallel()
	e, s := packNotFetchedEnv(t)
	start := e.clock
	e.tick(t)
	if n := e.episodeCalls(); n != 0 {
		t.Fatalf("episodes searched %d times while the pack waits", n)
	}
	var waits []time.Duration
	for try := 1; try <= len(packFetchRetries); try++ {
		row := e.row(t, s.ID, 1, 0)
		if row.LastResult != requests.ResultNotFetched || row.Failures != try || row.State != store.ScheduleActive {
			t.Fatalf("try %d: row = %+v", try, row)
		}
		waits = append(waits, row.NextAt.Sub(e.clock))
		it := e.item(t, s.ID, 1, 0)
		if it.State != store.StateChosen || it.Note != packNote+": riprovo alle "+row.NextAt.Local().Format("15:04") {
			t.Errorf("try %d: item = %+v", try, it)
		}
		// Before the next try: nothing; at it: the pack only.
		e.clock = row.NextAt.Add(-time.Second)
		if rep := e.tick(t); rep.Searches != 0 {
			t.Errorf("try %d: searched before the retry time: %+v", try, rep)
		}
		e.clock = row.NextAt
		e.tick(t)
	}
	if want := packFetchRetries; len(waits) != len(want) || waits[0] != want[0] || waits[1] != want[1] || waits[2] != want[2] || waits[3] != want[3] {
		t.Errorf("waits = %v, want %v", waits, want)
	}
	row := e.row(t, s.ID, 1, 0)
	if row.LastResult != requests.ResultNotFetchedEnd || row.Failures != 0 || !strings.Contains(row.LastNote, "dopo 5 tentativi: cerco le puntate") {
		t.Errorf("after the tries: row = %+v", row)
	}
	// The round of the last try looked at its rows before it: the
	// episodes go at the next round.
	if n := e.episodeCalls(); n != 0 {
		t.Errorf("episodes searched %d times in the round of the last try", n)
	}
	e.clock = e.clock.Add(5 * time.Minute)
	e.tick(t)
	if n := e.episodeCalls(); n != 3 {
		t.Errorf("episodes searched %d times after the tries, want 3", n)
	}
	if it := e.item(t, s.ID, 1, 0); !strings.Contains(it.Note, "cerco le puntate") {
		t.Errorf("item = %+v", it)
	}
	if got := e.clock.Sub(start); got != 2*time.Hour+5*time.Minute {
		t.Errorf("tries over after %v, want 2h", got)
	}
}

// A search by hand that finds the pack not fetchable (PackNotFetched, from
// the season of the request) records the try on the row of the pack, and
// the restart of the automatic searches after it keeps that row: its next
// try stays at 10 minutes, not at the band.
func TestPackNotFetchedByHandAndTheRestart(t *testing.T) {
	t.Parallel()
	e, s := packNotFetchedEnv(t)
	e.proc.handle = func(call) (requests.ItemResult, error) { return status(requests.ItemNotFound, "") }
	e.tick(t) // metadata read, rows made
	at, retrying := e.sc.PackNotFetched(ctx, s.ID, 1, packNote)
	if !retrying || !at.Equal(e.clock.Add(10*time.Minute)) {
		t.Fatalf("PackNotFetched = %v, %v; want in 10 minutes", at, retrying)
	}
	if err := e.sc.Restart(ctx, s.ID); err != nil {
		t.Fatal(err)
	}
	if row := e.row(t, s.ID, 1, 0); row.LastResult != requests.ResultNotFetched || !row.NextAt.Equal(at) || row.Failures != 1 {
		t.Errorf("pack row after the restart = %+v", row)
	}
	if row := e.row(t, s.ID, 1, 1); row.LastResult != "manual" {
		t.Errorf("episode row after the restart = %+v, want restarted", row)
	}
	for try := 2; try <= len(packFetchRetries); try++ {
		if _, retrying := e.sc.PackNotFetched(ctx, s.ID, 1, packNote); !retrying {
			t.Fatalf("try %d: not retrying", try)
		}
	}
	if _, retrying := e.sc.PackNotFetched(ctx, s.ID, 1, packNote); retrying {
		t.Error("retrying after the last try")
	}
}

// Not a pack the schedule wants (a movie, a season not over): nothing waits.
func TestPackNotFetchedNotWanted(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	s := e.show(t, 7, false, store.StateRequested, 1)
	e.tmdb.seasons[1] = season(3, day0(7)) // not out yet
	e.tick(t)
	if _, retrying := e.sc.PackNotFetched(ctx, s.ID, 1, packNote); retrying {
		t.Error("a season not over waits for a pack")
	}
}
