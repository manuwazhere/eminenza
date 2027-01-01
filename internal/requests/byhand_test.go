package requests

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/store"
)

// A choice by hand counts for the episodes it has, and the others are searched
// (decided by the user, message 550, 3).

// wantItems wants the states of the items of the season: "0:partial 1:sent",
// the season as 0.
func (l *largerEnv) wantItems(t *testing.T, want string) {
	t.Helper()
	var got []string
	st := l.states(t)
	for _, e := range sortedKeysOf(st) {
		got = append(got, fmt.Sprintf("%d:%s", e, st[e]))
	}
	if strings.Join(got, " ") != want {
		t.Errorf("items = %s, want %s", strings.Join(got, " "), want)
	}
}

// link adopts by hand a torrent on its way as the pack of the season.
func (l *largerEnv) link(t *testing.T, name string) store.Grab {
	t.Helper()
	plan, err := l.adoptPlan(t, name, nil)
	if err != nil {
		t.Fatal(err)
	}
	res, err := l.svc.Adopt(ctx, plan)
	if err != nil {
		t.Fatal(err)
	}
	return res.Grab
}

// told counts the events that say the episodes a download does not have.
func (l *largerEnv) told(t *testing.T) int {
	t.Helper()
	ev, err := l.st.Events(ctx, l.req.ID)
	if err != nil {
		t.Fatal(err)
	}
	return len(slices.DeleteFunc(ev, func(e store.Event) bool { return e.Kind != EventNotGiven }))
}

// The three roads of the import: with nothing there, in place of all there is,
// and in place of some of it.
func TestAPackByHandCountsForItsFiles(t *testing.T) {
	t.Parallel()
	const title = "Serie.Finta.S01.1080p.WEB-DL.x264.ITA-HAND"
	for _, method := range []string{MethodManual, MethodAdopted} {
		t.Run("alone, "+method, func(t *testing.T) {
			t.Parallel()
			l := newLargerEnv(t, 4)
			g := l.grabOf(t, 0, 0, "1080p", method)
			l.done(t, g, "E01", "E02", "E04")
			l.check(t)
			if g = l.grabNow(t, g.ID); g.State != store.GrabPartial {
				t.Errorf("the pack = %s %q, want partial", g.State, g.Note)
			}
			l.wantItems(t, "0:partial 1:sent 2:sent 3:requested 4:sent")
		})
	}
	t.Run("whole", func(t *testing.T) {
		t.Parallel()
		l := newLargerEnv(t, 3)
		g := l.grabOf(t, 0, 0, "1080p", MethodManual)
		l.done(t, g, each(1, 3)...)
		l.check(t)
		if g = l.grabNow(t, g.ID); g.State != store.GrabImported {
			t.Errorf("the pack = %s %q, want imported", g.State, g.Note)
		}
		l.wantItems(t, "0:sent")
	})
	t.Run("in place of all there is", func(t *testing.T) {
		t.Parallel()
		l := newLargerEnv(t, 4)
		l.there(t, 1, 1, "720p", "torrent")
		g := l.link(t, title)
		l.done(t, g, "E01", "E02")
		l.check(t)
		if got, want := l.owners(t), fmt.Sprintf("01:%d 02:%[1]d", g.ID); got != want {
			t.Errorf("library = %s, want %s", got, want)
		}
		if g = l.grabNow(t, g.ID); g.State != store.GrabPartial {
			t.Errorf("the pack = %s %q, want partial", g.State, g.Note)
		}
		l.wantItems(t, "0:partial 1:sent 2:sent 3:requested 4:requested")
	})
	t.Run("in place of some of it", func(t *testing.T) {
		t.Parallel()
		l := newLargerEnv(t, 4)
		l.there(t, 1, 1, "720p", "torrent")
		o := l.there(t, 3, 3, "720p", "torrent")
		g := l.link(t, title)
		l.done(t, g, "E01", "E02")
		l.check(t)
		if got, want := l.owners(t), fmt.Sprintf("01:%d 02:%[1]d 03:%d", g.ID, o.ID); got != want {
			t.Errorf("library = %s, want %s", got, want)
		}
		l.wantItems(t, "0:partial 1:sent 2:sent 3:sent 4:requested")
		if n := l.told(t); n != 1 {
			t.Errorf("told %d times, want once", n)
		}
	})
	t.Run("a pack of several seasons", func(t *testing.T) {
		t.Parallel()
		l := newLargerEnv(t, 3)
		g := l.link(t, "Serie.Finta.S01-S02.1080p.WEB-DL.x264.ITA-HAND")
		l.done(t, g, "E01")
		l.check(t)
		if g = l.grabNow(t, g.ID); g.State != store.GrabPartial {
			t.Errorf("the pack = %s %q, want partial: its files count", g.State, g.Note)
		}
		l.wantItems(t, "0:partial 1:sent 2:requested 3:requested")
	})
}

