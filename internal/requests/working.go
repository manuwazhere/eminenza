package requests

import "sync/atomic"

// working counts what goes on now and a stop would interrupt: the restart from
// the Settings page says it before.
type working struct{ searches, imports atomic.Int32 }

// Working is how many searches (also the ones waiting for their turn) and how
// many imports go on now, whoever started them. It waits for nothing.
func (s *Service) Working() (searches, imports int) {
	return int(s.working.searches.Load()), int(s.working.imports.Load())
}

// during counts one in n until the function it returns is called.
func during(n *atomic.Int32) (over func()) {
	n.Add(1)
	return func() { n.Add(-1) }
}
