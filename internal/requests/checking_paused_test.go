package requests

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"sync"
	"testing"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/download/downloadtest"
	"github.com/manuwazhere/eminenza/internal/store"
)

// checkingEngine makes the fake qBittorrent the embedded engine as the
// requests see it: seeding to a minimum ratio of 1 (the fake gives no
// ratio: 0), the torrents in check shown as the engine shows them (Checking,
// paused, queued or settling) and every removal and retirement noted, Delete and
// DeleteIncomplete going to the fake. DeleteIncomplete answers as the
// guard of the engine: ErrChecking for one being checked, or for any when
// guard is set (a check started after the last look), ErrBecameComplete
// when becomes is set.
type checkingEngine struct {
	Torrents
	mu       sync.Mutex
	checking map[string]bool
	paused   bool
	queued   bool
	guard    bool
	becomes  bool
	calls    []string
}

func newCheckingEngine(inner Torrents, paused bool, hashes ...string) *checkingEngine {
	c := &checkingEngine{Torrents: inner, paused: paused, checking: map[string]bool{}}
	for _, h := range hashes {
		c.checking[h] = true
	}
	return c
}

func (c *checkingEngine) shown(t download.Torrent) download.Torrent {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.checking[t.Hash] {
		t.Checking, t.State, t.Detail = true, download.StateSettling, "checking"
		if c.paused {
			t.State, t.Detail = download.StatePaused, "paused"
		}
		if c.queued {
			t.State, t.Detail = download.StateQueued, "queued"
		}
	}
	return t
}

// done ends the check of a torrent.
func (c *checkingEngine) done(hash string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.checking, hash)
}

func (c *checkingEngine) note(s string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.calls = append(c.calls, s)
}

func (c *checkingEngine) called() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.calls...)
}

func (c *checkingEngine) Get(ctx context.Context, hash string) (download.Torrent, error) {
	t, err := c.Torrents.Get(ctx, hash)
	return c.shown(t), err
}

func (c *checkingEngine) List(ctx context.Context) ([]download.Torrent, error) {
	ts, err := c.Torrents.List(ctx)
	for i := range ts {
		ts[i] = c.shown(ts[i])
	}
	return ts, err
}

func (c *checkingEngine) SeedRatios() (float64, float64) { return 1, 0 }

func (c *checkingEngine) Retire(_ context.Context, hash string) error {
	c.note("retire " + hash)
	return nil
}

func (c *checkingEngine) Delete(ctx context.Context, hash string, files bool) error {
	c.note(fmt.Sprintf("delete %s %v", hash, files))
	return c.Torrents.Delete(ctx, hash, files)
}

func (c *checkingEngine) DeleteIncomplete(ctx context.Context, hash string, files bool) error {
	c.mu.Lock()
	checking, guard, becomes := c.checking[hash], c.guard, c.becomes
	c.mu.Unlock()
	switch {
	case checking || guard:
		return fmt.Errorf("delete torrent %s: %w", hash, download.ErrChecking)
	case becomes:
		return fmt.Errorf("delete torrent %s: %w", hash, download.ErrBecameComplete)
	}
	c.note(fmt.Sprintf("incomplete %s %v", hash, files))
	return c.Torrents.Delete(ctx, hash, files)
}

// complete makes the torrent of the fake qBittorrent complete.
func (e *adoptEnv) complete(hash string) {
	e.qbt.Lock()
	defer e.qbt.Unlock()
	for i := range e.qbt.Entries {
		if e.qbt.Entries[i].Hash == hash {
			e.qbt.Entries[i].Progress, e.qbt.Entries[i].State = 1, download.StateActive
		}
	}
}

// both runs a test with a torrent being checked shown settling and shown
// paused (a torrent paused checks its pieces too).
func both(t *testing.T, f func(t *testing.T, paused bool)) {
	t.Run("settling", func(t *testing.T) { f(t, false) })
	t.Run("paused", func(t *testing.T) { f(t, true) })
}

