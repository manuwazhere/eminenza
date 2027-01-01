package requests

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/store"
)

// ends completes the torrent of a download of the site, as the client does.
func (w *namedWorld) ends(t *testing.T, group string) {
	t.Helper()
	g := w.grabOf(t, group)
	files, folder := map[string]string{}, w.folderOf(g)
	for _, f := range w.files[g.InfoHash] {
		files[folder+"/"+f.name] = f.truth()
	}
	w.complete(t, g.InfoHash, files)
	for i := range w.qbt.Entries {
		if w.qbt.Entries[i].Hash == g.InfoHash {
			w.qbt.Entries[i].SavePath, w.qbt.Entries[i].ContentPath = w.downloads(), w.downloads()+"/"+folder
		}
	}
	for range 3 {
		w.check(t)
	}
}

// blocks leaves the torrent of a download with no seeds.
func (w *namedWorld) blocks(t *testing.T, group string) {
	t.Helper()
	g := w.grabOf(t, group)
	for i := range w.qbt.Entries {
		if w.qbt.Entries[i].Hash == g.InfoHash {
			w.qbt.Entries[i].State, w.qbt.Entries[i].Availability = download.StateStalled, 0.2
		}
	}
}

// days are rounds of the monitor and of the scheduler, one a day.
func (w *namedWorld) days(t *testing.T, n int) {
	t.Helper()
	for range n {
		w.now = w.now.Add(25 * time.Hour)
		w.check(t)
		grabs, _ := w.st.Grabs(ctx, w.req.ID)
		for _, g := range grabs {
			if BlockedSearchable(g) {
				if _, err := w.svc.RefreshBlocked(ctx, w.req.ID, g.ID); err != nil {
					t.Fatal(err)
				}
			}
		}
		w.check(t)
		w.search(t)
		w.known(t, false)
		w.check(t)
	}
}

func (w *namedWorld) told(t *testing.T) string {
	t.Helper()
	var out []string
	grabs, _ := w.st.Grabs(ctx, w.req.ID)
	for _, g := range grabs {
		out = append(out, fmt.Sprintf("%d %s %s pending %v client %v %q", g.ID, g.Title, g.State, g.RemovePending, w.has(g.InfoHash), g.Note))
	}
	return strings.Join(out, "\n") + fmt.Sprintf("\nitems %v\nlibrary %s sent %q", w.itemsNow(t), w.owners(t), w.groups(t))
}

func (w *namedWorld) sentGroup(t *testing.T, group string) bool {
	t.Helper()
	return slices.Contains(strings.Fields(w.groups(t)), group)
}

