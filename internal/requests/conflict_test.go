package requests

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/store"
)

// filesTaken is the refusal of the embedded engine for a torrent in the
// place of another torrent.
var filesTaken = fmt.Errorf("add torrent x: %w", download.ErrFilesTaken)

// takenAdds makes the adds of the fake fail with ErrFilesTaken for the
// first n, then taken.
func takenAdds(e *env, n int) {
	calls := 0
	e.qbt.addErr = nil
	e.qbt.onAdd = func() error {
		if calls++; calls <= n {
			return filesTaken
		}
		return nil
	}
}

func noneDiscarded(t *testing.T, st *store.Store, requestID int64) {
	t.Helper()
	if d, err := st.Discarded(ctx, requestID); err != nil || len(d) != 0 {
		t.Errorf("discarded = %v, %v; want none: a conflict is a send that failed", d, err)
	}
}

// A release whose files would land on another torrent's is a send that
// failed, never the release's fault: the next one is tried, from a search
// and from the saved search alike, and nothing is discarded; with none
// left, the item is chosen with the reason (a send that failed: the
// scheduler tries again after SEARCH_RETRY_MINUTES).
func TestFilesTakenTriesTheNext(t *testing.T) {
	t.Parallel()
	t.Run("search", func(t *testing.T) {
		e := newEnv(t)
		e.ix.search = func(indexer.Query) []indexer.Release {
			return []indexer.Release{rel(movieA, gibs(8), 9), rel(movieB, gibs(8), 8)}
		}
		takenAdds(e, 1)
		req := e.movieRequest(t)
		res, err := e.svc.ProcessItem(ctx, req.ID, 0, 0, false)
		if err != nil || res.Status != ItemSent || res.Pick == nil || res.Pick.Release.Title != movieB {
			t.Fatalf("result = %+v, %v; want %s sent", res, err, movieB)
		}
		noneDiscarded(t, e.st, req.ID)
	})
	t.Run("search, every one taken", func(t *testing.T) {
		e := newEnv(t)
		e.ix.search = func(indexer.Query) []indexer.Release {
			return []indexer.Release{rel(movieA, gibs(8), 9), rel(movieB, gibs(8), 8)}
		}
		takenAdds(e, 99)
		req := e.movieRequest(t)
		res, err := e.svc.ProcessItem(ctx, req.ID, 0, 0, false)
		if err != nil || res.Status != ItemChosen || res.Note != takenNote || res.Pick == nil || res.Pick.Release.Title != movieA {
			t.Fatalf("result = %+v, %v; want chosen (%s) with the note of a conflict", res, err, movieA)
		}
		if it := e.item(t, req.ID, 0, 0); it.State != store.StateChosen || it.Note != takenNote {
			t.Errorf("item = %s %q", it.State, it.Note)
		}
		noneDiscarded(t, e.st, req.ID)
	})
	t.Run("retry from the saved search, not a refusal in a row", func(t *testing.T) {
		// A taken, B refused by the client, C sent: the conflict does not
		// count as a refusal in a row.
		e := refusedMovie(t, qbtDown, movieA, movieB, movieC)
		calls := 0
		e.qbt.addErr = nil
		e.qbt.onAdd = func() error {
			switch calls++; calls {
			case 1:
				return filesTaken
			case 2:
				return fmt.Errorf("add torrent x: %w", download.ErrRejected)
			}
			return nil
		}
		res, err := e.svc.ProcessItem(ctx, e.req.ID, 0, 0, false)
		if err != nil || res.Status != ItemSent || res.Pick == nil || res.Pick.Release.Title != movieC || e.searches() != 0 {
			t.Fatalf("result = %+v, %v, searches %d; want %s sent from the list", res, err, e.searches(), movieC)
		}
		noneDiscarded(t, e.st, e.req.ID)
	})
	t.Run("retry from the saved search, every one taken", func(t *testing.T) {
		e := refusedMovie(t, qbtDown, movieA, movieB)
		takenAdds(e.env, 99)
		res, err := e.svc.ProcessItem(ctx, e.req.ID, 0, 0, false)
		if err != nil || res.Status != ItemChosen || res.Note != takenNote || e.searches() != 0 {
			t.Fatalf("result = %+v, %v, searches %d; want chosen with the note of a conflict, no search", res, err, e.searches())
		}
		noneDiscarded(t, e.st, e.req.ID)
	})
}

// conflictTorrents shows the torrent with that hash as the embedded engine
// shows a magnet whose files would land on another torrent's.
type conflictTorrents struct {
	Torrents
	hash string
}

func (v conflictTorrents) List(ctx context.Context) ([]download.Torrent, error) {
	ts, err := v.Torrents.List(ctx)
	for i := range ts {
		if ts[i].Has(v.hash) {
			ts[i].State, ts[i].Detail, ts[i].Conflict = download.StateError, "files of another torrent", true
		}
	}
	return ts, err
}

