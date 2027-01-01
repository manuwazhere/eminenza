package requests

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/store"
)

// gone takes every torrent out of the downloader, as a person does there.
func (b *handBench) gone(t *testing.T) {
	t.Helper()
	b.client.Lock()
	b.client.Entries = nil
	b.client.Unlock()
	b.round(t)
}

// A torrent gone from the downloader, of a title by hand: it is said, and the
// person can choose the very same release or another one, for a film, an episode
// and a pack, also after new searches of the list. Of an automatic title the
// same release is refused, as always.
func TestByHandAGoneTorrentIsChosenAgain(t *testing.T) {
	t.Parallel()
	const episode = "Serie.Finta.S01E01.ITA.1080p.WEB-DL.x264-"
	for _, c := range []struct {
		name            string
		title           string
		season, episode int
	}{{"film", "Il.Nome.Della.Rosa.1986.ITA.1080p.BluRay.x265-", 0, 0}, {"episode", episode, 1, 1}, {"pack", handPack, 1, 0}} {
		for _, other := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, another %v", c.name, other), func(t *testing.T) {
				t.Parallel()
				b := newHandBench(t)
				b.tmdb.seasons[1] = season(1, 3, "2025-01-01")
				first, second := b.offer(c.title+"AAA", 3), b.offer(c.title+"BBB", 3)
				var req store.Request
				if c.season == 0 {
					req = b.movie(t, true)
				} else {
					req = b.show(t, true, 1)
				}
				b.search(t, req.ID)
				g := b.choose(t, req.ID, c.season, c.episode, first)
				b.gone(t)
				g = b.grab(t, req.ID, first)
				if g.State != store.GrabMissing || g.Note != missingByHandNote || !AsksToChooseAgain(g) {
					t.Fatalf("grab = %+v", g)
				}
				if BlockedSearchable(g) {
					for range NoAltSearchesLimit + 1 {
						res, err := b.svc.RefreshBlocked(context.Background(), req.ID, g.ID)
						if err != nil || !res.ByHand || res.ToChoose != 2 || res.Note != missingByHandNote {
							t.Fatalf("refresh = %+v, %v", res, err)
						}
					}
				}
				want := map[bool]indexer.Release{false: first, true: second}[other]
				b.choose(t, req.ID, c.season, c.episode, want)
				b.round(t)
				if g := b.grab(t, req.ID, want); g.State != store.GrabDownloading || !byHand(g) {
					t.Errorf("chosen again = %+v", g)
				}
				if g := b.grab(t, req.ID, first); other && g.State != store.GrabReplaced {
					t.Errorf("the one gone = %+v", g)
				}
				if n := len(b.client.Added); n != 2 {
					t.Errorf("sent %d times, want 2", n)
				}
			})
		}
	}
	t.Run("automatic", func(t *testing.T) {
		t.Parallel()
		b := newHandBench(t)
		first := b.offer(handMovieA, 6)
		req := b.movie(t, false)
		b.search(t, req.ID)
		b.gone(t)
		if g := b.grab(t, req.ID, first); g.State != store.GrabMissing || g.Note != "non è più fra i download" || AsksToChooseAgain(g) {
			t.Errorf("grab = %+v", g)
		}
		if _, err := b.chooseBy(ByPerson, req.ID, 0, 0, first); err == nil {
			t.Error("the release of a download gone was chosen again, automatic")
		}
	})
}