// A pack chosen by hand while the season is on the air gives what is out, and
// what is not is searched when it airs: the season is no more sent, and no
// episode is put to search before its time. Of a show not followed, which owes
// nothing more, the request is over.
func TestAPackByHandOfASeasonOnTheAir(t *testing.T) {
	t.Parallel()
	for _, followed := range []bool{true, false} {
		t.Run(fmt.Sprintf("followed %v", followed), func(t *testing.T) {
			t.Parallel()
			l := newLargerEnv(t, 5)
			if err := l.st.SetFollowing(ctx, l.req.ID, followed, 1); err != nil {
				t.Fatal(err)
			}
			req, err := l.st.Request(ctx, l.req.ID)
			if err != nil {
				t.Fatal(err)
			}
			var eps []store.Episode
			for i := 1; i <= 5; i++ { // three out, two to come
				eps = append(eps, store.Episode{Season: 1, Episode: i, AirDate: req.CreatedAt.AddDate(0, 0, 7*(i-4)+1), Runtime: 50})
			}
			if err := l.st.ReplaceSeason(ctx, l.req.ID, 1, eps[0].AirDate, eps, l.now); err != nil {
				t.Fatal(err)
			}
			if err := l.st.SetMeta(ctx, l.req.ID, "Returning Series", eps[0].AirDate, req.CreatedAt); err != nil {
				t.Fatal(err)
			}
			l.now = req.CreatedAt
			g := l.grabOf(t, 0, 0, "1080p", MethodManual)
			l.done(t, g, "E01", "E02", "E03")
			l.check(t)
			if g = l.grabNow(t, g.ID); g.State != store.GrabPartial {
				t.Errorf("the pack = %s %q, want partial", g.State, g.Note)
			}
			l.wantItems(t, "0:partial 1:sent 2:sent 3:sent")
			if l.told(t) != 0 {
				t.Error("told that episodes not out yet are missing")
			}
			if req, err = l.st.Request(ctx, l.req.ID); err != nil {
				t.Fatal(err)
			}
			if done, err := Done(ctx, l.st, req); err != nil || done == followed {
				t.Errorf("Done = %v, %v; want %v", done, err, !followed)
			}
		})
	}
}

// What a pack chosen by hand has stays when a larger release gives the episode
// it lacks, which comes from a pack with its files apart.
func TestAPackByHandKeepsWhatItHas(t *testing.T) {
	t.Parallel()
	l := newLargerEnv(t, 3)
	hand := l.grabOf(t, 0, 0, "1080p", MethodManual)
	l.done(t, hand, "E01", "E02")
	l.check(t)
	g := l.grabOf(t, 0, 0, "2160p", "torrent")
	if err := l.st.DropUnsentEpisodes(ctx, l.req.ID, 1); err != nil { // as a send does
		t.Fatal(err)
	}
	l.done(t, g, each(1, 3)...)
	l.check(t)
	if got, want := l.owners(t), fmt.Sprintf("01:%d 02:%[1]d 03:%d", hand.ID, g.ID); got != want {
		t.Errorf("library = %s, want %s", got, want)
	}
	if st := l.states(t); slices.Contains([]store.State{st[1], st[2], st[3]}, store.StateRequested) {
		t.Errorf("items = %v, want nothing to search", st)
	}
}

// A release that lacks an episode, replaced by hand and chosen again before the
// other one is in the library, is back for the files it has, and what it lacks
// is searched as before.
func TestAReplacedPackChosenAgainCountsForItsFiles(t *testing.T) {
	t.Parallel()
	w := newWorld(t, 3, 3)
	p := w.offer(t, 0, 0, "1080p", "P", "E01", "E02")
	w.search(t)
	w.finish(t)
	choose := func(id string) {
		t.Helper()
		plan, err := w.svc.PlanChoose(ctx, ChooseRequest{RequestID: w.req.ID, Season: 1, ReleaseID: id, Replace: true})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.svc.Adopt(ctx, plan); err != nil {
			t.Fatal(err)
		}
	}
	q := w.offer(t, 0, 0, "1080p", "Q")
	if _, err := w.svc.ResearchItem(ctx, w.req.ID, 1, 0); err != nil {
		t.Fatal(err)
	}
	l := &largerEnv{w.swapEnv}
	l.wantItems(t, "0:partial 1:sent 2:sent 3:requested")
	choose(q.ID())
	l.wantItems(t, "0:sent 1:sent 2:sent")
	choose(p.ID())
	l.wantItems(t, "0:partial 1:sent 2:sent 3:requested")
	grabs, err := w.st.Grabs(ctx, w.req.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, g := range grabs {
		if want := map[string]store.GrabState{p.Title: store.GrabPartial, q.Title: store.GrabReplaced}[g.Title]; g.State != want {
			t.Errorf("%s = %s, want %s", g.Title, g.State, want)
		}
	}
}

// An episode replaced by hand by a pack still on its way, and chosen again: the
// other episodes of the pack, which goes, are searched.
func TestAnEpisodeChosenAgainInPlaceOfAPack(t *testing.T) {
	t.Parallel()
	w := newWorld(t, 3, 3)
	w.offer(t, 1, 1, "1080p", "A")
	w.search(t)
	w.finish(t)
	l := &largerEnv{w.swapEnv}
	pack := l.link(t, "Serie.Finta.S01.1080p.WEB-DL.x264.ITA-P")
	plan, err := w.svc.PlanChoose(ctx, ChooseRequest{RequestID: w.req.ID, Season: 1, Episode: 1, ReleaseID: w.site[0].ID(), Replace: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.svc.Adopt(ctx, plan); err != nil {
		t.Fatal(err)
	}
	if g := w.grabNow(t, pack.ID); g.State != store.GrabReplaced {
		t.Fatalf("the pack = %s %q", g.State, g.Note)
	}
	l.wantItems(t, "0:partial 1:sent 2:requested 3:requested")
}