// A magnet found in conflict by the monitor, with an accepted alternative:
// replaced at once as a blocked one, without its files, and its release
// not discarded.
func TestConflictReplacedAtOnceWithoutDiscard(t *testing.T) {
	t.Parallel()
	e := newMonitorEnv(t, alt720)
	e.svc.Torrents = conflictTorrents{e.svc.Torrents, e.grab.InfoHash}
	failed := 0
	e.svc.SendFailed = func(context.Context, int64, int, []int, string) { failed++ }
	rep := e.check(t)

	blocked, alt := e.found[0], e.found[1]
	if want := blocked.InfoHash + " false"; len(e.qbt.deletes) != 1 || e.qbt.deletes[0] != want {
		t.Errorf("deletes = %v, want the torrent in conflict without its files", e.qbt.deletes)
	}
	if len(e.qbt.added) != 1 || e.qbt.added[0] != alt.InfoHash {
		t.Errorf("added = %v, want the alternative", e.qbt.added)
	}
	c := rep.Checks[0]
	if c.Grab.State != store.GrabReplaced || c.Replacement == nil || c.Replacement.Title != alt720 || !strings.HasPrefix(c.Grab.Note, "invio non riuscito") {
		t.Errorf("check = %+v", c)
	}
	noneDiscarded(t, e.st, e.req.ID)
	if failed != 0 {
		t.Errorf("SendFailed called %d times, want none: the alternative was sent", failed)
	}
}

// With no alternative: the torrent goes without its files, its grab too,
// the item is chosen with the reason, nothing is discarded, and the
// scheduler is told (the next search after SEARCH_RETRY_MINUTES).
func TestConflictWithoutAlternativeIsASendThatFailed(t *testing.T) {
	t.Parallel()
	e := newMonitorEnv(t)
	e.svc.Torrents = conflictTorrents{e.svc.Torrents, e.grab.InfoHash}
	type call struct {
		request  int64
		season   int
		episodes []int
		note     string
	}
	var calls []call
	e.svc.SendFailed = func(_ context.Context, r int64, s int, eps []int, note string) {
		calls = append(calls, call{r, s, eps, note})
	}
	e.check(t)

	if want := e.grab.InfoHash + " false"; len(e.qbt.deletes) != 1 || e.qbt.deletes[0] != want {
		t.Errorf("deletes = %v, want the torrent in conflict without its files", e.qbt.deletes)
	}
	if len(e.qbt.added) != 0 {
		t.Errorf("added = %v, want none", e.qbt.added)
	}
	if gs, _ := e.st.Grabs(ctx, e.req.ID); len(gs) != 0 {
		t.Errorf("grabs = %+v, want none", gs)
	}
	items, err := e.st.Items(ctx, e.req.ID)
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(items, func(it store.Item) bool { return it.Season == e.grab.Season && it.Episode == e.grab.Episode })
	if i < 0 {
		t.Fatalf("items = %+v, want the item of the grab", items)
	}
	it := items[i]
	if it.State != store.StateChosen || !strings.Contains(it.Note, conflictNote) {
		t.Errorf("item = %s %q, want chosen with the reason", it.State, it.Note)
	}
	noneDiscarded(t, e.st, e.req.ID)
	if len(calls) != 1 || calls[0].request != e.req.ID || calls[0].season != e.grab.Season || !slices.Equal(calls[0].episodes, []int{0}) ||
		!strings.Contains(calls[0].note, conflictNote) {
		t.Errorf("SendFailed calls = %+v, want one for the item", calls)
	}
}

// A torrent adopted by hand in conflict is never replaced nor removed: it
// stays, blocked, nothing discarded.
func TestConflictAdoptedStays(t *testing.T) {
	t.Parallel()
	e := newMonitorEnv(t, alt720)
	if err := e.st.DeleteGrab(ctx, e.grab.ID); err != nil {
		t.Fatal(err)
	}
	h := e.grab.InfoHash
	if _, err := e.st.AddGrab(ctx, store.Grab{RequestID: e.req.ID, ReleaseID: "adopted:" + h, InfoHash: h, Title: "manual", Method: MethodAdopted}); err != nil {
		t.Fatal(err)
	}
	e.svc.Torrents = conflictTorrents{e.svc.Torrents, h}
	g := e.check(t).Checks[0].Grab
	if g.State != store.GrabStalled || !strings.Contains(g.Note, conflictNote) || !strings.Contains(g.Note, "adottato a mano") {
		t.Errorf("grab = %s %q, want blocked, adopted", g.State, g.Note)
	}
	noneDiscarded(t, e.st, e.req.ID)
	if len(e.qbt.deletes) != 0 || len(e.qbt.added) != 0 {
		t.Errorf("deletes = %v, added = %v, want none", e.qbt.deletes, e.qbt.added)
	}
}
