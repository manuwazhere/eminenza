package requests

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/store"
)

// pausedOrQueued runs a test with a torrent being checked shown paused and
// shown queued: the engine checks its pieces in both, and its state is not
// settling.
func pausedOrQueued(t *testing.T, f func(t *testing.T, c func(e *monitorEnv) *checkingEngine)) {
	t.Run("paused", func(t *testing.T) {
		f(t, func(e *monitorEnv) *checkingEngine { return newCheckingEngine(e.svc.Torrents, true, e.grab.InfoHash) })
	})
	t.Run("queued", func(t *testing.T) {
		f(t, func(e *monitorEnv) *checkingEngine {
			c := newCheckingEngine(e.svc.Torrents, false, e.grab.InfoHash)
			c.queued = true
			return c
		})
	})
}

func countEvents(events, kind string) int {
	n := 0
	for _, k := range strings.Split(events, ",") {
		if k == kind {
			n++
		}
	}
	return n
}

// libraryEmpty fails if anything was imported in the folder of the movies.
func libraryEmpty(t *testing.T, dir string) {
	t.Helper()
	if es, err := os.ReadDir(dir); err == nil && len(es) != 0 {
		t.Errorf("imported while checked: %v", es)
	}
}

// A torrent at 100% being checked, paused or queued (the engine after a stop
// that was not clean, or «Ricontrolla»): whether it is complete is not known
// yet. The monitor neither imports it nor says «download completato», and it
// is a download in progress, looked at soon; at the end of the check it is
// imported, once.
func TestMonitorWaitsForTheCheckAt100(t *testing.T) {
	t.Parallel()
	pausedOrQueued(t, func(t *testing.T, checking func(e *monitorEnv) *checkingEngine) {
		e := newMonitorEnv(t)
		im, _ := withLibrary(t, e, map[string]int{"Rosa/rosa.1986.mkv": 100})
		c := checking(e)
		e.svc.Torrents = c
		rep := e.check(t)
		if g := rep.Checks[0].Grab; g.State != store.GrabDownloading {
			t.Errorf("grab while checked = %+v, want downloading", g)
		}
		if ev := e.events(t); countEvents(ev, EventCompleted) != 0 || countEvents(ev, EventImported) != 0 {
			t.Errorf("events while checked = %q, want neither completed nor imported", ev)
		}
		libraryEmpty(t, im.MoviesDir)
		if !Active(rep) {
			t.Error("a torrent being checked at 100% is not a download in progress")
		}

		c.done(e.grab.InfoHash)
		e.check(t)
		if g := e.grabs(t)[0]; g.State != store.GrabImported {
			t.Errorf("grab after the check = %+v, want imported", g)
		}
		if ev := e.events(t); countEvents(ev, EventCompleted) != 1 || countEvents(ev, EventImported) != 1 {
			t.Errorf("events after the check = %q, want completed and imported once", ev)
		}
	})
}

// A grab already complete and not imported yet («import da riprovare»)
// whose torrent enters a check, paused or queued: no import while it is
// checked, one import at the end of the check. How many times «download
// completato» is told is not fixed here: it is told again at the end of the
// check, with qBittorrent too (NOTES, «Da fare»: the second «download
// completato»).
func TestMonitorCompletedGrabEntersACheck(t *testing.T) {
	t.Parallel()
	pausedOrQueued(t, func(t *testing.T, checking func(e *monitorEnv) *checkingEngine) {
		e := newMonitorEnv(t)
		im, _ := withLibrary(t, e, map[string]int{"Rosa/rosa.1986.mkv": 100})
		g := e.grabs(t)[0]
		g.State, g.Note = store.GrabCompleted, "import da riprovare"
		if err := e.st.UpdateGrab(context.Background(), g); err != nil {
			t.Fatal(err)
		}
		c := checking(e)
		e.svc.Torrents = c
		rep := e.check(t)
		if g := rep.Checks[0].Grab; g.State != store.GrabDownloading {
			t.Errorf("grab while checked = %+v, want downloading", g)
		}
		if ev := e.events(t); countEvents(ev, EventImported) != 0 {
			t.Errorf("events while checked = %q, want no import", ev)
		}
		libraryEmpty(t, im.MoviesDir)

		c.done(e.grab.InfoHash)
		e.check(t)
		if g := e.grabs(t)[0]; g.State != store.GrabImported {
			t.Errorf("grab after the check = %+v, want imported", g)
		}
		e.check(t) // one more round: no import again
		if ev := e.events(t); countEvents(ev, EventImported) != 1 {
			t.Errorf("events after the check = %q, want one import", ev)
		}
	})
}
