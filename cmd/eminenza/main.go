// Command eminenza is a minimal, Italian-oriented media request and download manager.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net"
	"net/http"
	"os"
	"runtime/debug"
	"slices"
	"strings"
	"time"
	_ "time/tzdata" // zone names in a container with no zoneinfo, so that TZ=Europe/Rome works

	"github.com/manuwazhere/eminenza"
	"github.com/manuwazhere/eminenza/internal/app"
	"github.com/manuwazhere/eminenza/internal/backup"
	"github.com/manuwazhere/eminenza/internal/build"
	"github.com/manuwazhere/eminenza/internal/config"
	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/scheduler"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/svcerr"
	"github.com/manuwazhere/eminenza/internal/tmdb"
	"github.com/manuwazhere/eminenza/internal/view"
	"github.com/manuwazhere/eminenza/internal/web"
)

// subcommands are manual helpers that run instead of the server.
var subcommands = map[string]func(args []string, stdout, stderr io.Writer) error{
	"tmdb-search":    runTMDBSearch,
	"tmdb-detail":    runTMDBDetail,
	"torznab-search": runTorznabSearch,
	"request":        runRequest,
	"monitor":        runMonitor,
	"schedule":       runSchedule,
	"orphans":        runOrphans,
	"settings":       runSettings,
	"indexer":        runIndexer,
	"version":        runVersion,
	"licenses":       runLicenses,
}

func main() {
	started := app.Started(time.Now())
	if serve, code := dispatch(os.Args[1:], os.Stdout, os.Stderr); !serve {
		if code != 0 {
			os.Exit(code)
		}
		return
	}
	os.Exit(serve(started))
}

// dispatch runs the subcommand args ask for, and says whether the server is
// to be started instead: with no argument, or with "serve", which is what the
// unit of the service gives. Any other word is an error, said before
// anything is read or written (message 516: "eminenza version" of a build
// that did not know it started a server).
func dispatch(args []string, stdout, stderr io.Writer) (serve bool, code int) {
	if len(args) == 0 || len(args) == 1 && args[0] == "serve" {
		return true, 0
	}
	if sub, ok := subcommands[args[0]]; ok {
		return false, runSub(sub, args[1:], stdout, stderr)
	}
	names := slices.Sorted(maps.Keys(subcommands))
	list := "Comandi: serve (anche senza argomenti), " + strings.Join(names, ", ") + ".\n"
	switch args[0] {
	case "-h", "-help", "--help", "help":
		fmt.Fprint(stdout, list)
		return false, 0
	case "serve":
		fmt.Fprintln(stderr, "errore: serve non prende argomenti")
		return false, 2
	}
	fmt.Fprintf(stderr, "errore: comando sconosciuto %q\n%s", args[0], list)
	return false, 2
}

// runLicenses implements `eminenza licenses`: the license of Eminenza, then
// the names and the texts of the ones of all the software of others in the
// binary, for who has the binary alone. It reads nothing else.
func runLicenses(_ []string, stdout, _ io.Writer) error {
	if _, err := fmt.Fprint(stdout, eminenza.License, "\n", eminenza.ThirdParty); err != nil {
		return fmt.Errorf("writing the licenses: %w", err)
	}
	return nil
}

// runVersion implements `eminenza version`: how the binary was built. It
// reads nothing else.
func runVersion(_ []string, stdout, _ io.Writer) error {
	bi, ok := debug.ReadBuildInfo()
	if !ok {
		return errors.New("il binario non dice com'è stato compilato")
	}
	fmt.Fprintln(stdout, "eminenza", build.Version())
	fmt.Fprintln(stdout, "compilato con", bi.GoVersion)
	for _, d := range bi.Deps {
		if d.Path == "github.com/anacrolix/torrent" {
			fmt.Fprintln(stdout, "anacrolix/torrent", d.Version, "con le patch di third_party")
		}
	}
	for _, s := range bi.Settings {
		if s.Key == "vcs.revision" {
			fmt.Fprintln(stdout, "commit", s.Value)
		}
	}
	return nil
}

// runSub runs a subcommand and returns the exit code: 1 on an error, said in
// Italian on stderr (not for -h, which prints the usage).
func runSub(sub func(args []string, stdout, stderr io.Writer) error, args []string, stdout, stderr io.Writer) int {
	err := sub(args, stdout, stderr)
	if err == nil {
		return 0
	}
	if !errors.Is(err, flag.ErrHelp) {
		fmt.Fprintln(stderr, "errore:", userError(err))
	}
	return 1
}

