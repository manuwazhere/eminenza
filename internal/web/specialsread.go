package web

import (
	"context"
	"slices"
	"sync"
	"time"

	"github.com/manuwazhere/eminenza/internal/scheduler"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/view"
)

// specialsRetry is how long the page waits before it asks TMDB again for the
// specials of a request whose reading failed: the panel refreshes itself every
// few seconds and must not make a loop of it.
const specialsRetry = 30 * time.Minute

// specialsReads are the readings of season 0 started by the page of a show
// whose specials were never read: one at a time for each request.
type specialsReads struct {
	mu      sync.Mutex
	running map[int64]bool
	failed  map[int64]time.Time
}

// specialsPending says whether the specials of a show request are being read
// from TMDB for its panel, and starts the reading in the background if they
// were never read (no season 0 saved, not even the empty one that means
// «none») and no reading is in progress or failed a short while ago. It takes
// no lock and asks TMDB only from the goroutine, never while the panel is
// built; the result shows at the next refresh of the panel.
func (s *Server) specialsPending(ctx context.Context, req store.Request) bool {
	saved, err := s.opt.Store.Seasons(ctx, req.ID)
	if err != nil || slices.ContainsFunc(saved, func(sn store.Season) bool { return sn.Season == view.SpecialsNumber }) {
		return false
	}
	now := s.opt.Now()
	s.specials.mu.Lock()
	defer s.specials.mu.Unlock()
	if s.specials.running[req.ID] {
		return true
	}
	if at, ok := s.specials.failed[req.ID]; ok && now.Sub(at) < specialsRetry {
		return false
	}
	if s.specials.running == nil {
		s.specials.running = map[int64]bool{}
	}
	s.specials.running[req.ID] = true
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		err := scheduler.ReadSpecials(s.ctx, s.opt.Store, s.opt.TMDB, s.log, req, s.opt.Now())
		s.specials.mu.Lock()
		defer s.specials.mu.Unlock()
		delete(s.specials.running, req.ID)
		if err != nil {
			if s.specials.failed == nil {
				s.specials.failed = map[int64]time.Time{}
			}
			s.specials.failed[req.ID] = s.opt.Now()
		}
	}()
	return true
}