// The deletion of a request whose torrent is being checked: nothing is
// decided, nothing removed, files untouched; at the end of the check, at
// 100%, it is left to seed to the minimum.
func TestDeleteOfATorrentBeingChecked(t *testing.T) {
	t.Parallel()
	both(t, func(t *testing.T, paused bool) {
		e := newDeleteEnv(t, downloadtest.Ours(download.Torrent{Hash: hash('a'), State: download.StateActive, Progress: .4, ContentPath: savePath + "/Film"}))
		id := e.request(t, 1, hash('a'))
		c := newCheckingEngine(e.d.Torrents.(Torrents), paused, hash('a'))
		e.d.Torrents = c
		ctx := context.Background()
		plan, err := e.d.Plan(ctx, id, DeleteAll)
		if err != nil {
			t.Fatal(err)
		}
		if tp := plan.Torrents[0]; !tp.Checking || tp.Remove || tp.Retire || tp.DeleteFiles {
			t.Fatalf("plan = %+v, want nothing decided", tp)
		}
		if _, err := e.d.Execute(ctx, plan); !errors.Is(err, ErrTorrentChecking) {
			t.Fatalf("Execute = %v, want ErrTorrentChecking", err)
		}
		if len(c.called()) != 0 || len(e.qbt.deletes) != 0 || !e.exists(t, id) {
			t.Fatalf("calls %v, deletes %v: want nothing done", c.called(), e.qbt.deletes)
		}
		c.done(hash('a'))
		e.qbt.Lock()
		e.qbt.Entries[0].Progress, e.qbt.Entries[0].State = 1, download.StateActive
		e.qbt.Unlock()
		plan, err = e.d.Plan(ctx, id, DeleteAll)
		if err != nil {
			t.Fatal(err)
		}
		out, err := e.d.Execute(ctx, plan)
		if err != nil {
			t.Fatal(err)
		}
		if o := out.Torrents[0]; !o.Retired || o.Removed {
			t.Errorf("outcome = %+v, want left to seed", o)
		}
		if got := c.called(); len(got) != 1 || got[0] != "retire "+hash('a') {
			t.Errorf("calls = %v, want retire only", got)
		}
	})
}

// A check that starts between the last look and the removal: the guard of
// the engine refuses, and the deletion removes nothing.
func TestDeleteRefusedByTheGuardOfTheEngine(t *testing.T) {
	t.Parallel()
	e := newDeleteEnv(t, downloadtest.Ours(download.Torrent{Hash: hash('a'), State: download.StateActive, Progress: .4, ContentPath: savePath + "/Film"}))
	id := e.request(t, 1, hash('a'))
	c := newCheckingEngine(e.d.Torrents.(Torrents), true)
	c.guard = true
	e.d.Torrents = c
	ctx := context.Background()
	plan, err := e.d.Plan(ctx, id, DeleteAll)
	if err != nil {
		t.Fatal(err)
	}
	out, _ := e.d.Execute(ctx, plan)
	if len(out.Torrents) != 1 || !errors.Is(out.Torrents[0].Err, ErrTorrentChecking) || out.Torrents[0].Removed {
		t.Errorf("outcome = %+v, want refused while checked", out.Torrents)
	}
	if len(c.called()) != 0 || len(e.qbt.deletes) != 0 {
		t.Errorf("calls %v, deletes %v: want nothing removed", c.called(), e.qbt.deletes)
	}
}

// A replacement whose old torrent is being checked is refused at the plan,
// paused or not.
func TestReplaceOfATorrentBeingChecked(t *testing.T) {
	t.Parallel()
	both(t, func(t *testing.T, paused bool) {
		e := newAdoptEnv(t)
		ctx := context.Background()
		old := e.ours(movieName, 0.4)
		e.st.AddGrab(ctx, store.Grab{RequestID: e.movie.ID, ReleaseID: old, InfoHash: old, Title: movieName, Method: "torrent"})
		e.st.SetItem(ctx, e.movie.ID, 0, 0, store.StateSent, "")
		newer := e.ours("Il.Nome.Della.Rosa.1986.720p.BluRay.x264.ITA-ALTRO", 0.2)
		c := newCheckingEngine(e.svc.Torrents, paused, old)
		e.svc.Torrents = c
		if _, err := e.svc.PlanAdopt(ctx, AdoptRequest{RequestID: e.movie.ID, Hash: newer, Replace: true}); !errors.Is(err, ErrTorrentChecking) {
			t.Fatalf("PlanAdopt = %v, want ErrTorrentChecking", err)
		}
		if len(c.called()) != 0 {
			t.Errorf("calls = %v", c.called())
		}
		e.untouched(t)
	})
}