// run is the server, from the start to the end of its close. started is when
// the process started; again is the restart that the page may ask for. ctx ends
// with SIGTERM.
func run(ctx context.Context, started time.Time, again *restarter) error {
	getenv := app.Environment(os.Getenv)
	cfg, err := config.LoadEnv(getenv, false)
	if err != nil {
		return err
	}

	logger := app.NewLogger(os.Stderr, cfg.LogLevel)
	slog.SetDefault(logger)

	ctx, stopServe := context.WithCancel(ctx)
	defer stopServe()
	again.onStop(stopServe)
	heapProfiles(ctx, logger, os.Getenv(heapProfileEnv))

	// One serve per DATA_DIR, and none while a command changes it: held
	// until the process ends.
	release, err := app.LockServe(cfg.DataDir)
	if err != nil {
		return err
	}
	defer release()
	// A copy confirmed in the page of the first start takes the place of the
	// data before anything opens them. One that cannot be done leaves the data
	// of before; an error means that not even that went, and nothing is opened.
	fromCopy, err := backup.Apply(cfg.DataDir, logger)
	if err != nil {
		return err
	}
	if fromCopy.Error != "" {
		logger.Error("restore from a copy not done", "why", fromCopy.Error)
	}
	// The measure of the restart (page Status): the hour of a clean stop is
	// written last, with all that follows closed. clean stays true unless
	// something below did not close well; served is false while main runs, so
	// that a panic is no clean stop.
	restart, clean, served := app.OpenRestart(cfg.DataDir, started, logger), true, false
	defer func() { restart.Close(clean && (served || restart.Boot().Ready == 0)) }()

	// The database first and closed last: the embedded engine keeps its
	// torrents in it, and saves them when it closes.
	st, err := store.Open(store.DBPath(cfg.DataDir))
	if err != nil {
		return err
	}
	defer func() {
		if err := st.Close(); err != nil {
			clean = false
			logger.Warn("closing the database", "err", err)
		}
	}()

	// What the database has wins over the environment; env stays the
	// environment alone, for the Settings page.
	setup, err := app.ReadSetup(ctx, getenv, st, true)
	if err != nil {
		return err
	}
	env := setup.Env
	cfg = setup.Config
	if len(setup.Values) > 0 {
		logger.Info("settings of the database in place of the environment", "settings", config.Shown(setup.Values))
	}
	if setup.Missing.Any() {
		// Nothing else starts until the page has been filled in.
		err := serveFirstRun(ctx, setup, getenv, st, restart, again, logger)
		served = true
		return err
	}
	if err := cfg.Check(); err != nil {
		return err
	}
	backup.ForgetFailure(cfg.DataDir, logger)
	// The configuration in use: the environment with the settings above.
	logger.Info("starting eminenza", "version", build.Version(), "config", cfg)
	for _, w := range cfg.Warnings {
		logger.Warn(w)
	}
	for _, k := range setup.Kept {
		logger.Warn("a folder of the settings leaves files behind", "setting", k.Key, "saved", k.Saved, "in_use", k.InUse, "why", k.Text)
	}

	// The copies of the data, one a day; closed before the database.
	copies := app.NewBackup(setup, st, logger)
	copiesCtx, stopCopies := context.WithCancel(ctx)
	copiesEnd := make(chan struct{})
	go func() {
		defer close(copiesEnd)
		copies.Run(copiesCtx)
	}()
	defer func() {
		stopCopies()
		<-copiesEnd
	}()

	// The server is the only process that opens the embedded engine: every
	// service of the server below is made with this downloader, and it
	// closes after the web interface and the monitor, before the database.
	dl, closeDL, err := app.OpenDownloaderUntil(ctx, cfg, st)
	if err != nil {
		return err
	}
	defer func() {
		if err := closeDL(); err != nil {
			clean = false
			logger.Warn("closing the downloader", "err", err)
		}
	}()
	app.CheckDownloader(ctx, logger, dl, cfg.QBTAuth())

	tc, err := newTMDB(cfg)
	if err != nil {
		return err
	}
	checkTMDB(ctx, logger, tc)

	// The download monitor needs Prowlarr to send alternatives to blocked
	// downloads: without it the server runs, the monitor does not.
	// The service of the Indexers page; the monitor checks the catalog with it once a day.
	ixAdmin := app.NewIndexerAdmin(cfg, st, logger)
	app.SealSavedLinks(ctx, cfg, st, logger)
	monitorCtx, stopMonitor := context.WithCancel(ctx)
	monitorDone := make(chan struct{})
	var searcher web.Searcher
	var adopter web.Adopter
	var browser web.TorrentBrowser // the free search of «Cerca torrent»: needs Prowlarr, like the monitor
	var checkSvc *requests.Service
	rounds := &view.Rounds{}
	if svc, _, err := app.NewServiceWith(cfg, st, tc, dl, logger); err != nil {
		logger.Warn("download monitor and scheduler disabled", "err", err)
		rounds.Stop(noRounds(err))
		close(monitorDone)
		// Linking a torrent needs no Prowlarr: a service without an indexer does it.
		if bare, _, berr := app.NewBareServiceWith(cfg, st, tc, dl, logger); berr != nil {
			logger.Warn("linking torrents from the interface disabled", "err", berr)
		} else {
			adopter = bare
		}
	} else {
		adopter, checkSvc, browser = svc, svc, svc
		// The copies of the saved searches, compared by their hashes one at
		// a time (message 500).
		// After a restore neither this, nor the rest that goes by itself.
		copiesDone := make(chan struct{})
		if setup.Restored {
			close(copiesDone)
		} else {
			svc.Copies = requests.NewCopyQueue()
			go func() {
				defer close(copiesDone)
				svc.RunCopies(monitorCtx)
			}()
		}
		// The alternatives of the blocked downloads, fetched while the
		// monitor goes on (message 523).
		svc.Seeks = requests.NewSeekQueue()
		seeksDone := make(chan struct{})
		go func() {
			defer close(seeksDone)
			svc.RunSeeks(monitorCtx)
		}()
		defer func() {
			stopMonitor()
			<-copiesDone
			<-seeksDone
		}()
		srch := &app.Searcher{Config: cfg, Store: st, TMDB: tc, Service: svc, Downloader: dl, Log: logger}
		searcher = srch
		// The monitor and the automatic searches, each in its own loop.
		var sc *scheduler.Scheduler
		if setup.Restored {
			logger.Warn("the data come from a copy: no monitor and no automatic search until «Riprendi»")
		} else if cfg.Scheduler {
			sc = app.NewScheduler(cfg, st, tc, svc, logger)
		} else {
			logger.Info("scheduler disabled (SCHEDULER=false)")
		}
		srch.Scheduler = sc
		// An engine that was down for its bind and comes back wakes the monitor.
		app.WakeOnEngineUp(dl, svc.Wake)
		app.WakeOnTorrentComplete(dl, svc.Wake)
		var auto searches
		if sc != nil {
			auto = sc
		}
		if setup.Restored {
			rounds.Stop(view.NoRounds{Why: "in attesa dopo il ripristino dalla copia: si riparte con «Riprendi»"})
			close(monitorDone)
		} else {
			logger.Info("download monitor started", "interval", cfg.MonitorInterval.String(), "active_interval", cfg.MonitorActive.String(), "stall_after", svc.StallAfter.String(), "scheduler", sc != nil)
			go func() {
				defer close(monitorDone)
				serveRounds(monitorCtx, svc, auto, cfg.MonitorInterval, cfg.MonitorActive, logger, rounds, catalogCheck(ixAdmin, logger))
			}()
		}
	}
	// Stop the monitor and the scheduler and wait for the round in progress
	// (a search in progress is canceled) before the database closes.
	defer func() {
		stopMonitor()
		<-monitorDone
	}()

	wopt := web.Options{
		Config: cfg, Store: st, TMDB: &tmdb.Cache{Client: tc}, Torrents: dl, Searcher: searcher, TorrentBrowser: browser, Adopter: adopter, Log: logger, DevDir: cfg.UIDevDir,
		Checks: webChecks(cfg, tc, dl, checkSvc, st), Rounds: rounds,
		NewDeleter: func(mode requests.DeleteMode) (*requests.Deleter, error) {
			return app.NewDeleterWith(cfg, st, mode, dl, logger), nil
		},
	}
	if cfg.Scheduler {
		wopt.Upcoming = upcomingSearches(cfg, st, tc)
	}
	// The Download section: the embedded engine; with qBittorrent the page
	// points to its WebUI.
	if dls, ok := app.NewDownloads(dl, st, logger); ok {
		wopt.Downloads = dls
	}
	// The Settings page: the database over the environment (env, before the
	// settings), applied at once to the engine where it can be.
	wopt.Settings, wopt.Getenv = app.NewSettings(env, st, dl), getenv
	first := app.NewFirstRun(setup, getenv, st, logger, false)
	first.TMDBURL = tmdbBaseURL
	wopt.FirstRun, wopt.Kept = first, setup.Kept
	wopt.Backup, wopt.Restored = copies, setup.Restored
	if checkSvc != nil {
		wopt.Refill = checkSvc
	}
	wopt.Interfaces = app.Interfaces // the choices of TORRENT_BIND
	// The Indexers page: serve holds serve.lock, so it downloads the catalog too.
	wopt.Indexers = ixAdmin
	wopt.Origins = &app.Origins{Store: st}
	// The player: closed after the HTTP server (its handlers have returned),
	// before the database.
	player := app.NewPlayer(cfg, st, logger)
	defer func() {
		if err := player.Close(); err != nil {
			logger.Warn("closing the player", "err", err)
		}
	}()
	wopt.Player = player
	wopt.Restart = again
	if checkSvc != nil {
		wopt.Working = checkSvc.Working
	}
	wopt.Boot, wopt.DiskSpace, wopt.Memory = restart.Boot, downloadsSpace(cfg), memoryInUse
	ui, err := web.New(wopt)
	if err != nil {
		return fmt.Errorf("create web interface: %w", err)
	}
	// The searches started from the interface are canceled and waited for
	// before the database closes.
	defer ui.Close()

	mux := withHealth(ui, ui.Handler())

	ln, err := net.Listen("tcp", cfg.ListenAddr)
	if err != nil {
		return fmt.Errorf("http server: %w", err)
	}
	logger.Info("listening", "addr", cfg.ListenAddr)
	restart.Ready(dl)
	err = serveHTTP(ctx, ln, mux, shutdownWait, logger)
	served = true
	return err
}

