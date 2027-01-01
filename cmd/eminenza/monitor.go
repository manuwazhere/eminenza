package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"sync"
	"text/tabwriter"
	"time"

	"github.com/manuwazhere/eminenza/internal/app"
	"github.com/manuwazhere/eminenza/internal/integrated"
	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/scheduler"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/view"
)

const monitorUsage = `usage:
  eminenza monitor [-dry-run]

Non parte con serve attivo sulla stessa DATA_DIR (il suo monitor gira già),
né mentre un altro comando che cambia richieste o download lavora; anche -dry-run.`

// runMonitor runs one round of the download monitor and prints what it saw
// and did. The server runs the same round every MONITOR_INTERVAL.
func runMonitor(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("monitor", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dry := fs.Bool("dry-run", false, "say what would be done, but remove, send and save nothing")
	fs.Usage = func() {
		fmt.Fprintln(stderr, monitorUsage)
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		fs.Usage()
		return errors.New("monitor takes no arguments")
	}
	cfg, err := envAlone(os.Getenv)
	if err != nil {
		return err
	}
	// Not behind the back of a serve running (its monitor, its engine).
	release, err := app.LockCommand(cfg.DataDir)
	if err != nil {
		return err
	}
	defer release()
	st, err := store.Open(store.DBPath(cfg.DataDir))
	if err != nil {
		return err
	}
	defer st.Close()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	if cfg, err = inForce(ctx, os.Getenv, st, true); err != nil {
		return err
	}
	if err := notRestored(ctx, st); err != nil && !*dry {
		return err
	}
	tc, err := newTMDB(cfg)
	if err != nil {
		return err
	}
	svc, _, err := app.NewService(cfg, st, tc, nil)
	if err != nil {
		return err
	}
	fmt.Fprintf(stdout, "Soglie: bloccato se in stallo, fermo da più di %s e con availability sotto 1.0\n", cfg.StallAfter)
	rep, err := svc.Check(ctx, *dry)
	// The orphans get their suggestion here (a manual round), not in the
	// server loop, which does not search TMDB for them.
	orphans := rep.Orphans
	rep.Orphans = nil
	printCheckReport(ctx, stdout, st, rep, *dry)
	if len(orphans) > 0 && ctx.Err() == nil {
		suggested, serr := svc.Suggest(ctx, tc, orphans)
		if serr != nil {
			return errors.Join(err, serr)
		}
		printOrphans(stdout, suggested)
	}
	return err
}

func printCheckReport(ctx context.Context, w io.Writer, st *store.Store, rep requests.CheckReport, dry bool) {
	if dry {
		fmt.Fprintln(w, "Prova: nulla è stato rimosso, inviato o salvato.")
	}
	if len(rep.Checks) == 0 {
		fmt.Fprintln(w, "Nessun download da seguire.")
	}
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	if len(rep.Checks) > 0 {
		fmt.Fprintln(tw, "RICHIESTA\tSTATO\tAVANZ.\tRELEASE")
	}
	titles := map[int64]string{}
	for _, c := range rep.Checks {
		g := c.Grab
		title, ok := titles[g.RequestID]
		if !ok {
			title = fmt.Sprint(g.RequestID)
			if r, err := st.Request(ctx, g.RequestID); err == nil {
				title = fmt.Sprintf("%d %s", r.ID, r.Title)
			}
			titles[g.RequestID] = title
		}
		fmt.Fprintf(tw, "%s\t%s\t%d%%\t%s\n", title, view.GrabStateLabel(g.State), view.Percent(g.Progress), g.Title)
		if c.Action != "" && c.Action != view.GrabStateLabel(g.State) {
			fmt.Fprintf(tw, "\t\t\t└ %s\n", c.Action)
		}
		if c.Replacement != nil {
			fmt.Fprintf(tw, "\t\t\t└ inviata al suo posto: %s\n", c.Replacement.Title)
		}
	}
	tw.Flush()
	if len(rep.Orphans) > 0 {
		fmt.Fprintf(w, "\n%d torrent nella categoria senza richiesta (orfani, non toccati):\n", len(rep.Orphans))
		for _, t := range rep.Orphans {
			fmt.Fprintf(w, "  - %s\n", t.Name)
		}
	}
}

// monitorWait is how long the loop waits before the next look at the
// downloads: the short time while one is in progress (so that its import
// follows its end closely), otherwise the interval. active 0 turns the short
// time off.
func monitorWait(inProgress bool, interval, active time.Duration) time.Duration {
	if inProgress && active > 0 && active < interval {
		return active
	}
	return interval
}

// catalogCheck is the check of the catalog of the indexers after the round of
// the searches: once a day (integrated.CheckEvery), nothing without a
// catalog downloaded, a failure logged and kept for Stato (the next day, or
// «Controlla ora», tries again). It holds no lock while it waits for the
// source.
func catalogCheck(a *integrated.Admin, log *slog.Logger) func(context.Context) {
	return func(ctx context.Context) {
		if !a.CheckDue() {
			return
		}
		res, err := a.CheckCatalog(ctx)
		switch {
		case errors.Is(err, integrated.ErrCheckRunning), res.Skipped && err == nil:
		case err != nil:
			if ctx.Err() == nil {
				log.Warn("check of the catalog of the indexers failed", "err", err)
			}
		default:
			log.Info("catalog of the indexers checked", "updated", res.Applied, "waiting", res.Waiting)
		}
	}
}

// downloads is what the loop of the monitor needs of the service.
type downloads interface {
	Check(ctx context.Context, dryRun bool) (requests.CheckReport, error)
	Woken() <-chan struct{}
}

// searches is what the loop of the automatic searches needs of the scheduler.
type searches interface {
	ReadMissingSpecials(ctx context.Context) error
	Tick(ctx context.Context, dryRun bool) (scheduler.Report, error)
}

// serveRounds runs the rounds of the server until ctx is done, and returns
// when both loops have ended: the look at the downloads, and, on its own, the
// automatic searches (sc; nil: none) with the daily check of the catalog. A
// search may wait for its turn and for the indexers for minutes: the
// downloads are looked at, and imported, meanwhile. The searches begin after
// the first look that went well: what is there is known before anything is
// asked for.
func serveRounds(ctx context.Context, svc downloads, sc searches, interval, active time.Duration, log *slog.Logger, rounds *view.Rounds, daily func(context.Context)) {
	looked := make(chan struct{})
	var wg sync.WaitGroup
	wg.Go(func() { searchLoop(ctx, sc, interval, log, rounds, daily, looked) })
	wg.Go(func() { monitorLoop(ctx, svc, interval, active, log, rounds, sync.OnceFunc(func() { close(looked) })) })
	wg.Wait()
}

// monitorLoop looks at the downloads now and then again after monitorWait,
// until ctx is done, or at once when a torrent is sent (svc.Woken); looked is
// called after each look that went well. A failed one is logged; the next
// tries again.
func monitorLoop(ctx context.Context, svc downloads, interval, active time.Duration, log *slog.Logger, rounds *view.Rounds, looked func()) {
	for {
		start := time.Now()
		rep, err := svc.Check(ctx, false)
		inProgress := false
		switch {
		case ctx.Err() != nil:
			return
		case err != nil:
			log.Error("download check failed", "err", err)
			rounds.RecordMonitor(view.Round{At: start, Took: roundTook(start), Summary: userError(err), Failed: true})
		default:
			log.Debug("download check done", "followed", len(rep.Checks), "orphans", len(rep.Orphans))
			inProgress = requests.Active(rep)
			sum := fmt.Sprintf("%d %s", len(rep.Checks), view.Plural(len(rep.Checks), "download seguito", "download seguiti"))
			if n := len(rep.Orphans); n > 0 {
				sum += fmt.Sprintf(", %d %s senza richiesta", n, view.Plural(n, "torrent", "torrent"))
			}
			rounds.RecordMonitor(view.Round{At: start, Took: roundTook(start), Summary: sum})
			looked()
		}
		timer := time.NewTimer(monitorWait(inProgress, interval, active))
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		case <-svc.Woken():
			timer.Stop()
		}
	}
}

