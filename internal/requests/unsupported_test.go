package requests

import (
	"fmt"
	"testing"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/indexer"
)

// unsupportedRefused is the refusal of the embedded engine for a torrent of
// BitTorrent v2 only.
var unsupportedRefused = fmt.Errorf("add torrent x: BitTorrent v2 only: %w: %w", download.ErrUnsupported, download.ErrRejected)

// A release the downloader cannot take (BitTorrent v2 only, with the
// embedded engine) is the release's fault, as one refused for unsafe paths:
// discarded for good with its own reason, the next one sent at once, and
// not a refusal in a row.
func TestUnsupportedReleaseIsDiscarded(t *testing.T) {
	t.Parallel()
	refuseFirst := func(e *env, second error) {
		calls := 0
		e.qbt.addErr = nil
		e.qbt.onAdd = func() error {
			switch calls++; calls {
			case 1:
				return unsupportedRefused
			case 2:
				return second
			}
			return nil
		}
	}
	t.Run("search", func(t *testing.T) {
		e := newEnv(t)
		e.ix.search = func(indexer.Query) []indexer.Release {
			return []indexer.Release{rel(movieA, gibs(8), 9), rel(movieB, gibs(8), 8)}
		}
		refuseFirst(e, nil)
		req := e.movieRequest(t)
		res, err := e.svc.ProcessItem(ctx, req.ID, 0, 0, false)
		if err != nil || res.Status != ItemSent || res.Pick == nil || res.Pick.Release.Title != movieB {
			t.Fatalf("result = %+v, %v; want %s sent", res, err, movieB)
		}
		if !discardedFor(t, e, req.ID, movieA) {
			t.Errorf("%s not discarded", movieA)
		}
	})
	t.Run("not a refusal in a row", func(t *testing.T) {
		e := refusedMovie(t, qbtDown, movieA, movieB, movieC)
		refuseFirst(e.env, fmt.Errorf("add torrent x: %w", download.ErrRejected))
		res, err := e.svc.ProcessItem(ctx, e.req.ID, 0, 0, false)
		if err != nil || res.Status != ItemSent || res.Pick == nil || res.Pick.Release.Title != movieC || e.searches() != 0 {
			t.Fatalf("result = %+v, %v, searches %d; want %s sent from the list", res, err, e.searches(), movieC)
		}
		if !discardedFor(t, e.env, e.req.ID, movieA) {
			t.Errorf("%s not discarded", movieA)
		}
	})
	t.Run("reason", func(t *testing.T) {
		if got := sendNote(unsupportedRefused); got != unsupportedNote {
			t.Errorf("sendNote = %q, want %q", got, unsupportedNote)
		}
		if got := refusedNote(unsupportedRefused); got != unsupportedNote {
			t.Errorf("refusedNote = %q, want %q", got, unsupportedNote)
		}
		if got := refusedNote(unsafeRefused); got != unsafeNote {
			t.Errorf("refusedNote(unsafe) = %q, want %q", got, unsafeNote)
		}
	})
}
