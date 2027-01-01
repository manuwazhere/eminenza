package requests

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/download/downloadtest"
	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/store"
)

// The findings of the review of message 540, each with the sequence that
// proved it.

// A held pack below 1080p does not take the place of the better episodes of a
// larger release that gave only some of its own (partial).
func TestAWorseHeldPackLeavesTheEpisodesOfAPartialOne(t *testing.T) {
	t.Parallel()
	l := newLargerEnv(t, 5)
	pack := l.grabOf(t, 0, 0, "720p", "torrent")
	pack.State, pack.Note = store.GrabHeld, heldNote
	if err := l.st.UpdateGrab(ctx, pack); err != nil {
		t.Fatal(err)
	}
	if err := l.st.SetItem(ctx, l.req.ID, 1, 0, store.StateChosen, heldItemNote); err != nil {
		t.Fatal(err)
	}
	hand := l.there(t, 2, 2, "1080p", MethodManual)
	big := l.grabOf(t, 1, 4, "1080p", "torrent")
	l.done(t, big, each(1, 4)...)
	l.check(t)
	if got := l.grabNow(t, big.ID).State; got != store.GrabPartial {
		t.Fatalf("setup: the larger one = %s", got)
	}
	l.done(t, pack, each(1, 5)...)
	for range 3 {
		l.check(t)
	}
	want := fmt.Sprintf("01:%d 02:%d 03:%[1]d 04:%[1]d 05:%[3]d", big.ID, hand.ID, pack.ID)
	if got := l.owners(t); got != want {
		t.Errorf("library = %s, want %s", got, want)
	}
}

// An episode whose own download is gone, or failed to be imported, is not there:
// the larger release that has it gives it, though it is of a lower quality.
func TestALargerReleaseGivesAnEpisodeThatIsNotThere(t *testing.T) {
	t.Parallel()
	for _, how := range []string{"missing", "import failed"} {
		t.Run(how, func(t *testing.T) {
			l := newLargerEnv(t, 4)
			o := l.grabOf(t, 2, 2, "2160p", "torrent")
			g := l.grabOf(t, 1, 4, "720p", "torrent")
			want := store.GrabMissing
			if how == "missing" {
				l.drop(o.InfoHash)
			} else {
				want = store.GrabImportFailed
				l.complete(t, o.InfoHash, map[string]string{o.Title + "/a.S01E02.mkv": "x", o.Title + "/b.S01E02.mkv": "y"})
			}
			l.check(t)
			if got := l.grabNow(t, o.ID).State; got != want {
				t.Fatalf("setup: the episode = %s", got)
			}
			l.done(t, g, each(1, 4)...)
			for range 3 {
				l.check(t)
			}
			if got, want := l.owners(t), fmt.Sprintf("01:%d 02:%[1]d 03:%[1]d 04:%[1]d", g.ID); got != want {
				t.Errorf("library = %s, want %s", got, want)
			}
		})
	}
}

// drop takes a torrent away from the client.
func (l *largerEnv) drop(hash string) {
	l.qbt.Entries = slices.DeleteFunc(l.qbt.Entries, func(t downloadtest.Entry) bool { return t.Hash == hash })
}

// A held pack that lacks an episode still on its way holds only its own: when
// that download blocks, another release of it is taken.
func TestAHeldPackDoesNotHoldTheEpisodeItLacks(t *testing.T) {
	t.Parallel()
	h := newHeldEnv(t, "it")
	h.imported(t, 1, ep720(1), "torrent")
	h.imported(t, 2, ep720(2), "torrent")
	e3 := h.downloading(t, 3, ep720(3), store.GrabDownloading)
	if err := h.st.SetItem(ctx, h.req.ID, 1, 3, store.StateSent, ""); err != nil {
		t.Fatal(err)
	}
	h.complete(t, fmt.Sprintf(heldPackName, 1), fmt.Sprintf(heldPackName, 2))
	h.check(t)
	h.check(t)
	alt := rel("Serie.Finta.S01E03.1080p.WEB-DL.x264.ITA-ALT", 1<<30, 10)
	if err := h.st.ReplaceFound(ctx, h.req.ID, 1, 3, []store.FoundRelease{{ReleaseID: alt.ID(), Status: store.FoundAccepted, Title: alt.Title, InfoHash: alt.InfoHash,
		DownloadURL: alt.DownloadURL, Size: alt.Size, Score: 100}}); err != nil {
		t.Fatal(err)
	}
	for i := range h.qbt.Entries {
		if h.qbt.Entries[i].Hash == e3.InfoHash {
			h.qbt.Entries[i].State = download.StateStalled
		}
	}
	h.now = h.now.Add(time.Minute)
	h.check(t)
	h.now = h.now.Add(7 * time.Hour)
	h.check(t)
	if g := h.grabNow(t, e3.ID); g.State != store.GrabReplaced || len(h.qbt.added) != 1 {
		t.Errorf("episode 3 = %s %q, %d sent; want the other release in its place", g.State, g.Note, len(h.qbt.added))
	}
}

