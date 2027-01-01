package web

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/store"
)

// jobState is where the search of a request stands.
type jobState int

const (
	jobRunning jobState = iota
	jobDone
	jobFailed
	jobNote // not a search: a sentence for the request (the search will start by itself)
)

// job is the last search by hand of a request started from the interface.
type job struct {
	State    jobState
	Finished time.Time
	Summary  string // what the search did, in Italian
	// item: the search is «Rifai la ricerca» of an entry of the page
	// «Release trovate» (D51); nil for any other search.
	item *itemKey

	// stopped: a delete of the request stopped the search, and what to say
	// is decided when the delete is over (settleStopped, R21e): until then
	// the job is not shown, the one before it is. sent is what the search
	// sent before it was stopped.
	stopped bool
	sent    int
	// prev is the job the search took the place of: back when there is
	// nothing to say about a stopped search.
	prev *job
}

// jobs keeps the searches by hand that run in the background, one per
// request. A search takes minutes (every indexer is asked), so the page shows
// "ricerca in corso" and asks again. The state is in memory: a restart
// forgets the summary of the last search, never the results, which are saved
// by the flow itself.
type jobs struct {
	now  func() time.Time
	mu   sync.Mutex
	byID map[int64]job
	// deleting counts the deletes of each request this interface is making
	// (Deleter.Execute): a search they stop is settled when they end.
	deleting map[int64]int
}

func newJobs(now func() time.Time) *jobs {
	return &jobs{now: now, byID: map[int64]job{}, deleting: map[int64]int{}}
}

// get returns the job of a request, if there is one. A stopped search not
// settled yet is not one: the job before it, if any.
func (j *jobs) get(id int64) (job, bool) {
	j.mu.Lock()
	defer j.mu.Unlock()
	jb, ok := j.byID[id]
	if ok && jb.stopped {
		if jb.prev == nil {
			return job{}, false
		}
		return *jb.prev, true
	}
	return jb, ok
}

// running reports whether a search of the request is in progress.
func (j *jobs) running(id int64) bool {
	jb, ok := j.get(id)
	return ok && jb.State == jobRunning
}

// anyRunning reports whether a search of any request is in progress.
func (j *jobs) anyRunning() bool {
	j.mu.Lock()
	defer j.mu.Unlock()
	for _, jb := range j.byID {
		if jb.State == jobRunning && !jb.stopped {
			return true
		}
	}
	return false
}

// begin marks the request as being searched; it reports false when a search
// is already running, which a second click must not duplicate.
func (j *jobs) begin(id int64) bool { return j.beginFor(id, nil) }

// beginFor is begin for the search again of an entry (item), or for any other
// search (nil).
func (j *jobs) beginFor(id int64, item *itemKey) bool {
	j.mu.Lock()
	defer j.mu.Unlock()
	var prev *job
	if jb, ok := j.byID[id]; ok {
		if jb.State == jobRunning {
			return false
		}
		if jb.stopped {
			prev = jb.prev
		} else {
			jb.prev = nil
			prev = &jb
		}
	}
	j.byID[id] = job{State: jobRunning, prev: prev, item: item}
	return true
}

// note records a sentence for a request that no search is running for.
func (j *jobs) note(id int64, text string) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if jb, ok := j.byID[id]; ok && jb.State == jobRunning {
		return
	}
	j.byID[id] = job{State: jobNote, Finished: j.now(), Summary: text}
}

func (j *jobs) finish(id int64, ok bool, summary string) {
	j.mu.Lock()
	defer j.mu.Unlock()
	jb := j.byID[id]
	jb.State, jb.Finished, jb.Summary = jobDone, j.now(), summary
	if !ok {
		jb.State = jobFailed
	}
	j.byID[id] = jb
}

// stop records a search stopped by a delete, with what it sent before. It
// reports whether to settle it now: no delete of this interface is going
// on for the request (it ended first, or the delete is of another process).
func (j *jobs) stop(id int64, sent int) (settleNow bool) {
	j.mu.Lock()
	defer j.mu.Unlock()
	jb := j.byID[id]
	jb.State, jb.Finished, jb.stopped, jb.sent = jobDone, j.now(), true, sent
	j.byID[id] = jb
	return j.deleting[id] == 0
}

// deleteBegins counts a delete of the request this interface makes; the
// function it returns ends it.
func (j *jobs) deleteBegins(id int64) (ends func()) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.deleting[id]++
	return func() {
		j.mu.Lock()
		defer j.mu.Unlock()
		if j.deleting[id]--; j.deleting[id] <= 0 {
			delete(j.deleting, id)
		}
	}
}

// stoppedOf returns the stopped search of a request that is not settled.
func (j *jobs) stoppedOf(id int64) (job, bool) {
	j.mu.Lock()
	defer j.mu.Unlock()
	jb, ok := j.byID[id]
	return jb, ok && jb.stopped
}

