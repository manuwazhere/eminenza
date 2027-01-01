package requests

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/download/downloadtest"
	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/store"
)

// unanswered is a downloader that takes what is sent and does not answer: the
// service was stopped, or the page closed, while it was adding. From the send
// number from on (0: the first).
type unanswered struct {
	Torrents
	from   int
	n      int
	before func() // what happens between the plan and the send
	cancel context.CancelFunc
	err    error // what the caller hears; context.Canceled when nil
}

func (u *unanswered) Add(ctx context.Context, opts download.AddOptions) error {
	if u.before != nil {
		u.before()
	}
	err := u.Torrents.Add(context.WithoutCancel(ctx), opts)
	if u.n++; u.n <= u.from {
		return err
	}
	if u.cancel != nil {
		u.cancel()
	}
	if u.err != nil {
		return u.err
	}
	return context.Canceled
}

// cutSends makes the sends of svc end with no answer; ctx is the one of the
// work to cut.
func cutSends(svc *Service) (context.Context, *unanswered) {
	stop, cancel := context.WithCancel(context.Background())
	u := &unanswered{Torrents: svc.Torrents, cancel: cancel}
	svc.Torrents = u
	return stop, u
}

// A choice by hand whose send had no answer leaves no torrent with no owner, and
// it can be made again (message 626, 1). With the answer in time only the
// torrent is known to be of this send.
func TestASendWithNoAnswerIsTakenBack(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name     string
		replaced bool // the release has a row already, of a download replaced
		timeout  bool // the downloader took too long: the context is alive
	}{{"stopped", false, false}, {"with a row replaced", true, false}, {"too slow", false, true}} {
		t.Run(c.name, func(t *testing.T) {
			e := newAdoptEnv(t)
			pl := indexer.Payload{Torrent: torrentOf(movieName)}
			h, _ := pl.InfoHash()
			plan, err := e.svc.PlanAdopt(ctx, AdoptRequest{RequestID: e.movie.ID, Payload: &pl})
			if err != nil {
				t.Fatal(err)
			}
			e.qbt.clock = func() time.Time { return e.now.Add(2 * time.Second) }
			all := e.svc.Torrents
			stop, u := cutSends(e.svc)
			if c.timeout {
				u.cancel, u.err = nil, context.DeadlineExceeded
			}
			if c.replaced {
				u.before = func() {
					g, err := e.st.AddGrab(ctx, store.Grab{RequestID: e.movie.ID, ReleaseID: "old", InfoHash: h, Title: movieName, Method: "torrent"})
					if err != nil {
						t.Error(err)
					}
					if err := e.st.SetGrabState(ctx, g.ID, store.GrabReplaced); err != nil {
						t.Error(err)
					}
				}
			}
			if _, err := e.svc.Adopt(stop, plan); err == nil {
				t.Fatal("adopted with no answer")
			}
			if len(e.qbt.Entries) != 0 || !slices.Equal(e.qbt.deletes, []string{h + " false"}) {
				t.Fatalf("torrents %+v, deletes %v; want it gone, its files kept", e.qbt.Entries, e.qbt.deletes)
			}
			if gs, _ := e.st.Grabs(ctx, e.movie.ID); c.replaced != (len(gs) == 1 && gs[0].State == store.GrabReplaced) || !c.replaced && len(gs) != 0 {
				t.Errorf("grabs = %+v", gs)
			}
			e.svc.Torrents = all
			if _, err := e.svc.Adopt(ctx, plan); err != nil && !c.replaced { // by its row, from the found releases (Revive)
				t.Errorf("chosen again: %v", err)
			}
		})
	}
}