// withHealth is h with GET /healthz, which says that the program answers.
func withHealth(ui *web.Server, h http.Handler) http.Handler {
	mux := http.NewServeMux()
	mux.Handle("GET /healthz", ui.Guard(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Write([]byte("ok\n"))
	})))
	mux.Handle("/", h)
	return mux
}

// serveFirstRun is the server while something a start needs is missing
// (message 687, 2): the page that asks for it and nothing else. No engine, no
// monitor, no scheduler, no search; TMDB is asked only by «Prova» and «Inizia».
// The caller holds the lock of the data folder and the database; «Inizia» saves
// and restarts, as the Settings page does.
func serveFirstRun(ctx context.Context, setup app.Setup, getenv func(string) string, st *store.Store, restart *app.Restart, again *restarter, logger *slog.Logger) error {
	first := app.NewFirstRun(setup, getenv, st, logger, true)
	first.TMDBURL = tmdbBaseURL
	ui, err := web.NewFirstRun(web.Options{Config: setup.Config, FirstRun: first, Restore: app.NewRestore(setup, logger), Restart: again, Log: logger, DevDir: setup.Config.UIDevDir, Boot: restart.Boot})
	if err != nil {
		return fmt.Errorf("create the page of the first start: %w", err)
	}
	defer ui.Close()
	ln, err := net.Listen("tcp", setup.Config.ListenAddr)
	if err != nil {
		return fmt.Errorf("http server: %w", err)
	}
	logger.Info("listening", "version", build.Version(), "addr", setup.Config.ListenAddr, "data_dir", setup.Config.DataDir)
	// For the person, like the warnings of the configuration.
	logger.Warn("primo avvio: apri questo indirizzo nel browser per finire l'installazione", "url", strings.Join(app.PageAddresses(ln.Addr()), " "))
	restart.Ready(nil)
	return serveHTTP(ctx, ln, withHealth(ui, ui.FirstRunHandler()), shutdownWait, logger)
}

