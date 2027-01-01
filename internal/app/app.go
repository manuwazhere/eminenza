// Package app builds the services of the program from the configuration:
// the command line and the web interface get their clients, the flow of
// requests and the scheduler from here, so that both do the same things.
package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/manuwazhere/eminenza/internal/catalog"
	"github.com/manuwazhere/eminenza/internal/config"
	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/embedded"
	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/integrated"
	"github.com/manuwazhere/eminenza/internal/library"
	"github.com/manuwazhere/eminenza/internal/qbt"
	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/schedule"
	"github.com/manuwazhere/eminenza/internal/scheduler"
	"github.com/manuwazhere/eminenza/internal/scoring"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/tmdb"
	"github.com/manuwazhere/eminenza/internal/view"
)

// NewLogger returns the text logger of the app. Its times are always UTC,
// whatever the time zone of the process: tables for people show local time,
// logs are for comparing across machines.
func NewLogger(w io.Writer, level slog.Level) *slog.Logger {
	return slog.New(slog.NewTextHandler(w, &slog.HandlerOptions{
		Level: level,
		ReplaceAttr: func(groups []string, a slog.Attr) slog.Attr {
			if len(groups) == 0 && a.Key == slog.TimeKey && a.Value.Kind() == slog.KindTime {
				a.Value = slog.TimeValue(a.Value.Time().UTC())
			}
			return a
		},
	}))
}

// NewTMDB creates the TMDB client. baseURL is empty (the real TMDB) except in
// tests, which point it at a fake server.
func NewTMDB(cfg config.Config, baseURL string) (*tmdb.Client, error) {
	tc, err := tmdb.New(tmdb.Options{Token: cfg.TMDBReadToken, BaseURL: baseURL, Region: cfg.TMDBRegion})
	if err != nil {
		return nil, fmt.Errorf("create tmdb client: %w", err)
	}
	return tc, nil
}

// ErrServeOnly is the answer of the commands that touch the downloads with
// the embedded engine: only the server opens it (its state and its port are
// of one process), so they are done from the web interface.
var ErrServeOnly = errors.New("con DOWNLOADER=embedded i download si gestiscono dall'interfaccia web: il motore integrato lo apre solo il server")

// NewDownloader creates the downloader of a command: the qBittorrent client
// of our category. With the embedded engine it opens nothing and returns
// ErrServeOnly; the server opens it with OpenDownloader.
func NewDownloader(cfg config.Config) (download.Downloader, error) {
	switch cfg.Downloader {
	case "", config.DownloaderQBittorrent:
	case config.DownloaderEmbedded:
		return nil, ErrServeOnly
	default:
		return nil, fmt.Errorf("DOWNLOADER %q is not available", cfg.Downloader)
	}
	qc, err := newQBT(cfg)
	if err != nil {
		return nil, err
	}
	return qbt.NewDownloader(qc), nil
}

// WithSettings returns the configuration with the settings kept in the
// database in place of those of the environment (config.SettingKeys),
// checked, and the settings of the database. The server calls it when it
// starts, before it opens the downloader.
func WithSettings(ctx context.Context, cfg config.Config, st *store.Store) (config.Config, map[string]string, error) {
	values, err := st.Settings(ctx)
	if err != nil {
		return config.Config{}, nil, err
	}
	out, err := CheckSettings(cfg, values)
	if err != nil {
		return config.Config{}, nil, err
	}
	return out, values, nil
}

// CheckSettings is the configuration with the settings of values in place
// of those of the environment, or the error the server stops with: the
// check of WithSettings, and of eminenza settings set before it writes.
func CheckSettings(cfg config.Config, values map[string]string) (config.Config, error) {
	out, err := cfg.WithSettings(values)
	if err != nil {
		return config.Config{}, fmt.Errorf("the settings of the database: %w", err)
	}
	return out, nil
}

// OpenDownloader creates the downloader of the server, the only one that
// opens the embedded engine; close stops it (nothing to stop for
// qBittorrent). The services of the server are made with it (the With
// functions), so that the process has one engine. The engine keeps its
// torrents in st, which must stay open until close returns.
func OpenDownloader(cfg config.Config, st *store.Store) (d download.Downloader, close func() error, err error) {
	return OpenDownloaderUntil(context.Background(), cfg, st)
}

