package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"

	"github.com/manuwazhere/eminenza/internal/app"
	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/tmdb"
	"github.com/manuwazhere/eminenza/internal/view"
)

const orphansUsage = `usage:
  eminenza orphans

Parte anche con serve attivo, ma non crea né aggiorna il database: se manca o
è di una versione precedente, avvia serve.`

// runOrphans lists the torrents of our qBittorrent category that no request
// has, with the suggestion calculated from their names. Nothing is changed:
// to link one use the command shown.
func runOrphans(args []string, stdout, stderr io.Writer) error {
	if len(args) != 0 {
		fmt.Fprintln(stderr, orphansUsage)
		return errors.New("orphans takes no arguments")
	}
	cfg, err := envAlone(os.Getenv)
	if err != nil {
		return err
	}
	st, err := store.OpenExisting(store.DBPath(cfg.DataDir))
	if err != nil {
		return err
	}
	defer st.Close()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if cfg, err = inForce(ctx, os.Getenv, st, false); err != nil {
		return err
	}
	tc, err := newTMDB(cfg)
	if err != nil {
		return err
	}
	svc, _, err := app.NewBareService(cfg, st, tc, nil)
	if err != nil {
		return err
	}
	orphans, err := svc.Orphans(ctx, tc)
	if err != nil {
		return err
	}
	if len(orphans) == 0 {
		fmt.Fprintln(stdout, "Nessun torrent da assegnare.")
		return nil
	}
	printOrphans(stdout, orphans)
	return nil
}

// printOrphans writes the torrents to assign, each with its suggestion and
// the command that links it. The suggestion is never applied.
func printOrphans(w io.Writer, orphans []requests.Orphan) {
	fmt.Fprintf(w, "\n%d torrent nella categoria senza richiesta (da assegnare, non toccati):\n", len(orphans))
	for _, o := range orphans {
		t, sg := o.Torrent, o.Suggestion
		fmt.Fprintf(w, "\n  - %s\n", t.Name)
		fmt.Fprintf(w, "    hash %s, %s, %d%%\n", t.Hash, requests.SizeText(t.Size), view.Percent(t.Progress))
		flags := ""
		if sg.Target != nil {
			if f := sg.Target.AdoptFlags(); f != "" {
				flags = f + " "
			}
		} else if sg.Match != nil && sg.Match.Kind == tmdb.KindShow {
			flags = "-season N (-pack | -episodes …) "
		}
		switch {
		case sg.Match != nil && sg.Request != nil:
			fmt.Fprintf(w, "    suggerimento: %s, richiesta %d\n", sg.Match, sg.Request.ID)
			fmt.Fprintf(w, "    eminenza request adopt %s%d %s\n", flags, sg.Request.ID, t.Hash)
		case sg.Match != nil:
			add := fmt.Sprintf("eminenza request add %d", sg.Match.TMDBID)
			if sg.Match.Kind == tmdb.KindShow {
				add = fmt.Sprintf("eminenza request add -kind tv -seasons %d %d", max(seasonOf(sg), 1), sg.Match.TMDBID)
			}
			fmt.Fprintf(w, "    suggerimento: %s, ma non c'è una richiesta\n", sg.Match)
			fmt.Fprintf(w, "    1. %s\n    2. eminenza request adopt %sID_RICHIESTA %s\n", add, flags, t.Hash)
		}
		for _, c := range sg.Candidates {
			fmt.Fprintf(w, "    candidato: %s\n", c)
		}
		if sg.Note != "" {
			fmt.Fprintf(w, "    %s\n", sg.Note)
		}
	}
}

func seasonOf(sg requests.Suggestion) int {
	if sg.Target == nil {
		return 0
	}
	return sg.Target.Season
}
