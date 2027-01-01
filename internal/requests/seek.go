package requests

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/store"
)

// The alternative of a blocked download (message 523, 3). Its file is waited
// for with no lock held, so the decision is taken twice by the same code:
// checkGrab, when it needs a file it does not have, says which one (seek.want)
// and leaves the grab blocked; with the file in hand the grab is read again and
// checkGrab runs whole once more, under both locks. A torrent that moves
// again, that is complete, gone or replaced by hand meanwhile is seen there,
// and the file is thrown away.
//
// The order of the locks is always checkMu, then the one of the request:
// whoever holds the lock of a request lets it go before runSeek.

// Notes of a blocked grab while the file of its alternative is fetched. The
// second is for one told blocked already: toldState tells them apart, also
// after a restart.
const (
	seekingNote      = "cerco un'alternativa"
	seekingAgainNote = "cerco ancora un'alternativa"
)

// toldState is the state of a grab as its events told it: one blocked only
// while its alternative is fetched was not told yet, neither the block nor,
// if it moves again, the end of it.
func toldState(g store.Grab) store.GrabState {
	if g.State == store.GrabStalled && strings.HasSuffix(g.Note, "; "+seekingNote) {
		return store.GrabDownloading
	}
	return g.State
}

// seek is the search of a file to send in place of a blocked grab.
type seek struct {
	grab  store.Grab // the blocked one, as the check left it
	check int        // its place in CheckReport.Checks

	want   *Pick  // the file to fetch now; nil: none
	wantID string // the ID of its saved release

	// What was fetched, by the ID of the saved release, for the limits of
	// one replacement (maxDownloadTries, maxFilesTried).
	files  map[string]indexer.Payload
	failed map[string]bool // not had, or with no torrent to know it by
	asked  int
	known  int // torrents the request has or discarded
	spent  time.Duration
}

// DefaultSeekRetry is SEARCH_RETRY_MINUTES when not set.
const DefaultSeekRetry = 30 * time.Minute

// notHad is a blocked grab whose alternatives were tried and gave no file: the
// rounds, one every few seconds while another download goes on, do
// not ask their site again before SeekRetry (message 531, 4). It is of that
// release and of that search: a new list does not wait. In memory only.
type notHad struct {
	release string
	found   time.Time
	at      time.Time
}

func (s *Service) noteNotHad(g store.Grab, alts []store.FoundRelease) {
	s.seekMu.Lock()
	defer s.seekMu.Unlock()
	if s.notHad == nil {
		s.notHad = map[int64]notHad{}
	}
	s.notHad[g.ID] = notHad{release: g.ReleaseID, found: alts[0].FoundAt, at: s.now()}
}

// waitsForRetry reports whether the files of alts are not to be asked for yet.
func (s *Service) waitsForRetry(g store.Grab, alts []store.FoundRelease) bool {
	s.seekMu.Lock()
	defer s.seekMu.Unlock()
	n, ok := s.notHad[g.ID]
	if !ok {
		return false
	}
	wait := s.SeekRetry
	if wait <= 0 {
		wait = DefaultSeekRetry
	}
	if n.release == g.ReleaseID && n.found.Equal(alts[0].FoundAt) && s.now().Sub(n.at) < wait {
		return true
	}
	delete(s.notHad, g.ID)
	return false
}

// SeekQueue is the queue of the files to fetch for the blocked downloads:
// RunSeeks works on it, one file at a time, while the monitor goes on.
type SeekQueue struct {
	mu    sync.Mutex
	works []*seek
	more  chan struct{}
}

// NewSeekQueue returns an empty queue.
func NewSeekQueue() *SeekQueue { return &SeekQueue{more: make(chan struct{}, 1)} }

func (q *SeekQueue) put(w *seek) {
	q.mu.Lock()
	q.works = append(q.works, w)
	q.mu.Unlock()
	select {
	case q.more <- struct{}{}:
	default:
	}
}

func (q *SeekQueue) next(ctx context.Context) (*seek, error) {
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		q.mu.Lock()
		if len(q.works) > 0 {
			w := q.works[0]
			q.works = q.works[1:]
			q.mu.Unlock()
			return w, nil
		}
		q.mu.Unlock()
		select {
		case <-ctx.Done():
		case <-q.more:
		}
	}
}

// RunSeeks fetches the alternatives the rounds of the monitor left in Seeks
// and replaces the blocked downloads, until ctx ends. What is left then
// stays blocked in the database: the first round of the next start finds it.
func (s *Service) RunSeeks(ctx context.Context) {
	for {
		w, err := s.Seeks.next(ctx)
		if err != nil {
			return
		}
		c, left, err := s.runSeek(ctx, w)
		switch {
		case ctx.Err() != nil:
			return
		case err != nil:
			s.log().Error("alternative of a blocked download not sent", "request", w.grab.RequestID, "grab", w.grab.ID, "err", err)
		case !left && c.Grab.State != store.GrabStalled:
			s.Wake() // replaced, or moving again: the loop looks at it closely
		}
	}
}