// On a request completed (everything sent), the episodes of a larger download
// that goes without giving them are searched again: one that turns out not to
// have them, and one replaced by hand by a single episode.
func TestACompletedRequestDoesNotForgetEpisodes(t *testing.T) {
	t.Parallel()
	for _, how := range []string{"useless", "by hand"} {
		t.Run(how, func(t *testing.T) {
			l := newLargerEnv(t, 7)
			if err := l.st.SetMeta(ctx, l.req.ID, "Ended", time.Time{}, l.now); err != nil {
				t.Fatal(err)
			}
			a, b := l.grabOf(t, 1, 4, "720p", "torrent"), l.grabOf(t, 4, 7, "720p", "torrent")
			if err := l.st.SetItem(ctx, l.req.ID, 1, 0, store.StateSent, ""); err != nil {
				t.Fatal(err)
			}
			r, _ := l.st.Request(ctx, l.req.ID)
			if done, err := SettleCompleted(ctx, l.st, nil, r, l.now); err != nil || !done {
				t.Fatalf("setup: completed %v, %v", done, err)
			}
			lost := []int{1, 2, 3}
			if how == "useless" {
				l.done(t, b, each(4, 7)...)
				l.check(t)
				l.done(t, a, "E04")
			} else {
				lost = []int{1, 3}
				plan, err := l.adoptPlan(t, "Serie.Finta.S01E02.1080p.WEB-DL.x264.ITA-HAND", nil)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := l.svc.Adopt(ctx, plan); err != nil {
					t.Fatal(err)
				}
			}
			for range 3 {
				l.check(t)
			}
			for _, e := range lost {
				if st := l.states(t)[e]; st != store.StateRequested {
					t.Errorf("episode %d = %s, want it searched again", e, st)
				}
			}
			if r, _ := l.st.Request(ctx, l.req.ID); !r.CompletedAt.IsZero() {
				t.Error("the request is still completed")
			}
		})
	}
}

