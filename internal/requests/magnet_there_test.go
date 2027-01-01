package requests

import (
	"slices"
	"testing"

	"github.com/manuwazhere/eminenza/internal/store"
)

// A magnet left whose torrent cannot be taken away yet (an error of the client;
// with the engine the check of its pieces when it starts), and a restart: found
// again it is judged again, as one sent anew (571, 2.5; message 624, 2).
func TestAMagnetLeftStillThereAfterARestart(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name      string
		n, on     int
		stays     bool // its torrent is still there at the search after the restart
		offer     func(t *testing.T, w *namedWorld)
		wantAfter string
	}{
		{"names that say nothing, its torrent gone", 6, 6, false, func(t *testing.T, w *namedWorld) { w.unread(t, "U", 6, true) }, "P"},
		{"names that say nothing, its torrent there", 6, 6, true, func(t *testing.T, w *namedWorld) { w.unread(t, "U", 6, true) }, "last"},
		{"on the air, its torrent gone", 6, 3, false, func(t *testing.T, w *namedWorld) { w.asMagnet(w.season(t, ".Parte.1", "1080p", "U", 1, 4)) }, ""},
		{"on the air, its torrent there", 6, 3, true, func(t *testing.T, w *namedWorld) { w.asMagnet(w.season(t, ".Parte.1", "1080p", "U", 1, 4)) }, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := newNamedWorld(t, c.n, c.on)
			c.offer(t, w)
			w.round(t, true)
			u := w.grabOf(t, "U")
			if n := w.magnetLeft(t, u.InfoHash); n != 1 || u.State != store.GrabReplaced {
				t.Fatalf("setup: left %d times, %s", n, u.State)
			}
			w.restarted()
			if c.stays {
				w.qbt.DeleteErr = errClient
			}
			w.check(t) // the first round of the monitor, before the searches
			w.search(t)
			w.qbt.DeleteErr = nil
			if c.wantAfter == "last" { // nothing else on the site: known for what it is, and taken as with no restart (554)
				events, _ := w.st.Events(ctx, w.req.ID)
				if !slices.ContainsFunc(events, func(e store.Event) bool { return e.GrabID == u.ID && e.Kind == EventLastChoice }) {
					t.Errorf("U is %s (%s), and not as the last choice", w.grabOf(t, "U").State, w.grabOf(t, "U").Method)
				}
				return
			}
			if c.wantAfter != "" {
				w.season(t, "", "720p", "P", 1, 6)
			}
			for range 4 {
				w.known(t, true)
				w.check(t)
				w.search(t)
			}
			u = w.grabOf(t, "U")
			if u.State != store.GrabReplaced {
				t.Errorf("after the restart U is %s (%s), left %d times, gives %v; sent %q; items %v", u.State, u.Method, w.magnetLeft(t, u.InfoHash), u.Gives, w.groups(t), w.states(t))
			}
			w.arrive(t)
			w.arrive(t)
			if in := w.shown(t, 1); c.on < 4 && len(in) > 3 {
				t.Errorf("in the library %v with %d aired", in, c.on)
			}
		})
	}
}