// What is not surely of the send that had no answer stays, whole (message 626,
// 1): the downloader never hears of a removal.
func TestASendWithNoAnswerTakesNothingOfOthers(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name  string
		t     downloadtest.Entry
		at    time.Duration   // when it was added, from the send
		owner store.GrabState // the state of its grab, of another request
	}{
		{name: "put by hand", t: downloadtest.Theirs(download.Torrent{State: download.StateActive}), at: 2 * time.Second},
		{name: "of another request", t: downloadtest.Ours(download.Torrent{State: download.StateActive}), at: 2 * time.Second, owner: store.GrabDownloading},
		{name: "being sent for another request", t: downloadtest.Ours(download.Torrent{State: download.StateActive}), at: 2 * time.Second, owner: store.GrabReserved},
		{name: "seeding", t: downloadtest.Ours(download.Torrent{State: download.StateActive, Progress: 1}), at: 2 * time.Second},
		{name: "being checked", t: downloadtest.Ours(download.Torrent{State: download.StateSettling, Checking: true, Detail: "checkingUP", Progress: 0.5}), at: 2 * time.Second},
		{name: "come between the plan and the send", t: downloadtest.Ours(download.Torrent{State: download.StateActive}), at: -3 * time.Second},
		{name: "in the second of the send", t: downloadtest.Ours(download.Torrent{State: download.StateActive})},
		{name: "with no date", t: downloadtest.Ours(download.Torrent{State: download.StateActive}), at: -1},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newAdoptEnv(t)
			e.now = e.now.Truncate(time.Second).Add(400 * time.Millisecond)
			pl := indexer.Payload{Torrent: torrentOf(movieName)}
			h, _ := pl.InfoHash()
			plan, err := e.svc.PlanAdopt(ctx, AdoptRequest{RequestID: e.movie.ID, Payload: &pl})
			if err != nil {
				t.Fatal(err)
			}
			stop, u := cutSends(e.svc)
			u.Torrents = refusing{u.Torrents} // it is there: nothing is added
			u.before = func() {
				there := c.t
				if there.Hash = h; c.at != -1 {
					there.AddedAt = time.Unix(e.now.Add(c.at).Unix(), 0)
				}
				e.qbt.Entries = append(e.qbt.Entries, there)
				if c.owner != "" {
					g, err := e.st.AddGrab(ctx, store.Grab{RequestID: e.show.ID, Season: 2, ReleaseID: "x", InfoHash: h, Title: "Altra", Method: "torrent"})
					if err == nil {
						err = e.st.SetGrabState(ctx, g.ID, c.owner)
					}
					if err != nil {
						t.Error(err)
					}
				}
			}
			if _, err := e.svc.Adopt(stop, plan); err == nil {
				t.Fatal("adopted with no answer")
			}
			if len(e.qbt.Entries) != 1 || e.qbt.DeleteTries != 0 {
				t.Errorf("torrents %+v, %d removals asked; want it left alone", e.qbt.Entries, e.qbt.DeleteTries)
			}
		})
	}
}

// refusing adds nothing.
type refusing struct{ Torrents }

func (refusing) Add(context.Context, download.AddOptions) error { return download.ErrRejected }

// The downloader that says no has nothing of this send, even with the service
// stopping: what is there came from someone else.
func TestARefusalIsAnAnswer(t *testing.T) {
	t.Parallel()
	over, cancel := context.WithCancel(ctx)
	cancel()
	for _, err := range []error{download.ErrRejected, download.ErrBusy, download.ErrFilesTaken} {
		if noAnswer(over, err) {
			t.Errorf("%v: taken for no answer", err)
		}
	}
	if !noAnswer(over, errors.New("connection cut")) || !noAnswer(ctx, context.DeadlineExceeded) || noAnswer(ctx, errors.New("boom")) {
		t.Error("the sends with no answer are not told")
	}
}

// The pack of the whole series, sent with no answer.
func TestASeriesWithNoAnswerIsTakenBack(t *testing.T) {
	t.Parallel()
	e, both, _ := seriesEnv(t)
	e.ix.search = func(q indexer.Query) []indexer.Release { return []indexer.Release{both} }
	req := e.showRequest(t, 1)
	if _, err := e.svc.Process(ctx, req.ID, true); err != nil {
		t.Fatal(err)
	}
	plan, err := e.svc.PlanSeries(ctx, SeriesRequest{RequestID: req.ID, Season: 1, ReleaseID: both.ID()})
	if err != nil {
		t.Fatal(err)
	}
	all := &dated{Torrents: e.svc.Torrents, at: time.Now().Add(time.Hour)}
	e.svc.Torrents = all
	stop, _ := cutSends(e.svc)
	if _, err := e.svc.TakeSeries(stop, plan); err == nil {
		t.Fatal("taken with no answer")
	}
	if all.there || len(all.deleted) != 1 || all.deleted[0] {
		t.Errorf("there %v, removed with its files %v; want it gone, the files kept", all.there, all.deleted)
	}
	e.svc.Torrents = all
	if _, err := e.svc.TakeSeries(ctx, plan); err != nil {
		t.Errorf("taken again: %v", err)
	}
}

// dated has the torrent it was sent, added at a time.
type dated struct {
	Torrents
	at      time.Time
	there   bool
	deleted []bool // with the files
}

func (d *dated) Add(ctx context.Context, opts download.AddOptions) error {
	d.there = true
	return d.Torrents.Add(ctx, opts)
}

func (d *dated) Get(ctx context.Context, hash string) (download.Torrent, error) {
	if !d.there {
		return download.Torrent{}, download.ErrNoTorrent
	}
	return download.Torrent{Hash: hash, AddedAt: d.at}, nil
}

