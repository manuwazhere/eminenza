package scheduler

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

// days are rounds of the scheduler and of the monitor, with what is sent arriving.
func (w *worldSim) days(n int) {
	for range n {
		w.meta()
		w.pass(3)
		w.arrive()
		w.pass(1)
		w.clock = w.clock.Add(24 * time.Hour)
	}
}

// single puts on the site the episodes eps, each alone.
func (w *worldSim) single(quality string, eps ...int) {
	for _, e := range eps {
		w.offer(fmt.Sprintf("Serie.Finta.S01E%02d.%s.WEB-DL.x264.ITA-S%d", e, quality, e), namedSim(e, e))
	}
}

// The process is stopped (a deploy) while it sends the pack of a season on the
// air, and the pack is complete when it starts again: the episodes that come out
// after are searched.
func TestStoppedWhileThePackOfASeasonOnTheAirIsSent(t *testing.T) {
	for at, calls := 0, 1; at <= calls; at++ {
		t.Run(fmt.Sprintf("stopped at the call %d", at), func(t *testing.T) {
			w := newWorldSim(t, 6, 3, true)
			w.offer("Serie.Finta.S01.1080p.WEB-DL.x264.ITA-P", namedSim(1, 3))
			w.clock = w.clock.Add(5 * 60 * 1e9)
			w.check()
			calls = max(calls, w.goesWrong("stop", at, func() { w.tick() }))
			what := w.last
			w.arrive() // the client went on
			w.pass(3)
			between := w.states()
			w.clock = w.clock.AddDate(0, 0, 7)
			w.single("1080p", 4)
			w.days(6)
			if got := w.library(); got != "1P 2P 3P 4S4" {
				t.Errorf("stopped at %q: the library has %q, sent %q; before the fourth the items were %v%s", what, got, w.groups(), between, w.dump())
			}
		})
	}
}

// One of two parts of a season is gone from the downloader, and is given up after
// three searches, when the other is in the library: its episodes are searched.
func TestAPartGoneBesideOneInTheLibrary(t *testing.T) {
	w := newWorldSim(t, 6, 6, true)
	b := w.offer("Serie.Finta.S01.Parte.2.1080p.WEB-DL.x264.ITA-B", namedSim(4, 6))
	w.pass(2)
	w.offer("Serie.Finta.S01.Parte.1.1080p.WEB-DL.x264.ITA-A", namedSim(1, 3))
	w.cl.ts = nil // B is taken away in the client
	w.hours(7)
	if w.groups() != "B A" {
		t.Fatalf("setup: sent %q%s", w.groups(), w.dump())
	}
	w.arrive()
	b.gone = true
	w.days(6) // three searches, one a day
	w.single("1080p", 4, 5, 6)
	w.days(20)
	if got := w.library(); !strings.HasSuffix(got, "4S4 5S5 6S6") {
		t.Errorf("after 20 days with the three on the site: library %q, sent %q%s", got, w.groups(), w.dump())
	}
}