// settle gives a stopped search its summary, or with "" puts back the job
// before it (none: nothing). Only a search still stopped and not running:
// a search started again meanwhile is left alone.
func (j *jobs) settle(id int64, summary string) {
	j.mu.Lock()
	defer j.mu.Unlock()
	jb, ok := j.byID[id]
	if !ok || !jb.stopped {
		return
	}
	switch {
	case summary != "":
		jb.stopped, jb.Summary, jb.prev = false, summary, nil
		j.byID[id] = jb
	case jb.prev != nil:
		j.byID[id] = *jb.prev
	default:
		delete(j.byID, id)
	}
}

// searchEnd is how a search of the interface ended: its summary and whether
// it worked, or (stopped) that a delete of the request stopped it, with what
// it sent before.
type searchEnd struct {
	summary string
	ok      bool
	stopped bool
	sent    int
}

// startSearch runs fn in the background for a request, unless one is
// running. The context is the one of the server: shutting down cancels the
// search.
func (s *Server) startSearch(id int64, fn func(ctx context.Context) searchEnd) bool {
	return s.startSearchFor(id, nil, fn)
}

// startSearchFor is startSearch for the search again of an entry of the page
// «Release trovate» (D51), or for any other search with nil.
func (s *Server) startSearchFor(id int64, item *itemKey, fn func(ctx context.Context) searchEnd) bool {
	if !s.jobs.beginFor(id, item) {
		return false
	}
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		end := fn(s.ctx)
		if !end.stopped {
			s.jobs.finish(id, end.ok, end.summary)
			return
		}
		if s.jobs.stop(id, end.sent) {
			s.settleStopped(s.ctx, id)
		}
	}()
	return true
}

// settleStopped says what a search stopped by a delete did, once the delete
// is over (R21e): the delete of this interface settles it when it ends,
// with what is true then; a search that ends after it, or stopped by a
// delete of another process, settles it itself. One reading of the request,
// and of what is left to search for, for each stopped search:
//   - the request is gone: «Ricerca interrotta: richiesta eliminata.»;
//   - the search sent something: that, «poi interrotta da un'eliminazione»,
//     with nothing about what is left;
//   - something is left to search for: «Ricerca interrotta da
//     un'eliminazione.», and who searches for the rest;
//   - nothing is left: no summary, the one before stays (none: nothing).
func (s *Server) settleStopped(ctx context.Context, id int64) {
	jb, ok := s.jobs.stoppedOf(id)
	if !ok {
		return
	}
	req, err := s.opt.Store.Request(ctx, id)
	switch {
	case errors.Is(err, store.ErrNotFound):
		s.jobs.settle(id, "Ricerca interrotta: richiesta eliminata.")
		return
	case err != nil:
		s.log.Warn("search stopped by a delete: request not read", "request", id, "err", err)
		s.jobs.settle(id, "Ricerca interrotta da un'eliminazione.")
		return
	}
	if jb.sent > 0 {
		s.jobs.settle(id, fmt.Sprintf("%d %s, poi interrotta da un'eliminazione.", jb.sent, plural(jb.sent, "release inviata", "release inviate")))
		return
	}
	left, err := s.leftToSearch(ctx, req)
	if err != nil {
		s.log.Warn("search stopped by a delete: what is left not read", "request", id, "err", err)
		left = true
	}
	switch {
	case !left:
		s.jobs.settle(id, "")
	case s.opt.Config.Scheduler:
		s.jobs.settle(id, "Ricerca interrotta da un'eliminazione. Il resto si cerca da solo nei prossimi giri.")
	default:
		s.jobs.settle(id, "Ricerca interrotta da un'eliminazione. Per il resto usa «Cerca ora».")
	}
}

// leftToSearch reports whether something of a request is still to be
// searched for: with the automatic searches on, a row of the scheduler that
// is not suspended (due now or later: it is searched by itself); with them
// off, an item not sent of a season that is searched.
func (s *Server) leftToSearch(ctx context.Context, req store.Request) (bool, error) {
	if s.opt.Config.Scheduler {
		rows, err := s.opt.Store.Schedules(ctx, req.ID)
		if err != nil {
			return false, err
		}
		for _, r := range rows {
			if r.State == store.ScheduleActive && r.Kind != store.ScheduleLibrary { // a library row (D48) is no item left to search
				return true, nil
			}
		}
		return false, nil
	}
	items, err := s.opt.Store.Items(ctx, req.ID)
	if err != nil {
		return false, err
	}
	for _, it := range items {
		if it.State != store.StateSent && !requests.IsSpecial(it) {
			return true, nil
		}
	}
	return false, nil
}

// itemOf is the entry whose search again is running or was the last one of
// the request, if the last search was one.
func (j *jobs) itemOf(id int64) (itemKey, bool) {
	jb, ok := j.get(id)
	if !ok || jb.item == nil {
		return itemKey{}, false
	}
	return *jb.item, true
}
