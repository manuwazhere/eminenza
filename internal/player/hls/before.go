package hls

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// The film before the piece asked for: ffmpeg goes forward from where it began,
// and who goes back would wait. A second ffmpeg makes what is missing there, and
// follows who goes back: at every piece asked for, where less than enoughBefore
// is ready before it, two minutes more are made, down to the beginning. It works
// when nobody needs anything: the film ahead is ready, for this person and for
// the others, and no other one is at this work. It is held back like the first,
// one piece at a time, and it only takes room that is free or of pieces far from
// here: where they do not fit they are not made, for they would be the first to
// go.
//
// ffmpeg writes forward, so of a block the piece nearest to who watches comes
// last. The blocks are short where little is ready, and grow with it.
const (
	before       = 2 * time.Minute
	enoughBefore = 90 * time.Second       // under before: once made, nothing begins again until who watches goes back
	shortBlock   = 30 * time.Second       // under a second of work, 5.1 sound included
	readyFirst   = 30 * time.Second       // ready beyond the piece asked for, before this work
	lookAgain    = 200 * time.Millisecond // the others do not always wake who waits for them
	queue        = time.Second            // for the second ffmpeg, while it makes a piece somebody else waits for
)

var (
	// errEnough is that the piece where a block ends has come.
	errEnough = errors.New("all the pieces before are there")
	// errNoRoom is that the scenes here are too heavy for what was reckoned.
	errNoRoom = errors.New("no room for the pieces before")
)

// follow gives s the work of what is missing before piece n, if there is any,
// and stops the one there is if who watches has gone elsewhere. Called with the
// lock.
func (m *Manager) follow(s *session, n int) {
	if m.ctx.Err() != nil || !s.holding {
		return
	}
	from := s.readyFrom(n)
	if b := s.back; b.working() {
		if b.first <= n && b.first <= from && from <= b.end {
			return
		}
		b.cancel()
		s.back = nil
	}
	if from == 0 || s.index.Cuts[n]-s.index.Cuts[from] >= enoughBefore || s.tight {
		return
	}
	if b := s.reach(m, n, from); b != nil {
		m.goBack(s, b)
		return
	}
	s.back = &run{start: from, next: from, end: from, spare: true, done: true, err: errNoRoom, cancel: func() {}}
}

// mend has the second ffmpeg make piece n, which somebody waits for, where the
// film is ready a little further: the first one stays where it is. Or who goes
// back quickly, before anything was made there, would have it begin again every
// time, and never get far enough for the rest. ok false is that the first has to
// begin from n, unless busy: somebody else waits for a piece of the second one,
// which is free after that. Called with the lock.
func (m *Manager) mend(s *session, n int) (ok, busy bool) {
	end := s.join(n)
	if end < 0 || s.tight || s.run != nil && s.run.err != nil {
		return false, false
	}
	b := s.reach(m, n, n)
	if b == nil {
		return false, false
	}
	for _, o := range m.sessions { // one in all
		if o == s || !o.back.working() || !o.back.begun {
			continue
		}
		if o.waitsForBack() {
			return false, true
		}
		m.requeue(o)
	}
	if s.back != nil {
		s.back.cancel()
	}
	b.end, b.urgent, b.begun = end, true, true
	m.goBack(s, b)
	return true, false
}

// waitsForBack is whether somebody waits for a piece the second ffmpeg of s has
// still to make. Called with the lock.
func (s *session) waitsForBack() bool {
	for w := range s.waiting {
		if _, ok := s.pieces[w]; !ok && s.back.next <= w && w < s.back.end {
			return true
		}
	}
	return false
}

// requeue stops the second ffmpeg of s, for somebody who waits, and gives what
// is left of its work a new turn: s may be in pause, and ask for nothing more.
// Called with the lock.
func (m *Manager) requeue(s *session) {
	b := s.back
	b.cancel()
	m.goBack(s, &run{start: b.end, next: b.end, end: b.end, first: b.first, behind: b.behind, spare: true})
}