// A choice by hand over a download that gave some episodes only (partial): one
// that does not hold them all is refused by the plan, as over any download of
// more episodes; one that does shows its files, waits, and takes its place;
// one that does not come gives it back as it was, partial.
func TestAChoiceByHandOverAPartialDownload(t *testing.T) {
	t.Parallel()
	start := func(t *testing.T) (l *largerEnv, hand, big store.Grab) {
		l = newLargerEnv(t, 5)
		hand = l.there(t, 2, 2, "720p", MethodManual)
		big = l.grabOf(t, 1, 4, "1080p", "torrent")
		l.done(t, big, each(1, 4)...)
		l.check(t)
		if got := l.grabNow(t, big.ID).State; got != store.GrabPartial {
			t.Fatalf("setup: the larger one = %s", got)
		}
		return l, hand, big
	}
	t.Run("one episode", func(t *testing.T) {
		l, _, big := start(t)
		if _, err := l.adoptPlan(t, "Serie.Finta.S01E01.2160p.WEB-DL.x264.ITA-HAND", nil); !errors.Is(err, ErrAdoptImported) {
			t.Errorf("plan = %v, want refused: episodes 3 and 4 would be lost", err)
		}
		if got := l.grabNow(t, big.ID); got.State != store.GrabPartial || !l.has(big.InfoHash) {
			t.Errorf("the larger one = %s", got.State)
		}
	})
	for _, c := range []struct {
		name string
		last int
	}{{"S01E01-E04", 4}, {"S01", 5}} {
		adopt := func(t *testing.T) (l *largerEnv, hand, big, g store.Grab) {
			l, hand, big = start(t)
			plan, err := l.adoptPlan(t, "Serie.Finta."+c.name+".2160p.WEB-DL.x264.ITA-HAND", nil)
			if err != nil {
				t.Fatal(err)
			}
			if len(plan.Replaces) != 2 || !plan.Replaces[0].Imported || !plan.Replaces[1].Imported {
				t.Fatalf("replaces = %+v, want both, with their files", plan.Replaces)
			}
			res, err := l.svc.Adopt(ctx, plan)
			if err != nil {
				t.Fatal(err)
			}
			l.check(t)
			l.check(t)
			if !l.has(big.InfoHash) || len(l.qbt.deletes) != 0 {
				t.Errorf("deletes = %v while the new one downloads", l.qbt.deletes)
			}
			return l, hand, big, res.Grab
		}
		t.Run(c.name, func(t *testing.T) {
			l, _, big, g := adopt(t)
			files := map[string]string{}
			var want []string
			for e := 1; e <= c.last; e++ {
				files[g.Title+"/Serie.Finta.S01"+span(e, e)+".mkv"] = "HAND"
				want = append(want, fmt.Sprintf("%02d:%d", e, g.ID))
			}
			l.complete(t, g.InfoHash, files)
			l.check(t)
			l.check(t)
			if got := l.owners(t); got != strings.Join(want, " ") {
				t.Errorf("library = %s, want %v (%s)", got, want, l.grabNow(t, g.ID).Note)
			}
			if l.has(big.InfoHash) {
				t.Error("the torrent of the old one is still there")
			}
		})
		t.Run(c.name+" cancelled", func(t *testing.T) {
			l, hand, big, g := adopt(t)
			before := l.owners(t)
			plan, err := l.svc.PlanCancel(ctx, l.req.ID, g.ID)
			if err != nil || len(plan.Olds) != 2 {
				t.Fatalf("cancel plan = %+v, %v", plan, err)
			}
			if _, err := l.svc.CancelReplacement(ctx, l.req.ID, g.ID, plan); err != nil {
				t.Fatal(err)
			}
			if a, b := l.grabNow(t, big.ID), l.grabNow(t, hand.ID); a.State != store.GrabPartial || b.State != store.GrabImported || a.RemovePending || l.owners(t) != before {
				t.Errorf("after the cancel: %s, %s, library %s", a.State, b.State, l.owners(t))
			}
		})
		t.Run(c.name+" not imported, then retried", func(t *testing.T) {
			l, _, big, g := adopt(t)
			l.complete(t, g.InfoHash, map[string]string{g.Title + "/a.S01E01.mkv": "x", g.Title + "/b.S01E01.mkv": "y"})
			l.check(t)
			if a, b := l.grabNow(t, big.ID), l.grabNow(t, g.ID); a.State != store.GrabPartial || b.State != store.GrabImportFailed {
				t.Fatalf("after the failure: %s, %s", a.State, b.State)
			}
			files := map[string]string{}
			for e := 1; e <= c.last; e++ {
				files[g.Title+"/Serie.Finta.S01"+span(e, e)+".mkv"] = "HAND"
			}
			l.complete(t, g.InfoHash, files)
			if n, err := l.svc.RetryImports(ctx, l.req.ID); err != nil || n != 1 {
				t.Fatalf("retry = %d, %v", n, err)
			}
			l.check(t)
			if got := l.grabNow(t, g.ID); got.State != store.GrabImported {
				t.Errorf("retried = %s %q", got.State, got.Note)
			}
		})
	}
}