// OpenDownloaderUntil is OpenDownloader for a process that may be told to stop
// meanwhile: the end of ctx cuts short what the engine waits for when it
// starts (the search of a port, embedded/peerport.go), and nothing else.
func OpenDownloaderUntil(ctx context.Context, cfg config.Config, st *store.Store) (d download.Downloader, close func() error, err error) {
	if cfg.Downloader != config.DownloaderEmbedded {
		d, err := NewDownloader(cfg)
		return d, func() error { return nil }, err
	}
	if st == nil {
		return nil, nil, errors.New("start the embedded engine: no database")
	}
	ec := embedded.FromConfig(cfg)
	ec.DB, ec.Stopping = st, ctx.Done()
	values, err := st.Settings(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("start the embedded engine: %w", err)
	}
	ec.FromCopy, ec.Waiting = values[config.FromCopyMark] != "", values[config.RestoredMark] != ""
	e, err := embedded.New(ec)
	if err != nil {
		return nil, nil, fmt.Errorf("start the embedded engine: %w", err)
	}
	return e, e.Close, nil
}

// newQBT creates the qBittorrent client of our category.
func newQBT(cfg config.Config) (*qbt.Client, error) {
	qc, err := qbt.New(qbt.Options{URL: cfg.QBTURL, User: cfg.QBTUser, Pass: cfg.QBTPass, Category: cfg.QBTCategory, SavePath: cfg.QBTSavePath})
	if err != nil {
		return nil, fmt.Errorf("create qbittorrent client: %w", err)
	}
	return qc, nil
}

// client is the qBittorrent client behind a downloader of NewDownloader.
// Only this package sees it, for what only qBittorrent has: its version and
// category (the start-up check, the Status page). Any other downloader is
// an error, not a panic.
func client(d download.Downloader) (*qbt.Client, error) {
	qd, ok := d.(*qbt.Downloader)
	if !ok {
		return nil, fmt.Errorf("downloader %T is not the qBittorrent one", d)
	}
	return qd.Client(), nil
}

