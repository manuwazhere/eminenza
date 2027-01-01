package requests

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/tmdb"
)

// The automatic replacement of a download that gave only some episodes
// (message 548, 1): for the episodes of its files, and for nothing else.

// partialWorld is a season of n episodes whose downloads are made by the
// service itself, with an indexer that offers results.
type partialWorld struct {
	*largerEnv
	sw *showWorld
}

func newPartialWorld(t *testing.T, n int) *partialWorld {
	t.Helper()
	l := newLargerEnv(t, n)
	sd := tmdb.Season{Number: 1}
	for i := 1; i <= n; i++ {
		sd.Episodes = append(sd.Episodes, tmdb.Episode{Number: i, AirDate: l.now.AddDate(0, 0, i-100), Runtime: 50})
	}
	l.svc.TMDB = &fakeTMDB{show: tmdb.Show{Details: tmdb.Details{ID: 8, Title: "Serie Finta", OriginalTitle: "Serie Finta", OriginalLanguage: "it", Year: 2025},
		EpisodeRuntime: 50, Seasons: []tmdb.SeasonSummary{{Number: 1}}}, seasons: map[int]tmdb.Season{1: sd}}
	p := &partialWorld{l, &showWorld{swapEnv: l.swapEnv}}
	l.ix.search = func(indexer.Query) []indexer.Release { return p.sw.results }
	return p
}

// singles are episodes in the library at 1080p, one download each.
func (p *partialWorld) singles(t *testing.T, eps ...int) {
	t.Helper()
	for _, e := range eps {
		p.there(t, e, e, "1080p", "torrent")
	}
}

// gives completes a 720p pack with the episodes eps, and wants it partial.
func (p *partialWorld) gives(t *testing.T, eps ...int) store.Grab {
	t.Helper()
	g := p.grabOf(t, 0, 0, "720p", "torrent")
	var spans []string
	for _, e := range eps {
		spans = append(spans, span(e, e))
	}
	p.done(t, g, spans...)
	p.check(t)
	if g = p.grabNow(t, g.ID); g.State != store.GrabPartial {
		t.Fatalf("setup: the pack = %s %q, want partial", g.State, g.Note)
	}
	return g
}

func (p *partialWorld) upgrade(t *testing.T, episode int) UpgradeResult {
	t.Helper()
	res, err := p.svc.UpgradeItem(ctx, p.req.ID, 1, episode)
	if err != nil {
		t.Fatalf("UpgradeItem(1, %d): %v", episode, err)
	}
	return res
}