// A blocked release of several episodes does not wait for ever for one that
// holds them all, when the site has them one by one: after three searches its
// episodes are searched on their own. With nothing on the site it stays.
func TestABlockedRangeGivesWayToTheEpisodesAlone(t *testing.T) {
	t.Parallel()
	for _, alone := range []bool{true, false} {
		t.Run(fmt.Sprint("alone on the site: ", alone), func(t *testing.T) {
			w := newWorld(t, 6, 6)
			w.thereAs(t, 2, 2, "720p", "X", "torrent")
			w.thereAs(t, 5, 6, "1080p", "X", "torrent")
			w.offer(t, 1, 4, "1080p", "BIG")
			w.search(t)
			if got := w.sent(t); got != "E01-E04-BIG" {
				t.Fatalf("setup: sent %q", got)
			}
			grabs, _ := w.st.Grabs(ctx, w.req.ID)
			big := grabs[len(grabs)-1]
			if alone {
				for e := 1; e <= 4; e++ {
					w.offer(t, e, e, "1080p", "LATE")
				}
			}
			w.check(t)
			for i := range w.qbt.Entries {
				if w.qbt.Entries[i].Hash == big.InfoHash {
					w.qbt.Entries[i].State, w.qbt.Entries[i].Availability = download.StateStalled, 0.2
				}
			}
			for range 5 {
				w.now = w.now.Add(25 * time.Hour)
				w.check(t)
				if g := w.grabNow(t, big.ID); BlockedSearchable(g) {
					if _, err := w.svc.RefreshBlocked(ctx, w.req.ID, g.ID); err != nil {
						t.Fatal(err)
					}
				}
				w.check(t)
				w.search(t)
			}
			g := w.grabNow(t, big.ID)
			if !alone {
				if g.State != store.GrabStalled || !w.has(big.InfoHash) {
					t.Errorf("with nothing else on the site: %s", g.State)
				}
				return
			}
			w.finish(t)
			if got := w.sent(t); got != "E01-E04-BIG E01-LATE E03-LATE E04-LATE" || w.has(big.InfoHash) {
				t.Errorf("sent %q, the blocked one in the client: %v", got, w.has(big.InfoHash))
			}
			if got := w.holds(t); got != "1LATE 2X 3LATE 4LATE 5X 6X" {
				t.Errorf("library %q", got)
			}
			w.steady(t)
		})
	}
}

// Several missing episodes in one release over the size limit do not come
// before those alone within it.
func TestAPartialOverTheLimitIsNotPutFirst(t *testing.T) {
	t.Parallel()
	w := newWorld(t, 4, 4)
	w.thereAs(t, 1, 1, "1080p", "A", "torrent")
	for e := 2; e <= 4; e++ {
		w.offer(t, e, e, "1080p", "S")
	}
	w.offer(t, 2, 4, "1080p", "BIG")
	w.site[len(w.site)-1].Size = 180 << 30 // 60 GiB an episode
	w.search(t)
	if got := w.sent(t); got != "E02-S E03-S E04-S" {
		t.Errorf("sent %q, want the episodes within the limit", got)
	}
}

// stalls blocks the download of a release and returns it as the monitor leaves
// it.
func (w *world) stalls(t *testing.T, title string) store.Grab {
	t.Helper()
	w.check(t)
	grabs, _ := w.st.Grabs(ctx, w.req.ID)
	i := slices.IndexFunc(grabs, func(g store.Grab) bool { return g.Title == title })
	if i < 0 {
		t.Fatalf("no grab %s", title)
	}
	for k := range w.qbt.Entries {
		if w.qbt.Entries[k].Hash == grabs[i].InfoHash {
			w.qbt.Entries[k].State, w.qbt.Entries[k].Availability = download.StateStalled, 0.2
		}
	}
	w.now = w.now.Add(7 * time.Hour)
	w.check(t)
	return w.grabNow(t, grabs[i].ID)
}

// lastResult is the row of the schedule of an item after an attempt with that
// result, as the scheduler leaves it.
func (w *world) lastResult(t *testing.T, episode int, result string) {
	t.Helper()
	if err := w.st.SaveSchedule(ctx, store.Schedule{RequestID: w.req.ID, Season: 1, Episode: episode, AirAt: w.now.AddDate(0, 0, -30), AnchorAt: w.now.AddDate(0, 0, -1),
		LastAt: w.now, NextAt: w.now, Failures: 1, State: store.ScheduleActive, LastResult: result}); err != nil {
		t.Fatal(err)
	}
}

