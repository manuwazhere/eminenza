package requests

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/store"
)

// busyAdd is a downloader whose adds are refused as the embedded engine
// refuses one while a removal deletes files in the same place.
type busyAdd struct{ Torrents }

func (b busyAdd) Add(context.Context, download.AddOptions) error {
	return fmt.Errorf("add torrent x: /dl/Film: %w", download.ErrBusy)
}

// A send refused because the files in the same place are being removed is
// a send that did not succeed, tried again: the item stays chosen with a
// note that says to wait, no grab, nothing discarded; the next try sends.
func TestBusySendIsTriedAgain(t *testing.T) {
	t.Parallel()
	r := newRaceEnv(t)
	m := r.movieRequest(t)
	r.ix.search = func(indexer.Query) []indexer.Release { return []indexer.Release{rel(goodMovie, gibs(8), 9)} }
	ctx := context.Background()
	torrents := r.svc.Torrents
	r.svc.Torrents = busyAdd{torrents}
	res, err := r.svc.ProcessItem(ctx, m.ID, 0, 0, false)
	if err != nil || res.Status != ItemChosen || !strings.Contains(res.Note, "si riprova fra poco") {
		t.Fatalf("result = %+v, %v; want chosen, to try again", res, err)
	}
	if d, _ := r.st.Discarded(ctx, m.ID); len(d) != 0 {
		t.Errorf("discarded = %v, want none", d)
	}
	if gs, _ := r.st.Grabs(ctx, m.ID); len(gs) != 0 {
		t.Errorf("grabs = %+v, want none", gs)
	}
	r.svc.Torrents = torrents
	if res, err := r.svc.ProcessItem(ctx, m.ID, 0, 0, false); err != nil || res.Status != ItemSent {
		t.Errorf("second try = %+v, %v", res, err)
	}
}

// The monitor replacing a blocked download whose alternative is refused so:
// the blocked release is discarded (it went), the alternative is not, and
// the item waits for the next round with the note.
func TestMonitorBusyAlternativeIsNotDiscarded(t *testing.T) {
	t.Parallel()
	e := newMonitorEnv(t, alt720)
	e.svc.Torrents = busyAdd{e.svc.Torrents}
	e.now = e.now.Add(7 * time.Hour)
	e.check(t)
	ctx := context.Background()
	d, _ := e.st.Discarded(ctx, e.req.ID)
	if !d[e.found[0].ID()] || d[e.found[1].ID()] {
		t.Errorf("discarded = %v, want the blocked release only", d)
	}
	items, _ := e.st.Items(ctx, e.req.ID)
	if len(items) != 1 || items[0].State != store.StateChosen || !strings.Contains(items[0].Note, "si riprova fra poco") {
		t.Errorf("items = %+v, want chosen, to try again", items)
	}
}
