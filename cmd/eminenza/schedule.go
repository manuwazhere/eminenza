package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"text/tabwriter"
	"time"

	"github.com/manuwazhere/eminenza/internal/app"
	"github.com/manuwazhere/eminenza/internal/config"
	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/scheduler"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/view"
)

const scheduleUsage = `usage:
  eminenza schedule [-dry-run]

Senza -dry-run non parte con serve attivo sulla stessa DATA_DIR, né mentre un
altro comando che cambia richieste o download lavora. Con -dry-run parte
sempre, ma non crea né aggiorna il database: se manca o è di una versione
precedente, avvia serve.`

// runSchedule runs one round of the scheduler and prints what it did. With
// -dry-run it searches and saves nothing: it prints what would be searched
// and when the next search of every item is. The server runs the same round
// after the download monitor, every MONITOR_INTERVAL.
func runSchedule(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("schedule", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dry := fs.Bool("dry-run", false, "say what would be searched and when each item is next searched; search and save nothing")
	fs.Usage = func() {
		fmt.Fprintln(stderr, scheduleUsage)
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		fs.Usage()
		return errors.New("schedule takes no arguments")
	}
	cfg, err := envAlone(os.Getenv)
	if err != nil {
		return err
	}
	open := store.OpenExisting // -dry-run: no lock, so no migration
	if !*dry {
		// It searches and sends: not behind the back of a serve running.
		release, err := app.LockCommand(cfg.DataDir)
		if err != nil {
			return err
		}
		defer release()
		open = store.Open
	}
	st, err := open(store.DBPath(cfg.DataDir))
	if err != nil {
		return err
	}
	defer st.Close()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	// The settings of the database win over the environment, as in serve
	// (a value that is not valid stops the command, as it stops serve).
	if cfg, err = inForce(ctx, os.Getenv, st, !*dry); err != nil {
		return err
	}
	if err := notRestored(ctx, st); err != nil && !*dry {
		return err
	}

	tc, err := newTMDB(cfg)
	if err != nil {
		return err
	}
	// A dry run searches nothing, so it does not need Prowlarr and qBittorrent.
	var svc *requests.Service
	if !*dry {
		if svc, _, err = app.NewService(cfg, st, tc, nil); err != nil {
			return err
		}
	}
	sc := app.NewScheduler(cfg, st, tc, svc, nil)
	rep, err := sc.Tick(ctx, *dry)
	printScheduleReport(stdout, rep, cfg, *dry)
	return err
}

// maxNoteWidth is the width, in characters, at which the notes under a table
// are cut.
const maxNoteWidth = 100

// shorten cuts s to n characters, with "…" in place of the rest.
func shorten(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n-1]) + "…"
}

// printBlocked lists the blocked downloads: the ones whose search is done
// again, once every REFRESH_STALLED_HOURS, to find an alternative.
func printBlocked(w io.Writer, rep scheduler.Report, cfg config.Config) {
	if len(rep.Blocked) == 0 {
		return
	}
	fmt.Fprintln(w, "\nDownload bloccati (nuova ricerca di un'alternativa):")
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "RICHIESTA\tVOCE\tRELEASE\tULTIMA RICERCA\tORA")
	for _, b := range rep.Blocked {
		var next time.Time
		if !b.LastSearch.IsZero() {
			next = b.LastSearch.Add(cfg.RefreshStalledEach)
		}
		what := turnText(b.Searched || b.Selected, b.Due, false, next, rep.Now, cfg)
		if b.Action != "" {
			what += " (" + b.Action + ")"
		}
		fmt.Fprintf(tw, "%d %s\t%s\t%s\t%s\t%s\n", b.Request.ID, b.Request.Title, view.ScheduleItemName(b.Request, b.Grab.Season, b.Grab.Episode), b.Grab.Title, view.When(b.LastSearch), what)
	}
	tw.Flush()
	fmt.Fprintln(w)
}

