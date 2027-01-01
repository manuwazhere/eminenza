package integrated

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/manuwazhere/eminenza/internal/cardigann"
	"github.com/manuwazhere/eminenza/internal/catalog"
	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/store"
)

// LoginName is the file, in the folder of the catalogs, that keeps the
// state of the logins (cardigann.LoginState) by definition: the wait after a
// failure and the logins of the last hour outlive a restart, and count also
// for an indexer being added or deleted and added again. A file and not a
// column, so that the schema does not change. No credential goes there.
const LoginName = "login.json"

// LoginFile is the path of LoginName in a data folder.
func LoginFile(dataDir string) string { return filepath.Join(dataDir, catalog.Dir, LoginName) }

// loginRecord is the state of the logins of a definition.
type loginRecord struct {
	// For is the definition, domain and solver mode the state is of: with
	// others, a refusal or a wait of before says nothing.
	For string `json:"for,omitempty"`
	// Epoch grows when the user starts again from nothing («Prova», the
	// settings saved): every engine of before is dropped, in every Set and
	// in every process.
	Epoch int `json:"epoch,omitempty"`
	cardigann.LoginState
}

// loginStates are the records by the id of the definition: in the file, or
// in memory without a path or when the file cannot be written.
type loginStates struct {
	path string
	mu   sync.Mutex
	mem  map[string]loginRecord
	// bad: the last write failed, the memory is newer than the file.
	bad  bool
	warn func(msg string, err error)
}

// loginFiles are the loginStates of the process by path: the Set of the
// searches and the one of the page share theirs.
var loginFiles sync.Map

func openLoginStates(path string, warn func(string, error)) *loginStates {
	if path == "" {
		return &loginStates{warn: warn}
	}
	l, _ := loginFiles.LoadOrStore(path, &loginStates{path: path, warn: warn})
	return l.(*loginStates)
}

func (l *loginStates) read() map[string]loginRecord {
	if l.path == "" || l.bad {
		return l.mem
	}
	b, err := os.ReadFile(l.path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	var m map[string]loginRecord
	if err == nil {
		err = json.Unmarshal(b, &m)
	}
	if err != nil {
		l.warn("state of the logins not readable, the one in memory counts", err)
		return l.mem
	}
	return m
}

// get reads the record of a definition.
func (l *loginStates) get(id string) loginRecord {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.read()[id]
}

// change changes the record of a definition and writes it, alone among the
// goroutines and the processes (a command beside serve): the lock is held
// for the time of a small file.
func (l *loginStates) change(id string, f func(*loginRecord)) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.path != "" {
		if err := os.MkdirAll(filepath.Dir(l.path), 0o700); err != nil {
			l.warn("state of the logins not locked", err)
		} else if lock, err := os.OpenFile(l.path+".lock", os.O_CREATE|os.O_RDWR, 0o600); err != nil {
			l.warn("state of the logins not locked", err)
		} else {
			defer lock.Close()
			if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
				l.warn("state of the logins not locked", err)
			}
		}
	}
	m := map[string]loginRecord{}
	for k, v := range l.read() {
		m[k] = v
	}
	r := m[id]
	f(&r)
	m[id] = r
	l.mem = m
	if l.path == "" {
		return
	}
	if err := writeLogins(l.path, m); err != nil {
		l.bad = true
		l.warn("state of the logins not saved", err)
		return
	}
	l.bad = false
}

func writeLogins(path string, m map[string]loginRecord) error {
	b, err := json.Marshal(m)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".login-")
	if err != nil {
		return fmt.Errorf("write the state of the logins: %w", err)
	}
	_, werr := tmp.Write(b)
	if cerr := tmp.Close(); werr == nil {
		werr = cerr
	}
	if werr == nil {
		werr = os.Rename(tmp.Name(), path)
	}
	if werr != nil {
		os.Remove(tmp.Name())
		return fmt.Errorf("write the state of the logins: %w", werr)
	}
	return nil
}

// loginState is Options.LoginState of the engine of ix, built at epoch. The
// texts are kept without the values of its secrets. Once the user started
// again from nothing the engine is of before: a login it had begun says
// nothing of the new settings, and goes on with a state of its own; only the
// logins of the hour are counted together.
func (s *Set) loginState(ix store.Indexer, epoch int) func(func(*cardigann.LoginState)) {
	of := strings.Join([]string{ix.DefSHA, ix.BaseURL, ix.Solver}, "|")
	secrets := secretValues(ix)
	var own cardigann.LoginState // as the engine saw it last; under the lock of change
	return func(change func(*cardigann.LoginState)) {
		s.logins.change(ix.DefID, func(r *loginRecord) {
			if r.Epoch != epoch {
				before := len(r.Logins)
				own.Logins = r.Logins
				change(&own)
				r.Logins = own.Logins
				if len(r.Logins) > before {
					s.opts.Log.Info("indexer login", "indexer", ix.Name, "last_hour", len(r.Logins))
				}
				return
			}
			defer func() { own = r.LoginState }()
			if r.For != of {
				if !strings.HasPrefix(r.For, ix.DefSHA+"|") {
					r.Bare = "" // of another definition
				}
				r.For = of
				r.Reset()
			}
			before := len(r.Logins)
			change(&r.LoginState)
			r.Why, r.Refused = indexer.HideSecrets(r.Why, secrets), indexer.HideSecrets(r.Refused, secrets)
			if len(r.Logins) > before {
				s.opts.Log.Info("indexer login", "indexer", ix.Name, "last_hour", len(r.Logins))
			}
		})
	}
}

// restartLogin makes ix start again from nothing, as the user asked: no
// refusal, no wait, no session, and new engines everywhere.
func (s *Set) restartLogin(ctx context.Context, ix store.Indexer) error {
	forget := func() error {
		cookies, err := s.opts.Store.IndexerCookies(ctx, ix.ID)
		if err != nil {
			return err
		}
		for host := range cookies {
			if strings.HasPrefix(host, cardigann.SessionHost("")) {
				if err := s.opts.Store.DeleteIndexerCookies(ctx, ix.ID, host); err != nil {
					return err
				}
			}
		}
		return nil
	}
	// The session goes away and the epoch grows in one change, as a login
	// that ends keeps its session (saveSession): one of before never stays.
	var err error
	s.logins.change(ix.DefID, func(r *loginRecord) {
		if err = forget(); err == nil {
			r.again()
		}
	})
	return err
}

// StartAgain makes the indexer id start from nothing, as one just added: what
// an indexer of the same definition left (a login refused, a wait) says nothing
// of its settings. Admin.Add does it by itself.
func (a *Admin) StartAgain(ctx context.Context, id int64) error {
	ix, err := a.store().FindIndexer(ctx, fmt.Sprint(id))
	if err != nil {
		return err
	}
	return a.Set.restartLogin(ctx, ix)
}

// again starts from nothing: every engine of before is dropped, and what its
// login still says is of before.
func (r *loginRecord) again() {
	r.Restart()
	r.Epoch++
}

// loginByHand is an error when the user made too many logins of the
// definition in the last hour to try another now.
func (s *Set) loginByHand(defID string) error {
	r := s.logins.get(defID)
	return r.ByHand(time.Now())
}