// A replacement planned with the old torrent not complete, refused by the
// guard of the engine at the removal (a check started meanwhile): nothing
// removed, the mark stays, the result and the note say the monitor
// completes it; the monitor does, once the check is over, at 100%, leaving
// it to seed.
func TestReplaceRefusedByTheGuardLeavesItToTheMonitor(t *testing.T) {
	t.Parallel()
	e := newAdoptEnv(t)
	ctx := context.Background()
	old := e.ours(movieName, 0.4)
	e.st.AddGrab(ctx, store.Grab{RequestID: e.movie.ID, ReleaseID: old, InfoHash: old, Title: movieName, Method: "torrent"})
	e.st.SetItem(ctx, e.movie.ID, 0, 0, store.StateSent, "")
	newer := e.ours("Il.Nome.Della.Rosa.1986.720p.BluRay.x264.ITA-ALTRO", 0.2)
	c := newCheckingEngine(e.svc.Torrents, true)
	e.svc.Torrents = c
	plan, err := e.svc.PlanAdopt(ctx, AdoptRequest{RequestID: e.movie.ID, Hash: newer, Replace: true})
	if err != nil {
		t.Fatal(err)
	}
	c.mu.Lock()
	c.guard = true
	c.mu.Unlock()
	res, err := e.svc.Adopt(ctx, plan)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Checking) != 1 || len(res.NotRemoved) != 0 || len(res.Removed) != 0 {
		t.Errorf("result = %+v, want the old one left to the monitor", res)
	}
	if len(c.called()) != 0 || len(e.qbt.deletes) != 0 {
		t.Fatalf("calls %v, deletes %v: want nothing removed", c.called(), e.qbt.deletes)
	}
	if p := e.pending(t); len(p) != 1 || !strings.Contains(p[0].Note, "lo toglie il monitor a controllo finito") {
		t.Fatalf("pending = %+v, want the mark kept", p)
	}
	c.mu.Lock()
	c.guard = false
	c.mu.Unlock()
	e.complete(old)
	if _, err := e.svc.Check(ctx, false); err != nil {
		t.Fatal(err)
	}
	if got := c.called(); len(got) != 1 || got[0] != "retire "+old {
		t.Errorf("calls = %v, want retire only", got)
	}
	if p := e.pending(t); len(p) != 0 {
		t.Errorf("pending = %+v, want none", p)
	}
}

// A replacement planned with the old torrent not complete, which completes
// before its removal: decided again with the default, left to seed to the
// minimum, never removed by force.
func TestReplaceOfATorrentThatCompletedMeanwhile(t *testing.T) {
	t.Parallel()
	e := newAdoptEnv(t)
	ctx := context.Background()
	old := e.ours(movieName, 0.4)
	e.st.AddGrab(ctx, store.Grab{RequestID: e.movie.ID, ReleaseID: old, InfoHash: old, Title: movieName, Method: "torrent"})
	e.st.SetItem(ctx, e.movie.ID, 0, 0, store.StateSent, "")
	newer := e.ours("Il.Nome.Della.Rosa.1986.720p.BluRay.x264.ITA-ALTRO", 0.2)
	c := newCheckingEngine(e.svc.Torrents, false)
	c.becomes = true
	e.svc.Torrents = &completingAtRemoval{checkingEngine: c, e: e, hash: old}
	plan, err := e.svc.PlanAdopt(ctx, AdoptRequest{RequestID: e.movie.ID, Hash: newer, Replace: true})
	if err != nil {
		t.Fatal(err)
	}
	res, err := e.svc.Adopt(ctx, plan)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Retired) != 1 || len(res.Removed) != 0 {
		t.Errorf("result = %+v, want the old one left to seed", res)
	}
	if got := c.called(); len(got) != 1 || got[0] != "retire "+old || len(e.qbt.deletes) != 0 {
		t.Errorf("calls = %v, deletes %v, want retire only", got, e.qbt.deletes)
	}
	gs, _ := e.st.Grabs(ctx, e.movie.ID)
	for _, g := range gs {
		if g.InfoHash == old && !strings.Contains(g.Note, "completato nel frattempo") {
			t.Errorf("note = %q", g.Note)
		}
	}
}

