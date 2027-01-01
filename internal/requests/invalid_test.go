package requests

import (
	"context"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/store"
)

// invalidTorrents shows the torrent with that hash as the embedded engine
// shows a magnet whose metadata came with files outside its folder; with
// restarted, as it shows it after a restart (its row marked invalid, its
// metadata never kept): no name, no size, nothing done.
type invalidTorrents struct {
	Torrents
	hash      string
	restarted bool
}

func (v invalidTorrents) List(ctx context.Context) ([]download.Torrent, error) {
	ts, err := v.Torrents.List(ctx)
	for i := range ts {
		if ts[i].Has(v.hash) {
			ts[i].State, ts[i].Detail, ts[i].Invalid = download.StateError, "invalid torrent", true
			if v.restarted {
				ts[i].Name, ts[i].Size, ts[i].Progress, ts[i].ContentPath = "", 0, 0, ""
			}
		}
	}
	return ts, err
}

// A torrent with files outside its folder is blocked at once, without
// waiting for STALL_HOURS: its release discarded for good, the alternative
// sent, the torrent removed never with its files.
func TestInvalidTorrentReplacedAtOnce(t *testing.T) {
	t.Parallel()
	e := newMonitorEnv(t, alt720)
	e.svc.Torrents = invalidTorrents{Torrents: e.svc.Torrents, hash: e.grab.InfoHash}
	rep := e.check(t)

	blocked, alt := e.found[0], e.found[1]
	if want := blocked.InfoHash + " false"; len(e.qbt.deletes) != 1 || e.qbt.deletes[0] != want {
		t.Errorf("deletes = %v, want the invalid torrent without its files", e.qbt.deletes)
	}
	if len(e.qbt.added) != 1 || e.qbt.added[0] != alt.InfoHash {
		t.Errorf("added = %v, want the alternative", e.qbt.added)
	}
	if c := rep.Checks[0]; c.Grab.State != store.GrabReplaced || c.Replacement == nil || c.Replacement.Title != alt720 {
		t.Errorf("check = %+v", c)
	}
	d, _ := e.st.Discarded(context.Background(), e.req.ID)
	if !d[blocked.ID()] || d[alt.ID()] {
		t.Errorf("discarded = %v, want the invalid release only", d)
	}
}

// With no alternative the torrent stays, blocked with the reason, and its
// release is discarded; a second round does nothing new: no removal, no
// event, the same state.
func TestInvalidTorrentWithoutAlternativeStays(t *testing.T) {
	t.Parallel()
	e := newMonitorEnv(t)
	e.svc.Torrents = invalidTorrents{Torrents: e.svc.Torrents, hash: e.grab.InfoHash}
	ctx := context.Background()
	g := e.check(t).Checks[0].Grab
	if g.State != store.GrabStalled || !strings.Contains(g.Note, invalidNote) {
		t.Fatalf("grab = %s %q, want blocked: %s", g.State, g.Note, invalidNote)
	}
	if d, _ := e.st.Discarded(ctx, e.req.ID); !d[e.found[0].ID()] {
		t.Errorf("discarded = %v, want the invalid release", d)
	}
	events, _ := e.st.Events(ctx, e.req.ID)

	again := e.check(t).Checks[0].Grab
	if again.State != g.State || again.Note != g.Note {
		t.Errorf("second round: %s %q, want %s %q", again.State, again.Note, g.State, g.Note)
	}
	if len(e.qbt.deletes) != 0 || len(e.qbt.added) != 0 {
		t.Errorf("deletes = %v, added = %v, want none", e.qbt.deletes, e.qbt.added)
	}
	if now, _ := e.st.Events(ctx, e.req.ID); len(now) != len(events) {
		t.Errorf("events = %+v, want none new after %+v", now, events)
	}
}

// A torrent adopted by hand is never replaced: blocked, nothing discarded,
// nothing removed.
func TestInvalidTorrentAdoptedStays(t *testing.T) {
	t.Parallel()
	e := newMonitorEnv(t, alt720)
	ctx := context.Background()
	if err := e.st.DeleteGrab(ctx, e.grab.ID); err != nil {
		t.Fatal(err)
	}
	h := e.grab.InfoHash
	if _, err := e.st.AddGrab(ctx, store.Grab{RequestID: e.req.ID, ReleaseID: "adopted:" + h, InfoHash: h, Title: "manual", Method: MethodAdopted}); err != nil {
		t.Fatal(err)
	}
	e.svc.Torrents = invalidTorrents{Torrents: e.svc.Torrents, hash: h}
	g := e.check(t).Checks[0].Grab
	if g.State != store.GrabStalled || !strings.Contains(g.Note, invalidNote) || !strings.Contains(g.Note, "adottato a mano") {
		t.Errorf("grab = %s %q, want blocked, adopted", g.State, g.Note)
	}
	if d, _ := e.st.Discarded(ctx, e.req.ID); len(d) != 0 {
		t.Errorf("discarded = %v, want none", d)
	}
	if len(e.qbt.deletes) != 0 || len(e.qbt.added) != 0 {
		t.Errorf("deletes = %v, added = %v, want none", e.qbt.deletes, e.qbt.added)
	}
}

// After a restart the engine shows a torrent refused before as invalid at
// once, with no metadata (c, D3): the monitor keeps it blocked as it was,
// with no event (before c the engine showed it as a magnet waiting for its
// metadata, and the monitor wrote «di nuovo in download», then «bloccato»
// when they came; first review of 17 November, opus-4, note 1).
func TestInvalidTorrentAtARestartStaysBlocked(t *testing.T) {
	t.Parallel()
	e := newMonitorEnv(t)
	e.svc.Torrents = invalidTorrents{Torrents: e.svc.Torrents, hash: e.grab.InfoHash}
	ctx := context.Background()
	g := e.check(t).Checks[0].Grab
	if g.State != store.GrabStalled || !strings.Contains(g.Note, invalidNote) {
		t.Fatalf("grab = %s %q, want blocked: %s", g.State, g.Note, invalidNote)
	}
	events, _ := e.st.Events(ctx, e.req.ID)

	e.svc.Torrents = invalidTorrents{Torrents: e.svc.Torrents.(invalidTorrents).Torrents, hash: e.grab.InfoHash, restarted: true}
	again := e.check(t).Checks[0].Grab
	if again.State != g.State || again.Note != g.Note {
		t.Errorf("after the restart: %s %q, want %s %q", again.State, again.Note, g.State, g.Note)
	}
	if len(e.qbt.deletes) != 0 || len(e.qbt.added) != 0 {
		t.Errorf("deletes = %v, added = %v, want none", e.qbt.deletes, e.qbt.added)
	}
	if now, _ := e.st.Events(ctx, e.req.ID); len(now) != len(events) {
		t.Errorf("events = %+v, want none new after %+v", now, events)
	}
}
