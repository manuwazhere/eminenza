package main

import (
	"context"
	"errors"
	"fmt"
	"io"

	"github.com/manuwazhere/eminenza/internal/app"
	"github.com/manuwazhere/eminenza/internal/backup"
	"github.com/manuwazhere/eminenza/internal/config"
	"github.com/manuwazhere/eminenza/internal/store"
)

// The configuration of the commands: DATA_DIR and all the rest from the
// environment, and over it what the database has, as serve reads it. What is
// missing for a start is told by the command that needs it.

// envAlone is the configuration of the environment, enough to open the
// database (and for the commands that need nothing of it).
func envAlone(getenv func(string) string) (config.Config, error) {
	return config.LoadEnv(app.Environment(getenv), false)
}

// inForce is the configuration in use, the one of serve: the folders, the key
// of TMDB, the downloader and the indexers may be in the database only.
// Something a start needs that is nowhere is an error.
func inForce(ctx context.Context, getenv func(string) string, st *store.Store, locked bool) (config.Config, error) {
	s, err := app.ReadSetup(ctx, app.Environment(getenv), st, locked)
	if err != nil {
		return config.Config{}, err
	}
	if err := s.Config.Check(); err != nil {
		return config.Config{}, err
	}
	return s.Config, nil
}

// withSaved is the configuration in use for a command that needs no database:
// one that is not there, that this binary does not read, or with a value that is
// not valid, leaves the environment alone.
func withSaved(ctx context.Context, getenv func(string) string, stderr io.Writer) (config.Config, error) {
	cfg, err := envAlone(getenv)
	if err != nil {
		return cfg, err
	}
	st, err := store.OpenExisting(store.DBPath(cfg.DataDir))
	if err != nil {
		if !errors.Is(err, store.ErrSchemaBehind) {
			fmt.Fprintf(stderr, "avviso: le impostazioni salvate non si leggono (%v): vale l'ambiente\n", err)
		}
		return cfg, nil
	}
	defer st.Close()
	s, err := app.ReadSetup(ctx, app.Environment(getenv), st, false)
	if err != nil {
		fmt.Fprintf(stderr, "avviso: le impostazioni salvate non vanno bene (%v): vale l'ambiente\n", err)
		return cfg, nil
	}
	return s.Config, nil
}

// notRestored refuses the rounds of the terminal while the data of a copy wait
// for the person, as serve makes none.
func notRestored(ctx context.Context, st *store.Store) error {
	if waits, err := backup.IsRestored(ctx, st); err != nil || !waits {
		return err
	}
	return backup.ErrRestored
}
