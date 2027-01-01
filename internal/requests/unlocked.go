package requests

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/tmdb"
)

// Limits of the files a run fetches from the indexers with no lock held. The
// timeout of an indexer is for each HTTP request, and a login or a solver
// make more than one for a file.
const (
	// DefaultFileTimeout is how long one .torrent may take.
	DefaultFileTimeout = 2 * time.Minute
	// DefaultItemFilesTimeout is how long the files tried for one item may
	// take in all; then the item is left as one whose file was not had.
	DefaultItemFilesTimeout = 5 * time.Minute
)

// errFilesTime is the cause of a file not asked for because those before it
// took all the time of the item (DefaultItemFilesTimeout).
var errFilesTime = errors.New("the files of the item took too long, not fetching this one")

// pauseError is why a run cannot go on after it let the lock of its request
// go: stopped by a delete (ErrSearchStopped), its context canceled, the lock
// or the database not had. It is an error of the search and never of a
// release or of the downloader: nothing is written for it.
type pauseError struct{ err error }

func (e *pauseError) Error() string { return e.err.Error() }
func (e *pauseError) Unwrap() error { return e.err }

// leavesItem reports whether an error of send leaves the item as it is: a
// download came for it meanwhile, or the run was stopped.
func leavesItem(err error) bool {
	var pe *pauseError
	return errors.Is(err, ErrItemCovered) || errors.Is(err, ErrChoiceByHand) || errors.As(err, &pe)
}

// unlocked calls f, which waits for a service, with the lock of the request
// let go, as run.search does with the indexers. A delete of the request
// cancels the context of f. The lock is taken back whatever happens, and the
// request, its items and its discarded releases are read again: the caller
// looks again at what it had decided on them. Its error is a *pauseError.
func (r *run) unlocked(ctx context.Context, f func(ctx context.Context)) error {
	if r.held.stopped() {
		return &pauseError{ErrSearchStopped}
	}
	r.held.release()
	f(r.held.searchContext(ctx))
	if err := r.held.retake(context.WithoutCancel(ctx)); err != nil {
		return &pauseError{err}
	}
	if r.held.stopped() {
		r.log().Info("run stopped: the request is being deleted, nothing saved or sent", "request", r.req.ID)
		return &pauseError{ErrSearchStopped}
	}
	if err := ctx.Err(); err != nil {
		return &pauseError{err}
	}
	switch err := r.reload(ctx); {
	case errors.Is(err, store.ErrNotFound):
		r.log().Info("request deleted meanwhile: nothing saved or sent", "request", r.req.ID)
		return &pauseError{fmt.Errorf("request %d: %w", r.req.ID, ErrSearchStopped)}
	case err != nil:
		return &pauseError{err}
	}
	return nil
}

// sentSince reports whether an item was sent after before was read: itself,
// the season it is of, or an episode of it for a season.
func (r *run) sentSince(before []store.Item, season, episode int) bool {
	was := map[[2]int]bool{}
	for _, it := range before {
		was[[2]int{it.Season, it.Episode}] = it.State == store.StateSent
	}
	for _, it := range r.items {
		if it.State != store.StateSent || it.Season != season || was[[2]int{it.Season, it.Episode}] {
			continue
		}
		if it.Episode == episode || season > 0 && (it.Episode == 0 || episode == 0) {
			return true
		}
	}
	return false
}

// readTMDB reads from TMDB with no lock held.
func readTMDB[T any](ctx context.Context, r *run, read func(ctx context.Context) (T, error)) (v T, err error) {
	if perr := r.unlocked(ctx, func(ctx context.Context) { v, err = read(ctx) }); perr != nil {
		return v, perr
	}
	return v, err
}

func (r *run) readMovie(ctx context.Context) (tmdb.Movie, error) {
	id := r.req.TMDBID
	return readTMDB(ctx, r, func(ctx context.Context) (tmdb.Movie, error) { return r.TMDB.Movie(ctx, id) })
}

// readShow reads the show of the request into r.show.
func (r *run) readShow(ctx context.Context) error {
	id := r.req.TMDBID
	sh, err := readTMDB(ctx, r, func(ctx context.Context) (tmdb.Show, error) { return r.TMDB.Show(ctx, id) })
	if err == nil {
		r.show = sh
	}
	return err
}

