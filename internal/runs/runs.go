// Package runs keeps the runs in progress in this process by key (the ID of
// a request), so that they can be stopped from elsewhere: a delete stops the
// searches of its request before it takes the lock of the request.
package runs

import (
	"context"
	"sync"
	"sync/atomic"
	"time"
)

// Set is the runs in progress, by key. The zero value is ready to use.
type Set struct {
	mu    sync.Mutex
	byKey map[int64]map[*Run]bool
}

// Run is one run of a key. Its context is canceled by Stop; End removes it.
type Run struct {
	set     *Set
	key     int64
	ctx     context.Context
	cancel  context.CancelFunc
	done    chan struct{}
	stopped atomic.Bool
	endOnce sync.Once
}

// Start records a run of key. Its context is ctx, canceled also by Stop.
// The caller must call End when the run is over.
func (s *Set) Start(ctx context.Context, key int64) *Run {
	rctx, cancel := context.WithCancel(ctx)
	r := &Run{set: s, key: key, ctx: rctx, cancel: cancel, done: make(chan struct{})}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.byKey == nil {
		s.byKey = map[int64]map[*Run]bool{}
	}
	if s.byKey[key] == nil {
		s.byKey[key] = map[*Run]bool{}
	}
	s.byKey[key][r] = true
	return r
}

// Context is canceled when the run is stopped, or when the context it was
// started with is.
func (r *Run) Context() context.Context { return r.ctx }

// Stopped reports whether Stop stopped the run.
func (r *Run) Stopped() bool { return r.stopped.Load() }

// End removes the run from its set; a second call does nothing.
func (r *Run) End() {
	r.endOnce.Do(func() {
		s := r.set
		s.mu.Lock()
		delete(s.byKey[r.key], r)
		if len(s.byKey[r.key]) == 0 {
			delete(s.byKey, r.key)
		}
		s.mu.Unlock()
		r.cancel()
		close(r.done)
	})
}

// Stop marks every run of key as stopped, cancels their contexts and waits
// until they end, at most wait or until ctx is done. n is how many it
// stopped, ended whether they all ended in time.
func (s *Set) Stop(ctx context.Context, key int64, wait time.Duration) (n int, ended bool) {
	s.mu.Lock()
	var stopped []*Run
	for r := range s.byKey[key] {
		r.stopped.Store(true)
		r.cancel()
		stopped = append(stopped, r)
	}
	s.mu.Unlock()
	if len(stopped) == 0 {
		return 0, true
	}
	t := time.NewTimer(wait)
	defer t.Stop()
	for _, r := range stopped {
		select {
		case <-r.done:
		case <-t.C:
			return len(stopped), false
		case <-ctx.Done():
			return len(stopped), false
		}
	}
	return len(stopped), true
}

// Len is how many keys have runs in progress.
func (s *Set) Len() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.byKey)
}