// searchLoop does a round of the automatic searches (sc; nil: none) every
// interval, then the daily check, from the first time looked is closed until
// ctx is done. A round longer than the interval is followed by the next at
// once. A failed one is logged; the next tries again.
func searchLoop(ctx context.Context, sc searches, interval time.Duration, log *slog.Logger, rounds *view.Rounds, daily func(context.Context), looked <-chan struct{}) {
	select {
	case <-ctx.Done():
		return
	case <-looked:
	}
	specialsRead := false
	for {
		start := time.Now()
		if sc != nil {
			if !specialsRead {
				// Once per start: the specials (season 0) of the shows that
				// never had them read, without waiting for the metadata to expire.
				specialsRead = true
				if err := sc.ReadMissingSpecials(ctx); err != nil && ctx.Err() == nil {
					log.Warn("specials of the requests not read", "err", err)
				}
				if ctx.Err() != nil {
					return
				}
			}
			srep, err := sc.Tick(ctx, false)
			switch {
			case ctx.Err() != nil:
				return
			case err != nil:
				log.Error("scheduler round failed", "err", err)
				rounds.RecordScheduler(view.Round{At: start, Took: roundTook(start), Summary: userError(err), Failed: true})
			default:
				log.Debug("scheduler round done", "searches", srep.Searches, "stopped", srep.Stopped)
				sum := fmt.Sprintf("%d %s", srep.Searches, view.Plural(srep.Searches, "ricerca fatta", "ricerche fatte"))
				if srep.Stopped != "" {
					sum += ", giro terminato prima: " + srep.Stopped
				}
				rounds.RecordScheduler(view.Round{At: start, Took: roundTook(start), Summary: sum})
			}
		}
		if daily != nil {
			daily(ctx)
		}
		timer := time.NewTimer(max(0, interval-time.Since(start)))
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}
