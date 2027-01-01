package requests

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/store"
)

// firstRead is a downloader whose first reading of the files of a torrent
// fails (err), or comes a moment before its metadata (err nil).
type firstRead struct {
	Torrents
	left int
	err  error
}

func (f *firstRead) Files(ctx context.Context, hash string) ([]download.File, error) {
	fs, err := f.Torrents.Files(ctx, hash)
	if err == nil && len(fs) > 0 && f.left > 0 {
		f.left--
		return nil, f.err
	}
	return fs, err
}

// The first reading of the files of a magnet fails, or finds none a moment
// before the metadata: it is judged at the next round, as the log says.
func TestMagnetNotJudgedAfterAnError(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name  string
		n, on int // episodes, aired
		offer func(t *testing.T, w *namedWorld)
		want  string
	}{
		{"names that say nothing, and another pack", 6, 6, func(t *testing.T, w *namedWorld) {
			w.unread(t, "U", 6, true)
			w.season(t, "", "720p", "P", 1, 6)
		}, "U P"},
		{"a season on the air, a part with one still to come", 6, 3, func(t *testing.T, w *namedWorld) {
			w.asMagnet(w.season(t, ".Parte.1", "1080p", "U", 1, 4))
		}, "U"},
	} {
		for _, r := range []struct {
			name string
			left int
			err  error
		}{{"read well", 0, nil}, {"an error", 1, errors.New("the downloader does not answer")}, {"the metadata come between the two readings of a round", 1, nil}} {
			t.Run(c.name+"/"+r.name, func(t *testing.T) {
				w := newNamedWorld(t, c.n, c.on)
				c.offer(t, w)
				w.search(t)
				w.known(t, true)
				w.svc.Torrents = &firstRead{w.svc.Torrents, r.left, r.err}
				for range 4 {
					w.check(t)
					w.search(t)
					w.known(t, true)
				}
				w.check(t)
				u := w.grabOf(t, "U")
				if n := w.magnetLeft(t, u.InfoHash); n == 0 {
					t.Errorf("never judged: U is %s, gives %v; sent %q, want %q; items %v", u.State, u.Gives, w.groups(t), c.want, w.states(t))
				}
				w.arrive(t)
				w.arrive(t)
				if in := w.shown(t, 1); u.State == store.GrabDownloading && len(in) > 0 {
					t.Errorf("in the library %v, with %d aired; items %v", in, c.on, w.states(t))
				}
			})
		}
	}
}

// stall makes the torrent of a group blocked: no data since longer than
// STALL_HOURS.
func (w *namedWorld) stall(t *testing.T, group string) {
	t.Helper()
	h := w.grabOf(t, group).InfoHash
	for i := range w.qbt.Entries {
		if w.qbt.Entries[i].Hash == h {
			w.qbt.Entries[i].State, w.qbt.Entries[i].Availability = download.StateStalled, 0.2
		}
	}
	w.check(t)
	w.now = w.now.Add(7 * time.Hour)
	w.check(t)
	if g := w.grabOf(t, group); g.State != store.GrabStalled {
		t.Fatalf("setup: %s is %s (%s)", group, g.State, g.Note)
	}
}

// The pack of a season on the air blocks: the one that takes its place has none
// of the episodes still to come either.
func TestTheAlternativeOfAPackOfASeasonOnTheAir(t *testing.T) {
	t.Parallel()
	for _, magnet := range []bool{false, true} {
		t.Run(map[bool]string{false: "a .torrent", true: "a magnet"}[magnet], func(t *testing.T) {
			w := newNamedWorld(t, 6, 3)
			w.season(t, "", "1080p", "A", 1, 3)
			w.round(t, true)
			if got := w.groups(t); got != "A" {
				t.Fatalf("setup: sent %q", got)
			}
			// On the site there is only one that says it has an episode still to come:
			// for the search of an episode it is not taken (TestThePackOfASeasonOnTheAir).
			b := w.season(t, "", "1080p", "B", 1, 4)
			if magnet {
				w.asMagnet(b)
			}
			w.stall(t, "A")
			w.now = w.now.Add(25 * time.Hour)
			if _, err := w.svc.RefreshBlocked(ctx, w.req.ID, w.grabOf(t, "A").ID); err != nil {
				t.Fatal(err)
			}
			w.known(t, true)
			w.check(t)
			w.check(t)
			if got := w.groups(t); got != "A" && w.grabOf(t, "B").State != store.GrabReplaced {
				t.Errorf("sent %q: B is %s, gives %v, with 3 aired; A is %s (%s)", got, w.grabOf(t, "B").State, w.grabOf(t, "B").Gives, w.grabOf(t, "A").State, w.grabOf(t, "A").Note)
			}
			w.arrive(t)
			w.arrive(t)
			if in := episodeRanges(w.shown(t, 1)); in == "1-4" {
				t.Errorf("in the library %s, and the fourth is not out: items %v", in, w.states(t))
			}
			// The fourth comes out: it is searched.
			w.now = w.now.AddDate(0, 0, 7)
			w.season(t, "E04", "1080p", "N", 4, 4)
			w.search(t)
			t.Logf("a week later sent %q; items %v; library %s", w.groups(t), w.states(t), w.holds(t))
		})
	}
}