// The monitor completes a replacement cut halfway whose old torrent is
// being checked (after the crash that cut it, paused or not): nothing is
// done, the mark stays, the log tells it once; at a round after the check,
// at 100%, the old torrent is left to seed.
func TestMonitorWaitsForTheCheckOfAReplacement(t *testing.T) {
	t.Parallel()
	both(t, func(t *testing.T, paused bool) {
		e := newAdoptEnv(t)
		var logged bytes.Buffer
		e.svc.Log = slog.New(slog.NewTextHandler(&logged, nil))
		old, oldHash := cutReplacement(t, e)
		c := newCheckingEngine(e.svc.Torrents, paused, oldHash)
		e.svc.Torrents = c
		ctx := context.Background()
		for range 2 {
			if _, err := e.svc.Check(ctx, false); err != nil {
				t.Fatal(err)
			}
		}
		if len(c.called()) != 0 || len(e.qbt.deletes) != 0 {
			t.Fatalf("calls %v, deletes %v: want nothing done while checked", c.called(), e.qbt.deletes)
		}
		if p := e.pending(t); len(p) != 1 || p[0].ID != old.ID {
			t.Fatalf("pending = %+v, want the mark kept", p)
		}
		if n := strings.Count(logged.String(), "the old torrent is being checked"); n != 1 {
			t.Errorf("told %d times, want once:\n%s", n, logged.String())
		}
		if strings.Contains(logged.String(), "level=ERROR") {
			t.Errorf("an error logged:\n%s", logged.String())
		}
		c.done(oldHash)
		e.complete(oldHash)
		if _, err := e.svc.Check(ctx, false); err != nil {
			t.Fatal(err)
		}
		if got := c.called(); len(got) != 1 || got[0] != "retire "+oldHash {
			t.Errorf("calls = %v, want retire only", got)
		}
		if p := e.pending(t); len(p) != 0 {
			t.Errorf("pending = %+v, want none", p)
		}
		gs, _ := e.st.Grabs(ctx, e.movie.ID)
		if !strings.Contains(gs[0].Note, "resta a seminare fino al minimo") {
			t.Errorf("note = %q", gs[0].Note)
		}
	})
}

// The monitor completes a replacement cut halfway with the old torrent not
// complete: it goes with DeleteIncomplete; if it completed meanwhile, it
// is left to seed.
func TestMonitorReplacementGoesAsNotComplete(t *testing.T) {
	t.Parallel()
	t.Run("not complete", func(t *testing.T) {
		e := newAdoptEnv(t)
		_, oldHash := cutReplacement(t, e)
		c := newCheckingEngine(e.svc.Torrents, false)
		e.svc.Torrents = c
		if _, err := e.svc.Check(context.Background(), false); err != nil {
			t.Fatal(err)
		}
		if got := c.called(); len(got) != 1 || got[0] != "incomplete "+oldHash+" true" {
			t.Errorf("calls = %v, want DeleteIncomplete", got)
		}
	})
	t.Run("completed meanwhile", func(t *testing.T) {
		e := newAdoptEnv(t)
		_, oldHash := cutReplacement(t, e)
		c := newCheckingEngine(e.svc.Torrents, false)
		c.becomes = true
		// Read as not complete, complete at the removal: DeleteIncomplete
		// refuses, the read after it sees it complete.
		e.svc.Torrents = &completingAtRemoval{checkingEngine: c, e: e, hash: oldHash}
		if _, err := e.svc.Check(context.Background(), false); err != nil {
			t.Fatal(err)
		}
		if got := c.called(); len(got) != 1 || got[0] != "retire "+oldHash || len(e.qbt.deletes) != 0 {
			t.Errorf("calls = %v, deletes %v, want retire only", got, e.qbt.deletes)
		}
		if p := e.pending(t); len(p) != 0 {
			t.Errorf("pending = %+v, want none", p)
		}
	})
}

