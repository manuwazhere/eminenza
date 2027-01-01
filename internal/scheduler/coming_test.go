package scheduler

import (
	"strings"
	"testing"
)

// The app is off while the downloader goes on: a magnet of a season on the air
// is complete at the first round that knows its files, and the fourth of them
// has not come out. It is left in the torrent, and the real one is sent when it
// comes out, after a restart too (finding 2.7).
func TestAnEpisodeStillToComeIsLeftOutAndSearchedWhenItAirs(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name           string
		first, last    int
		double         bool // the third and the fourth in one file
		before, after  string
		sent, sentThen string
		restart        bool
	}{
		{"three that came out and one that did not", 1, 4, false, "1A 2A 3A", "1A 2A 3A 4N", "A", "A N", false},
		{"with a restart before it airs", 1, 4, false, "1A 2A 3A", "1A 2A 3A 4N", "A", "A N", true},
		{"in one file with one that came out", 1, 4, true, "1A 2A", "1A 2A 4N", "A", "A N", true},
		{"nothing that came out", 4, 5, false, "", "4N", "A", "A N", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			w := newWorldSim(t, 6, 3, true)
			files := namedSim(c.first, c.last)
			if c.double {
				files = append(files[:2], fileSim{"Serie.Finta.S01E03E04.mkv", []int{3, 4}, 2})
			}
			w.offer("Serie.Finta.S01.Parte.1.1080p.WEB-DL.x264.ITA-A", files).magnet = true
			w.pass(1)
			w.cl.complete(w.cl.ts[0])
			w.start() // the app is on again
			w.pass(2)
			if got := w.library(); got != c.before {
				t.Fatalf("3 episodes out: the library has %q, want %q; A is %s %q%s", got, c.before, w.grab("A").State, w.grab("A").Note, w.dump())
			}
			if got := w.groups(); got != c.sent {
				t.Errorf("sent %q, want %q", got, c.sent)
			}
			if c.restart {
				w.start()
			}
			w.hours(30)
			w.arrive()
			if got := w.library(); got != c.before {
				t.Errorf("a day later the library has %q, want %q", got, c.before)
			}
			w.site[0].gone = true
			w.clock = w.clock.AddDate(0, 0, 7)
			w.offer("Serie.Finta.S01E04.1080p.WEB-DL.x264.ITA-N", namedSim(4, 4))
			w.hours(3)
			w.arrive()
			if got := w.library(); got != c.after || !strings.HasSuffix(w.groups(), "N") {
				t.Errorf("a week later the library has %q, want %q; sent %q%s", got, c.after, w.groups(), w.dump())
			}
		})
	}
}
