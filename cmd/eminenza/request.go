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
	"text/tabwriter"
	"time"

	"github.com/manuwazhere/eminenza/internal/app"
	"github.com/manuwazhere/eminenza/internal/config"
	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/scheduler"
	"github.com/manuwazhere/eminenza/internal/scoring"
	"github.com/manuwazhere/eminenza/internal/search"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/tmdb"
	"github.com/manuwazhere/eminenza/internal/view"
)

// clock is the time of the command line; the tests of the commands replace it.
var clock = time.Now

const requestUsage = `usage:
  eminenza request add [-kind movie|tv] [-seasons 1,2|all] [-follow | -no-follow] TMDB_ID
  eminenza request follow ID
  eminenza request quality ID auto|1080p|2160p
  eminenza request unfollow ID
  eminenza request search [-dry-run] ID
  eminenza request list
  eminenza request show [-v] ID
  eminenza request import ID
  eminenza request adopt [-season N (-pack | -episodes 1,2,3)] [-replace] [-yes] ID HASH
  eminenza request add-torrent [-season N (-pack | -episodes 1,2,3)] [-replace] [-yes] ID <magnet|file .torrent|URL>
  eminenza request delete [-yes] [-keep-files | -db-only] ID
  eminenza request cancel-replacement [-dry-run] [-yes] ID GRAB

search, import, adopt, add-torrent, delete e cancel-replacement non partono
con serve attivo sulla stessa DATA_DIR (usa l'interfaccia web, oppure ferma
serve), né mentre un altro di questi comandi, monitor o schedule lavora. Gli altri (add, follow, unfollow,
list, show) partono anche con serve attivo, ma non creano né aggiornano il
database: se manca o è di una versione precedente, avvia serve (oppure uno dei
comandi qui sopra con il servizio fermo).`

// runRequest implements the `eminenza request` subcommands: the whole flow of a
// request from the command line. The web interface comes later. Secrets come
// from the environment and are never printed.
func runRequest(args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		fmt.Fprintln(stderr, requestUsage)
		return errors.New("missing request command")
	}
	cmd, rest := args[0], args[1:]

	cfg, err := envAlone(os.Getenv)
	if err != nil {
		return err
	}
	// The others run alongside serve: they never create or migrate the
	// database (store.OpenExisting), only serve and the commands that hold
	// the lock of the data folder do.
	open, locked := store.OpenExisting, false
	switch cmd {
	case "search", "delete", "import", "adopt", "add-torrent", "cancel-replacement":
		// They change downloads or files: not behind the back of a serve
		// running (its monitor, its scheduler, its engine), before any
		// effect, the database untouched.
		release, err := app.LockCommand(cfg.DataDir)
		if err != nil {
			return err
		}
		defer release()
		open, locked = store.Open, true
	}
	st, err := open(store.DBPath(cfg.DataDir))
	if err != nil {
		return err
	}
	defer st.Close()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if cfg, err = inForce(ctx, os.Getenv, st, locked); err != nil {
		return err
	}

	switch cmd {
	case "add":
		return requestAdd(ctx, cfg, st, rest, stdout, stderr)
	case "follow", "unfollow":
		return requestFollow(ctx, cfg, st, cmd == "follow", rest, stdout, stderr)
	case "quality":
		return requestQuality(ctx, st, rest, stdout, stderr)
	case "search":
		return requestSearch(ctx, cfg, st, rest, stdout, stderr)
	case "list":
		return requestList(ctx, cfg, st, stdout)
	case "show":
		return requestShow(ctx, cfg, st, rest, stdout, stderr)
	case "delete":
		return requestDelete(ctx, cfg, st, rest, stdin, stdout, stderr)
	case "import":
		return requestImport(ctx, cfg, st, rest, stdout, stderr)
	case "adopt", "add-torrent":
		return requestAdopt(ctx, cfg, st, cmd == "add-torrent", rest, stdin, stdout, stderr)
	case "cancel-replacement":
		return requestCancelReplacement(ctx, cfg, st, rest, stdin, stdout, stderr)
	}
	fmt.Fprintln(stderr, requestUsage)
	return fmt.Errorf("unknown request command %q", cmd)
}

// stdin is where request delete reads the confirmation from.
var stdin io.Reader = os.Stdin

// missingRequest turns a request that does not exist into a message that
// says what to do.
func missingRequest(err error, id int64) error {
	if errors.Is(err, store.ErrNotFound) {
		return fmt.Errorf("nessuna richiesta con ID %d (usa request list)", id)
	}
	return err
}