// A pack worse than what the season has is the last choice for the retry of a
// pack not fetched and in place of a blocked one too: the episode alone is
// searched first.
func TestAWorsePackWaitsForTheEpisodesAlone(t *testing.T) {
	t.Parallel()
	start := func(t *testing.T) (*world, indexer.Release) {
		w := newWorld(t, 3, 3)
		w.svc.SendMaxAge = 6 * time.Hour
		w.thereAs(t, 1, 2, "1080p", "A", "torrent")
		return w, w.offer(t, 0, 0, "1080p", "P")
	}
	t.Run("retry of a pack not fetched", func(t *testing.T) {
		w, p := start(t)
		w.offer(t, 0, 0, "720p", "LOW")
		w.ix.failTitle = map[string]bool{p.Title: true}
		if res, err := w.svc.ProcessItem(ctx, w.req.ID, 1, 0, false); err != nil || res.Status != ItemChosen {
			t.Fatalf("setup: %+v, %v", res, err)
		}
		found, _ := w.st.Found(ctx, w.req.ID, 1, 0)
		w.now = found[0].FoundAt.Add(10 * time.Minute)
		w.lastResult(t, 0, ResultNotFetched)
		if err := w.st.SetItem(ctx, w.req.ID, 1, 0, store.StateChosen, ""); err != nil {
			t.Fatal(err)
		}
		if _, err := w.svc.ProcessItem(ctx, w.req.ID, 1, 0, false); err != nil {
			t.Fatal(err)
		}
		if got := w.sent(t); got != "" {
			t.Errorf("sent %q", got)
		}
	})
	t.Run("in place of a blocked one", func(t *testing.T) {
		w, p := start(t)
		w.search(t)
		g := w.stalls(t, p.Title)
		if g.State != store.GrabStalled {
			t.Fatalf("setup: %s", g.State)
		}
		w.offer(t, 0, 0, "720p", "LOW")
		w.offer(t, 3, 3, "1080p", "S")
		for range 3 { // held, and the episode is searched
			if _, err := w.svc.RefreshBlocked(ctx, w.req.ID, g.ID); err != nil {
				t.Fatal(err)
			}
		}
		if got := w.sent(t); got != "P" {
			t.Fatalf("sent %q", got)
		}
		w.search(t)
		if got := w.sent(t); got != "P E03-S" {
			t.Errorf("sent %q, want the episode alone", got)
		}
	})
}

// An episode a release names and does not have, not aired yet, is searched
// when it comes out.
func TestAnEpisodeNamedBeforeItAiredIsSearched(t *testing.T) {
	t.Parallel()
	w := newWorld(t, 6, 3)
	w.offer(t, 1, 4, "1080p", "R", "E01", "E02", "E03")
	w.search(t)
	w.finish(t)
	if got := w.holds(t); got != "1R 2R 3R" {
		t.Fatalf("setup: library %q", got)
	}
	w.steady(t)
	w.now = w.now.AddDate(0, 0, 7)
	w.offer(t, 4, 4, "1080p", "S")
	w.search(t)
	w.finish(t)
	if got := w.holds(t); got != "1R 2R 3R 4S" {
		t.Errorf("library %q, states %v", got, w.states(t))
	}
}

// Magnets that name an episode and do not have it: they go as soon as they say
// their files, and no more than three in a day (message 552, 3; one was
// downloaded before).
func TestMagnetsWithoutTheEpisodeAreNotTakenOneAfterTheOther(t *testing.T) {
	t.Parallel()
	w := newWorld(t, 4, 4)
	for _, e := range []int{1, 2, 4} {
		w.thereAs(t, e, e, "1080p", "A", "torrent")
	}
	for i := range 4 {
		r := w.offer(t, 2, 4, "1080p", fmt.Sprint("B", i), "E02", "E04")
		w.ix.payloads[r.Title] = indexer.Payload{Magnet: "magnet:?xt=urn:btih:" + r.InfoHash}
	}
	for range 5 {
		w.search(t)
		w.finish(t)
	}
	if n := len(w.qbt.added); n != magnetsLeftLimit {
		t.Errorf("%d sent: %q", n, w.sent(t))
	}
	if got := w.holds(t); got != "1A 2A 4A" {
		t.Errorf("library %q", got)
	}
	w.offer(t, 2, 4, "1080p", "C")
	w.search(t)
	w.finish(t)
	if got := w.holds(t); got != "1A 2C 3C 4C" {
		t.Errorf("library %q, want the one whose files have it", got)
	}
}

