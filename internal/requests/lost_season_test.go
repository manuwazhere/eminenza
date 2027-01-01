package requests

import (
	"bytes"
	"fmt"
	"log/slog"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/store"
)

// The safety net looks at a season episode by episode, in a completed request
// too (message 628): what nobody holds is searched again at the second round,
// and never what is not owed, not known, or being worked on.
func TestTheNetLooksAtEveryEpisodeOfASeason(t *testing.T) {
	t.Parallel()
	item := func(t *testing.T, w *namedWorld, episode int, state store.State) {
		t.Helper()
		if err := w.st.SetItem(ctx, w.req.ID, 1, episode, state, ""); err != nil {
			t.Fatal(err)
		}
	}
	complete := func(t *testing.T, w *namedWorld) {
		t.Helper()
		if err := w.st.SetCompleted(ctx, w.req.ID, w.now); err != nil {
			t.Fatal(err)
		}
	}
	// pack is a season in the library, with a file per name.
	pack := func(t *testing.T, w *namedWorld, state store.GrabState, note string, names ...string) store.Grab {
		t.Helper()
		g := w.grab(t, 1, 0, "Serie.Finta.S01.1080p.WEB-DL.x264.ITA-P", store.GrabDownloading)
		g.State, g.Note = state, note
		if err := w.st.UpdateGrab(ctx, g); err != nil {
			t.Fatal(err)
		}
		for _, name := range names {
			if err := w.st.AddImport(ctx, store.Import{RequestID: w.req.ID, GrabID: g.ID, Season: 1, Source: "/downloads/" + name, Dest: filepath.Join(w.root, "series", name), Method: "hardlink"}); err != nil {
				t.Fatal(err)
			}
		}
		item(t, w, 0, store.StateSent)
		return g
	}
	for _, c := range []struct {
		name  string
		aired int // of 4
		prep  func(t *testing.T, w *namedWorld)
		want  []int
	}{
		{"one in the library hides none of the others", 4, func(t *testing.T, w *namedWorld) {
			w.thereAs(t, 1, 1, "1080p", "A", "torrent")
			item(t, w, 0, store.StateSent)
		}, []int{2, 3, 4}},
		{"a completed request, the season sent", 4, func(t *testing.T, w *namedWorld) {
			item(t, w, 0, store.StateSent)
			complete(t, w)
		}, []int{1, 2, 3, 4}},
		{"a completed request, the season in part", 3, func(t *testing.T, w *namedWorld) { // the seed 277
			w.thereAs(t, 1, 2, "1080p", "A", "torrent")
			item(t, w, 0, store.StatePartial)
			item(t, w, 3, store.StateSent)
			complete(t, w)
		}, []int{3}},
		{"one still to come", 3, func(t *testing.T, w *namedWorld) {
			w.thereAs(t, 1, 3, "1080p", "A", "torrent")
			item(t, w, 0, store.StateSent)
			item(t, w, 4, store.StateSent)
			complete(t, w)
		}, nil},
		{"one the request does not want", 4, func(t *testing.T, w *namedWorld) {
			eps, err := w.st.Episodes(ctx, w.req.ID)
			if err != nil {
				t.Fatal(err)
			}
			if err := w.st.DeleteSeason(ctx, w.req.ID, 1); err != nil {
				t.Fatal(err)
			}
			if err := w.st.ReplaceSeason(ctx, w.req.ID, 1, eps[0].AirDate, eps, w.now); err != nil {
				t.Fatal(err)
			}
			w.grab(t, 1, 1, "Serie.Finta.S01E01.1080p.WEB-DL.x264.ITA-A", store.GrabDownloading)
			item(t, w, 1, store.StateSent)
		}, nil},
		{"a pack imported as it is", 4, func(t *testing.T, w *namedWorld) {
			pack(t, w, store.GrabImported, AsIsNotePrefix+"1 file importato", "Serie Finta - S01E01.mkv")
			complete(t, w)
		}, nil},
		{"files that do not say their episodes", 4, func(t *testing.T, w *namedWorld) {
			pack(t, w, store.GrabPartial, "2 file importati", "Serie Finta - S01E01.mkv", "il finale.mkv")
		}, nil},
		{"a replacement not over", 4, func(t *testing.T, w *namedWorld) {
			g := pack(t, w, store.GrabReplaced, "sostituito")
			if err := w.st.SetRemovePending(ctx, g.ID, true); err != nil {
				t.Fatal(err)
			}
		}, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			w := newNamedWorld(t, 4, c.aired)
			var log bytes.Buffer
			w.svc.Log = slog.New(slog.NewTextHandler(&log, nil))
			c.prep(t, w)
			before, _ := w.st.Request(ctx, w.req.ID)
			items := w.itemsNow(t)
			net := func() {
				t.Helper()
				if err := w.svc.reopenLost(ctx); err != nil {
					t.Fatal(err)
				}
			}
			same := func(when string) {
				t.Helper()
				if got := w.itemsNow(t); fmt.Sprint(got) != fmt.Sprint(items) {
					t.Fatalf("%s: items %v, were %v\n%s", when, got, items, &log)
				}
			}
			w.svc.lost = nil
			net()
			same("after one round")
			if c.want != nil {
				unlock, ok := w.st.RequestLocks().TryLock(w.req.ID)
				if !ok {
					t.Fatal("setup: busy")
				}
				net()
				unlock()
				same("while the request is busy")
			}
			net()
			if c.want == nil {
				net()
				same("after three rounds")
				if after, _ := w.st.Request(ctx, w.req.ID); !after.CompletedAt.Equal(before.CompletedAt) || w.netCaught(t) != "" {
					t.Errorf("completed at %v, was %v; net %q", after.CompletedAt, before.CompletedAt, w.netCaught(t))
				}
				return
			}
			var searched []int
			for e, st := range w.states(t) {
				if e > 0 && st == store.StateRequested {
					searched = append(searched, e)
				}
			}
			if slices.Sort(searched); !slices.Equal(searched, c.want) || w.states(t)[0] != store.StatePartial {
				t.Errorf("to search %v, want %v; items %v", searched, c.want, w.itemsNow(t))
			}
			if n := strings.Count(log.String(), "item sent without a download"); n != len(c.want) || w.netCaught(t) == "" {
				t.Errorf("%d warnings, want %d; event %q", n, len(c.want), w.netCaught(t))
			}
			if r, _ := w.st.Request(ctx, w.req.ID); !r.CompletedAt.IsZero() {
				t.Error("the request is completed still")
			}
			items = w.itemsNow(t)
			net()
			net()
			same("once searched again")
		})
	}
}

