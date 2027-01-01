package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"

	"github.com/manuwazhere/eminenza/internal/app"
	"github.com/manuwazhere/eminenza/internal/config"
	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/view"
)

// requestDelete removes a request, by default with its library files, its
// torrents and their files. It shows what will go and asks first, unless -yes.
func requestDelete(ctx context.Context, cfg config.Config, st *store.Store, args []string, in io.Reader, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("request delete", flag.ContinueOnError)
	fs.SetOutput(stderr)
	yes := fs.Bool("yes", false, "do not ask for confirmation")
	keepFiles := fs.Bool("keep-files", false, "remove the torrents but keep the downloaded files and the library files")
	dbOnly := fs.Bool("db-only", false, "remove only the request from the database; torrents and files stay")
	fs.Usage = func() {
		fmt.Fprintln(stderr, requestUsage)
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		return err
	}
	id, err := requestID(fs.Args(), stderr)
	if err != nil {
		return err
	}
	mode := requests.DeleteAll
	switch {
	case *dbOnly:
		mode = requests.DBOnly
	case *keepFiles:
		mode = requests.KeepFiles
	}

	d, err := app.NewDeleter(cfg, st, mode, nil)
	if err != nil {
		return err
	}
	plan, err := d.Plan(ctx, id, mode)
	if err != nil {
		if mode != requests.DBOnly && !errors.Is(err, store.ErrNotFound) {
			return fmt.Errorf("%w (con -db-only si elimina solo la richiesta)", err)
		}
		return missingRequest(err, id)
	}

	printDeletePlan(stdout, plan)
	if !*yes && !confirm(in, stdout, "Procedo? [s/N] ") {
		fmt.Fprintln(stdout, "Annullato, nulla è stato rimosso.")
		return nil
	}
	out, err := d.Execute(ctx, plan)
	printDeleteOutcome(stdout, out)
	if err != nil {
		return err
	}
	fmt.Fprintf(stdout, "Richiesta %d eliminata.\n", id)
	return nil
}

func printDeletePlan(w io.Writer, plan requests.DeletePlan) {
	printPlan(w, view.DeletePlanText(plan))
}

// printPlan writes a plan as text: the heading, then each section with its
// lines indented, bulleted for a list.
func printPlan(w io.Writer, pt view.PlanText) {
	fmt.Fprintln(w, pt.Heading)
	for _, sec := range pt.Sections {
		fmt.Fprintln(w, sec.Title)
		for _, l := range sec.Lines {
			if sec.Bullets {
				fmt.Fprintf(w, "  - %s\n", l)
			} else {
				fmt.Fprintf(w, "  %s\n", l)
			}
		}
		// The seasons of a show (R21d): the summary, then the files under
		// their folder and the other lines, one level more inside.
		for _, g := range sec.Groups {
			fmt.Fprintf(w, "  %s\n", g.Summary)
			for _, d := range g.Dirs {
				in := "    "
				if d.Head != "" {
					fmt.Fprintf(w, "    %s\n", d.Head)
					in = "      "
				}
				for _, n := range d.Names {
					fmt.Fprintf(w, "%s- %s\n", in, n)
				}
			}
			for _, l := range g.Lines {
				fmt.Fprintf(w, "    - %s\n", l)
			}
		}
		for _, l := range sec.Live {
			fmt.Fprintf(w, "  %s\n", l)
		}
	}
}

func printDeleteOutcome(w io.Writer, out requests.DeleteOutcome) {
	for _, l := range view.DeleteOutcomeText(out) {
		fmt.Fprintf(w, "  %s\n", l)
	}
}

// confirm asks a yes/no question; anything but yes is no.
func confirm(in io.Reader, w io.Writer, question string) bool {
	fmt.Fprint(w, question)
	line, _ := bufio.NewReader(in).ReadString('\n')
	switch strings.ToLower(strings.TrimSpace(line)) {
	case "s", "si", "sì", "y", "yes":
		return true
	}
	return false
}
