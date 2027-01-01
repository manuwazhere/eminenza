package requests_test

import (
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/store"
)

// A title marked 2160p, in the library in 1080p. The program sends a 2160p in its
// place and a person cancels it: no other one is sent by itself, for the person
// said no. (What the program undoes, or a stall, is another matter: the search
// goes on, retry_undone_test.go.)
func TestACancelledReplacementIsNotSearchedAgain(t *testing.T) {
	t.Parallel()
	r := inLibrary(t, "1080p", 2, true)
	r.Silent(false)
	r.Finds(t, 1, "2160p", "ONE", 20, false)
	r.Finds(t, 1, "2160p", "TWO", 25, false)
	cancelled := 0
	for range 24 * 4 {
		r.Forward(time.Hour)
		tick(t, r)
		for _, g := range must(r.Store().GrabsOfMethod(t.Context(), requests.MethodUpgrade)) {
			if g.State != store.GrabDownloading {
				continue
			}
			plan, err := r.Svc().PlanCancel(t.Context(), g.RequestID, g.ID)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := r.Svc().CancelReplacement(t.Context(), g.RequestID, g.ID, plan); err != nil {
				t.Fatal(err)
			}
			cancelled++
		}
	}
	if cancelled != 1 {
		t.Errorf("%d replacements were sent and cancelled in four days, want 1 (sent %q)", cancelled, r.Sent(t))
	}
	is(t, r, "at the end", "1A 2A 3A")
}