// Something written on the season between two rounds is a season seen for the
// first time.
func TestTheNetWaitsForTwoEqualRounds(t *testing.T) {
	t.Parallel()
	w := newNamedWorld(t, 3, 3)
	w.st.SetClock(func() time.Time { return w.now })
	for range 3 {
		if err := w.st.SetItem(ctx, w.req.ID, 1, 0, store.StateSent, ""); err != nil {
			t.Fatal(err)
		}
		if err := w.svc.reopenLost(ctx); err != nil {
			t.Fatal(err)
		}
		if st := w.states(t); st[0] != store.StateSent {
			t.Fatalf("items %v", st)
		}
		w.now = w.now.Add(2 * time.Second)
	}
}

// A season that a person took away is nobody's to search.
func TestTheNetLeavesASeasonTakenAway(t *testing.T) {
	t.Parallel()
	w := newNamedWorld(t, 3, 3)
	w.thereAs(t, 1, 1, "1080p", "A", "torrent")
	for _, season := range []int{1, 2} {
		if err := w.st.SetItem(ctx, w.req.ID, season, 0, store.StateSent, ""); err != nil {
			t.Fatal(err)
		}
	}
	d := &Deleter{Store: w.st, Torrents: w.svc.Torrents, SavePath: w.downloads(), MoviesDir: w.im.MoviesDir, TVDir: w.im.TVDir, Log: w.svc.Log}
	plan, err := d.PlanSeason(ctx, w.req.ID, 1, DeleteAll)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.Execute(ctx, plan); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		if err := w.svc.reopenLost(ctx); err != nil {
			t.Fatal(err)
		}
	}
	items, _ := w.st.Items(ctx, w.req.ID)
	if slices.ContainsFunc(items, func(it store.Item) bool { return it.Season == 1 }) {
		t.Errorf("items %+v", items)
	}
}