func (d *dated) Delete(_ context.Context, _ string, files bool) error {
	d.there, d.deleted = false, append(d.deleted, files)
	return nil
}

// Of a group none stays: the member with no answer goes as those before it.
func TestAGroupWithNoAnswerIsTakenBack(t *testing.T) {
	t.Parallel()
	sw := newShowWorld(t, upDouble, map[string]int{"Serie Finta - S01E01-E02.mkv": 1})
	sw.results = []indexer.Release{up1080("E01"), up1080("E02")}
	sw.qbt.clock = func() time.Time { return sw.now.Add(2 * time.Second) }
	stop, u := cutSends(sw.svc)
	u.from = 1
	sw.svc.UpgradeItem(stop, sw.req.ID, 1, 1)
	if len(sw.qbt.added) != 2 || len(sw.qbt.Entries) != 1 || len(sw.qbt.deletes) != 2 {
		t.Errorf("sent %v, removed %v, there %+v; want both sent and gone", sw.qbt.added, sw.qbt.deletes, sw.qbt.Entries)
	}
}

// A search keeps the row it reserved: who looks at the client later decides
// (settleOne), with the torrent there or not.
func TestASearchWithNoAnswerKeepsItsRow(t *testing.T) {
	t.Parallel()
	for _, there := range []bool{true, false} {
		w := newNamedWorld(t, 4, 4)
		w.season(t, "", "1080p", "N", 1, 4)
		all := w.svc.Torrents
		stop, u := cutSends(w.svc)
		u.cancel, u.err = nil, context.DeadlineExceeded // the service goes on
		if !there {
			u.Torrents = refusing{all}
		}
		w.svc.ProcessItem(stop, w.req.ID, 1, 0, false)
		if g := w.grabOf(t, "N"); g.State != store.GrabReserved {
			t.Fatalf("there %v: %s, want it reserved", there, g.State)
		}
		w.svc.Torrents = all
		w.now = w.now.Add(reservedGrace + time.Minute)
		w.check(t)
		g, ok := w.named(t, "N")
		if there && (g.State != store.GrabDownloading || w.states(t)[0] != store.StateSent) || !there && ok {
			t.Errorf("there %v: %v %s, items %v", there, ok, g.State, w.states(t))
		}
	}
}

// byHandClient is a client with a torrent added by hand (the engine).
type byHandClient struct {
	Torrents
	download.Controller
	t        download.Torrent
	adopting func() error
	released int
}

func (c *byHandClient) Get(ctx context.Context, hash string) (download.Torrent, error) {
	if c.t.Role != download.RoleManaged {
		return download.Torrent{}, download.ErrNotOurs
	}
	return c.t, nil
}
func (c *byHandClient) List(context.Context) ([]download.Torrent, error) { return nil, nil }
func (c *byHandClient) ListAll(context.Context) ([]download.Torrent, error) {
	return []download.Torrent{c.t}, nil
}
func (c *byHandClient) FilesOf(context.Context, string) ([]download.File, error) {
	return nil, nil
}
func (c *byHandClient) Adopt(context.Context, string) error {
	c.t.Role = download.RoleManaged
	return c.adopting()
}
func (c *byHandClient) Release(ctx context.Context, _ string) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	c.released++
	c.t.Role = download.RoleManual
	return nil
}

// A torrent added by hand goes back to the hand when the service stops while it
// becomes one of the requests, and it is never removed.
func TestATorrentByHandGoesBackWithNoAnswer(t *testing.T) {
	t.Parallel()
	for _, answered := range []bool{true, false} {
		e := newAdoptEnv(t)
		c := &byHandClient{Torrents: e.svc.Torrents, t: download.Torrent{Hash: hash('a'), Name: movieName, Role: download.RoleManual, Size: 4 << 30, AddedAt: e.now.Add(time.Hour)}}
		e.svc.Torrents = c
		plan, err := e.svc.PlanAdopt(ctx, AdoptRequest{RequestID: e.movie.ID, Hash: hash('a')})
		if err != nil || !plan.Manual {
			t.Fatalf("plan = %+v, %v", plan, err)
		}
		stop, cancel := context.WithCancel(ctx)
		c.adopting = func() error {
			cancel()
			if answered {
				return nil
			}
			return context.Canceled
		}
		if _, err := e.svc.Adopt(stop, plan); err == nil {
			t.Fatal("adopted with the service stopped")
		}
		if c.t.Role != download.RoleManual || c.released != 1 || e.qbt.DeleteTries != 0 {
			t.Errorf("answered %v: role %s, given back %d times, %d removals", answered, c.t.Role, c.released, e.qbt.DeleteTries)
		}
	}
}
