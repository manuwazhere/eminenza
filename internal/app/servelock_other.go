//go:build !unix

package app

import "errors"

// ServeLockFile, ErrServeRunning, ErrDataDirBusy, LockServe and LockCommand
// are in servelock.go; without flock (not unix) there is no lock: the app
// is built for macOS and Linux only.

const ServeLockFile = "serve.lock"

var (
	ErrServeRunning = errors.New("la cartella dei dati è in uso dal servizio (serve) o da un altro comando: con serve attivo usa l'interfaccia web oppure ferma il servizio; altrimenti aspetta che l'altro comando finisca")
	ErrDataDirBusy  = errors.New("la cartella dei dati è già in uso da un altro serve o da un comando che la sta cambiando: fermalo prima")
)

func LockServe(string) (func(), error)   { return func() {}, nil }
func LockCommand(string) (func(), error) { return func() {}, nil }