func requestID(args []string, stderr io.Writer) (int64, error) {
	if len(args) != 1 {
		fmt.Fprintln(stderr, requestUsage)
		return 0, errors.New("expected exactly one request id")
	}
	id, err := strconv.ParseInt(args[0], 10, 64)
	if err != nil || id <= 0 {
		return 0, fmt.Errorf("invalid request id %q", args[0])
	}
	return id, nil
}

// tmdbBaseURL is empty (the real TMDB) except in tests, which point it at a
// fake server.
var tmdbBaseURL string

func newTMDB(cfg config.Config) (*tmdb.Client, error) { return app.NewTMDB(cfg, tmdbBaseURL) }

func requestAdd(ctx context.Context, cfg config.Config, st *store.Store, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("request add", flag.ContinueOnError)
	fs.SetOutput(stderr)
	kind := fs.String("kind", string(tmdb.KindMovie), "movie or tv")
	seasons := fs.String("seasons", "", "tv only: seasons to request, e.g. 1,2 or all")
	follow := fs.Bool("follow", false, "tv only: take on the seasons that come out (the default when the last season out is among those requested); with no -seasons, the request waits for them")
	noFollow := fs.Bool("no-follow", false, "tv only: do not take on the seasons that come out")
	quality := fs.String("quality", "auto", "auto (as in the settings), 1080p (never more) or 2160p (that first, also over the size limit); of a new request only")
	fs.Usage = func() {
		fmt.Fprintln(stderr, requestUsage)
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		return err
	}
	q, err := scoring.ParseQuality(*quality)
	if err != nil {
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
	if *follow && *noFollow {
		return errors.New("-follow and -no-follow go one without the other")
	}
	tc, err := newTMDB(cfg)
	if err != nil {
		return err
	}
	svc := &requests.Service{Store: st, TMDB: tc}

	var nums []int
	all := *seasons == "all"
	if *seasons != "" && !all {
		for _, f := range strings.Split(*seasons, ",") {
			n, err := strconv.Atoi(strings.TrimSpace(f))
			if err != nil {
				return fmt.Errorf("invalid season %q in -seasons", f)
			}
			nums = append(nums, n)
		}
	}
	if all {
		if nums, err = svc.ListedSeasons(ctx, id); err != nil {
			return err
		}
	}
	doFollow := *follow
	if tmdb.Kind(*kind) == tmdb.KindShow && !*follow && !*noFollow {
		// The default: the last season out is among those asked for.
		if doFollow, err = svc.FollowDefault(ctx, id, nums); err != nil {
			return err
		}
	}
	req, created, err := app.CreateRequest(ctx, svc, tmdb.Kind(*kind), id, nums, doFollow, requests.WithQuality(q))
	if err != nil {
		return err
	}
	verb := "aggiornata"
	if created {
		verb = "creata"
	}
	fmt.Fprintf(stdout, "Richiesta %d %s: %s\n", req.ID, verb, view.RequestTitle(req))
	return nil
}

// requestQuality changes the quality of a request; nothing is searched.
func requestQuality(ctx context.Context, st *store.Store, args []string, stdout, stderr io.Writer) error {
	if len(args) != 2 {
		fmt.Fprintln(stderr, requestUsage)
		return errors.New("expected a request id and a quality")
	}
	id, err := requestID(args[:1], stderr)
	if err != nil {
		return err
	}
	q, err := scoring.ParseQuality(args[1])
	if err != nil {
		return err
	}
	if err := st.SetQuality(ctx, id, q); err != nil {
		return missingRequest(err, id)
	}
	fmt.Fprintf(stdout, "Richiesta %d: qualità %s, dalle prossime ricerche\n", id, args[1])
	return nil
}

// requestFollow starts or stops following a show. Nothing is searched: the
// scheduler takes it from there.
func requestFollow(ctx context.Context, cfg config.Config, st *store.Store, follow bool, args []string, stdout, stderr io.Writer) error {
	id, err := requestID(args, stderr)
	if err != nil {
		return err
	}
	svc := &requests.Service{Store: st}
	if follow {
		// Following reads the show: the seasons it lists now are seen.
		tc, err := newTMDB(cfg)
		if err != nil {
			return err
		}
		svc.TMDB = tc
	}
	r, err := svc.SetFollowed(ctx, id, follow)
	switch {
	case errors.Is(err, requests.ErrNotShow):
		return fmt.Errorf("la richiesta %d non è una serie: si seguono solo le serie", id)
	case err != nil:
		return missingRequest(err, id)
	}
	verb := "non più seguita"
	if follow {
		verb = "seguita"
	}
	fmt.Fprintf(stdout, "Richiesta %d %s: %s\n", r.ID, verb, view.RequestTitle(r))
	return nil
}

func requestSearch(ctx context.Context, cfg config.Config, st *store.Store, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("request search", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dry := fs.Bool("dry-run", false, "search and choose, but send nothing and change no state")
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
	if _, err := st.Request(ctx, id); err != nil {
		return missingRequest(err, id)
	}
	tc, err := newTMDB(cfg)
	if err != nil {
		return err
	}
	svc, qc, err := app.NewService(cfg, st, tc, nil)
	if err != nil {
		return err
	}
	res, err := app.Search(ctx, cfg, st, tc, svc, qc, id, *dry, nil)
	if errors.Is(err, requests.ErrSearchStopped) {
		// Deleted meanwhile: nothing to report as an error.
		printResult(stdout, res, *dry, false)
		fmt.Fprintf(stdout, "Ricerca interrotta: la richiesta %d è stata eliminata nel frattempo.\n", id)
		return nil
	}
	printResult(stdout, res, *dry, err == nil)
	if cerr := printToChoose(ctx, stdout, st, svc, id); err == nil {
		err = cerr
	}
	return missingRequest(err, id)
}

// printToChoose says, of a title whose releases the person chooses, what there
// is to choose from: nothing was sent.
func printToChoose(ctx context.Context, w io.Writer, st *store.Store, svc *requests.Service, id int64) error {
	req, err := st.Request(ctx, id)
	if err != nil || !req.ByHand {
		return err
	}
	items, err := svc.ToChoose(ctx, req)
	if err != nil {
		return err
	}
	fmt.Fprintln(w)
	for _, line := range view.ToChooseLines(req.Kind, items) {
		fmt.Fprintln(w, line)
	}
	return nil
}

// printResult shows what a search did. ok is false when the search ended with
// an error: then "nothing to search" cannot be said, because it is not known.
func printResult(w io.Writer, res requests.Result, dry, ok bool) {
	if res.Request.ID == 0 {
		return
	}
	fmt.Fprintf(w, "Richiesta %d: %s\n", res.Request.ID, view.RequestTitle(res.Request))
	if len(res.Outcomes) == 0 && ok {
		fmt.Fprintln(w, "  niente da cercare (tutto già inviato)")
	}
	for _, o := range res.Outcomes {
		fmt.Fprintf(w, "\n%s: %s", view.ItemName(o.Season, 0, res.Request.Kind), view.OutcomeLabel(o))
		if o.Note != "" {
			fmt.Fprintf(w, " (%s)", o.Note)
		}
		fmt.Fprintln(w)
		for _, p := range o.Picks {
			var how string
			switch {
			case p.Grab != nil && p.Grab.Method == "existing":
				how = "già fra i download"
			case p.Grab != nil:
				how = "inviata come " + p.Grab.Method
			case dry:
				how = "scelta (prova, non inviata)"
			default:
				how = "scelta, non inviata"
			}
			d := p.Decision
			over := ""
			if d.OverLimit {
				over = fmt.Sprintf(", sopra il limite (%.1f GiB contro %.1f GiB%s)", d.PerUnitGiB, d.Limit, d.LimitWhy())
			}
			fmt.Fprintf(w, "  %s → %s\n      %s, %+d punti, %s, %s, %d seeder, %s%s\n",
				view.ItemName(p.Season, p.Episode, res.Request.Kind), p.Release.Title, d.Quality, d.Score, d.Info.Codec,
				search.HumanSize(p.Release.Size), d.Seeders, how, over)
		}
	}
}

func requestList(ctx context.Context, cfg config.Config, st *store.Store, w io.Writer) error {
	list, err := view.LoadList(ctx, st, func(ctx context.Context, pending []store.Grab) view.Live {
		return app.FetchLive(ctx, cfg, pending, clock)
	}, nil, cfg.Scheduler)
	if err != nil {
		return err
	}
	if len(list.Rows) == 0 {
		fmt.Fprintln(w, "Nessuna richiesta.")
		return nil
	}
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "ID\tTITOLO\tTIPO\tRICERCA\tDOWNLOAD")
	for _, r := range list.Rows {
		fmt.Fprintf(tw, "%d\t%s\t%s\t%s\t%s\n", r.Request.ID, r.Title, r.Request.Kind, r.Search, r.Downloads)
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	switch {
	case list.Live.OK:
		fmt.Fprintf(w, "\n%s.\n", list.Live.ReadSentence(clock()))
	case list.AnySaved():
		fmt.Fprintln(w, "\n"+list.Live.SavedSentence())
	}
	return nil
}

func requestShow(ctx context.Context, cfg config.Config, st *store.Store, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("request show", flag.ContinueOnError)
	fs.SetOutput(stderr)
	verbose := fs.Bool("v", false, "list every release of the last search, not only the first accepted ones")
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
	d, err := view.LoadDetail(ctx, st, id, func(ctx context.Context, grabs []store.Grab) view.Live {
		return app.FetchLive(ctx, cfg, grabs, clock)
	}, view.ProfileFallback(cfg), false)
	if err != nil {
		return missingRequest(err, id)
	}
	r, lv := d.Request, d.Live
	fmt.Fprintf(stdout, "Richiesta %d: %s\nLingua originale: %s, %s\n", r.ID, view.RequestTitle(r), view.OrDash(r.OriginalLanguage), d.Runtime)
	switch {
	case !r.CompletedAt.IsZero():
		why := "tutto l'arretrato delle stagioni chieste è stato inviato"
		if r.Followed {
			why = fmt.Sprintf("serie conclusa (%s) e tutte le stagioni inviate", view.OrDash(r.TMDBStatus))
		}
		fmt.Fprintf(stdout, "Ricerca conclusa il %s: %s\n", view.When(r.CompletedAt), why)
	case d.Concluded: // a movie with a release sent
		fmt.Fprintf(stdout, "Ricerca conclusa il %s: release inviata\n", view.When(d.Items[0].Item.UpdatedAt))
	case r.TMDBStatus != "":
		fmt.Fprintf(stdout, "Stato su TMDB: %s\n", r.TMDBStatus)
	}
	if d.Concluded && d.Imported {
		fmt.Fprintln(stdout, "Completata: la ricerca è conclusa e tutti i download sono importati")
	}
	if d.Downloads == "nessun download" {
		fmt.Fprintln(stdout, "Download: nessuno")
	} else {
		fmt.Fprintf(stdout, "Download: %s", strings.TrimPrefix(strings.TrimPrefix(d.Downloads, "download: "), "download "))
		if d.DataNote != "" {
			fmt.Fprintf(stdout, " (%s)", d.DataNote)
		}
		fmt.Fprintln(stdout)
	}
	if r.Followed {
		fmt.Fprintln(stdout, view.FollowedText(r))
	}

	for _, it := range d.Items {
		fmt.Fprintf(stdout, "\n%s: %s", view.ItemName(it.Item.Season, it.Item.Episode, r.Kind), view.StateLabel(it.Item.State))
		if it.Item.Note != "" {
			fmt.Fprintf(stdout, " (%s)", it.Item.Note)
		}
		fmt.Fprintln(stdout)
		for _, g := range it.Grabs {
			if g.Method == requests.MethodAdopted {
				fmt.Fprintf(stdout, "  adottato a mano il %s: %s\n      %s, %s, %s\n",
					view.When(g.SentAt), g.Title, g.Quality, search.HumanSize(g.Size), g.InfoHash)
			} else {
				fmt.Fprintf(stdout, "  inviata il %s come %s: %s\n      %s, %+d punti, %s, %s\n",
					view.When(g.SentAt), g.Method, g.Title, g.Quality, g.Score, search.HumanSize(g.Size), g.InfoHash)
			}
			fmt.Fprintf(stdout, "      download: %s, %d%%", view.GrabStateLabel(g.State), view.Percent(g.Progress))
			switch {
			case lv.OK && view.Pending(g) && g.CheckedAt.Equal(lv.At):
				fmt.Fprintf(stdout, " (%s)", lv.ReadNote(clock()))
			case !g.CheckedAt.IsZero():
				fmt.Fprintf(stdout, " (controllato il %s)", view.When(g.CheckedAt))
			}
			fmt.Fprintln(stdout)
			if g.Note != "" {
				fmt.Fprintf(stdout, "      └ %s\n", requests.NoteText(g.Note))
			}
			if n := view.UpgradePartialNote(g); n != "" {
				fmt.Fprintf(stdout, "      └ %s\n", n)
			}
		}
		printFound(stdout, it.Found, *verbose)
	}

	if len(d.Imports) > 0 {
		fmt.Fprintln(stdout, "\nIn libreria:")
		for _, im := range d.Imports {
			fmt.Fprintf(stdout, "  %s (%s, %s)\n", im.Dest, requests.MethodLabel(im.Method), search.HumanSize(im.Size))
		}
	}

	printAutomatic(stdout, d.Schedules, r.Kind)
	printLibraryRows(stdout, d.Library, r.Kind)

	if len(d.Events) > 0 {
		fmt.Fprintln(stdout, "\nEventi:")
		for _, e := range d.Events {
			fmt.Fprintf(stdout, "  %s  %s\n", view.When(e.At), e.Message)
		}
	}
	return nil
}

// printAutomatic lists what the scheduler does for a request: the items it
// searches for, how it went and when it will try next. Searches that fail
// again and again are called out.
func printAutomatic(w io.Writer, rows []store.Schedule, kind string) {
	if len(rows) == 0 {
		return
	}
	req := store.Request{Kind: kind}
	fmt.Fprintln(w, "\nRicerca automatica:")
	for _, row := range rows {
		state := "attiva"
		if row.State == store.ScheduleSuspended {
			state = "sospesa"
		}
		fmt.Fprintf(w, "  %s: %s, %s, ultima %s, prossima %s\n", view.ScheduleItemName(req, row.Season, row.Episode), state, view.AttemptsText(row.Attempts), view.When(row.LastAt), view.When(row.NextAt))
		switch {
		case row.Failures > 0:
			fmt.Fprintf(w, "      %d errori di fila, ultimo: %s\n", row.Failures, row.LastNote)
		case row.LastNote != "":
			fmt.Fprintf(w, "      %s\n", row.LastNote)
		}
		if row.LastResult == "refused" && row.Failures > scheduler.RefusedWarnAfter {
			fmt.Fprintf(w, "      ATTENZIONE: l'invio di questa voce è stato rifiutato %d volte di fila (si riprova da solo)\n", row.Failures)
		}
	}
}

// printLibraryRows lists the library items of a request that the scheduler
// searches again for a better release (D48), with the note of the last search.
func printLibraryRows(w io.Writer, rows []store.Schedule, kind string) {
	if len(rows) == 0 {
		return
	}
	req := store.Request{Kind: kind}
	fmt.Fprintln(w, "\nIn libreria, ricerca di una versione migliore:")
	for _, row := range rows {
		fmt.Fprintf(w, "  %s: %s\n", view.ScheduleItemName(req, row.Season, row.Episode), view.LibraryRowText(row))
		if row.LastNote != "" && row.LastResult != scheduler.ResultLibraryRetry {
			fmt.Fprintf(w, "      %s\n", row.LastNote)
		}
	}
}

func printFound(w io.Writer, found []store.FoundRelease, verbose bool) {
	if len(found) == 0 {
		return
	}
	var accepted, other []store.FoundRelease
	for _, f := range found {
		if f.Status == store.FoundAccepted {
			accepted = append(accepted, f)
		} else {
			other = append(other, f)
		}
	}
	fmt.Fprintf(w, "  ultima ricerca (%s): %d accettate, %d scartate o ignorate\n", view.When(found[0].FoundAt), len(accepted), len(other))
	shown := accepted
	if !verbose && len(shown) > 5 {
		shown = shown[:5]
	}
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	for i, f := range shown {
		fmt.Fprintf(tw, "    %d\t%s\t%+d\t%s\t%s\t%d seeder\t%s\n", i+1, f.Quality, f.Score, f.Codec, search.HumanSize(f.Size), f.Seeders, f.Title)
		if f.Note != "" {
			fmt.Fprintf(tw, "\t└ %s\n", f.Note)
		}
	}
	tw.Flush()
	if verbose {
		for _, f := range other {
			fmt.Fprintf(w, "    - %s\n        └ %s\n", f.Title, f.Reason)
		}
	}
}

// requestImport retries the failed imports of a request with a monitor
// round, which also checks every other download.
func requestImport(ctx context.Context, cfg config.Config, st *store.Store, args []string, stdout, stderr io.Writer) error {
	id, err := requestID(args, stderr)
	if err != nil {
		return err
	}
	if _, err := st.Request(ctx, id); err != nil {
		return missingRequest(err, id)
	}
	tc, err := newTMDB(cfg)
	if err != nil {
		return err
	}
	svc, _, err := app.NewService(cfg, st, tc, nil)
	if err != nil {
		return err
	}
	if svc.Library == nil {
		return errors.New("MOVIES_DIR e TV_DIR non impostate: nessun import possibile")
	}
	n, err := svc.RetryImports(ctx, id)
	if err != nil {
		return err
	}
	fmt.Fprintf(stdout, "Richiesta %d: %d import da riprovare.\n", id, n)
	rep, err := svc.Check(ctx, false)
	printCheckReport(ctx, stdout, st, rep, false)
	return err
}
