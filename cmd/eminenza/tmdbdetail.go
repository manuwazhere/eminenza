package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"time"

	"github.com/manuwazhere/eminenza/internal/tmdb"
	"github.com/manuwazhere/eminenza/internal/view"
)

// runTMDBDetail implements `eminenza tmdb-detail [-kind movie|tv] ID`, a manual
// check of the TMDB details, including which language the overview came from.
// The token comes from the environment and is never printed.
func runTMDBDetail(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("tmdb-detail", flag.ContinueOnError)
	fs.SetOutput(stderr)
	kind := fs.String("kind", string(tmdb.KindMovie), "movie or tv")
	fs.Usage = func() {
		fmt.Fprintln(stderr, "usage: eminenza tmdb-detail [-kind movie|tv] ID")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		fs.Usage()
		return errors.New("expected exactly one TMDB id")
	}
	id, err := strconv.Atoi(fs.Arg(0))
	if err != nil || id <= 0 {
		return fmt.Errorf("invalid TMDB id %q", fs.Arg(0))
	}
	if !tmdb.Kind(*kind).Valid() {
		return fmt.Errorf("invalid -kind %q (want movie or tv)", *kind)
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

	if tmdb.Kind(*kind) == tmdb.KindShow {
		s, err := tc.Show(ctx, id)
		if err != nil {
			return err
		}
		printShow(stdout, s)
		return nil
	}
	m, err := tc.Movie(ctx, id)
	if err != nil {
		return err
	}
	printMovie(stdout, m)
	return nil
}

func printMovie(w io.Writer, m tmdb.Movie) {
	printCommon(w, m.Details)
	if m.Runtime > 0 {
		fmt.Fprintf(w, "Durata:            %d min\n", m.Runtime)
	} else {
		fmt.Fprintln(w, "Durata:            sconosciuta")
	}
	fmt.Fprintf(w, "ID esterni:        IMDb %s\n", view.OrDash(m.IMDbID))
	printTail(w, m.Details)
}

func printShow(w io.Writer, s tmdb.Show) {
	printCommon(w, s.Details)
	fmt.Fprintf(w, "Stagioni:          %d (%d episodi)", s.NumberOfSeasons, s.NumberOfEpisodes)
	if s.EpisodeRuntime > 0 {
		fmt.Fprintf(w, ", circa %d min a episodio", s.EpisodeRuntime)
	}
	fmt.Fprintln(w)
	tvdb := "-"
	if s.TVDBID != 0 {
		tvdb = strconv.Itoa(s.TVDBID)
	}
	fmt.Fprintf(w, "ID esterni:        IMDb %s, TVDB %s\n", view.OrDash(s.IMDbID), tvdb)
	printTail(w, s.Details)
}

func printCommon(w io.Writer, d tmdb.Details) {
	fmt.Fprintf(w, "Titolo:            %s\n", d.Title)
	fmt.Fprintf(w, "Titolo originale:  %s\n", view.OrDash(d.OriginalTitle))
	fmt.Fprintf(w, "Lingua originale:  %s\n", view.OrDash(d.OriginalLanguage))
	fmt.Fprintf(w, "Titolo inglese:    %s\n", view.OrDash(d.EnglishTitle))
	if d.Year != 0 {
		fmt.Fprintf(w, "Anno:              %d (%s)\n", d.Year, d.ReleaseDate.Format(time.DateOnly))
	} else {
		fmt.Fprintln(w, "Anno:              sconosciuto")
	}
}

func printTail(w io.Writer, d tmdb.Details) {
	fmt.Fprintf(w, "Generi:            %s\n", view.OrDash(strings.Join(d.Genres, ", ")))
	if len(d.AlternativeTitles) == 0 {
		fmt.Fprintln(w, "Titoli alternativi: nessuno")
	} else {
		fmt.Fprintln(w, "Titoli alternativi:")
		for _, a := range d.AlternativeTitles {
			if a.Country != "" {
				fmt.Fprintf(w, "  - %s (%s)\n", a.Title, a.Country)
			} else {
				fmt.Fprintf(w, "  - %s\n", a.Title)
			}
		}
	}
	if d.Overview == "" {
		fmt.Fprintln(w, "Trama:             nessuna (né in italiano né in inglese)")
		return
	}
	fmt.Fprintf(w, "Trama [%s]:    %s\n", d.OverviewLanguage, d.Overview)
}
