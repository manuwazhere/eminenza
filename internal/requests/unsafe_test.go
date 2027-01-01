package requests

import (
	"fmt"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/store"
)

// unsafeRefused is the refusal of the embedded engine for a torrent whose
// files would go outside its folder.
var unsafeRefused = fmt.Errorf("add torrent x: %w: %w", download.ErrRejected, download.ErrUnsafePaths)

// refuseFirstUnsafe makes the first add of the fake refused for unsafe
// paths, the others taken.
func refuseFirstUnsafe(e *env) {
	calls := 0
	e.qbt.addErr = nil
	e.qbt.onAdd = func() error {
		if calls++; calls == 1 {
			return unsafeRefused
		}
		return nil
	}
}

// discardedFor reports whether the release of the saved search with that
// title is discarded for the request, by its ID and by its hash.
func discardedFor(t *testing.T, e *env, requestID int64, title string) bool {
	t.Helper()
	d, err := e.st.Discarded(ctx, requestID)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range e.remembered(t, requestID, 0, 0) {
		if f.Title == title {
			if f.InfoHash == "" {
				t.Fatalf("%s has no hash", title)
			}
			return d[f.ReleaseID] && d[strings.ToLower(f.InfoHash)]
		}
	}
	t.Fatalf("%s not in the saved search", title)
	return false
}

// A release refused for unsafe paths is the release's fault, as a blocked
// one: discarded for good, the next one sent at once. Before, the retry
// took it first again at every round.
func TestUnsafeReleaseIsDiscarded(t *testing.T) {
	t.Parallel()
	t.Run("search", func(t *testing.T) {
		e := newEnv(t)
		e.ix.search = func(indexer.Query) []indexer.Release {
			return []indexer.Release{rel(movieA, gibs(8), 9), rel(movieB, gibs(8), 8)}
		}
		refuseFirstUnsafe(e)
		req := e.movieRequest(t)
		res, err := e.svc.ProcessItem(ctx, req.ID, 0, 0, false)
		if err != nil || res.Status != ItemSent || res.Pick == nil || res.Pick.Release.Title != movieB {
			t.Fatalf("result = %+v, %v; want %s sent", res, err, movieB)
		}
		if !discardedFor(t, e, req.ID, movieA) {
			t.Errorf("%s not discarded", movieA)
		}
	})
	t.Run("same release from a second indexer", func(t *testing.T) {
		// Discarded by hash too: the same torrent under another GUID, from
		// another indexer, is not sent at the next search. B is refused by
		// the client, so the item is still to send.
		e := newEnv(t)
		e.svc.SendMaxAge = 0 // the next round searches again
		a := rel(movieA, gibs(8), 9)
		e.ix.search = func(indexer.Query) []indexer.Release {
			return []indexer.Release{a, rel(movieB, gibs(8), 8)}
		}
		calls := 0
		e.qbt.addErr = nil
		e.qbt.onAdd = func() error {
			switch calls++; calls {
			case 1:
				return unsafeRefused
			case 2:
				return fmt.Errorf("add torrent x: %w", download.ErrRejected)
			}
			return nil
		}
		req := e.movieRequest(t)
		if res, err := e.svc.ProcessItem(ctx, req.ID, 0, 0, false); err != nil || res.Status != ItemChosen {
			t.Fatalf("first search = %+v, %v; want chosen (B refused)", res, err)
		}
		if !discardedFor(t, e, req.ID, movieA) {
			t.Fatalf("%s not discarded", movieA)
		}
		again := a
		again.Indexer, again.GUID = "other", "other-guid-"+movieA
		e.ix.search = func(indexer.Query) []indexer.Release { return []indexer.Release{again} }
		before := e.qbt.addCalls
		res, err := e.svc.ProcessItem(ctx, req.ID, 0, 0, false)
		if err != nil {
			t.Fatal(err)
		}
		if n := e.qbt.addCalls - before; n != 0 || res.Status == ItemSent {
			t.Errorf("discarded release tried again from another indexer: %d sends, result %+v", n, res)
		}
		if n := len(e.ix.queries); n < 2 {
			t.Errorf("%d searches, want the second round to search", n)
		}
	})
	t.Run("not a refusal in a row", func(t *testing.T) {
		// A then B refused would be two refusals in a row (the client's
		// fault, the retry stops); A refused for its paths does not count,
		// so after B refused by the client C is still tried and sent.
		e := refusedMovie(t, qbtDown, movieA, movieB, movieC)
		calls := 0
		e.qbt.addErr = nil
		e.qbt.onAdd = func() error {
			switch calls++; calls {
			case 1:
				return unsafeRefused
			case 2:
				return fmt.Errorf("add torrent x: %w", download.ErrRejected)
			}
			return nil
		}
		res, err := e.svc.ProcessItem(ctx, e.req.ID, 0, 0, false)
		if err != nil || res.Status != ItemSent || res.Pick == nil || res.Pick.Release.Title != movieC || e.searches() != 0 {
			t.Fatalf("result = %+v, %v, searches %d; want %s sent from the list", res, err, e.searches(), movieC)
		}
	})
	t.Run("retry from the saved search", func(t *testing.T) {
		e := refusedMovie(t, qbtDown, movieA, movieB)
		refuseFirstUnsafe(e.env)
		res, err := e.svc.ProcessItem(ctx, e.req.ID, 0, 0, false)
		if err != nil || res.Status != ItemSent || res.Pick == nil || res.Pick.Release.Title != movieB || e.searches() != 0 {
			t.Fatalf("result = %+v, %v, searches %d; want %s sent from the list", res, err, e.searches(), movieB)
		}
		if !discardedFor(t, e.env, e.req.ID, movieA) {
			t.Errorf("%s not discarded", movieA)
		}
		// The next search says it, as for every discarded release.
		if it := e.item(t, e.req.ID, 0, 0); it.State != store.StateSent {
			t.Errorf("state = %s", it.State)
		}
	})
}