// Seeking reports whether the file of an alternative is being fetched for
// a grab, or waits for its turn.
func (s *Service) Seeking(id int64) bool {
	s.seekMu.Lock()
	defer s.seekMu.Unlock()
	return s.seeking[id]
}

func (s *Service) setSeeking(id int64, on bool) {
	s.seekMu.Lock()
	defer s.seekMu.Unlock()
	if !on {
		delete(s.seeking, id)
		return
	}
	if s.seeking == nil {
		s.seeking = map[int64]bool{}
	}
	s.seeking[id] = true
}

// startSeek notes that the file w wants is being fetched for its grab, so that
// no round takes the grab up until runSeek ends; the lock of the request is
// held. false: the check wants no file.
func (s *Service) startSeek(w *seek, c Check) bool {
	if w.want == nil {
		return false
	}
	w.grab = c.Grab
	s.setSeeking(w.grab.ID, true)
	return true
}

// runSeek fetches the file w wants and checks the grab again with it, until
// the check wants no other. The caller holds no lock. c is the last check;
// left says that there was none to make: the grab is gone, closed by another
// action, or its request is being deleted.
func (s *Service) runSeek(ctx context.Context, w *seek) (c Check, left bool, err error) {
	defer s.setSeeking(w.grab.ID, false)
	for w.want != nil {
		if stopped, err := s.fetchWanted(ctx, w); err != nil || stopped {
			return c, stopped, err
		}
		if c, left, err = s.checkAgain(ctx, w); err != nil || left {
			return c, left, err
		}
	}
	return c, false, nil
}

// fetchWanted fetches the file w wants, with no lock held. A delete of the
// request stops it. An error is only the end of ctx: a file not had is noted
// in w.
func (s *Service) fetchWanted(ctx context.Context, w *seek) (stopped bool, err error) {
	run := s.Store.RequestSearches().Start(ctx, w.grab.RequestID)
	defer run.End()
	w.asked++
	payload, took, ferr := s.fetchFile(run.Context(), w.want.Release, s.fileLimit(w.spent), false)
	w.spent += took
	log := s.log().With("request", w.grab.RequestID, "grab", w.grab.ID, "release", w.grab.Title, "alternative", w.want.Release)
	switch {
	case ctx.Err() != nil:
		return false, ctx.Err()
	case run.Stopped():
		log.Info("alternative not fetched: the request is being deleted")
		return true, nil
	case ferr != nil:
		log.Warn("cannot fetch the alternative, trying the next one", "err", ferr)
		w.fail(w.wantID)
	default:
		if w.files == nil {
			w.files = map[string]indexer.Payload{}
		}
		w.files[w.wantID] = payload
	}
	return false, nil
}

func (w *seek) fail(id string) {
	if w.failed == nil {
		w.failed = map[string]bool{}
	}
	w.failed[id] = true
}

// checkAgain is the check of the monitor for the grab of w with the files had
// so far, on the grab and the torrent as they are now. Once begun it is not
// cut by the end of ctx: a blocked torrent removed has its alternative sent.
func (s *Service) checkAgain(ctx context.Context, w *seek) (c Check, left bool, err error) {
	s.checkMu.Lock()
	defer s.checkMu.Unlock()
	unlock, err := s.Store.RequestLocks().Lock(ctx, w.grab.RequestID)
	if err != nil {
		return c, false, err
	}
	locked := true
	defer func() {
		if locked {
			unlock()
		}
	}()
	if err := ctx.Err(); err != nil {
		return c, false, err
	}
	ctx = context.WithoutCancel(ctx)
	g, err := s.Store.Grab(ctx, w.grab.ID)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return c, false, fmt.Errorf("read again grab %d of request %d: %w", w.grab.ID, w.grab.RequestID, err)
	}
	// The id of a deleted grab may be the one of another download by now.
	if err != nil || g.RequestID != w.grab.RequestID || g.ReleaseID != w.grab.ReleaseID || !g.SentAt.Equal(w.grab.SentAt) || !g.State.Active() {
		s.log().Info("blocked download changed while its alternative was fetched, left alone", "request", w.grab.RequestID, "grab", w.grab.ID)
		return c, true, nil
	}
	torrents, err := s.Torrents.List(ctx)
	if err != nil {
		return c, false, fmt.Errorf("list torrents: %w", err)
	}
	var t *download.Torrent
	for i := range torrents {
		if torrents[i].Has(g.IDs()...) {
			t = &torrents[i]
			break
		}
	}
	w.want = nil
	c, err = s.checkLocked(ctx, g, t, false, w)
	unlock()
	locked = false
	if err == nil && importedIn([]Check{c}) {
		s.finishReplacements(ctx) // as at the end of a round
	}
	return c, false, err
}
