package integrated

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/manuwazhere/eminenza/internal/cardigann"
	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/store"
)

// Integrated implements indexer.HashChecker: every release of the set is
// of an integrated indexer.
func (s *Set) Integrated(indexer.Release) bool { return true }

// CheckHash implements indexer.HashChecker: the hashes of the payload of
// Download (the .torrent, or the magnet the indexer gives), kept nowhere.
// The error is only its kind (hashCheckReason): the one of the engine may
// carry the link of the release, with its key.
func (s *Set) CheckHash(ctx context.Context, r indexer.Release) (indexer.Hashes, error) {
	pl, err := s.Download(ctx, r)
	if err != nil {
		return indexer.Hashes{}, errors.New(hashCheckReason(ctx, err))
	}
	h, err := pl.Hashes()
	if err != nil {
		return indexer.Hashes{}, errors.New("not a .torrent")
	}
	return h, nil
}

// UsesSolver implements indexer.SolverUser, from the row of the indexer: its
// solver mode is always, or auto and the site asked for it already (the
// cookies the solver got are saved with the row).
func (s *Set) UsesSolver(ctx context.Context, r indexer.Release) bool {
	addr, err := s.solverNow(ctx, s.opts.Store)
	if err != nil || addr == "" {
		return false
	}
	name := strings.TrimSuffix(r.Indexer, indexer.EmbeddedSuffix)
	rows, err := s.opts.Store.Indexers(ctx)
	if err != nil {
		return false
	}
	for _, ix := range rows {
		if ix.Name != name {
			continue
		}
		if ix.Solver != store.SolverAuto {
			return ix.Solver == store.SolverAlways
		}
		cookies, err := s.opts.Store.IndexerCookies(ctx, ix.ID)
		if err != nil {
			return false
		}
		for host, c := range cookies {
			if !isSession(host) && s.ofSolver(c, addr) {
				return true
			}
		}
		return false
	}
	return false
}

// hashCheckReason is the kind of an error of a download, without the words
// of the error: timeout, canceled, the status of the site, login, the
// indexer not in the table, not a .torrent, or failed.
func hashCheckReason(ctx context.Context, err error) string {
	var se *cardigann.StatusError
	var le *cardigann.LoginError
	var we *cardigann.LoginWaitError
	var te interface{ Timeout() bool }
	switch {
	case errors.Is(err, context.DeadlineExceeded) || errors.As(err, &te) && te.Timeout():
		return "timeout"
	case errors.Is(err, context.Canceled) || ctx.Err() != nil:
		return "canceled"
	case errors.As(err, &we):
		return "login not possible now"
	case errors.As(err, &se):
		return fmt.Sprintf("site answered %d", se.Code)
	case errors.As(err, &le):
		return "login refused"
	case errors.Is(err, store.ErrNoIndexer):
		return "indexer not in the table"
	case strings.Contains(err.Error(), "not a .torrent"):
		return "not a .torrent"
	}
	return "download failed"
}