// CheckDownloader verifies the qBittorrent connection and the managed
// category at start-up. It only logs failures: the app keeps running if
// qBittorrent is unavailable. The embedded engine is in the process: it
// says it is there.
func CheckDownloader(ctx context.Context, logger *slog.Logger, d download.Downloader, auth bool) {
	if e, ok := d.(*embedded.Engine); ok {
		// Only an engine that is up is ready: one that is down has told why
		// (an ERROR), and one whose bind comes back says it itself, after
		// its torrents are back.
		if e.Down() == nil {
			logger.Info("embedded engine ready", "download_dir", e.SaveRoot(), "listening", e.ListenAddrs())
		}
		return
	}
	qc, err := client(d)
	if err != nil {
		logger.Warn("qbittorrent check skipped", "err", err)
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()

	if err := qc.Login(ctx); err != nil {
		logger.Warn("qbittorrent login failed", "err", err)
		return
	}
	version, err := qc.Version(ctx)
	if err != nil {
		logger.Warn("qbittorrent not reachable", "err", err)
		return
	}
	res, err := qc.EnsureCategory(ctx)
	if err != nil {
		logger.Warn("qbittorrent category check failed", "category", qc.Category(), "err", err)
		return
	}
	logger.Info("qbittorrent ready", "version", version, "auth", auth, "category", qc.Category(), "category_status", res)
}

// DownloaderStatus is what the Status page shows of the downloader.
type DownloaderStatus struct {
	Version  string
	Torrents int // in our category
	Category string
	// FlushFailures: of the embedded engine, the flushes of the files in
	// the background that failed in a row up to now (a full disk, a disk in
	// error); 0 when the last worked.
	FlushFailures int64
	// Braked and BrakeTightens: of the embedded engine, whether its brake
	// holds the downloads now (the disk behind the network), and how many
	// times it did since the start.
	Braked        bool
	BrakeTightens int64
	// BrakeReason: why the brake holds them (embedded.BrakeReason), when
	// Braked.
	BrakeReason string
	// DiskGone: of the embedded engine, the disk of the downloads was not
	// there at the start (embedded.DiskGone): every torrent is stopped.
	DiskGone bool
}

// ErrEngineNotListening is what ReadDownloaderStatus answers while the
// embedded engine is down (its bind address is not there, or it could not
// start), with the engine's own error inside, for the log only.
// ErrEngineNotStarted comes with it when the engine could not start and does
// not try again: the service must restart; without it the engine tries again
// by itself (its bind, or its port taken).
var (
	ErrEngineNotListening = errors.New("the embedded engine is not listening")
	ErrEngineNotStarted   = errors.New("the embedded engine did not start")
)

// The two texts of the engine down, the same wherever the person reads them
// (the Status page, the round of the monitor, the pages and the terminal);
// never the address of the bind nor the raw error, which stay in the log.
const (
	EngineNotListeningText = "Motore torrent non raggiungibile: riprova da solo ogni pochi secondi"
	EngineNotStartedText   = "Motore torrent non avviato: serve un riavvio del servizio"
)

// portDownText is the text of an engine down for its port: what is wrong with
// it, that it is changed in the Settings page, and that the engine tries again
// by itself when it does.
func portDownText(pe *embedded.PortError) string {
	const down, change = "Motore torrent non avviato: ", " Cambiala in Impostazioni e riavvia."
	switch {
	case pe.Port == 0:
		return down + "nessuna porta libera trovata. Scegline una in Impostazioni e riavvia."
	case errors.Is(pe, embedded.ErrWebPort):
		return fmt.Sprintf(down+"la porta %d è la stessa della pagina web."+change, pe.Port)
	case errors.Is(pe, syscall.EACCES):
		return fmt.Sprintf(down+"il sistema non permette di usare la porta %d (sotto 1024 serve un permesso apposta)."+change, pe.Port)
	}
	return fmt.Sprintf(down+"la porta %d è già occupata da un altro programma. Riprova da solo ogni mezzo minuto; se non basta, cambiala in Impostazioni e riavvia.", pe.Port)
}

// EngineDownMessage is the text of err when its cause is one of the ways the
// embedded engine is down (its bind, its port, a start that failed), false for anything else (a timeout, a closed
// engine: the usual text of the service). It goes by the engine's own cause,
// which comes through every %w: ReadDownloaderStatus puts
// ErrEngineNotListening on any cause, a closed engine too, so on its own
// that sentinel does not decide.
func EngineDownMessage(err error) (string, bool) {
	var pe *embedded.PortError
	switch {
	case errors.As(err, &pe):
		return portDownText(pe), true
	case errors.Is(err, embedded.ErrNotStarted), errors.Is(err, ErrEngineNotStarted):
		return EngineNotStartedText, true
	case errors.Is(err, embedded.ErrBindUnavailable):
		return EngineNotListeningText, true
	}
	return "", false
}

// WakeOnEngineUp makes wake be called when the embedded engine d, down for
// the lack of its bind or for its port taken, comes up (the monitor then looks at the downloads at
// once). Any other downloader: nothing.
func WakeOnEngineUp(d download.Downloader, wake func()) {
	if e, ok := d.(*embedded.Engine); ok {
		setOnUp(e, wake)
	}
}

// WakeOnTorrentComplete makes wake be called when a torrent of the embedded
// engine d becomes complete (the monitor then imports it at once, not at its
// next round). Any other downloader: nothing.
func WakeOnTorrentComplete(d download.Downloader, wake func()) {
	if e, ok := d.(*embedded.Engine); ok {
		setOnComplete(e, wake)
	}
}

// setOnComplete is (*embedded.Engine).SetOnComplete; a variable so that the
// tests can see what WakeOnTorrentComplete hands over.
var setOnComplete = (*embedded.Engine).SetOnComplete

// setOnUp is (*embedded.Engine).SetOnUp; a variable so that the tests can
// see what WakeOnEngineUp hands over (a bind that comes back cannot be made
// from this package).
var setOnUp = (*embedded.Engine).SetOnUp

// ReadDownloaderStatus reads the version of qBittorrent and then the
// torrents of our category; of the embedded engine, all its torrents (of
// the requests and added by hand: block 4) and its brake.
func ReadDownloaderStatus(ctx context.Context, d download.Downloader) (DownloaderStatus, error) {
	if e, ok := d.(*embedded.Engine); ok {
		if down := e.Down(); down != nil {
			if errors.Is(down, embedded.ErrNotStarted) {
				return DownloaderStatus{}, fmt.Errorf("%w: %w: %w", ErrEngineNotListening, ErrEngineNotStarted, down)
			}
			return DownloaderStatus{}, fmt.Errorf("%w: %w", ErrEngineNotListening, down)
		}
		ts, err := e.ListAll(ctx)
		if err != nil {
			return DownloaderStatus{}, err
		}
		return DownloaderStatus{Torrents: len(ts), FlushFailures: e.FlushFailures(), Braked: e.Braked(), BrakeTightens: e.BrakeTightens(),
			BrakeReason: string(e.BrakeReason()), DiskGone: e.DiskGone()}, nil
	}
	qc, err := client(d)
	if err != nil {
		return DownloaderStatus{}, err
	}
	version, err := qc.Version(ctx)
	if err != nil {
		return DownloaderStatus{}, err
	}
	ts, err := d.List(ctx)
	if err != nil {
		return DownloaderStatus{}, err
	}
	return DownloaderStatus{Version: version, Torrents: len(ts), Category: qc.Category()}, nil
}

// FetchLive reads the torrents of our category with one call, for a
// read-only view of the command line. When no download is pending it does
// not call qBittorrent at all; with the embedded engine it reads nothing
// (NewDownloader opens no engine), and says so (NotRead).
func FetchLive(ctx context.Context, cfg config.Config, grabs []store.Grab, now func() time.Time) view.Live {
	if !view.AnyPending(grabs) {
		return view.Live{}
	}
	d, err := NewDownloader(cfg)
	if errors.Is(err, ErrServeOnly) {
		return view.Live{Source: (*embedded.Engine)(nil).Label(), NotRead: true, Now: now}
	}
	if err != nil {
		return view.Live{}
	}
	return view.Read(ctx, d, now)
}

// ErrNoProwlarr is returned when the services that search need Prowlarr and
// it is not configured.
var ErrNoProwlarr = errors.New("PROWLARR_URL and PROWLARR_API_KEY must be set")

// SourceOptions says how a .torrent address given by the user is fetched:
// Prowlarr's address allowed, qBittorrent's and the solver's never: the one in
// force with the settings values of the database, and the one of the environment
// under it, which may well run still.
func SourceOptions(cfg config.Config, values map[string]string) indexer.SourceOptions {
	return indexer.SourceOptions{Prowlarr: cfg.ProwlarrURL, Services: []string{cfg.QBTURL, cfg.SolverURL(values), cfg.EnvSolverURL()}}
}

// HasProwlarr reports whether Prowlarr is configured.
func HasProwlarr(cfg config.Config) bool {
	return cfg.ProwlarrURL != "" && cfg.ProwlarrAPIKey != ""
}

// CanSearch reports whether the configuration can search: with
// INDEXERS=embedded the indexers of the table, which need no Prowlarr.
func CanSearch(cfg config.Config) bool {
	return cfg.IndexerMode == "embedded" || HasProwlarr(cfg)
}

// NewIndexer is the source of the releases of INDEXER: Prowlarr, the
// indexers of the table (integrated), or both together.
func NewIndexer(cfg config.Config, st *store.Store, log *slog.Logger) (indexer.Indexer, error) {
	return newIndexer(cfg, st, log, false)
}

// newIndexer is NewIndexer; sweep is integrated.Options.Sweep, for serve.
func newIndexer(cfg config.Config, st *store.Store, log *slog.Logger, sweep bool) (indexer.Indexer, error) {
	if cfg.IndexerMode != "embedded" && !HasProwlarr(cfg) {
		return nil, ErrNoProwlarr
	}
	var sealer *indexer.Sealer // a configuration with no data folder (a test) seals nothing
	if cfg.DataDir != "" {
		var err error
		if sealer, err = indexer.LoadSealer(LinkKeyFile(cfg.DataDir)); err != nil {
			return nil, err
		}
	}
	embedded := func(suffix string) *integrated.Set {
		return integrated.New(integrated.Options{
			Store: st, SolverURL: cfg.EnvSolverURL(), Timeout: cfg.IndexerTimeout, SearchTimeout: cfg.SearchTimeout,
			Trackers: cfg.MagnetTrackers, Suffix: suffix, Prefer: indexer.Prefer(cfg.GrabPrefer), Log: log, Sealer: sealer, Sweep: sweep,
			LocalDir: filepath.Join(cfg.DataDir, integrated.LocalDir), TookFile: integrated.TookFile(cfg.DataDir), LoginFile: integrated.LoginFile(cfg.DataDir),
		})
	}
	if cfg.IndexerMode == "embedded" {
		return embedded(""), nil
	}
	px, err := indexer.NewProwlarr(indexer.ProwlarrOptions{
		URL: cfg.ProwlarrURL, APIKey: cfg.ProwlarrAPIKey, Indexers: cfg.ProwlarrIndexers,
		RequestTimeout: cfg.IndexerTimeout, SearchTimeout: cfg.SearchTimeout, Prefer: indexer.Prefer(cfg.GrabPrefer), Sealer: sealer,
	})
	if err != nil {
		return nil, fmt.Errorf("create prowlarr client: %w", err)
	}
	if cfg.IndexerMode == "both" {
		return &indexer.Both{Prowlarr: px, Embedded: embedded(indexer.EmbeddedSuffix)}, nil
	}
	return px, nil
}

// LinkKeyFile is the key of the sealed links of the integrated indexers
// (indexer.Sealer, message 488) in the data folder.
func LinkKeyFile(dataDir string) string { return filepath.Join(dataDir, "link.key") }

// SealSavedLinks seals the magnets saved in clear (of Prowlarr too, message
// 516), and the links of the integrated indexers saved before message 488 (the link of a site can carry the key of the user in
// its path): serve does it at its start, once; a link already sealed stays.
// With INDEXERS=both the rows of the integrated indexers are the ones with
// indexer.EmbeddedSuffix; with embedded all but the links to Prowlarr. An
// error is a line of the log: the links in clear still download.
func SealSavedLinks(ctx context.Context, cfg config.Config, st *store.Store, log *slog.Logger) {
	sealer, err := indexer.LoadSealer(LinkKeyFile(cfg.DataDir))
	if err != nil {
		log.Warn("saved links not sealed", "err", err)
		return
	}
	prowlarr := strings.TrimRight(cfg.ProwlarrURL, "/") + "/"
	mine := func(ix, link string) bool {
		if strings.HasPrefix(link, "magnet:") {
			return true
		}
		if cfg.IndexerMode != "embedded" && cfg.IndexerMode != "both" {
			return false
		}
		if cfg.IndexerMode == "both" {
			return strings.HasSuffix(ix, indexer.EmbeddedSuffix)
		}
		return cfg.ProwlarrURL == "" || !strings.HasPrefix(link, prowlarr)
	}
	n, err := st.SealFoundLinks(ctx, mine, sealer.Seal)
	if err != nil {
		log.Warn("saved links not sealed", "err", err)
		return
	}
	if n > 0 {
		log.Info("saved links sealed", "rows", n)
	}
}

// NewIndexerAdmin is the service of the Indexer page: the catalog of the
// data folder and the table of the indexers, searched as INDEXER does. For serve.
func NewIndexerAdmin(cfg config.Config, st *store.Store, log *slog.Logger) *integrated.Admin {
	set := integrated.New(integrated.Options{
		Store: st, SolverURL: cfg.EnvSolverURL(), Timeout: cfg.IndexerTimeout, SearchTimeout: cfg.SearchTimeout,
		Trackers: cfg.MagnetTrackers, Prefer: indexer.Prefer(cfg.GrabPrefer), Log: log, Sweep: true,
		LocalDir: filepath.Join(cfg.DataDir, integrated.LocalDir), TookFile: integrated.TookFile(cfg.DataDir), LoginFile: integrated.LoginFile(cfg.DataDir),
	})
	return &integrated.Admin{Set: set, DataDir: cfg.DataDir, Fetch: catalog.FetchOptions{URL: cfg.IndexerCatalogURL, Timeout: cfg.IndexerCatalogTimeout}}
}

// NewService wires the flow to the real services, for a command: its
// downloader comes from NewDownloader. A nil log logs to stderr at
// LOG_LEVEL.
func NewService(cfg config.Config, st *store.Store, tc *tmdb.Client, log *slog.Logger) (*requests.Service, download.Downloader, error) {
	d, err := NewDownloader(cfg)
	if err != nil {
		return nil, nil, err
	}
	return newServiceWith(cfg, st, tc, d, log, false)
}

// NewServiceWith is NewService for the server, with its downloader.
func NewServiceWith(cfg config.Config, st *store.Store, tc *tmdb.Client, d download.Downloader, log *slog.Logger) (*requests.Service, download.Downloader, error) {
	return newServiceWith(cfg, st, tc, d, log, true)
}

func newServiceWith(cfg config.Config, st *store.Store, tc *tmdb.Client, d download.Downloader, log *slog.Logger, serve bool) (*requests.Service, download.Downloader, error) {
	if !CanSearch(cfg) {
		return nil, nil, ErrNoProwlarr
	}
	profile, err := scoring.Load(cfg.ScoringFile, cfg.MinScore)
	if err != nil {
		return nil, nil, err
	}
	profile.MinSeeders, profile.AllowSD = cfg.MinSeeders, cfg.AllowSD
	profile.AllowRemux, profile.MaxRemuxGB = cfg.AllowRemux, cfg.MaxRemuxGB
	if log == nil {
		log = NewLogger(os.Stderr, cfg.LogLevel)
	}
	px, err := newIndexer(cfg, st, log, serve)
	if err != nil {
		return nil, nil, err
	}
	svc, d, err := NewBareServiceWith(cfg, st, tc, d, log)
	if err != nil {
		return nil, nil, err
	}
	svc.Indexer, svc.Profile = px, profile
	return svc, d, nil
}

// NewBareService wires the flow to the downloader, the library and the
// database, without an indexer: enough for what needs no search, such as
// adopting a torrent. For a command: its downloader comes from
// NewDownloader. A nil log logs to stderr at LOG_LEVEL.
func NewBareService(cfg config.Config, st *store.Store, tc *tmdb.Client, log *slog.Logger) (*requests.Service, download.Downloader, error) {
	d, err := NewDownloader(cfg)
	if err != nil {
		return nil, nil, err
	}
	return NewBareServiceWith(cfg, st, tc, d, log)
}

// NewBareServiceWith is NewBareService with the downloader given (the
// server's).
func NewBareServiceWith(cfg config.Config, st *store.Store, tc *tmdb.Client, d download.Downloader, log *slog.Logger) (*requests.Service, download.Downloader, error) {
	if log == nil {
		log = NewLogger(os.Stderr, cfg.LogLevel)
	}
	lib, err := NewLibrary(cfg, log)
	if err != nil {
		return nil, nil, err
	}
	if lib == nil {
		log.Warn("MOVIES_DIR and TV_DIR not set: completed downloads will not be imported")
	}
	return &requests.Service{
		Store: st, TMDB: tc, Torrents: d, NoYear: cfg.AllowNoYear, Embedded: cfg.IndexerMode == "embedded",
		MaxResolution: func(ctx context.Context, tv bool) (int, error) {
			values, err := st.Settings(ctx)
			return cfg.MaxResolution(values, tv), err
		},
		ReleaseByHand: func(ctx context.Context) (bool, error) {
			values, err := st.Settings(ctx)
			return cfg.ReleaseByHand(values), err
		},
		MaxBitrate: func(ctx context.Context) (float64, bool, error) {
			values, err := st.Settings(ctx)
			b := cfg.BitrateWith(values)
			return b.Mbit, b.Set, err
		},
		StallAfter: cfg.StallAfter, CheckEvery: cfg.MonitorInterval, SeekRetry: cfg.SearchRetry, SendMaxAge: cfg.SendMaxAge, Library: lib, SavePath: d.SaveRoot(), Log: log,
		UpgradeMinFree: int64(cfg.AutoUpgradeMinFree) << 30, NoAutoUpgrade: !cfg.AutoUpgrade,
		Bands: bands(cfg),
		Pace:  &requests.Pacer{Store: st, Pause: cfg.SearchPause, Hold: cfg.SearchTimeout + time.Minute, Log: log},
	}, d, nil
}

// bands is the timing of the searches of each kind of request, for what waits
// for an indexer that did not answer.
func bands(cfg config.Config) func(kind string) schedule.Policy {
	ep, mv := scheduler.Policies(cfg)
	return func(kind string) schedule.Policy {
		if kind == string(tmdb.KindMovie) {
			return mv
		}
		return ep
	}
}

// NewLibrary returns the importer, or nil when no library folder is set.
func NewLibrary(cfg config.Config, log *slog.Logger) (*library.Importer, error) {
	if cfg.MoviesDir == "" && cfg.TVDir == "" {
		return nil, nil
	}
	n, err := library.ParseNaming(cfg.MovieFormat, cfg.EpisodeFormat)
	if err != nil {
		return nil, err
	}
	return &library.Importer{MoviesDir: cfg.MoviesDir, TVDir: cfg.TVDir, Naming: n, Log: log}, nil
}

// The service searches and replaces the library items of the rows of the
// kind library (D48). The assertion is here: in package requests it would be
// an import cycle (the scheduler imports requests).
var _ scheduler.Upgrader = (*requests.Service)(nil)

// NewScheduler wires the scheduler to the services; svc may be nil for a
// dry run. A nil log logs to stderr at LOG_LEVEL.
func NewScheduler(cfg config.Config, st *store.Store, tc *tmdb.Client, svc *requests.Service, log *slog.Logger) *scheduler.Scheduler {
	if log == nil {
		log = NewLogger(os.Stderr, cfg.LogLevel)
	}
	ep, mv := scheduler.Policies(cfg)
	sc := &scheduler.Scheduler{
		Store: st, TMDB: tc, Episode: ep, Movie: mv,
		MaxPerTick: cfg.SearchMaxPerTick, MetadataTTL: cfg.MetadataRefresh, RefreshStalled: cfg.RefreshStalledEach, Log: log,
		AutoUpgrade: cfg.AutoUpgrade, UpgradeEvery: time.Duration(cfg.AutoUpgradeInterval) * time.Hour,
	}
	if svc != nil {
		sc.Items = svc
		sc.Absolute = svc
		// A blocked download whose alternative is on its way is not searched.
		sc.Seeking = svc.Seeking
		// A send that failed after its grab, found by the monitor: the
		// next search after SEARCH_RETRY_MINUTES.
		svc.SendFailed = sc.SendFailed
		// A pack found and not fetched: tried again shortly, the
		// episodes waiting.
		svc.PackNotFetched = sc.PackNotFetched
	}
	return sc
}

// NewDeleter wires the deletion of a request, for a command: its downloader
// comes from NewDownloader. Torrents are left out for a database-only
// deletion, which needs no downloader.
func NewDeleter(cfg config.Config, st *store.Store, mode requests.DeleteMode, log *slog.Logger) (*requests.Deleter, error) {
	var dl download.Downloader
	if mode != requests.DBOnly {
		var err error
		if dl, err = NewDownloader(cfg); err != nil {
			return nil, err
		}
	}
	return NewDeleterWith(cfg, st, mode, dl, log), nil
}

// NewDeleterWith is NewDeleter with the downloader given (the server's);
// it is left out for a database-only deletion, which touches no torrent and
// no download, so it needs no SavePath either.
func NewDeleterWith(cfg config.Config, st *store.Store, mode requests.DeleteMode, dl download.Downloader, log *slog.Logger) *requests.Deleter {
	if log == nil {
		log = NewLogger(os.Stderr, cfg.LogLevel)
	}
	d := &requests.Deleter{Store: st, MoviesDir: cfg.MoviesDir, TVDir: cfg.TVDir, Log: log}
	if mode != requests.DBOnly && dl != nil {
		d.Torrents, d.SavePath = dl, dl.SaveRoot()
	}
	return d
}

// CreateRequest creates (or updates) the request for a movie or a show. For
// a show, seasons lists the ones wanted (it may be empty with follow: the
// request waits for the seasons to come); follow takes on the seasons that
// TMDB lists from now on.
func CreateRequest(ctx context.Context, svc *requests.Service, kind tmdb.Kind, tmdbID int, seasons []int, follow bool, opts ...requests.CreateOption) (store.Request, bool, error) {
	if follow {
		opts = append(opts, requests.Follow())
	}
	return svc.Create(ctx, kind, tmdbID, seasons, opts...)
}

// Search runs the search of a request by hand, as `request search` does:
// the category is made sure to exist, the request is processed and, when a
// search was really made, the automatic searches start over for it. A search
// that could not be done (TMDB or Prowlarr down, every indexer failed)
// changes nothing about the request.
func Search(ctx context.Context, cfg config.Config, st *store.Store, tc *tmdb.Client, svc *requests.Service, d download.Downloader, id int64, dry bool, log *slog.Logger) (requests.Result, error) {
	if p, ok := d.(download.Preparer); ok && !dry {
		// Make sure the category exists before the first torrent goes in.
		if err := p.Prepare(ctx); err != nil {
			return requests.Result{}, fmt.Errorf("prepare qbittorrent category: %w", err)
		}
	}
	res, err := svc.Process(ctx, id, dry)
	if !dry && res.Searched {
		if rerr := NewScheduler(cfg, st, tc, nil, log).Restart(ctx, id); rerr != nil && err == nil {
			err = fmt.Errorf("restart the automatic searches: %w", rerr)
		}
	}
	return res, err
}

// Searcher runs the search of a request by hand with the services of the
// server, which are shared with the monitor and the scheduler (so that their
// searches take turns).
type Searcher struct {
	Config     config.Config
	Store      *store.Store
	TMDB       *tmdb.Client
	Service    *requests.Service
	Downloader download.Downloader
	Log        *slog.Logger
	// Scheduler is the one of the server (nil with SCHEDULER=false): a
	// request just made is searched through it, at its pace.
	Scheduler *scheduler.Scheduler
}

// Kickoff searches what is due now for a request that was just made, without
// waiting for the next round and at the pace of the scheduler: its budget
// (SEARCH_MAX_PER_TICK searches, SEARCH_PAUSE between them) and nothing of the
// other requests. What is not searched now follows in the rounds. summary says
// in Italian what it did, also with requests.ErrSearchStopped (a delete of the
// request stopped a search): the delete may then not happen. Stopped, the
// error is a *requests.StoppedError with the releases sent before (R21e).
func (s *Searcher) Kickoff(ctx context.Context, id int64) (summary string, err error) {
	if s.Scheduler == nil {
		return "", ErrNoScheduler
	}
	rep, err := s.Scheduler.TickRequest(ctx, id)
	if err != nil {
		return "", err
	}
	end := view.RoundWhole
	switch rep.Stopped {
	case "", scheduler.StoppedDeleted: // the stop of a delete is told by ErrSearchStopped, below
	case scheduler.StoppedFailed:
		end = view.RoundFailed
	default:
		end = view.RoundCut
	}
	summary = view.KickoffSummary(rep.Searches, rep.Left(id), end)
	stopped, sent := false, 0
	for _, e := range rep.Entries {
		switch e.Action {
		case scheduler.ActionStopped:
			stopped = true
		case scheduler.ActionSent:
			sent++
		}
	}
	for _, b := range rep.Blocked {
		if b.Action == scheduler.ActionStopped {
			stopped = true
		}
	}
	if stopped {
		return summary, &requests.StoppedError{Sent: sent}
	}
	return summary, nil
}

// ErrNoScheduler is returned by Kickoff when the automatic searches are off.
var ErrNoScheduler = errors.New("le ricerche automatiche sono spente")

// Research searches again for one entry of a request (D51, «Rifai la ricerca»):
// the list of an entry with a release taken, the best release sent for one
// never sent, unless listOnly (requests.Service.Research). Unlike Search it does not start
// the automatic searches over: the schedule is not touched.
func (s *Searcher) Research(ctx context.Context, id int64, season, episode int, listOnly bool) (requests.ResearchResult, error) {
	if p, ok := s.Downloader.(download.Preparer); ok {
		// Make sure the category exists before a torrent can go in.
		if err := p.Prepare(ctx); err != nil {
			return requests.ResearchResult{}, fmt.Errorf("prepare qbittorrent category: %w", err)
		}
	}
	return s.Service.Research(ctx, id, season, episode, listOnly)
}

// Search runs the search of the request, as `request search` does.
func (s *Searcher) Search(ctx context.Context, id int64) (requests.Result, error) {
	return Search(ctx, s.Config, s.Store, s.TMDB, s.Service, s.Downloader, id, false, s.Log)
}
