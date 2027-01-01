package requests

import (
	"strings"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/store"
)

// Two parts of a season at once, and the pack of a season on the air (message
// 552, 2).

// round is a search, the files of the .torrent sent, and a round of the monitor.
func (w *namedWorld) round(t *testing.T, metadata bool) {
	t.Helper()
	w.search(t)
	w.known(t, metadata)
	w.check(t)
}

func (w *namedWorld) all(t *testing.T, want string) {
	t.Helper()
	if got := episodeRanges(w.shown(t, 1)); got != want {
		t.Errorf("the library has %q, want %q", got, want)
	}
}

func TestTwoPartsOfASeasonTogether(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name  string
		offer func(t *testing.T, w *namedWorld)
		later func(t *testing.T, w *namedWorld) // once the first is on its way
		first string                            // the groups sent before anything is complete
		then  string                            // and after
		has   string
	}{
		{"nothing in common", func(t *testing.T, w *namedWorld) {
			w.season(t, ".Parte.1", "1080p", "A", 1, 3)
			w.season(t, ".Parte.2", "1080p", "B", 4, 6)
		}, nil, "A B", "A B", "1-6"},
		{"one in common: when the first is complete", func(t *testing.T, w *namedWorld) {
			w.season(t, ".Parte.1", "1080p", "A", 1, 3)
			w.season(t, ".Parte.2", "1080p", "B", 3, 6)
		}, nil, "A", "A B", "1-6"},
		{"a part that lacks one: it alone", func(t *testing.T, w *namedWorld) {
			w.season(t, ".Parte.1", "1080p", "A", 1, 3)
			w.season(t, ".Parte.2", "1080p", "B", 4, 5)
			w.season(t, "E06", "720p", "S", 6, 6)
		}, nil, "A B S", "A B S", "1-6"},
		{"a part beside one that says it is the season and has other episodes", func(t *testing.T, w *namedWorld) {
			w.season(t, ".Parte.1", "2160p", "A", 1, 3)
			w.season(t, "", "720p", "B", 4, 6)
		}, nil, "B A", "B A", "1-6"},
		{"one that says it is the season waits, whatever its files", func(t *testing.T, w *namedWorld) {
			w.season(t, ".Parte.1", "1080p", "A", 1, 3)
		}, func(t *testing.T, w *namedWorld) { w.season(t, "", "1080p", "B", 4, 6) }, "A", "A B", "1-6"},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := newNamedWorld(t, 6, 6)
			c.offer(t, w)
			w.round(t, false)
			if c.later != nil {
				c.later(t, w)
			}
			for range 3 {
				w.round(t, false)
			}
			if got := w.groups(t); got != c.first {
				t.Errorf("sent %q, want %q", got, c.first)
			}
			for range 3 {
				w.arrive(t)
				w.round(t, false)
			}
			w.arrive(t)
			if got := w.groups(t); got != c.then {
				t.Errorf("in the end sent %q, want %q", got, c.then)
			}
			w.all(t, c.has)
		})
	}
}

// The free space counts what the pack on its way has still to download.
func TestTheSecondPartNeedsItsSpace(t *testing.T) {
	t.Parallel()
	for free, want := range map[int64]string{25: "A", 26: "A B"} {
		w := newNamedWorld(t, 6, 6)
		w.season(t, ".Parte.1", "1080p", "A", 1, 3)
		w.season(t, ".Parte.2", "1080p", "B", 4, 6)
		w.svc.UpgradeMinFree, w.svc.FreeSpace = 20*gib, func(string) (int64, error) { return free * gib, nil }
		for range 3 {
			w.round(t, false)
		}
		if got := w.groups(t); got != want {
			t.Errorf("%d GiB free: sent %q, want %q", free, got, want)
		}
	}
}