// The retry of a refused send, and the alternative of a blocked episode, wait
// for the file of the episode alone as a search does: a larger release that
// touches the others is not taken in its place.
func TestTheFileOfTheEpisodeAloneIsWaitedFor(t *testing.T) {
	t.Parallel()
	t.Run("retry of a refused send", func(t *testing.T) {
		w := newWorld(t, 3, 2)
		w.svc.SendMaxAge = 6 * time.Hour
		w.thereAs(t, 1, 1, "1080p", "A", "torrent")
		s := w.offer(t, 2, 2, "1080p", "S")
		w.offer(t, 1, 2, "1080p", "B")
		w.qbt.AddErr = download.ErrRejected
		if res, err := w.svc.ProcessItem(ctx, w.req.ID, 1, 2, false); err != nil || res.Status != ItemChosen {
			t.Fatalf("setup: %+v, %v", res, err)
		}
		w.qbt.AddErr = nil
		found, _ := w.st.Found(ctx, w.req.ID, 1, 2)
		w.now = found[0].FoundAt.Add(30 * time.Minute)
		w.lastResult(t, 2, "refused")
		w.ix.failTitle = map[string]bool{s.Title: true}
		if res, err := w.svc.ProcessItem(ctx, w.req.ID, 1, 2, false); err != nil || !errors.Is(res.Err, ErrNotFetched) {
			t.Errorf("retry: %+v, %v; want not fetched", res, err)
		}
		if got := w.sent(t); got != "" {
			t.Errorf("sent %q", got)
		}
	})
	t.Run("in place of a blocked episode", func(t *testing.T) {
		w := newWorld(t, 3, 2)
		w.thereAs(t, 1, 1, "1080p", "A", "torrent")
		w.offer(t, 2, 2, "1080p", "S1")
		w.search(t)
		s2 := w.offer(t, 2, 2, "720p", "S2")
		w.offer(t, 1, 2, "1080p", "B")
		w.ix.failTitle = map[string]bool{s2.Title: true}
		g := w.stalls(t, w.site[0].Title)
		if _, err := w.svc.RefreshBlocked(ctx, w.req.ID, g.ID); err != nil {
			t.Fatal(err)
		}
		if got := w.sent(t); got != "E02-S1" {
			t.Errorf("sent %q", got)
		}
	})
}

// Of a show not followed, a pack sent by hand for the episodes that came out
// after the request is not useless because those of before are there.
func TestAPackByHandForLaterEpisodesIsNotUseless(t *testing.T) {
	t.Parallel()
	w := newWorld(t, 6, 6)
	if err := w.st.SetFollowing(ctx, w.req.ID, false, 1); err != nil {
		t.Fatal(err)
	}
	sd := w.svc.TMDB.(*fakeTMDB).seasons[1]
	req, err := w.st.Request(ctx, w.req.ID)
	if err != nil {
		t.Fatal(err)
	}
	var eps []store.Episode
	for i := range sd.Episodes { // three out before the request, three after
		sd.Episodes[i].AirDate = req.CreatedAt.AddDate(0, 0, 7*(i-2)-1)
		eps = append(eps, store.Episode{Season: 1, Episode: i + 1, AirDate: sd.Episodes[i].AirDate, Runtime: 50})
	}
	if err := w.st.ReplaceSeason(ctx, w.req.ID, 1, eps[0].AirDate, eps, w.now); err != nil {
		t.Fatal(err)
	}
	w.now = req.CreatedAt.AddDate(0, 0, 40)
	w.thereAs(t, 1, 3, "1080p", "A", "torrent")
	p := w.offer(t, 0, 0, "1080p", "P")
	if _, err := w.svc.Process(ctx, w.req.ID, false); err != nil {
		t.Fatal(err)
	}
	if got := w.sent(t); got != "P" {
		t.Fatalf("setup: sent %q", got)
	}
	g := w.stalls(t, p.Title)
	if d, _ := w.st.Discarded(ctx, w.req.ID); g.State != store.GrabStalled || d[p.ID()] {
		t.Errorf("the pack = %s %q, discarded %v; want blocked, waiting for an alternative", g.State, g.Note, d[p.ID()])
	}
}