// noRounds is what the Status page says of the rounds that err keeps from
// starting: nothing to search with is a choice, all the rest is a problem.
func noRounds(err error) view.NoRounds {
	if errors.Is(err, app.ErrNoProwlarr) {
		return view.NoRounds{Why: "nessun indexer configurato (mancano PROWLARR_URL e PROWLARR_API_KEY)"}
	}
	return view.NoRounds{Why: "non è partito per un errore, vedi il log dell'avvio", Failed: true}
}

// checkTMDB verifies the TMDB token. It only logs failures: the app keeps
// running if TMDB is unavailable or not configured.
func checkTMDB(ctx context.Context, logger *slog.Logger, tc *tmdb.Client) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()

	switch err := tc.Check(ctx); {
	case errors.Is(err, tmdb.ErrNoToken):
		logger.Warn("tmdb not configured, title search will be unavailable")
	case err != nil:
		logger.Warn("tmdb check failed", "err", err)
	default:
		logger.Info("tmdb ready")
	}
}

// userError is the error as the person at the terminal reads it: when an
// external service is the problem, a sentence in Italian; the technical
// detail (it may hold URLs) goes to the log only. Tokens and API keys are
// never part of it.
func userError(err error) string {
	switch {
	case errors.Is(err, tmdb.ErrNoToken):
		return "TMDB_READ_TOKEN non è impostato."
	}
	msg, ok := app.EngineDownMessage(err)
	if !ok {
		msg, ok = svcerr.Message(err)
	}
	if !ok {
		return err.Error()
	}
	slog.Warn("a service failed", "err", err)
	return msg
}