// A season asked for later, of a title by hand, is not linked by itself to a pack
// the program chose when the title was automatic: it is searched, and the pack is
// in its list, there to be chosen with nothing sent. One the person chose links,
// as for an automatic title.
func TestByHandASeasonIsLinkedOnlyToAPackOfThePerson(t *testing.T) {
	t.Parallel()
	const title = "Serie.Finta.S01-S02.ITA.1080p.WEB-DL.x264-PRG"
	for _, c := range []struct {
		name           string
		person, byHand bool // who chose the pack; how the title is when season 2 comes
		one            bool // searched as the scheduler does
		linked         bool
	}{
		{"of the program, by hand", false, true, false, false},
		{"of the program, by hand, one item", false, true, true, false},
		{"of the person, by hand", true, true, false, true},
		{"of the person, by hand, one item", true, true, true, true},
		{"of the program, automatic", false, false, false, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			b := newHandBench(t)
			b.tmdb.seasons[1], b.tmdb.seasons[2] = season(1, 3, "2025-01-01"), season(2, 3, "2025-02-01")
			pack := b.offer(title, 12)
			req := b.show(t, c.person, 1)
			b.search(t, req.ID)
			if c.person {
				b.choose(t, req.ID, 1, 0, pack)
			}
			b.wantSent(t, pack)
			if c.byHand {
				b.set(t, req.ID, true)
			}
			if _, _, err := b.svc.Create(ctx, "tv", 7, []int{2}); err != nil {
				t.Fatal(err)
			}
			asked := len(b.ix.queries)
			if c.one {
				b.searchItem(t, req.ID, 2, 0)
			} else {
				b.search(t, req.ID)
			}
			b.wantSent(t, pack)
			of := func() (gs []store.Grab) {
				all, err := b.st.Grabs(ctx, req.ID)
				if err != nil {
					t.Fatal(err)
				}
				return slices.DeleteFunc(all, func(g store.Grab) bool { return g.Season != 2 })
			}
			if c.linked {
				if gs := of(); len(gs) != 1 || gs[0].Method != "existing" || b.item(t, req.ID, 2, 0).State != store.StateSent {
					t.Errorf("not linked: %+v", gs)
				}
				return
			}
			if gs := of(); len(gs) != 0 || len(b.ix.queries) == asked {
				t.Fatalf("grabs %+v, %d searches", gs, len(b.ix.queries)-asked)
			}
			b.wantToChoose(t, req.ID, map[ItemKey]int{{2, 0}: 1})
			found, err := FoundWithOwn(ctx, b.st, req.ID, 2, 0)
			if err != nil || len(found) != 1 || !strings.HasPrefix(found[0].Note, OwnPackNote) {
				t.Errorf("list = %+v, %v", found, err)
			}
			b.choose(t, req.ID, 2, 0, pack)
			b.wantSent(t, pack)
			b.wantToChoose(t, req.ID, map[ItemKey]int{})
			if gs := of(); len(gs) != 1 || !byHand(gs[0]) || b.item(t, req.ID, 2, 0).State != store.StateSent {
				t.Errorf("chosen: %+v", gs)
			}
		})
	}
}

// A pack to choose does not hide the missing episode of a season that has the
// others: it is searched too, and both are there to choose. With nothing of the
// season the episodes wait for the choice.
func TestByHandAMissingEpisodeIsSearchedBesideThePack(t *testing.T) {
	t.Parallel()
	for _, some := range []bool{true, false} {
		b := newHandBench(t)
		b.tmdb.seasons[1] = season(1, 3, "2025-01-01")
		var eps []indexer.Release
		for i := 1; i <= 2 && some; i++ {
			eps = append(eps, b.offer(fmt.Sprintf("Serie.Finta.S01E%02d.ITA.1080p.WEB-DL.x264-AAA", i), 2))
		}
		req := b.show(t, false, 1)
		b.search(t, req.ID)
		b.wantSent(t, eps...)
		b.set(t, req.ID, true)
		b.offer(handPack+"PCK", 6)
		b.offer("Serie.Finta.S01E03.ITA.1080p.WEB-DL.x264-AAA", 2)
		asked := len(b.ix.queries)
		res := b.search(t, req.ID)
		b.wantSent(t, eps...)
		searched := map[int]bool{}
		for _, q := range b.ix.queries[asked:] {
			searched[q.Episode] = true
		}
		if some {
			// The search of an episode finds the pack too.
			b.wantToChoose(t, req.ID, map[ItemKey]int{{1, 0}: 1, {1, 3}: 2})
			if len(searched) != 2 || !searched[3] || res.Outcomes[0].ToChoose != 3 {
				t.Errorf("searched %v, %+v", searched, res.Outcomes)
			}
			if it := b.item(t, req.ID, 1, 0); it.State != store.StatePartial || it.Note != "1 puntata da scegliere, 2 di 3 inviate" {
				t.Errorf("season = %+v", it)
			}
		} else if b.wantToChoose(t, req.ID, map[ItemKey]int{{1, 0}: 1}); len(searched) != 1 {
			t.Errorf("with nothing of the season: searched %v", searched)
		}
	}
}