// completingAtRemoval completes the torrent in the fake qBittorrent when
// DeleteIncomplete is asked, as a last piece checked just then.
type completingAtRemoval struct {
	*checkingEngine
	e    *adoptEnv
	hash string
}

func (c *completingAtRemoval) DeleteIncomplete(ctx context.Context, hash string, files bool) error {
	c.e.complete(c.hash)
	return c.checkingEngine.DeleteIncomplete(ctx, hash, files)
}

// An orphan being checked: the plan decides nothing (no files, no choice)
// and says so, the removal is refused with nothing done; at the end of the
// check, at 100%, it is left to seed. One planned not complete that
// completes before its removal is left to seed too.
func TestOrphanBeingChecked(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	both(t, func(t *testing.T, paused bool) {
		e := newAdoptEnv(t)
		h := e.ours(movieName, 0.4)
		c := newCheckingEngine(e.svc.Torrents, paused, h)
		e.svc.Torrents = c
		plan, err := e.svc.PlanOrphanRemove(ctx, h, true, RetireInBackground)
		if err != nil {
			t.Fatal(err)
		}
		if !plan.Seed.Checking || plan.Seed.Retire || plan.Seed.Complete || plan.Files {
			t.Fatalf("plan = %+v, want nothing decided", plan)
		}
		if _, err := e.svc.RemoveOrphan(ctx, plan); !errors.Is(err, ErrTorrentChecking) {
			t.Fatalf("RemoveOrphan = %v, want ErrTorrentChecking", err)
		}
		if len(c.called()) != 0 || len(e.qbt.deletes) != 0 {
			t.Fatalf("calls %v, deletes %v", c.called(), e.qbt.deletes)
		}
		// A plan made before the check, confirmed during it: changed.
		c.done(h)
		before, _ := e.svc.PlanOrphanRemove(ctx, h, true, RetireInBackground)
		c.mu.Lock()
		c.checking[h] = true
		c.mu.Unlock()
		if _, err := e.svc.RemoveOrphan(ctx, before); !errors.Is(err, ErrOrphanChanged) {
			t.Fatalf("RemoveOrphan of a plan from before the check = %v, want ErrOrphanChanged", err)
		}
		c.done(h)
		e.complete(h)
		plan, err = e.svc.PlanOrphanRemove(ctx, h, true, RetireInBackground)
		if err != nil || !plan.Seed.Retire {
			t.Fatalf("plan after the check = %+v, %v", plan, err)
		}
		out, err := e.svc.RemoveOrphan(ctx, plan)
		if err != nil || !out.Retired {
			t.Fatalf("outcome = %+v, %v", out, err)
		}
		if got := c.called(); len(got) != 1 || got[0] != "retire "+h {
			t.Errorf("calls = %v, want retire only", got)
		}
	})
	t.Run("completed meanwhile", func(t *testing.T) {
		e := newAdoptEnv(t)
		h := e.ours(movieName, 0.4)
		c := newCheckingEngine(e.svc.Torrents, false)
		e.svc.Torrents = &completingAtRemoval{checkingEngine: c, e: e, hash: h}
		c.becomes = true
		plan, err := e.svc.PlanOrphanRemove(ctx, h, true, RetireInBackground)
		if err != nil || plan.Seed.Complete {
			t.Fatalf("plan = %+v, %v", plan, err)
		}
		out, err := e.svc.RemoveOrphan(ctx, plan)
		if err != nil || !out.Retired || out.Removed {
			t.Fatalf("outcome = %+v, %v", out, err)
		}
		if got := c.called(); len(got) != 1 || got[0] != "retire "+h || len(e.qbt.deletes) != 0 {
			t.Errorf("calls = %v, deletes %v, want retire only", got, e.qbt.deletes)
		}
	})
}