// Finding 12: a pack whose files are known is held when the season was marked as
// all sent, episode by episode: the episodes of the pack stay sent.
func TestTheEpisodesOfAHeldPackAreSearched(t *testing.T) {
	for _, before := range []string{"nothing else", "a change of mind by hand", "the request is completed"} {
		t.Run(before, func(t *testing.T) {
			changed := before == "a change of mind by hand"
			w := newNamedWorld(t, 6, 6)
			w.season(t, ".Parte.2", "1080p", "P", 4, 6)
			w.search(t)
			w.known(t, true)
			w.check(t)
			for e := 1; e <= 3; e++ {
				w.season(t, fmt.Sprintf("E%02d", e), "1080p", fmt.Sprintf("S%d", e), e, e)
			}
			w.search(t)
			w.known(t, true)
			w.check(t)
			for e := 1; e <= 3; e++ {
				w.ends(t, fmt.Sprintf("S%d", e))
			}
			if changed { // E01 chosen by hand, then another one before it arrives
				for _, name := range []string{"Serie.Finta.S01E01.1080p.ITA-H1", "Serie.Finta.S01E01.2160p.ITA-H2"} {
					plan, err := w.adoptPlan(t, name, nil)
					if err != nil {
						t.Fatal(err)
					}
					if _, err := w.svc.Adopt(ctx, plan); err != nil {
						t.Fatal(err)
					}
				}
				w.complete(t, hashOf("Serie.Finta.S01E01.2160p.ITA-H2"), map[string]string{"Serie.Finta.S01E01.2160p.ITA-H2/Serie.Finta.S01E01.mkv": "TRUE 1;"})
				for range 3 {
					w.check(t)
				}
			}
			if before == "the request is completed" { // the show is over, and all is sent (scheduler.Complete)
				if err := w.st.SetMeta(ctx, w.req.ID, "Ended", time.Time{}, w.now); err != nil {
					t.Fatal(err)
				}
				r, _ := w.st.Request(ctx, w.req.ID)
				if done, err := SettleCompleted(ctx, w.st, nil, r, w.now); err != nil || !done {
					t.Fatalf("setup: completed %v, %v", done, err)
				}
			}
			grabs, _ := w.st.Grabs(ctx, w.req.ID)
			for _, g := range grabs {
				if saved, _ := w.st.Replacements(ctx, g.ID); len(saved) > 0 {
					t.Logf("saved replacement left behind by %s (%s), which nobody follows any more: %v", g.Title, g.State, saved)
				}
			}
			t.Logf("before it is blocked:\n%s", w.told(t))
			w.blocks(t, "P")
			for e := 4; e <= 6; e++ {
				w.season(t, fmt.Sprintf("E%02d", e), "1080p", fmt.Sprintf("S%d", e), e, e)
			}
			held := 0
			for d := 1; d <= 14; d++ {
				w.days(t, 1)
				if held == 0 && w.grabOf(t, "P").State == store.GrabHeld {
					held = d
					t.Logf("held on day %d: items %v", d, w.itemsNow(t))
				}
			}
			t.Logf("after fourteen days:\n%s", w.told(t))
			if r, _ := w.st.Request(ctx, w.req.ID); !r.CompletedAt.IsZero() {
				t.Error("the request is still completed, with three episodes missing")
			}
			if held == 0 {
				t.Fatal("setup: never held")
			}
			for e := 4; e <= 6; e++ {
				if !slices.Contains(strings.Fields(w.groups(t)), fmt.Sprintf("S%d", e)) {
					t.Errorf("episode %d, on the site alone, was never searched after the pack was held", e)
				}
			}
			items, _ := w.st.Items(ctx, w.req.ID)
			for _, it := range items {
				if strings.Contains(it.Note, lostNote) {
					t.Errorf("episode %d was found only by the safety net: %q", it.Episode, it.Note)
				}
			}
			events, _ := w.st.Events(ctx, w.req.ID)
			for _, e := range events {
				if e.Kind == EventItemLost {
					t.Errorf("only the safety net found it: %s", e.Message)
				}
			}
		})
	}
}

// Finding 12, the other two ways: a pack whose files are known goes by hand when
// the season was marked as all sent, episode by episode. Right after, its
// episodes must be to search again.
func TestTheEpisodesOfAPackThatGoesByHandAreSearched(t *testing.T) {
	for _, way := range []string{"discard of a failed import", "cancel of the choice"} {
		for _, all := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, the others sent alone %v", way, all), func(t *testing.T) {
				w := newNamedWorld(t, 6, 6)
				if way == "cancel of the choice" {
					w.thereAs(t, 4, 4, "720p", "O", "torrent")
					if _, ok := w.linked(t, "Serie.Finta.S01.1080p.WEB-DL.x264.ITA-P", episodeFiles(4, 5, 6)); !ok {
						t.Fatal("not linked")
					}
				} else {
					w.season(t, ".Parte.2", "1080p", "P", 4, 6)
					w.search(t)
				}
				w.known(t, true)
				w.check(t)
				p := w.grabOf(t, "P")
				if fmt.Sprint(p.Gives) != "[4 5 6]" {
					t.Fatalf("setup: P gives %v", p.Gives)
				}
				if all {
					for e := 1; e <= 3; e++ {
						w.season(t, fmt.Sprintf("E%02d", e), "1080p", fmt.Sprintf("S%d", e), e, e)
					}
					w.search(t)
					w.known(t, true)
					w.check(t)
					for e := 1; e <= 3; e++ {
						w.ends(t, fmt.Sprintf("S%d", e))
					}
				}
				before := w.itemsNow(t)
				if way == "cancel of the choice" {
					plan, err := w.svc.PlanCancel(ctx, w.req.ID, p.ID)
					if err != nil {
						t.Fatal(err)
					}
					if _, err := w.svc.CancelReplacement(ctx, w.req.ID, p.ID, plan); err != nil {
						t.Fatal(err)
					}
				} else {
					w.im.Link = func(string, string) error { return errors.New("input/output error") }
					w.ends(t, "P")
					w.im.Link = nil
					if p = w.grabNow(t, p.ID); p.State != store.GrabImportFailed {
						t.Fatalf("setup: P is %s %q", p.State, p.Note)
					}
					plan, err := w.svc.PlanFailed(ctx, w.req.ID, p.ID, FailedDiscard)
					if err != nil {
						t.Fatal(err)
					}
					res, err := w.svc.DoFailed(ctx, plan)
					if err != nil {
						t.Fatal(err)
					}
					t.Logf("told the person: %q", res.Lines)
				}
				now := w.itemsNow(t)
				t.Logf("items before %v\nafter %v", before, now)
				states := w.states(t)
				for _, e := range []int{5, 6} {
					// Without an item of its own an episode is searched when its season is not sent.
					if st, own := states[e]; own && st == store.StateSent || !own && states[0] == store.StateSent {
						t.Errorf("episode %d has no download any more and is still sent (the season is %s)", e, states[0])
					}
				}
				if strings.Contains(now["1/0"], "sent") {
					t.Errorf("the season is still %q", now["1/0"])
				}
			})
		}
	}
}

