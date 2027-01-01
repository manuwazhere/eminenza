package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"time"

	"github.com/manuwazhere/eminenza/internal/tmdb"
)

// runTMDBSearch implements `eminenza tmdb-search [-kind movie|tv] [-year N] title...`,
// a manual check of the TMDB integration. The token comes from the environment
// and is never printed.
func runTMDBSearch(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("tmdb-search", flag.ContinueOnError)
	fs.SetOutput(stderr)
	kind := fs.String("kind", "", "limit to movie or tv (default: both)")
	year := fs.Int("year", 0, "release year (first air year for tv)")
	fs.Usage = func() {
		fmt.Fprintln(stderr, "usage: eminenza tmdb-search [-kind movie|tv] [-year N] title...")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		return err
	}
	query := strings.Join(fs.Args(), " ")
	if strings.TrimSpace(query) == "" {
		fs.Usage()
		return errors.New("missing title")
	}

	cfg, err := withSaved(context.Background(), os.Getenv, stderr)
	if err != nil {
		return err
	}
	tc, err := newTMDB(cfg)
	if err != nil {
		return fmt.Errorf("create tmdb client: %w", err)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	opts := tmdb.SearchOptions{Year: *year}
	var results []tmdb.SearchResult
	switch tmdb.Kind(*kind) {
	case "":
		results, err = tc.Search(ctx, query, opts)
	case tmdb.KindMovie:
		results, err = tc.SearchMovies(ctx, query, opts)
	case tmdb.KindShow:
		results, err = tc.SearchShows(ctx, query, opts)
	default:
		return fmt.Errorf("invalid -kind %q (want movie or tv)", *kind)
	}
	if err != nil {
		return err
	}

	if len(results) == 0 {
		fmt.Fprintln(stdout, "nessun risultato")
		return nil
	}
	for _, r := range results {
		year := "----"
		if r.Year != 0 {
			year = fmt.Sprint(r.Year)
		}
		line := fmt.Sprintf("%-5s %-8d %s  %s", r.Kind, r.ID, year, r.Title)
		if r.OriginalTitle != "" && r.OriginalTitle != r.Title {
			line += " (" + r.OriginalTitle + ")"
		}
		fmt.Fprintf(stdout, "%s  voto %.1f  pop %.1f\n", line, r.VoteAverage, r.Popularity)
	}
	return nil
}