// rows are the episodes of the library rows of the season, as the scheduler
// makes them: the downloads below 1080p.
func (p *partialWorld) rows(t *testing.T) []int {
	t.Helper()
	grabs, err := p.st.LibraryGrabs(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var out []int
	for _, g := range grabs {
		if strings.Contains(g.Title, "1080p") {
			continue
		}
		if e, ok, err := LibraryEpisode(ctx, p.st, g); err != nil {
			t.Fatal(err)
		} else if ok {
			out = append(out, e)
		}
	}
	return out
}

// rounds runs n weeks: a round of the downloads and one of the library. No
// episode of before ever leaves the library.
func (p *partialWorld) rounds(t *testing.T, n int, before []int) {
	t.Helper()
	for i := range n {
		for range 2 {
			p.check(t)
		}
		for _, e := range p.rows(t) {
			p.upgrade(t, e)
		}
		p.noneLost(t, fmt.Sprintf("week %d", i+1), 1, before)
		p.now = p.now.Add(8 * 24 * time.Hour)
	}
}

func (p *partialWorld) wantOwners(t *testing.T, want string, ids ...any) {
	t.Helper()
	p.check(t)
	if got := p.owners(t); got != fmt.Sprintf(want, ids...) {
		t.Errorf("the library = %s, want %s", got, fmt.Sprintf(want, ids...))
	}
	p.noJournal(t, "at the end")
	p.noLeftovers(t, "at the end")
}

// allSent wants every episode sent, and the season with them.
func (p *partialWorld) allSent(t *testing.T) {
	t.Helper()
	for e, st := range p.states(t) {
		if st != store.StateSent {
			t.Errorf("the item %d = %s, want sent", e, st)
		}
	}
}

// The case of the message: E03 came from a 720p pack among 1080p episodes. It
// is searched as E03, and the 1080p E03 alone takes its place: not the pack
// nor the double, which would touch the others.
func TestAPartialIsReplacedForItsEpisodeOnly(t *testing.T) {
	t.Parallel()
	p := newPartialWorld(t, 5)
	p.singles(t, 1, 2, 4, 5)
	pack := p.gives(t, 1, 2, 3, 4, 5)
	p.wantOwners(t, "01:2 02:3 03:%d 04:4 05:5", pack.ID)
	if got := p.rows(t); !slices.Equal(got, []int{3}) {
		t.Fatalf("library rows = %v, want the one of E03", got)
	}
	// The key of its item, the season, is nobody's.
	if _, err := p.svc.UpgradeItem(ctx, p.req.ID, 1, 0); !errors.Is(err, ErrNoSuchItem) {
		t.Errorf("the season = %v, want no such item", err)
	}

	p.sw.results = []indexer.Release{up1080(""), up1080("E03E04")}
	if res := p.upgrade(t, 3); res.Status != UpgradeNotDone || res.Note != upgradeOthers || len(p.qbt.added) != 0 {
		t.Fatalf("with releases that touch the others: %+v, want nothing sent", res)
	}
	e3 := up1080("E03")
	p.sw.results = append(p.sw.results, e3)
	if res := p.upgrade(t, 3); res.Status != UpgradeSent || res.Release != e3.Title {
		t.Fatalf("result = %+v, want E03 sent", res)
	}
	if g := p.grabNow(t, pack.ID); g.State != store.GrabReplaced || !g.RemovePending {
		t.Errorf("the pack = %s, want waiting for the new one", g.State)
	}
	if got := p.rows(t); !slices.Equal(got, []int{3}) {
		t.Errorf("library rows with the swap to come = %v, want the same one", got)
	}
	if rows, err := p.st.Schedules(ctx, p.req.ID); err != nil || len(rows) != 1 || rows[0].Episode != 3 || rows[0].LastResult != ResultLibraryReplacing || rows[0].LastAt.Unix() != p.now.Unix() {
		t.Errorf("rows = %+v, %v; want the one of E03, from now", rows, err)
	}
	if res := p.upgrade(t, 3); res.Status != UpgradeWaits {
		t.Errorf("a second search meanwhile = %+v, want waiting", res)
	}
	p.sw.arrives(t, e3, "E03")
	p.wantOwners(t, "01:2 02:3 03:%d 04:4 05:5", p.sw.byTitle(t, e3.Title).ID)
	if g := p.grabNow(t, pack.ID); g.State != store.GrabReplaced || g.RemovePending || p.has(pack.InfoHash) {
		t.Errorf("the pack = %s, pending %v, in the client %v; want gone", g.State, g.RemovePending, p.has(pack.InfoHash))
	}
	p.allSent(t)
	p.rounds(t, 4, []int{1, 2, 3, 4, 5})
	if len(p.qbt.added) != 1 || len(p.rows(t)) != 0 {
		t.Errorf("weeks later: sent %d, rows %v; want nothing more", len(p.qbt.added), p.rows(t))
	}
}

// Two of them in a season, each with its own row and its own replacement: the
// first does not wait for the second, nor takes its episode, and the season
// stays all sent though the episode of a pack has no item of its own.
func TestTwoPartialsOfASeason(t *testing.T) {
	t.Parallel()
	p := newPartialWorld(t, 6)
	p.singles(t, 1, 2, 4, 6)
	a := p.gives(t, 1, 2, 3, 4) // lacks E05, searched again
	if st := p.states(t)[5]; st != store.StateRequested {
		t.Fatalf("setup: E05 = %s", st)
	}
	b := p.grabOf(t, 0, 0, "720p", "torrent")
	if err := p.st.DropUnsentEpisodes(ctx, p.req.ID, 1); err != nil { // as a pack sent does
		t.Fatal(err)
	}
	p.done(t, b, each(1, 6)...)
	p.wantOwners(t, "01:2 02:3 03:%d 04:4 05:%d 06:5", a.ID, b.ID)
	if got := p.rows(t); !slices.Equal(got, []int{3, 5}) {
		t.Fatalf("library rows = %v, want E03 and E05", got)
	}
	e3, e5 := up1080("E03"), up1080("E05")
	p.sw.results = []indexer.Release{e3, e5}
	if res := p.upgrade(t, 3); res.Status != UpgradeSent || res.Release != e3.Title {
		t.Fatalf("E03 = %+v", res)
	}
	if res := p.upgrade(t, 5); res.Status != UpgradeWaits || !res.Ceiling {
		t.Errorf("E05 with E03 under way = %+v, want one at a time", res)
	}
	p.sw.arrives(t, e3, "E03")
	p.allSent(t)
	if res := p.upgrade(t, 5); res.Status != UpgradeSent || res.Release != e5.Title {
		t.Fatalf("E05 = %+v", res)
	}
	p.sw.arrives(t, e5, "E05")
	p.wantOwners(t, "01:2 02:3 03:%d 04:4 05:%d 06:5", p.sw.byTitle(t, e3.Title).ID, p.sw.byTitle(t, e5.Title).ID)
	p.allSent(t)
}

// titled is a 720p E02-E04 of which E02 is not its own: a better one is there.
// Its row is the one of E03, the first episode it has.
func titled(t *testing.T) (p *partialWorld, e2, g store.Grab) {
	t.Helper()
	p = newPartialWorld(t, 4)
	p.singles(t, 1, 2)
	g = p.grabOf(t, 2, 4, "720p", "torrent")
	p.done(t, g, each(2, 4)...)
	p.check(t)
	if g = p.grabNow(t, g.ID); g.State != store.GrabPartial {
		t.Fatalf("setup: %s %q", g.State, g.Note)
	}
	p.wantOwners(t, "01:2 02:3 03:%d 04:%[1]d", g.ID)
	if err := p.st.SetItem(ctx, p.req.ID, 1, 0, store.StateSent, "tutti gli episodi inviati"); err != nil {
		t.Fatal(err)
	}
	return p, p.grabNow(t, 3), g
}

func TestAPartialWhoseFirstEpisodeIsAnothers(t *testing.T) {
	t.Parallel()
	t.Run("one release", func(t *testing.T) {
		p, e2, _ := titled(t)
		if got := p.rows(t); !slices.Equal(got, []int{3}) {
			t.Fatalf("library rows = %v, want the one of E03", got)
		}
		both := up1080("E03E04")
		p.sw.results = []indexer.Release{up1080("E02-E04"), up1080("E03"), both}
		if res := p.upgrade(t, 3); res.Status != UpgradeSent || res.Release != both.Title {
			t.Fatalf("result = %+v, want the one of E03 and E04 only", res)
		}
		p.sw.arrives(t, both, "E03", "E04")
		p.wantOwners(t, "01:2 02:%d 03:%d 04:%[2]d", e2.ID, p.sw.byTitle(t, both.Title).ID)
		p.allSent(t)
	})
	t.Run("two releases together", func(t *testing.T) {
		p, e2, old := titled(t)
		e3, e4 := up1080("E03"), up1080("E04")
		p.sw.results = []indexer.Release{up1080("E02-E04"), e3, e4}
		if res := p.upgrade(t, 3); res.Status != UpgradeSent || len(p.qbt.added) != 2 {
			t.Fatalf("result = %+v, sent %d; want the two", res, len(p.qbt.added))
		}
		p.sw.arrives(t, e4, "E04")
		p.check(t)
		p.wantOwners(t, "01:2 02:%d 03:%d 04:%[2]d", e2.ID, old.ID) // whole until both are there
		p.sw.arrives(t, e3, "E03")
		p.wantOwners(t, "01:2 02:%d 03:%d 04:%d", e2.ID, p.sw.byTitle(t, e3.Title).ID, p.sw.byTitle(t, e4.Title).ID)
		if g := p.grabNow(t, old.ID); g.State != store.GrabReplaced || p.has(old.InfoHash) {
			t.Errorf("the old one = %s, in the client %v", g.State, p.has(old.InfoHash))
		}
		p.allSent(t)
	})
	t.Run("not all in seven days", func(t *testing.T) {
		p, e2, old := titled(t)
		e3, e4 := up1080("E03"), up1080("E04")
		p.sw.results = []indexer.Release{e3, e4}
		p.upgrade(t, 3)
		p.sw.arrives(t, e3, "E03")
		p.now = p.now.Add(GroupWait + time.Hour)
		p.check(t)
		p.wantOwners(t, "01:2 02:%d 03:%d 04:%[2]d", e2.ID, old.ID)
		if g := p.grabNow(t, old.ID); g.State != store.GrabPartial {
			t.Errorf("the old one = %s, want partial as before", g.State)
		}
	})
}

// The file of the new one cannot be placed: the old one is partial
// again, with its file, and the weeks after send nothing more.
func TestAPartialWhoseReplacementFailsIsPartialAgain(t *testing.T) {
	t.Parallel()
	p := newPartialWorld(t, 4)
	p.singles(t, 1, 2, 4)
	pack := p.gives(t, 1, 2, 3, 4)
	e3 := up1080("E03")
	p.sw.results = []indexer.Release{e3}
	if res := p.upgrade(t, 3); res.Status != UpgradeSent {
		t.Fatalf("result = %+v", res)
	}
	p.sw.completeSent(t, e3.InfoHash, map[string]string{"A/Serie.Finta.S01E03.mkv": "NEW"})
	if err := os.Remove(filepath.Join(p.downloads(), "A", "Serie.Finta.S01E03.mkv")); err != nil {
		t.Fatal(err)
	}
	p.rounds(t, 5, []int{1, 2, 3, 4})
	if g := p.grabNow(t, pack.ID); g.State != store.GrabPartial || g.RemovePending || !p.has(pack.InfoHash) {
		t.Errorf("the pack = %s, pending %v, in the client %v; want partial, as before", g.State, g.RemovePending, p.has(pack.InfoHash))
	}
	if g := p.sw.byTitle(t, e3.Title); g.State != store.GrabImportFailed {
		t.Errorf("the new one = %s %q", g.State, g.Note)
	}
	// As with an imported one, a person decides about the failed one first: it
	// is no group on its way.
	p.sw.results = append(p.sw.results, rel("Serie.Finta.S01E03.1080p.WEB-DL.x264.ITA-ALTRA", 2*gib, 10))
	if res := p.upgrade(t, 3); res.Status != UpgradeNotDone || res.Note != upgradeNotImported {
		t.Errorf("another release after the failure = %+v, want not done", res)
	}
	if len(p.qbt.added) != 1 {
		t.Errorf("sent %d, want one", len(p.qbt.added))
	}
	p.wantOwners(t, "01:2 02:3 03:%d 04:4", pack.ID)
}

// A pack takes the place of a partial one only when it is the only download of
// a season that is over; the episodes it was sent for and does not have are
// searched again, and so are they when it goes without being imported.
func TestAPackInPlaceOfAPartialOne(t *testing.T) {
	t.Parallel()
	big := up1080("")
	start := func(t *testing.T) (*partialWorld, store.Grab) {
		p := newPartialWorld(t, 4)
		old := p.gives(t, 1, 2, 3)
		if st := p.states(t); st[4] != store.StateRequested || st[1] != store.StateSent {
			t.Fatalf("setup: items = %v", st)
		}
		p.sw.results = []indexer.Release{big}
		return p, old
	}
	sent := func(t *testing.T) (*partialWorld, store.Grab) {
		p, old := start(t)
		if res := p.upgrade(t, 1); res.Status != UpgradeSent || res.Release != big.Title {
			t.Fatalf("result = %+v, want the pack", res)
		}
		return p, old
	}
	t.Run("whole", func(t *testing.T) {
		p, _ := sent(t)
		p.sw.arrives(t, big, each(1, 4)...)
		p.wantOwners(t, "01:%d 02:%[1]d 03:%[1]d 04:%[1]d", p.sw.byTitle(t, big.Title).ID)
		p.allSent(t)
	})
	t.Run("without the missing one", func(t *testing.T) {
		p, _ := sent(t)
		p.sw.arrives(t, big, each(1, 3)...)
		g := p.sw.byTitle(t, big.Title)
		p.wantOwners(t, "01:%d 02:%[1]d 03:%[1]d", g.ID)
		if st := p.states(t); g.State != store.GrabPartial || UpgradeStopped(g) || st[4] != store.StateRequested || st[0] != store.StatePartial || st[3] != store.StateSent {
			t.Errorf("the pack = %s %q, items %v; want partial and E04 to search", g.State, g.Note, st)
		}
	})
	for _, c := range []struct{ name, hand, note string }{
		{"and a choice by hand not imported", "Serie.Finta.S01.2160p.WEB-DL.x264.ITA-HAND", replaceUndoneNote},
		{"and a choice by hand without one of them", "Serie.Finta.S01.2160p.WEB-DL.x264.ITA-HAND", lackedOldNote},
	} {
		// It took the place of the old one, and stays when another chosen by
		// hand does not take its own: nothing is stopped (message 550, 2).
		t.Run("without the missing one, "+c.name, func(t *testing.T) {
			p, _ := sent(t)
			p.sw.arrives(t, big, each(1, 3)...)
			g := p.sw.byTitle(t, big.Title)
			plan, err := p.adoptPlan(t, c.hand, nil)
			if err != nil {
				t.Fatal(err)
			}
			res, err := p.svc.Adopt(ctx, plan)
			if err != nil {
				t.Fatal(err)
			}
			files := map[string]string{res.Grab.Title + "/Serie.Finta.S01E04.mkv": "E04"}
			if c.note == replaceUndoneNote {
				files = map[string]string{res.Grab.Title + "/uno.mkv": "1", res.Grab.Title + "/due.mkv": "2"}
			}
			p.complete(t, res.Grab.InfoHash, files)
			p.check(t)
			g = p.grabNow(t, g.ID)
			if g.State != store.GrabPartial || g.Note != c.note || UpgradeStopped(g) {
				t.Errorf("the replacement = %s %q, stopped %v; want partial with %q, not stopped", g.State, g.Note, UpgradeStopped(g), c.note)
			}
		})
	}
	t.Run("without one of the old", func(t *testing.T) {
		p, old := sent(t)
		p.sw.arrives(t, big, "E01", "E02", "E04")
		p.check(t)
		p.wantOwners(t, "01:%d 02:%[1]d 03:%[1]d", old.ID)
		if g := p.grabNow(t, old.ID); g.State != store.GrabPartial {
			t.Errorf("the old one = %s", g.State)
		}
	})
	t.Run("closed", func(t *testing.T) {
		p, old := sent(t)
		if err := p.st.SetGrabState(ctx, p.sw.byTitle(t, big.Title).ID, store.GrabStalled); err != nil {
			t.Fatal(err)
		}
		if closed, err := p.svc.CloseUpgrade(ctx, p.req.ID, p.sw.byTitle(t, big.Title).ID); err != nil || !closed {
			t.Fatalf("CloseUpgrade = %v, %v", closed, err)
		}
		if st := p.states(t); st[4] != store.StateRequested || st[0] != store.StatePartial || st[1] != store.StateSent {
			t.Errorf("items = %v, want E04 searched again", st)
		}
		if g := p.grabNow(t, old.ID); g.State != store.GrabPartial {
			t.Errorf("the old one = %s", g.State)
		}
	})
	t.Run("cancelled by hand", func(t *testing.T) {
		p, _ := sent(t)
		p.now = p.now.Add(3 * time.Hour)
		plan, err := p.svc.PlanCancel(ctx, p.req.ID, p.sw.byTitle(t, big.Title).ID)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := p.svc.CancelReplacement(ctx, p.req.ID, plan.Grab.ID, plan); err != nil {
			t.Fatal(err)
		}
		if st := p.states(t); st[4] != store.StateRequested || st[1] != store.StateSent {
			t.Errorf("items = %v, want E04 searched again", st)
		}
		if row, err := p.st.Schedule(ctx, p.req.ID, 1, 1); err != nil || row.Kind != store.ScheduleLibrary || row.LastAt.Unix() != p.now.Unix() {
			t.Errorf("row of E01 = %+v, %v; want put off from now", row, err)
		}
	})
	t.Run("with another download in the season", func(t *testing.T) {
		p, _ := start(t)
		p.singles(t, 4)
		if res := p.upgrade(t, 1); res.Status != UpgradeNone || len(p.qbt.added) != 0 {
			t.Errorf("result = %+v, want nothing", res)
		}
	})
	t.Run("season not over", func(t *testing.T) {
		p, _ := start(t)
		sd := p.svc.TMDB.(*fakeTMDB).seasons[1]
		sd.Episodes = append(sd.Episodes, tmdb.Episode{Number: 5, AirDate: p.now.AddDate(0, 0, 7), Runtime: 50})
		p.svc.TMDB.(*fakeTMDB).seasons[1] = sd
		if res := p.upgrade(t, 1); res.Status != UpgradeNone || len(p.qbt.added) != 0 {
			t.Errorf("result = %+v, want nothing", res)
		}
	})
}

// The files of the library do not say their episodes: no row, and nothing is
// ever sent for it.
func TestAPartialThatCannotBeReadIsLeft(t *testing.T) {
	t.Parallel()
	p := newPartialWorld(t, 3)
	g := p.grab(t, 1, 0, "Serie.Finta.S01.720p.WEB-DL.x264.ITA-OLD", store.GrabPartial)
	p.oldFile(t, g, p.im.TVDir+"/Serie Finta (2025)/Season 01/la terza.mkv", "OLD", 1, 3)
	p.sw.results = []indexer.Release{up1080("E03"), up1080("")}
	if got := p.rows(t); len(got) != 0 {
		t.Errorf("library rows = %v, want none", got)
	}
	for _, e := range []int{0, 3} {
		if _, err := p.svc.UpgradeItem(ctx, p.req.ID, 1, e); !errors.Is(err, ErrNoSuchItem) {
			t.Errorf("the item %d = %v, want no such item", e, err)
		}
	}
	p.untouched(t)
}

// A whole 720p pack is not made better by its episodes one by one (decided by
// the user, message 548, 1).
func TestAWholePackIsNotReplacedByEpisodes(t *testing.T) {
	t.Parallel()
	p := newPartialWorld(t, 3)
	pack := p.grabOf(t, 0, 0, "720p", "torrent")
	p.done(t, pack, each(1, 3)...)
	p.check(t)
	if g := p.grabNow(t, pack.ID); g.State != store.GrabImported {
		t.Fatalf("setup: %s", g.State)
	}
	p.sw.results = []indexer.Release{up1080("E01"), up1080("E02"), up1080("E03")}
	if res := p.upgrade(t, 0); res.Status != UpgradeNone || len(p.qbt.added) != 0 {
		t.Errorf("result = %+v, sent %d; want nothing", res, len(p.qbt.added))
	}
}

// Cut after every step of the swap, and of the two of a group: another
// service goes on, no episode ever leaves the library, and the end is the one
// of a replacement with no cut.
func TestAPartialCutAfterEveryStep(t *testing.T) {
	t.Parallel()
	all := []int{1, 2, 3, 4}
	single := func(t *testing.T) *partialWorld {
		p := newPartialWorld(t, 4)
		p.singles(t, 1, 2, 4)
		p.gives(t, 1, 2, 3, 4)
		e3 := up1080("E03")
		p.sw.results = []indexer.Release{e3}
		if res := p.upgrade(t, 3); res.Status != UpgradeSent {
			t.Fatalf("setup: %+v", res)
		}
		p.sw.completeSent(t, e3.InfoHash, map[string]string{"A/Serie.Finta.S01E03.mkv": "NEW"})
		return p
	}
	group := func(t *testing.T) *partialWorld {
		p, _, _ := titled(t)
		e3, e4 := up1080("E03"), up1080("E04")
		p.sw.results = []indexer.Release{e3, e4}
		if res := p.upgrade(t, 3); res.Status != UpgradeSent {
			t.Fatalf("setup: %+v", res)
		}
		p.sw.completeSent(t, e3.InfoHash, map[string]string{"A/Serie.Finta.S01E03.mkv": "NEW"})
		p.sw.completeSent(t, e4.InfoHash, map[string]string{"B/Serie.Finta.S01E04.mkv": "NEW"})
		return p
	}
	for name, build := range map[string]func(*testing.T) *partialWorld{"single": single, "group": group} {
		ref := build(t)
		var steps []string
		ref.svc.swapStep = func(step string, n int) error { steps = append(steps, fmt.Sprint(step, n)); return nil }
		ref.check(t)
		ref.check(t)
		want := ref.owners(t)
		if n := map[string]int{"single": 1, "group": 2}[name]; len(steps) < 5*n {
			t.Fatalf("%s: steps = %v", name, steps)
		}
		for k, step := range steps {
			t.Run(fmt.Sprintf("%s/%d %s", name, k, step), func(t *testing.T) {
				p := build(t)
				i := 0
				p.svc.swapStep = func(string, int) error {
					if i++; i == k+1 {
						return errors.New("cut here")
					}
					return nil
				}
				p.svc.Check(ctx, false) // cut
				p.noneLost(t, "at the cut", 1, all)
				svc := p.fresh()
				svc.Profile = p.svc.Profile
				for range 4 {
					if _, err := svc.Check(ctx, false); err != nil {
						t.Fatal(err)
					}
					p.noneLost(t, "after a round", 1, all)
				}
				if got := p.owners(t); got != want {
					t.Errorf("at the end = %s, want %s", got, want)
				}
				if len(p.rows(t)) != 0 {
					t.Errorf("library rows = %v, want none", p.rows(t))
				}
				p.noLeftovers(t, "at the end")
				p.noJournal(t, "at the end")
				p.allSent(t)
			})
		}
	}
}