func printScheduleReport(w io.Writer, rep scheduler.Report, cfg config.Config, dry bool) {
	if dry {
		fmt.Fprintln(w, "Prova: nessuna ricerca, nulla salvato.")
	}
	fmt.Fprintf(w, "Adesso: %s.\n", view.When(rep.Now))
	printBlocked(w, rep, cfg)
	if len(rep.Unread) > 0 {
		fmt.Fprintln(w, "\nRichieste da mettere in programma, con i dati TMDB ancora da leggere (verranno letti al primo giro):")
		for _, r := range rep.Unread {
			fmt.Fprintf(w, "  %d %s\n", r.ID, view.RequestTitle(r))
		}
		fmt.Fprintln(w)
	}
	if len(rep.Entries) == 0 {
		if len(rep.Unread) == 0 && len(rep.Blocked) == 0 && len(rep.Library) == 0 {
			fmt.Fprintln(w, "Niente in programma.")
		}
		if len(rep.Blocked) > 0 || len(rep.Library) > 0 {
			printLibrary(w, rep)
			fmt.Fprintln(w, turnSummary(rep, cfg))
		}
		return
	}
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "RICHIESTA\tVOCE\tSTATO\tTENT.\tERRORI\tULTIMA\tPROSSIMA\tORA")
	var notes []string // the notes of the rows go under the table, so they cannot widen it
	for _, e := range rep.Entries {
		row := e.Row
		state := "attiva"
		if row.State == store.ScheduleSuspended {
			state = "sospesa"
		}
		what := ""
		note := ""
		if e.New {
			state = "nuova"
			note = "non ancora in programma, prima ricerca " + view.When(row.NextAt)
		}
		what = turnText(e.Searched || e.Selected, e.Due, row.State == store.ScheduleSuspended, row.NextAt, rep.Now, cfg)
		if e.Searched && !dry && e.Result != nil {
			what += ": " + string(e.Result.Status)
		}
		if e.Action != "" {
			what += " (" + e.Action + ")"
		}
		if note != "" {
			if what != "" {
				note += "; "
			}
			what = note + what
		}
		fmt.Fprintf(tw, "%d %s\t%s\t%s\t%d\t%d\t%s\t%s\t%s\n", e.Request.ID, e.Request.Title, view.ScheduleItemName(e.Request, row.Season, row.Episode),
			state, row.Attempts, row.Failures, view.When(row.LastAt), view.When(row.NextAt), what)
		if row.LastNote != "" {
			notes = append(notes, fmt.Sprintf("  %d %s, %s: %s", e.Request.ID, e.Request.Title, view.ScheduleItemName(e.Request, row.Season, row.Episode), shorten(row.LastNote, maxNoteWidth)))
		}
	}
	tw.Flush()
	printLibrary(w, rep)
	fmt.Fprintln(w, "\n"+turnSummary(rep, cfg))
	if len(notes) > 0 {
		fmt.Fprintln(w, "\nNote:")
		for _, n := range notes {
			fmt.Fprintln(w, n)
		}
	}
	if rep.Stopped != "" {
		fmt.Fprintf(w, "\nGiro terminato prima: %s.\n", rep.Stopped)
	}
	if !dry {
		fmt.Fprintf(w, "\n%d %s.\n", rep.Searches, view.Plural(rep.Searches, "ricerca fatta", "ricerche fatte"))
	}
}

// printLibrary lists the library items searched again for a better release
// (D48): the rows of the kind library, apart from the items to find.
func printLibrary(w io.Writer, rep scheduler.Report) {
	if len(rep.Library) == 0 {
		return
	}
	fmt.Fprintln(w, "\nIn libreria (ricerca di una versione migliore):")
	for _, e := range rep.Library {
		line := fmt.Sprintf("  %d %s, %s: %s", e.Request.ID, e.Request.Title, view.ScheduleItemName(e.Request, e.Row.Season, e.Row.Episode), view.LibraryNextText(e.Row.NextAt))
		switch {
		case e.Action != "":
			line += " (" + e.Action + ")"
		case e.Searched || e.Selected:
			line += " (cercata in questo giro)"
		case e.Due:
			line += " (in coda: al prossimo giro)"
		}
		if e.New {
			line += " [nuova]"
		}
		fmt.Fprintln(w, line)
	}
}

// turnText says in the ORA column what happens to an item in this round:
// searched, waiting for the next round, suspended, or not due yet.
func turnText(thisRound, due, suspended bool, next, now time.Time, cfg config.Config) string {
	switch {
	case thisRound:
		return "cercata in questo giro"
	case due:
		if m := int(cfg.MonitorInterval.Minutes()); m > 0 {
			return fmt.Sprintf("in coda: al prossimo giro (tra %d %s)", m, view.Plural(m, "minuto", "minuti"))
		}
		return "in coda: al prossimo giro"
	case suspended:
		return "sospesa"
	case next.IsZero():
		return "non ancora dovuta"
	}
	next, now = next.In(time.Local), now.In(time.Local)
	if next.YearDay() == now.YearDay() && next.Year() == now.Year() {
		return "non ancora dovuta, prossima alle " + next.Format("15:04")
	}
	return "non ancora dovuta, prossima il " + next.Format("2006-01-02 15:04")
}

// turnSummary is the line under the table: the limits of a round and how many
// items wait for the next one.
func turnSummary(rep scheduler.Report, cfg config.Config) string {
	waiting := 0
	for _, e := range rep.Entries {
		if e.Due && !e.Selected && !e.Searched {
			waiting++
		}
	}
	for _, b := range rep.Blocked {
		if b.Due && !b.Selected && !b.Searched {
			waiting++
		}
	}
	for _, e := range rep.Library {
		if e.Due && !e.Selected && !e.Searched && e.Action == "" {
			waiting++
		}
	}
	secs := int(cfg.SearchPause.Seconds())
	return fmt.Sprintf("Massimo %d %s per giro, %d %s di pausa tra una e l'altra; %d %s il giro successivo.",
		cfg.SearchMaxPerTick, view.Plural(cfg.SearchMaxPerTick, "ricerca", "ricerche"), secs, view.Plural(secs, "secondo", "secondi"),
		waiting, view.Plural(waiting, "voce aspetta", "voci aspettano"))
}
