package web

import (
	"context"
	"sync"
	"time"

	"github.com/manuwazhere/eminenza/internal/view"
)

// snapshotTTL is how long a reading of the torrents is shared: every tab and
// every client that asks within it gets the same reading, so that the
// refresh every second never multiplies the readings of the engine (which
// take the lock of the library).
const snapshotTTL = time.Second

// snapshot is a shared reading of the engine (the torrents, its totals and
// signals): at most one reading at a time, and none again within
// snapshotTTL.
type snapshot[T any] struct {
	mu      sync.Mutex
	at      time.Time
	items   T
	err     error
	reading chan struct{} // closed when the reading in progress ends; nil when none
}

// dlSnapshot is the shared reading of the torrents.
type dlSnapshot = snapshot[[]view.DownloadItem]

// get returns the reading of now: the shared one while it is fresh,
// otherwise a new one, read once for everyone waiting. fresh asks for a
// reading made after the call (a plan to confirm, after an action).
func (d *snapshot[T]) get(ctx context.Context, read func(context.Context) (T, error), fresh bool) (T, error) {
	for {
		d.mu.Lock()
		if wait := d.reading; wait != nil {
			// one reading at a time: wait for it, then look again
			d.mu.Unlock()
			select {
			case <-wait:
				continue
			case <-ctx.Done():
				var zero T
				return zero, ctx.Err()
			}
		}
		if !fresh && !d.at.IsZero() && time.Since(d.at) < snapshotTTL {
			items, err := d.items, d.err
			d.mu.Unlock()
			return items, err
		}
		done := make(chan struct{})
		d.reading = done
		d.mu.Unlock()
		// The reading is everyone's: it does not end with the request that
		// started it.
		rctx, cancel := context.WithTimeout(context.Background(), downloadsTimeout)
		items, err := read(rctx)
		cancel()
		d.mu.Lock()
		d.items, d.err, d.at, d.reading = items, err, time.Now(), nil
		d.mu.Unlock()
		close(done)
		return items, err
	}
}

// forget makes the next reading a new one (after an action).
func (d *snapshot[T]) forget() {
	d.mu.Lock()
	d.at = time.Time{}
	d.mu.Unlock()
}
