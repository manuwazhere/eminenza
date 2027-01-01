package requests

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/store"
)

// A blocked torrent that cannot be removed keeps its place (message 687): the
// alternative in hand is not sent beside it, nothing is discarded, and the
// download says why. The next round, with the removal done, sends it.
func TestTheAlternativeWaitsForTheBlockedTorrentToGo(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		err     error
		discard bool // false: a torrent in conflict, whose release is kept
	}{
		"client failing":              {errors.New("boom"), true},
		"client failing, in conflict": {errors.New("boom"), false},
		"not ours any more":           {download.ErrNotOurs, true},
		"gone already":                {download.ErrNoTorrent, true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			b := newHandBench(t)
			sent, other := b.offer(handMovieA, 6), b.offer(handMovieB, 5)
			req := b.movie(t, false)
			b.search(t, req.ID)
			if !b.client.Entries[0].Has(sent.InfoHash) {
				sent, other = other, sent
			}
			g := b.grab(t, req.ID, sent)
			alts, why, err := b.svc.alternatives(ctx, g, b.svc.log())
			if err != nil || len(alts) != 1 {
				t.Fatalf("alternatives = %+v, %q, %v", alts, why, err)
			}
			replace := func(removal error) Check {
				t.Helper()
				b.client.Lock()
				b.client.DeleteErr = removal
				tr := b.client.Entries[0].Torrent
				b.client.Unlock()
				w := &seek{files: map[string]indexer.Payload{other.ID(): b.ix.payloads[other.Title]}}
				chk, done, err := b.svc.replace(ctx, g, &tr, store.GrabDownloading, alts, "fermo", c.discard, b.svc.log(), false, w)
				if err != nil || !done {
					t.Fatalf("replace = %+v, %v, %v", chk, done, err)
				}
				return chk
			}

			chk := replace(c.err)
			b.wantSent(t, sent)
			if known, err := b.st.Discarded(ctx, req.ID); err != nil || len(known) != 0 {
				t.Errorf("discarded %v, %v; want nothing", known, err)
			}
			grabs, err := b.st.Grabs(ctx, req.ID)
			if err != nil || len(grabs) != 1 || grabs[0].State != store.GrabStalled || !strings.Contains(grabs[0].Note, "rimozione non riuscita") {
				t.Errorf("grabs = %+v, %v; want the blocked one alone, with why", grabs, err)
			}
			if chk.Replacement != nil {
				t.Errorf("a replacement: %+v", chk.Replacement)
			}
			if t.Failed() {
				return
			}

			g = grabs[0]
			if chk := replace(nil); chk.Replacement == nil {
				t.Errorf("the removal works and nothing is sent: %+v", chk)
			}
			if known, err := b.st.Discarded(ctx, req.ID); err != nil || (len(known) != 0) != c.discard {
				t.Errorf("after the removal discarded %v, %v", known, err)
			}
		})
	}
}
