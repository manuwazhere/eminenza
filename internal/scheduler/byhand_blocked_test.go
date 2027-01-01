package scheduler

import (
	"testing"

	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/store"
)

// The search that keeps fresh the list of a blocked download of a title by hand
// is made once a day at most, whatever REFRESH_STALLED_HOURS is.
func TestBlockedByHandSearchedOnceADay(t *testing.T) {
	t.Parallel()
	e := blockedEnv(t)
	e.sc.RefreshStalled = 2 * hour
	r, _ := e.stalled(t, 1, store.GrabStalled)
	if err := e.st.SetByHand(ctx, r.ID, true); err != nil {
		t.Fatal(err)
	}
	fit := 3
	e.proc.refresh = func(c refreshCall) (requests.RefreshResult, error) {
		e.saveSearch(t, c.request, c.grab)
		return requests.RefreshResult{ByHand: true, ToChoose: fit}, nil
	}
	rep := e.tick(t)
	if len(rep.Blocked) != 1 || rep.Blocked[0].Action != "scelta a mano: il download resta, 3 release adatte da scegliere" {
		t.Errorf("blocked = %+v", rep.Blocked)
	}
	e.clock = e.clock.Add(23 * hour)
	e.tick(t)
	if len(e.proc.refreshes) != 1 {
		t.Errorf("searched again before a day: %d", len(e.proc.refreshes))
	}
	e.clock = e.clock.Add(2 * hour)
	fit = 1
	if rep = e.tick(t); len(rep.Blocked) != 1 || rep.Blocked[0].Action != "scelta a mano: il download resta, 1 release adatta da scegliere" {
		t.Errorf("one release: %+v", rep.Blocked)
	}
	if len(e.proc.refreshes) != 2 {
		t.Errorf("searches after a day = %d, want 2", len(e.proc.refreshes))
	}
}