// The monitor replacing a blocked torrent being checked (never with the
// engine, where a blocked torrent is not being checked: the guard): nothing
// removed, nothing discarded, nothing sent, told once, no error.
func TestMonitorNeverReplacesATorrentBeingChecked(t *testing.T) {
	t.Parallel()
	e := newMonitorEnv(t, alt720)
	c := newCheckingEngine(e.svc.Torrents, false)
	e.svc.Torrents = c
	ctx := context.Background()
	var logged bytes.Buffer
	log := slog.New(slog.NewTextHandler(&logged, nil))
	alts, _, err := e.svc.alternatives(ctx, e.grab, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil || len(alts) == 0 {
		t.Fatalf("alternatives = %v, %v", alts, err)
	}
	tor := download.Torrent{Hash: e.grab.InfoHash, Progress: .3, Checking: true, State: download.StateStalled, ContentPath: "/downloads/" + blockedName}
	g := e.grab
	for range 2 {
		cc, done, err := e.svc.replace(ctx, g, &tor, g.State, alts, "fermo", true, log, false, inHand(t, e.svc, alts))
		if err != nil || !done {
			t.Fatalf("replace = %v, %v", done, err)
		}
		g = cc.Grab
		if !strings.Contains(g.Note, "in controllo") || g.State != store.GrabStalled {
			t.Errorf("grab = %+v", g)
		}
	}
	if len(c.called()) != 0 || len(e.qbt.deletes) != 0 || len(e.qbt.added) != 0 {
		t.Errorf("calls %v, deletes %v, added %v: want nothing done", c.called(), e.qbt.deletes, e.qbt.added)
	}
	if d, _ := e.st.Discarded(ctx, e.grab.RequestID); len(d) != 0 {
		t.Errorf("discarded = %v", d)
	}
	if n := strings.Count(logged.String(), "being checked"); n != 1 || strings.Contains(logged.String(), "level=ERROR") {
		t.Errorf("log:\n%s", logged.String())
	}
}

// A torrent being checked: nothing decided for it, complete or not, at any
// ratio, whatever the choice; with qBittorrent nothing of this.
func TestSeedDecisionWhileChecked(t *testing.T) {
	t.Parallel()
	seeder := &fakeSeeder{min: 1}
	for _, tor := range []download.Torrent{{Progress: 1, Ratio: .4, Checking: true}, {Progress: .4, Checking: true, State: download.StatePaused}} {
		for _, below := range []BelowMinimum{RetireInBackground, RemoveNow} {
			s := seedDecision(seeder, tor, true, below)
			if !s.Checking || s.Complete || s.Retire || s.BelowMinimumNow() {
				t.Errorf("%+v, %v: %+v, want nothing decided", tor, below, s)
			}
			if got := s.seedText(tor.Progress); !strings.Contains(got, "in controllo") {
				t.Errorf("text = %q", got)
			}
			if _, err := dispose(context.Background(), seeder, "h", s, true, slog.New(slog.DiscardHandler), "x"); !errors.Is(err, ErrTorrentChecking) {
				t.Errorf("dispose = %v, want ErrTorrentChecking", err)
			}
		}
	}
	if len(seeder.retired) != 0 || len(seeder.deleted) != 0 {
		t.Errorf("retired %v, deleted %v", seeder.retired, seeder.deleted)
	}
	if s := seedDecision(&fakeTorrents{}, download.Torrent{Progress: .4, Checking: true}, true, RetireInBackground); s.Seeding || s.Checking {
		t.Errorf("qBittorrent: %+v", s)
	}
}
