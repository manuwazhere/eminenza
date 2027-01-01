package requests

import (
	"testing"

	"github.com/manuwazhere/eminenza/internal/tmdb"
)

// madeAgain deletes the request with everything and makes it again, as a person
// does when it went wrong; the episodes are saved as the scheduler does
// (Refresh).
func (w *namedWorld) madeAgain(t *testing.T) {
	t.Helper()
	eps, err := w.st.Episodes(ctx, w.req.ID)
	if err != nil {
		t.Fatal(err)
	}
	d := &Deleter{Store: w.st, Torrents: w.svc.Torrents, SavePath: w.downloads(), MoviesDir: w.im.MoviesDir, TVDir: w.im.TVDir, Now: w.svc.Now}
	plan, err := d.Plan(ctx, w.req.ID, DeleteAll)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.Execute(ctx, plan); err != nil {
		t.Fatal(err)
	}
	req, created, err := w.svc.Create(ctx, tmdb.KindShow, 8, []int{1}, Follow())
	if err != nil || !created {
		t.Fatalf("made again: %v, %v", created, err)
	}
	for i := range eps {
		eps[i].RequestID = req.ID
	}
	if err := w.st.ReplaceSeason(ctx, req.ID, 1, eps[0].AirDate, eps, w.now); err != nil {
		t.Fatal(err)
	}
	w.req = req
}

// Finding 2.3 of review 571: a download takes the id of one deleted, whose files said nothing sure: its own
// files are looked at all the same.
func TestTheMarkOfADeletedDownloadIsNotOfTheNext(t *testing.T) {
	t.Parallel()
	for _, again := range []bool{false, true} {
		for _, magnet := range []bool{true, false} {
			name := map[bool]string{true: "a request made again", false: "a request made once"}[again] + map[bool]string{true: ", a magnet with names that say nothing", false: ", a pack that lacks one"}[magnet]
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				w := newNamedWorld(t, 6, 6)
				var was int64
				if again {
					w.put(t, "Serie.Finta.S01.1080p.WEB-DL.x264.ITA-OLD", []namedFile{{"Serie.Finta.S01E01.mkv", []int{1}, 1}, {"Serie Finta - Il finale.mkv", []int{6}, 1}}, false)
					w.round(t, true)
					was = w.grabOf(t, "OLD").ID
					w.madeAgain(t)
					w.site = nil
				}
				if magnet {
					w.unread(t, "NEW", 6, true)
				} else {
					w.season(t, "", "1080p", "NEW", 1, 5)
				}
				w.season(t, "E06", "720p", "S", 6, 6)
				w.season(t, "", "720p", "P", 1, 6)
				for range 3 {
					w.round(t, true)
				}
				g := w.grabOf(t, "NEW")
				if again && g.ID != was {
					t.Fatalf("setup: the id is %d, was %d", g.ID, was)
				}
				want := map[bool]string{true: "NEW P", false: "NEW S"}[magnet]
				if got := w.groups(t); got != want {
					t.Errorf("sent %q, want %q; NEW (id %d) is %s, gives %v, left %d times; items %v", got, want, g.ID, g.State, g.Gives, w.magnetLeft(t, g.InfoHash), w.states(t))
				}
			})
		}
	}
}