func TestThePackOfASeasonOnTheAir(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name  string
		offer func(t *testing.T, w *namedWorld)
		sent  string
		has   string
		then  string // a week later, with the fourth on the site
	}{
		{"what came out", func(t *testing.T, w *namedWorld) { w.season(t, "", "1080p", "A", 1, 3) }, "A", "1-3", "A N"},
		{"a part", func(t *testing.T, w *namedWorld) { w.season(t, ".Parte.1", "1080p", "A", 1, 3) }, "A", "1-3", "A N"},
		{"the episodes alone first", func(t *testing.T, w *namedWorld) {
			w.season(t, "", "2160p", "A", 1, 3)
			w.season(t, "E01", "720p", "S", 1, 1)
		}, "S A", "1-3", "S A N"},
		{"over one chosen by hand", func(t *testing.T, w *namedWorld) {
			w.thereAs(t, 1, 1, "1080p", "H", MethodManual)
			w.season(t, "", "1080p", "A", 1, 3)
		}, "A", "1-3", "A N"},
		{"one still to come", func(t *testing.T, w *namedWorld) { w.season(t, "", "1080p", "A", 1, 4) }, "", "", "A"},
		{"names that do not say it", func(t *testing.T, w *namedWorld) {
			w.put(t, "Serie.Finta.S01.1080p.WEB-DL.x264.ITA-A", []namedFile{{"Serie.Finta.S01E01.mkv", []int{1}, 1}, {"Il finale.mkv", []int{2}, 1}}, false)
		}, "", "", "N"},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := newNamedWorld(t, 6, 3)
			c.offer(t, w)
			for range 3 {
				w.round(t, false)
				w.arrive(t)
			}
			if got := w.groups(t); got != c.sent {
				t.Errorf("sent %q, want %q", got, c.sent)
			}
			w.all(t, c.has)
			// The next one is searched when it comes out.
			w.now = w.now.AddDate(0, 0, 7)
			w.season(t, "E04", "1080p", "N", 4, 4)
			w.round(t, false)
			if got := w.groups(t); got != c.then {
				t.Errorf("a week later sent %q, want %q", got, c.then)
			}
			w.arrive(t)
			if len(c.has) > 0 {
				w.all(t, "1-4")
			}
		})
	}
}

// A part that blocks beside another one does not take the season with it: no
// pack takes its place, and its episodes are searched.
func TestABlockedPartBesideAnother(t *testing.T) {
	t.Parallel()
	w := newNamedWorld(t, 6, 6)
	w.season(t, ".Parte.1", "1080p", "A", 1, 3)
	w.season(t, ".Parte.2", "1080p", "B", 4, 6)
	for range 3 {
		w.round(t, false)
	}
	if got := w.groups(t); got != "A B" {
		t.Fatalf("sent %q", got)
	}
	w.season(t, "", "1080p", "P", 1, 6)
	for i := range w.qbt.Entries {
		if w.qbt.Entries[i].Hash == w.grabOf(t, "A").InfoHash {
			w.qbt.Entries[i].State, w.qbt.Entries[i].Availability = download.StateStalled, 0.2
		}
	}
	w.now = w.now.Add(7 * time.Hour)
	for range 5 {
		w.now = w.now.Add(25 * time.Hour)
		w.check(t)
		if _, err := w.svc.RefreshBlocked(ctx, w.req.ID, w.grabOf(t, "A").ID); err != nil {
			t.Log(err)
		}
	}
	for e := 1; e <= 3; e++ {
		w.season(t, []string{"", "E01", "E02", "E03"}[e], "720p", "S", e, e)
	}
	w.round(t, false)
	if a := w.grabOf(t, "A"); a.State != store.GrabHeld {
		t.Errorf("the blocked part is %s (%s), want held", a.State, a.Note)
	}
	if got := w.groups(t); got != "A B S S S" {
		t.Errorf("sent %q, want the episodes of the blocked part alone", got)
	}
}

func (w *namedWorld) grabOf(t *testing.T, group string) store.Grab {
	t.Helper()
	grabs, err := w.st.Grabs(ctx, w.req.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, g := range grabs {
		if strings.HasSuffix(g.Title, "-"+group) {
			return g
		}
	}
	t.Fatalf("no download of %s", group)
	return store.Grab{}
}
