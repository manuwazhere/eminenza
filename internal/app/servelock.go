//go:build unix

package app

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"

	"github.com/manuwazhere/eminenza/internal/backup"
)

// The server and the commands that change requests, downloads or files
// share DATA_DIR/serve.lock, an flock the kernel lets go when the process
// ends (no lock is ever left behind by a process that died). Each holds it
// exclusive, never waiting for it:
//
//   - serve for its whole life: a second serve on the same DATA_DIR does
//     not start, nor does one while such a command runs;
//   - those commands while they run: refused while serve runs (they would
//     act behind the back of its monitor, its scheduler and its engine),
//     and while another of them runs (two monitors, or a search and a
//     delete of the same request, from two terminals).
//
// The commands that only read, or whose change serve picks up by itself
// (request add, follow, settings set), take no lock. settings set and the
// page of the settings write the same table: the last write wins (a page
// opened before the command sends back the values it showed). Without the
// lock they neither create nor migrate the database (store.OpenExisting):
// only serve and the commands that hold the lock do.

// ServeLockFile is the name of the lock in DATA_DIR.
const ServeLockFile = "serve.lock"

var (
	// ErrServeRunning: a command that changes things, with serve or
	// another such command running (the lock does not say which).
	ErrServeRunning = errors.New("la cartella dei dati è in uso dal servizio (serve) o da un altro comando: con serve attivo usa l'interfaccia web oppure ferma il servizio; altrimenti aspetta che l'altro comando finisca")
	// ErrDataDirBusy: serve, with another serve or such a command running.
	ErrDataDirBusy = errors.New("la cartella dei dati è già in uso da un altro serve o da un comando che la sta cambiando: fermalo prima")
	// ErrRestorePending: a copy was confirmed, and serve has not put it in
	// place yet (or was stopped while it did): the database is not one to open.
	ErrRestorePending = errors.New("un ripristino da una copia di sicurezza aspetta il prossimo avvio: avvia serve, poi riprova")
)

// LockServe takes the lock of the server, exclusive, for the life of the
// process: release lets it go (the kernel does it anyway at the exit).
func LockServe(dataDir string) (release func(), err error) {
	return lockDataDir(dataDir, syscall.LOCK_EX, ErrDataDirBusy)
}

// LockCommand takes the lock of a command that changes requests,
// downloads or files, exclusive, for as long as the command runs:
// ErrServeRunning when serve or another such command holds it.
func LockCommand(dataDir string) (release func(), err error) {
	release, err = lockDataDir(dataDir, syscall.LOCK_EX, ErrServeRunning)
	if err == nil && backup.Pending(dataDir) {
		release()
		return nil, ErrRestorePending
	}
	return release, err
}

func lockDataDir(dataDir string, how int, busy error) (func(), error) {
	// Made here for the first time it is of nobody else: the database has the
	// key of TMDB and the logins of the indexers.
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return nil, fmt.Errorf("lock of %s: %w", dataDir, err)
	}
	path := filepath.Join(dataDir, ServeLockFile)
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o644)
	if err != nil {
		return nil, fmt.Errorf("lock of %s: %w", dataDir, err)
	}
	if err := syscall.Flock(int(f.Fd()), how|syscall.LOCK_NB); err != nil {
		f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, busy
		}
		return nil, fmt.Errorf("lock %s: %w", path, err)
	}
	return func() { f.Close() }, nil
}
