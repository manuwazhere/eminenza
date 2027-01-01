package requests

import (
	"context"
	"database/sql"
	"errors"
	"testing"

	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/store"
)

// MAX_BITRATE (message 646, 1): each place that looks at a size limit looks at
// the one of now, with no restart. A test for each: the search, the choice for a
// season, a pack held, a larger release that overlaps, the automatic upgrades.

func at(mbit float64) func(context.Context) (float64, bool, error) {
	return func(context.Context) (float64, bool, error) { return mbit, true, nil }
}

func notSet(context.Context) (float64, bool, error) { return 0, false, nil }

func sizeOf(t *testing.T, st *store.Store, g store.Grab, size int64) {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+st.Path())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`UPDATE grabs SET size = ? WHERE id = ?`, size, g.ID); err != nil {
		t.Fatal(err)
	}
}

// Without a value the profile is the very same, not a copy.
func TestWithoutAMaxBitrateTheProfileIsItself(t *testing.T) {
	t.Parallel()
	p := maxProfile(t)
	s := &Service{Profile: p}
	for _, f := range []func(context.Context) (float64, bool, error){nil, notSet} {
		s.MaxBitrate = f
		if got, err := s.profileNow(ctx); got != p || err != nil {
			t.Errorf("a profile worked out again (%v)", err)
		}
	}
	s.MaxBitrate = func(context.Context) (float64, bool, error) { return 0, false, errors.New("no") }
	if _, err := s.profileNow(ctx); err == nil {
		t.Error("an error of the settings is lost")
	}
	if got, err := (&Service{MaxBitrate: at(5)}).profileNow(ctx); got != nil || err != nil {
		t.Errorf("no profile = %v, %v", got, err)
	}
}

func TestTheSearchHasTheBitrateOfNow(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	small := rel("Il.Nome.Della.Rosa.1986.ITA.1080p.WEB-DL.x264-AAA", gibs(5), 1)
	big := rel("Il.Nome.Della.Rosa.1986.ITA.1080p.BluRay.x264-BBB", gibs(10), 99)
	e.ix.search = func(indexer.Query) []indexer.Release { return []indexer.Release{big, small} }
	req := e.movieRequest(t)
	for _, c := range []struct {
		now  func(context.Context) (float64, bool, error)
		want string
	}{{notSet, big.Title}, {at(7), small.Title}, {at(0), big.Title}} { // 10 GiB in 131 minutes are 10,9 Mbit/s
		e.svc.MaxBitrate = c.now
		res, err := e.svc.Process(ctx, req.ID, true)
		if err != nil {
			t.Fatal(err)
		}
		if got := res.Outcomes[0].Picks[0].Release.Title; got != c.want {
			t.Errorf("picked %s, want %s", got, c.want)
		}
	}
}

func TestTheChoiceForASeasonHasTheBitrateOfNow(t *testing.T) {
	t.Parallel()
	w := newWorld(t, 3, 3)
	pack := store.Grab{Title: "Serie.Finta.S01.1080p.WEB-DL.x264.ITA-GRP", Size: 9 << 30, Season: 1} // 8,6 Mbit/s
	for _, c := range []struct {
		now  func(context.Context) (float64, bool, error)
		want error
	}{{notSet, nil}, {at(5), errTooLarge}, {at(0), nil}} {
		w.svc.MaxBitrate = c.now
		v, err := (&run{Service: w.svc, req: w.req}).viewOf(ctx, 1, 0)
		if err != nil {
			t.Fatal(err)
		}
		if got := v.limits(pack, nil); got != c.want {
			t.Errorf("limits = %v, want %v", got, c.want)
		}
	}
}

// A pack below 1080p, twice as large as the episodes there: within the limit it
// takes the season, over it (and they are not) it does not.
func TestAHeldPackHasTheBitrateOfNow(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		now  func(context.Context) (float64, bool, error)
		want store.GrabState
	}{{notSet, store.GrabImported}, {at(9), store.GrabReplaced}} { // 720p: 1,6 GiB an episode of 50 minutes
		h := newWorseHeldEnv(t, "it")
		h.svc.MaxBitrate = c.now
		sizeOf(t, h.st, h.pack, 6<<30)
		for i := 1; i <= 3; i++ {
			h.imported(t, i, ep720(i), "torrent")
		}
		h.completeAll(t)
		h.pack = h.grabNow(t, h.pack.ID)
		if got := h.packCheck(t).Grab.State; got != c.want {
			t.Errorf("pack = %s, want %s", got, c.want)
		}
	}
}

func TestALargerReleaseThatOverlapsHasTheBitrateOfNow(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		now  func(context.Context) (float64, bool, error)
		want bool
	}{{notSet, true}, {at(9), false}} {
		l := newLargerEnv(t, 2)
		l.svc.MaxBitrate = c.now
		old := l.there(t, 1, 1, "720p", "torrent")
		g := l.grabOf(t, 1, 2, "720p", "torrent")
		sizeOf(t, l.st, g, 4<<30)
		l.done(t, g, each(1, 2)...)
		l.check(t)
		if got := l.grabNow(t, old.ID).State != store.GrabImported; got != c.want {
			t.Errorf("the episode replaced = %v, want %v: %s", got, c.want, l.owners(t))
		}
	}
}

func TestAnAutomaticUpgradeHasTheBitrateOfNow(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		now  func(context.Context) (float64, bool, error)
		want UpgradeStatus
	}{{notSet, UpgradeSent}, {at(2), UpgradeNone}} { // 4 GiB in 131 minutes are 4,4 Mbit/s
		uw := newUpgradeWorld(t)
		uw.svc.MaxBitrate = c.now
		uw.offer(rel(upNew1080b, 4*gib, 10))
		if got := uw.upgrade(t); got.Status != c.want {
			t.Errorf("%+v, want %v", got, c.want)
		}
	}
}
