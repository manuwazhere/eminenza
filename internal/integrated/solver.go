package integrated

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"strings"
	"time"

	"github.com/manuwazhere/eminenza/internal/cardigann"
	"github.com/manuwazhere/eminenza/internal/config"
	"github.com/manuwazhere/eminenza/internal/store"
)

// The address of the solver is a setting read again at every search, from the
// database, so a change made by the page or by a command counts from the next
// one. The cookies a solver got are good only with that solver (its address on
// the network, its browser): each row says which one it is of (solverMark), and
// those of another are not used, and serve removes them (Options.Sweep). The cookies of a login are not of
// the solver (cardigann.SessionHost), and stay: the logins are counted.

// solverNow is the address of the solver in force, "" for none; st may be a
// transaction.
func (s *Set) solverNow(ctx context.Context, st *store.Store) (string, error) {
	values, err := st.Settings(ctx)
	if err != nil {
		return "", err
	}
	return config.SolverIn(s.opts.SolverURL, values), nil
}

// solverMark tells a solver from another without its address.
func solverMark(addr string) string {
	if addr == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(addr))
	return hex.EncodeToString(sum[:8])
}

// ofSolver reports whether what is saved for a host came from the solver addr.
// A row with no mark is of the solver of the environment, the only one there
// could be up to 0.9.6.
func (s *Set) ofSolver(c store.SolverCookies, addr string) bool {
	if c.Solver == "" {
		return addr == s.opts.SolverURL
	}
	return c.Solver == solverMark(addr)
}

func isSession(host string) bool { return strings.HasPrefix(host, cardigann.SessionHost("")) }

// ifSolver runs fn in a transaction, only while addr is still the solver in
// force: a search that began with the one before writes nothing.
func (s *Set) ifSolver(ctx context.Context, addr string, fn func(tx *store.Store) error) error {
	return s.opts.Store.Tx(ctx, func(tx *store.Store) error {
		now, err := s.solverNow(ctx, tx)
		if err != nil || now != addr {
			return err
		}
		return fn(tx)
	})
}

// saveSolved keeps what the solver addr got for a host of the indexer id.
func (s *Set) saveSolved(ctx context.Context, id int64, addr, host string, c store.SolverCookies) error {
	c.Solver = solverMark(addr)
	return s.ifSolver(ctx, addr, func(tx *store.Store) error { return tx.SaveIndexerCookies(ctx, id, host, c) })
}

// forgetOthers removes from the table what other solvers than addr got, for
// every indexer: at the first search of the Set and when the address changes.
func (s *Set) forgetOthers(ctx context.Context, addr string) {
	s.sweepMu.Lock()
	done := s.swept && s.sweptFor == addr
	s.sweepMu.Unlock()
	if done {
		return
	}
	n := 0
	err := s.ifSolver(ctx, addr, func(tx *store.Store) error {
		rows, err := tx.Indexers(ctx)
		if err != nil {
			return err
		}
		for _, ix := range rows {
			cookies, err := tx.IndexerCookies(ctx, ix.ID)
			if err != nil {
				return err
			}
			for host, c := range cookies {
				if isSession(host) || s.ofSolver(c, addr) {
					continue
				}
				if err := tx.DeleteIndexerCookies(ctx, ix.ID, host); err != nil {
					return err
				}
				n++
			}
		}
		return nil
	})
	if err != nil {
		// Not used all the same: hooks looks at the mark of each.
		s.opts.Log.Warn("cookies of the solver of before not forgotten", "err", err)
		return
	}
	if n > 0 {
		s.opts.Log.Info("the solver changed: the cookies of the one before are forgotten", "hosts", n)
	}
	s.sweepMu.Lock()
	s.swept, s.sweptFor = true, addr
	s.sweepMu.Unlock()
}

// solverHooks are OnSolved and OnCleared of an engine made with the solver
// addr, for the indexer id: they keep and forget in the table.
func (s *Set) solverHooks(id int64, name, addr string) (solved func(string, []*http.Cookie, string), cleared func(string)) {
	log := s.opts.Log.With("indexer", name)
	solved = func(host string, cs []*http.Cookie, ua string) {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := s.saveSolved(ctx, id, addr, host, store.SolverCookies{Cookies: cs, UserAgent: ua, SolvedAt: time.Now()}); err != nil {
			log.Warn("cookies of the solver not saved", "host", host, "err", err)
		}
	}
	cleared = func(host string) {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := s.ifSolver(ctx, addr, func(tx *store.Store) error { return tx.DeleteIndexerCookies(ctx, id, host) }); err != nil {
			log.Warn("cookies of the solver not forgotten", "host", host, "err", err)
		}
	}
	return solved, cleared
}