// roomier has the work before begin again for who had no room for it, when the
// part of each has grown from was. Called with the lock.
func (m *Manager) roomier(was int64) {
	if m.part() <= was {
		return
	}
	for _, s := range m.sessions {
		if s.tight && s.holding {
			s.tight = false
			if s.run != nil { // or he has been still for long
				m.follow(s, s.wanted)
			}
		}
	}
}

// join is where the film ready after the missing piece n begins, -1 if it is far
// or too little. Called with the lock.
func (s *session) join(n int) int {
	for e := n + 1; e < s.index.Len() && s.index.Cuts[e]-s.index.Cuts[n] <= before; e++ {
		to := e
		for to < s.index.Len() {
			if _, ok := s.pieces[to]; !ok && !s.hollow[to] {
				break
			}
			to++
		}
		if to == e {
			continue
		}
		if s.run.working() {
			if e <= s.run.next && to >= s.run.next {
				return e
			}
		} else if to == s.index.Len() || s.index.Cuts[to]-s.index.Cuts[e] >= readyFirst {
			return e
		}
		e = to
	}
	return -1
}

// reach is the work before piece n, down to two minutes before piece from, where
// what is ready begins; nil if it does not fit. Called with the lock.
func (s *session) reach(m *Manager, n, from int) *run {
	all := s.index.Cuts[n] - s.index.Cuts[0]
	behind := min(s.index.Cuts[n]-s.index.Cuts[from]+before, all, s.room(m))
	first := s.index.At(s.index.Cuts[n] - behind)
	if behind < min(before, all) || first > from || first == from && from > 0 {
		return nil
	}
	return &run{start: from, next: from, end: from, first: first, behind: behind, spare: true}
}

// goBack sets b at work for s. Called with the lock.
func (m *Manager) goBack(s *session, b *run) {
	b.ctx, b.cancel = context.WithCancel(m.ctx)
	s.back = b
	m.wg.Go(func() {
		defer b.cancel()
		err := errEnough
		for errors.Is(err, errEnough) {
			prefix, more := m.block(s, b)
			if !more {
				break
			}
			if err = m.turn(s, b); err == nil {
				err = m.alone(s, b, prefix)
			}
		}
		m.mu.Lock()
		defer m.mu.Unlock()
		b.done, b.err = true, err
		switch {
		case s.back != b || errors.Is(err, errStopped):
		case errors.Is(err, errEnough):
			m.follow(s, s.wanted) // who watches may have gone on going back
		default:
			s.tight = true // or every piece asked for would try again
			m.log.Debug("player: the pieces before are not made", "film", s.film.Path, "from", b.start, "err", err)
		}
		s.wake()
	})
}

// alone is work, once the ffmpeg that was at this before has ended: it was
// stopped, or b would not have its turn, and that takes a moment.
func (m *Manager) alone(s *session, b *run, prefix string) error {
	select {
	case m.spare <- struct{}{}:
		defer func() { <-m.spare }()
		return m.work(s, b, prefix)
	case <-b.ctx.Done():
		return errStopped
	}
}

// readyFrom is the first of the pieces that are there, one after the other, up
// to piece n; n itself for none. The ones the first ffmpeg has still to make
// count: they are its work. Called with the lock.
func (s *session) readyFrom(n int) int {
	for n > 0 {
		_, ok := s.pieces[n-1]
		if !ok && !s.hollow[n-1] && !(s.run.working() && n-1 >= s.run.next) {
			break
		}
		n--
	}
	return n
}

// room is how much film may be kept before who watches, with what is prepared
// ahead: a fifth stays out, for the scenes are not all alike. Called with the
// lock.
func (s *session) room(m *Manager) time.Duration {
	return s.fits(m)*4/5 - s.ahead(m)
}