func (r *run) readSeason(ctx context.Context, number int) (tmdb.Season, error) {
	id := r.req.TMDBID
	sd, err := readTMDB(ctx, r, func(ctx context.Context) (tmdb.Season, error) { return r.TMDB.Season(ctx, id, number) })
	if err == nil {
		if r.seasons == nil {
			r.seasons = map[int]tmdb.Season{}
		}
		r.seasons[number] = sd
		err = r.readTitles(ctx, sd, number)
	}
	return sd, err
}

// fetch gets the file of a chosen release with no lock held, within the
// limits of one file and of all the files of its item. Its errors: a
// *pauseError; ErrItemCovered when the item was sent meanwhile, whether the
// file came or not; a *fetchError for a file not had; errDiscardedTorrent
// when the release was discarded meanwhile.
func (r *run) fetch(ctx context.Context, p *Pick) (indexer.Payload, error) {
	item := [2]int{p.Season, p.Episode}
	limit := r.fileLimit(r.fetchTime[item])
	if limit <= 0 {
		return indexer.Payload{}, &fetchError{errFilesTime}
	}

	before := r.items
	var payload indexer.Payload
	var ferr error
	var took time.Duration
	perr := r.unlocked(ctx, func(ctx context.Context) {
		payload, took, ferr = r.fetchFile(ctx, p.Release, limit, false)
	})
	if r.fetchTime == nil {
		r.fetchTime = map[[2]int]time.Duration{}
	}
	r.fetchTime[item] += took
	covered := r.sentSince(before, p.Season, max(p.Episode, p.For))
	if p.view != nil && p.Episode == 0 && p.For == 0 {
		covered = r.seasonSent(p.Season) // an episode sent meanwhile does not cover its season: reserveFor looks
	}
	switch {
	case perr != nil:
		return indexer.Payload{}, perr
	case covered:
		err := fmt.Errorf("%w (inviata durante lo scaricamento del file)", ErrItemCovered)
		r.searchDiscarded(ctx, p, err)
		return indexer.Payload{}, err
	case ferr != nil:
		return indexer.Payload{}, &fetchError{ferr}
	case r.excluded[p.Release.ID()]:
		r.log().Info("release not sent: discarded while its file was fetched", "request", r.req.ID, "release", p.Release)
		return indexer.Payload{}, fmt.Errorf("%q: %w", p.Release.Title, errDiscardedTorrent)
	}
	return payload, nil
}

// fileLimit is how long the next file of an item may take, when the ones
// before it took spent; 0 or less: no time left.
func (s *Service) fileLimit(spent time.Duration) time.Duration {
	perFile, perItem := s.FileTimeout, s.ItemFilesTimeout
	if perFile <= 0 {
		perFile = DefaultFileTimeout
	}
	if perItem <= 0 {
		perItem = DefaultItemFilesTimeout
	}
	return min(perFile, perItem-spent)
}

// ErrSiteBusy: the time of a choice by hand was over while the indexer was
// still answering another request of the app.
var ErrSiteBusy = errors.New("the indexer is still answering another request")

// fetchFile is the one place that asks an indexer for the file of a release
// (TestOnePlaceFetchesFiles), within limit and with no lock held by the
// caller. Never two requests at once to an indexer read through the solver
// (CopyQueue.fetching): it waits for the one in progress, outside of limit.
// byHand: someone is waiting for this file, which goes before the others.
// took is without the wait.
func (s *Service) fetchFile(ctx context.Context, rel indexer.Release, limit time.Duration, byHand bool) (p indexer.Payload, took time.Duration, err error) {
	slow, asked := s.slowIndexer(ctx, rel), time.Now()
	end, err := s.Copies.fetching(ctx, slow, byHand)
	if wait := time.Since(asked).Round(time.Millisecond); wait > time.Second {
		s.log().Info("file waited for another request to its indexer", "indexer", slow, "release", rel, "by_hand", byHand, "waited", wait.String())
	}
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			err = fmt.Errorf("%w: %w", ErrSiteBusy, err)
		}
		return p, 0, err
	}
	defer end()
	// Before the limit is set: a file that takes all of it must count as all
	// of it, or a moment would be left for the next one.
	began := time.Now()
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	p, err = s.Indexer.Download(ctx, rel)
	return p, time.Since(began), err
}

// slowIndexer is the name of the indexer of rel when it is read through the
// challenge solver, "" otherwise.
func (s *Service) slowIndexer(ctx context.Context, rel indexer.Release) string {
	if su, ok := s.Indexer.(indexer.SolverUser); ok && su.UsesSolver(ctx, rel) {
		return rel.Indexer
	}
	return ""
}