// Finding 14: a pack chosen by hand over one that gave only a part is cancelled:
// the season is again what the partial one has, and what it lacks is searched.
func TestCancelOverAPartialPackSearchesWhatItLacks(t *testing.T) {
	for _, over := range []string{"episodes alone", "a partial pack"} {
		t.Run("over "+over, func(t *testing.T) {
			w := newNamedWorld(t, 5, 5)
			if over == "a partial pack" {
				w.season(t, "", "1080p", "O", 1, 4)
				w.search(t)
				w.known(t, true)
				w.check(t)
				w.ends(t, "O")
				if o := w.grabOf(t, "O"); o.State != store.GrabPartial {
					t.Fatalf("setup: O is %s %q", o.State, o.Note)
				}
			} else {
				for e := 1; e <= 4; e++ {
					w.thereAs(t, e, e, "1080p", fmt.Sprintf("O%d", e), "torrent")
				}
				if err := w.st.SetItem(ctx, w.req.ID, 1, 5, store.StateRequested, ""); err != nil {
					t.Fatal(err)
				}
				if err := w.st.SetItem(ctx, w.req.ID, 1, 0, store.StatePartial, ""); err != nil {
					t.Fatal(err)
				}
			}
			t.Logf("before the choice: %v", w.itemsNow(t))
			if _, ok := w.linked(t, "Serie.Finta.S01.2160p.WEB-DL.x264.ITA-H", episodeFiles(1, 2, 3, 4, 5)); !ok {
				t.Fatal("not linked")
			}
			h := w.grabOf(t, "H")
			plan, err := w.svc.PlanCancel(ctx, w.req.ID, h.ID)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := w.svc.CancelReplacement(ctx, w.req.ID, h.ID, plan); err != nil {
				t.Fatal(err)
			}
			for range 3 {
				w.check(t)
			}
			t.Logf("after the cancel: %v, library %s", w.itemsNow(t), w.owners(t))
			w.season(t, "E05", "1080p", "S5", 5, 5)
			w.days(t, 10)
			if got := w.groups(t); got == "" || got[max(0, len(got)-2):] != "S5" {
				t.Errorf("ten days after the cancel sent %q: the episode 5, alone on the site, was never searched; items %v", got, w.itemsNow(t))
			}
		})
	}
}