// block chooses the next pieces for b to make, the nearest to who watches first.
func (m *Manager) block(s *session, b *run) (prefix string, more bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if b.urgent { // the piece somebody waits for, chosen by mend
		b.urgent = false
		m.spares++
		return m.prefix(s), true
	}
	b.end = s.readyFrom(b.end)
	if b.end <= b.first {
		return "", false
	}
	end := s.index.Cuts[b.end]
	long := min(max(s.index.Cuts[s.wanted]-end, shortBlock), before)
	b.start = max(s.index.At(end-long), b.first)
	if s.index.Cuts[b.start]-s.index.Cuts[b.first] < shortBlock/2 {
		b.start = b.first // no ffmpeg for a crumb
	}
	b.next, b.begun, b.writing = b.start, false, 0
	m.spares++
	return m.prefix(s), true
}

// turn waits for the moment to begin, and finds the first piece missing.
func (m *Manager) turn(s *session, b *run) error {
	for {
		m.mu.Lock()
		if b.begun { // somebody waits
			m.unlock()
			return nil
		}
		if !s.worth(m, b) {
			m.unlock()
			return errStopped
		}
		if m.quiet(s, b) {
			for b.start < b.end {
				if _, ok := s.pieces[b.start]; !ok {
					break
				}
				b.start++
			}
			b.next = b.start
			b.begun = b.start < b.end
			m.unlock()
			if b.start == b.end {
				return errEnough
			}
			return nil
		}
		if err := m.later(s, b); err != nil {
			return err
		}
	}
}

// later leaves the lock, and waits before looking again.
func (m *Manager) later(s *session, b *run) error {
	changed := s.changed
	m.unlock()
	t := time.NewTimer(lookAgain)
	defer t.Stop()
	select {
	case <-changed:
	case <-t.C:
	case <-b.ctx.Done():
		return errStopped
	}
	return nil
}

// admitSpare is admit for this work. there is that the piece exists already.
func (m *Manager) admitSpare(s *session, b *run, n int) (there bool, err error) {
	for {
		m.mu.Lock()
		if n > b.next {
			for i := b.next; i < n; i++ { // or they would be looked for again for ever
				if _, ok := s.pieces[i]; !ok {
					s.hollow[i] = true
				}
			}
			b.next = n
			s.wake()
		}
		if n >= b.end {
			m.unlock()
			return false, errEnough
		}
		if _, ok := s.pieces[n]; ok {
			b.next = n + 1 // it is not made here, even if it goes now
			m.unlock()
			return true, nil
		}
		asked := s.back == b && b.ctx.Err() == nil && s.waitedBy(n) // who watches went back here: no more waiting
		if !asked && !s.worth(m, b) {
			m.unlock()
			return false, errStopped
		}
		if asked || m.quiet(s, b) {
			if !s.makeRoom(m, b, n, !asked) && !asked {
				m.unlock()
				return false, errNoRoom
			}
			b.writing = s.guess(n)
			m.unlock()
			free, err := m.free(m.dir)
			if err == nil && free < reserve+b.writing {
				err = fmt.Errorf("%w: %s free", ErrSpace, gigabytes(free))
			}
			return false, err
		}
		if err := m.later(s, b); err != nil {
			return false, err
		}
	}
}

// worth is whether the pieces before are still of use, and fit with what is
// prepared ahead: another person may have come. Called with the lock.
func (s *session) worth(m *Manager, b *run) bool {
	return b.ctx.Err() == nil && s.back == b && !s.tight && (s.run == nil || s.run.err == nil) &&
		s.wanted >= b.first && b.behind <= s.room(m)
}

// quiet is whether nobody needs the machine: everybody has some film ready
// ahead. Called with the lock.
func (m *Manager) quiet(s *session, b *run) bool {
	for _, o := range m.sessions {
		if o != s && (len(o.waiting) > 0 || !b.begun && o.back != nil && o.back.begun && !o.back.done) {
			return false
		}
		if r := o.run; r != nil && !r.done && r.next < o.index.Len() && o.index.Cuts[r.next]-o.index.Cuts[o.wanted] < readyFirst {
			return false
		}
	}
	return true
}