// Back to the program, all there is to choose is due at once: also what a search
// of the person found, which leaves the row of the schedule as it was, and what
// the program had given up.
func TestBackToAutomaticEverythingToChooseIsDue(t *testing.T) {
	t.Parallel()
	for _, state := range []store.ScheduleState{store.ScheduleActive, store.ScheduleSuspended} {
		for _, some := range []bool{true, false} {
			b := newHandBench(t)
			ctx := context.Background()
			req := b.movie(t, true)
			b.searchItem(t, req.ID, 0, 0)
			later := b.clock.Add(5 * 24 * time.Hour).Truncate(time.Second)
			row := store.Schedule{RequestID: req.ID, AnchorAt: b.clock.AddDate(0, 0, -30), LastAt: b.clock, NextAt: later, State: state, LastResult: "not_found"}
			if err := b.st.SaveSchedule(ctx, row); err != nil {
				t.Fatal(err)
			}
			if some {
				b.offer(handMovieA, 6)
			}
			if _, err := b.svc.ResearchItem(ctx, req.ID, 0, 0); err != nil {
				t.Fatal(err)
			}
			if it := b.item(t, req.ID, 0, 0); some { // as suspend writes it
				if err := b.st.SetItem(ctx, req.ID, 0, 0, it.State, it.Note+"; ricerca automatica sospesa"); err != nil {
					t.Fatal(err)
				}
			}
			b.set(t, req.ID, false)
			got, err := b.st.Schedule(ctx, req.ID, 0, 0)
			if err != nil {
				t.Fatal(err)
			}
			if some && (got.State != store.ScheduleActive || got.NextAt.After(b.clock) || b.item(t, req.ID, 0, 0).Note != backToProgramNote) {
				t.Errorf("%s: row = %+v, note %q", state, got, b.item(t, req.ID, 0, 0).Note)
			}
			if !some && (got.State != state || !got.NextAt.Equal(later)) {
				t.Errorf("%s, nothing to choose: row = %+v", state, got)
			}
		}
	}
}

// replace alone stops for a title by hand, before the blocked torrent is touched:
// alternatives found just before the choice changed do not take its place.
func TestByHandReplaceTouchesNothing(t *testing.T) {
	t.Parallel()
	for _, byHand := range []bool{true, false} {
		b := newHandBench(t)
		ctx := context.Background()
		first := b.offer(handMovieA, 6)
		second := b.offer(handMovieB, 5)
		req := b.movie(t, false)
		b.search(t, req.ID)
		sent, other := first, second
		if !b.client.Entries[0].Has(first.InfoHash) {
			sent, other = second, first
		}
		g := b.grab(t, req.ID, sent)
		alts, why, err := b.svc.alternatives(ctx, g, b.svc.log())
		if err != nil || len(alts) != 1 {
			t.Fatalf("alternatives = %+v, %q, %v", alts, why, err)
		}
		if byHand {
			setHand(t, b.st, req.ID)
		}
		w := &seek{files: map[string]indexer.Payload{other.ID(): b.ix.payloads[other.Title]}}
		tr := b.client.Entries[0].Torrent
		c, done, err := b.svc.replace(ctx, g, &tr, store.GrabDownloading, alts, "fermo", true, b.svc.log(), false, w)
		if err != nil || done == byHand {
			t.Fatalf("by hand %v: %+v, %v, %v", byHand, c, done, err)
		}
		if byHand {
			b.wantSent(t, sent)
			if known, _ := b.st.Discarded(ctx, req.ID); len(known) != 0 || c.Action != byHandAltWhy {
				t.Errorf("%q, discarded %v", c.Action, known)
			}
		} else if len(b.client.Deletes) != 1 || len(b.client.Added) != 2 {
			t.Errorf("automatic: not replaced: %v", b.client.Deletes)
		}
	}
}

// To the person with the download on its way: it goes on, its files are imported
// and its torrent stays to seed.
func TestToByHandTheDownloadGoesOn(t *testing.T) {
	t.Parallel()
	w := newWorld(t, 3, 3)
	pack := w.offer(t, 0, 0, "1080p", "A")
	w.search(t)
	c := countSends(w.svc)
	if req, err := w.svc.SetByHand(ctx, w.req.ID, true); err != nil || !req.ByHand {
		t.Fatalf("SetByHand = %+v, %v", req, err)
	}
	w.finish(t)
	if got := w.holds(t); got != "1A 2A 3A" {
		t.Errorf("library = %q", got)
	}
	l := &largerEnv{w.swapEnv}
	l.wantItems(t, "0:sent")
	grabs, err := w.st.Grabs(ctx, w.req.ID)
	if err != nil || len(grabs) != 1 || grabs[0].State != store.GrabImported || grabs[0].RemovePending {
		t.Errorf("grabs = %+v, %v", grabs, err)
	}
	tr, err := w.svc.Torrents.Get(ctx, pack.InfoHash)
	if err != nil || c.added != 0 || c.removed != 0 {
		t.Errorf("torrent %+v, %v; %d sent, %d removed", tr, err, c.added, c.removed)
	}
}