// Finding 15: a release of more episodes vanishes from the client, in a season
// where a pack has given only a part. Its episodes are searched again; but so are
// those of the partial pack, which have no item of their own, and that search finds
// the pack itself, marks the season as sent and forgets the others.
func TestTheEpisodesOfAVanishedRangeAreSearched(t *testing.T) {
	for _, last := range []string{"two episodes alone", "a partial pack"} {
		t.Run("the last ones from "+last, func(t *testing.T) {
			w := newNamedWorld(t, 7, 7)
			w.thereAs(t, 5, 5, "1080p", "X", "torrent")
			w.season(t, "E01-E05", "1080p", "R", 1, 5)
			w.search(t)
			w.known(t, true)
			w.check(t)
			if last == "a partial pack" {
				w.season(t, ".Parte.2", "720p", "P", 4, 7)
			} else {
				w.season(t, "E06", "720p", "P", 6, 6)
				w.season(t, "E07", "720p", "Q", 7, 7)
			}
			w.search(t)
			w.known(t, true)
			w.check(t)
			w.ends(t, "P")
			if last != "a partial pack" {
				w.ends(t, "Q")
			}
			t.Logf("the last ones are there: %v, library %s", w.itemsNow(t), w.owners(t))
			w.drop(w.grabOf(t, "R").InfoHash)
			for range 3 {
				w.check(t)
			}
			if r := w.grabOf(t, "R"); r.State != store.GrabReplaced {
				t.Fatalf("setup: R is %s %q", r.State, r.Note)
			}
			t.Logf("R vanished: %v", w.itemsNow(t))
			w.search(t) // nothing for them on the site yet
			t.Logf("after a search: %v", w.itemsNow(t))
			for e := 1; e <= 4; e++ {
				w.season(t, fmt.Sprintf("E%02d", e), "1080p", fmt.Sprintf("S%d", e), e, e)
			}
			w.days(t, 10)
			for e := 1; e <= 4; e++ {
				if !w.sentGroup(t, fmt.Sprintf("S%d", e)) {
					t.Errorf("episode %d, alone on the site for ten days, was never searched (sent %q); items %v", e, w.groups(t), w.itemsNow(t))
					break
				}
			}
		})
	}
}

// The opposite mistake: settling a season never puts to search what the request
// does not ask for, a season that was removed, or what is searched already.
func TestSettlingASeasonAsksForNothingNew(t *testing.T) {
	setup := func(t *testing.T) *swapEnv {
		w := newSwapEnv(t, true)
		w.seasonEpisodes(t, 1, 4, false)
		return w
	}
	settle := func(t *testing.T, w *swapEnv) map[int]store.Item {
		t.Helper()
		if err := w.st.Tx(ctx, func(tx *store.Store) error {
			return settleSeasonIn(ctx, tx, w.svc.log(), w.req.ID, 1, "why", w.now)
		}); err != nil {
			t.Fatal(err)
		}
		return w.itemsOf(t, 1)
	}
	t.Run("a request of one episode", func(t *testing.T) {
		w := setup(t)
		if err := w.st.DeleteSeason(ctx, w.req.ID, 1); err != nil {
			t.Fatal(err)
		}
		w.seasonEpisodes(t, 1, 4, false)
		w.setItem(t, 1, 2, store.StateSent, "")
		items := settle(t, w)
		if len(items) != 1 || items[2].State != store.StateRequested {
			t.Errorf("items %v, want the second episode alone, to search", items)
		}
	})
	t.Run("a season removed", func(t *testing.T) {
		w := setup(t)
		if err := w.st.DeleteSeason(ctx, w.req.ID, 1); err != nil {
			t.Fatal(err)
		}
		w.seasonEpisodes(t, 1, 4, false)
		if items := settle(t, w); len(items) != 0 {
			t.Errorf("items %v, want none", items)
		}
	})
	// Message 583, seed 4047 of the test at random: under a season sent, an item
	// of an episode that is there goes, as under a pack just sent.
	t.Run("not found and there, under a season sent", func(t *testing.T) {
		at := time.Now() // the same for the two compared: the items have the second they changed at
		fill := func(t *testing.T) *swapEnv {
			w := setup(t)
			w.st.SetClock(func() time.Time { return at })
			w.setItem(t, 1, 0, store.StateSent, "pacchetto importato al posto delle puntate")
			for e := 1; e <= 4; e++ {
				w.libraryEpisode(t, 1, e)
				w.setItem(t, 1, e, store.StateSent, "")
			}
			w.setItem(t, 1, 4, store.StateNotFound, "nessuna release")
			return w
		}
		dropped := fill(t)
		if err := dropped.st.DropUnsentEpisodes(ctx, dropped.req.ID, 1); err != nil {
			t.Fatal(err)
		}
		want := dropped.itemsOf(t, 1)
		if items := settle(t, fill(t)); fmt.Sprint(items) != fmt.Sprint(want) || len(items) != 4 {
			t.Errorf("items %v, want those DropUnsentEpisodes leaves %v", items, want)
		}
	})
	t.Run("searched already", func(t *testing.T) {
		w := setup(t)
		w.setItem(t, 1, 0, store.StatePartial, "1 di 4 episodi inviati")
		w.libraryEpisode(t, 1, 1)
		w.setItem(t, 1, 1, store.StateSent, "")
		w.setItem(t, 1, 2, store.StateNotFound, "nessuna release")
		before := w.itemsOf(t, 1)
		if items := settle(t, w); fmt.Sprint(items) != fmt.Sprint(before) {
			t.Errorf("items %v, want them as they were %v", items, before)
		}
	})
}

// Message 581, seeds 376 and 485 of the test at random: a held pack that arrives
// after all, and has a part of the season only. The season is what the library and
// the downloads have, and not sent for the pack.
func TestAHeldPartThatArrivesSettlesItsSeason(t *testing.T) {
	for _, c := range []struct {
		name        string
		first, last int // of the pack
		better      []int
		sent, asked []int
	}{
		{"it takes its place", 4, 6, nil, []int{4, 5, 6}, []int{1, 2, 3}},
		{"worse than an episode there: only what lacks", 1, 2, []int{2}, []int{1, 2}, []int{3, 4, 5, 6}},
		{"it has them all", 1, 6, nil, []int{1, 2, 3, 4, 5, 6}, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			w := newNamedWorld(t, 6, 6)
			w.season(t, map[bool]string{true: "", false: ".Parte.2"}[c.first == 1 && c.last == 6], "720p", "P", c.first, c.last)
			w.search(t)
			w.known(t, true)
			w.check(t)
			w.blocks(t, "P")
			for d := 0; d < 14 && w.grabOf(t, "P").State != store.GrabHeld; d++ {
				w.days(t, 1)
			}
			if p := w.grabOf(t, "P"); p.State != store.GrabHeld {
				t.Fatalf("setup: P is %s %q", p.State, p.Note)
			}
			for _, e := range c.better {
				w.season(t, fmt.Sprintf("E%02d", e), "2160p", fmt.Sprintf("S%d", e), e, e)
				w.days(t, 1)
				w.ends(t, fmt.Sprintf("S%d", e))
			}
			w.ends(t, "P")
			states := w.states(t)
			if got, want := states[0] == store.StateSent, len(c.asked) == 0; got != want {
				t.Errorf("season sent %v, want %v", got, want)
			}
			for _, e := range c.asked {
				if states[e] == store.StateSent {
					t.Errorf("episode %d is sent, and nobody has it", e)
				}
			}
			for _, e := range c.sent {
				if states[0] != store.StateSent && states[e] != store.StateSent {
					t.Errorf("episode %d is %q, and it is in the library", e, states[e])
				}
			}
			if t.Failed() {
				t.Log(w.told(t))
			}
		})
	}
}

// Seed 4047 whole: a pack by hand has given all but the last episode; a held pack
// that has them all arrives and gives that one only, which had been searched
// alone. The season is sent, and that episode is searched no more: neither now nor
// when a replacement writes the season again.
func TestAHeldPackThatGivesTheLastEpisodeEndsItsSearch(t *testing.T) {
	t.Parallel()
	w := newNamedWorld(t, 4, 4)
	if _, ok := w.linked(t, "Serie.Finta.S01.2160p.WEB-DL.x264.ITA-H", episodeFiles(1, 2, 3)); !ok {
		t.Fatal("setup: not linked")
	}
	w.known(t, true)
	w.check(t)
	w.ends(t, "H")
	w.season(t, "", "1080p", "P", 1, 4)
	w.search(t)
	w.known(t, true)
	w.check(t)
	w.blocks(t, "P")
	for d := 0; d < 14 && w.grabOf(t, "P").State != store.GrabHeld; d++ {
		w.days(t, 1)
	}
	w.days(t, 1)
	if s := w.states(t); w.grabOf(t, "P").State != store.GrabHeld || s[4] != store.StateNotFound {
		t.Fatalf("setup: want P held and E04 not found:\n%s", w.told(t))
	}
	w.ends(t, "P")
	if s := w.states(t); s[0] != store.StateSent || s[4] != "" && s[4] != store.StateSent || !slices.Contains(w.shown(t, 1), 4) {
		t.Errorf("want the season sent, E04 there and searched no more:\n%s", w.told(t))
	}
}
