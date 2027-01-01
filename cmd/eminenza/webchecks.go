package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"time"

	"github.com/manuwazhere/eminenza/internal/app"
	"github.com/manuwazhere/eminenza/internal/catalog"
	"github.com/manuwazhere/eminenza/internal/config"
	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/embedded"
	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/integrated"
	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/scheduler"
	"github.com/manuwazhere/eminenza/internal/solver"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/svcerr"
	"github.com/manuwazhere/eminenza/internal/tmdb"
	"github.com/manuwazhere/eminenza/internal/view"
)

// asService marks an error as one of a service, so that the page says
// "X non risponde" and never shows the address in it.
func asService(name string, err error) error {
	if err == nil {
		return nil
	}
	if _, ok := svcerr.Message(err); ok {
		return err
	}
	return svcerr.New(name, svcerr.Unreachable, err)
}

// engineDownError is the error of the engine's check: the two ways the
// engine is down have each a text of their own (never its address nor the
// raw error, which stay in the log through Err); any other error is the
// service's usual one.
func engineDownError(err error) error {
	if msg, ok := app.EngineDownMessage(err); ok {
		return svcerr.WithText("Motore torrent", svcerr.Unreachable, msg, err)
	}
	return asService("Motore torrent", err)
}

// diskGoneText is the one notice of the engine whose disk of the downloads
// was not there at the start.
const diskGoneText = "il disco dei download non c'è, o ha perso i file di tutti i torrent completi: i torrent sono fermi e niente si scarica. Ricollega il disco e riavvia il servizio; se i file li hai tolti tu, togli quei torrent dalla pagina Download"

// notUsed is a check of what these settings do not use.
const notUsed = "non usato"

// webChecks are the connections the Status page tries when it is opened, in
// the order it shows them; those the settings do not use are there too, off.
// svc may be nil (no Prowlarr, or the profile could not be read), st too (no
// table of the indexers then).
func webChecks(cfg config.Config, tc *tmdb.Client, dl download.Downloader, svc *requests.Service, st *store.Store) []view.Check {
	return webChecksWith(cfg, tc, dl, svc, st, app.ReadDownloaderStatus)
}

// webChecksWith is webChecks with the reading of the downloader given.
func webChecksWith(cfg config.Config, tc *tmdb.Client, dl download.Downloader, svc *requests.Service, st *store.Store,
	read func(context.Context, download.Downloader) (app.DownloaderStatus, error)) []view.Check {
	qbit := view.Check{Name: "qBittorrent", Configured: cfg.QBTURL != "", Run: func(ctx context.Context) ([]string, error) {
		st, err := read(ctx, dl)
		if err != nil {
			return nil, asService("qBittorrent", err)
		}
		return []string{"versione " + st.Version, fmt.Sprintf("%d torrent", st.Torrents), "categoria «" + st.Category + "»"}, nil
	}}
	engine := view.Check{Name: view.EngineCheck, Off: notUsed}
	if cfg.Downloader == config.DownloaderEmbedded {
		qbit = view.Check{Name: "qBittorrent", Off: notUsed}
		engine = view.Check{Name: view.EngineCheck, Configured: true, Run: func(ctx context.Context) ([]string, error) {
			st, err := read(ctx, dl)
			if err != nil {
				return nil, engineDownError(err)
			}
			if st.DiskGone {
				return nil, svcerr.WithText("Motore torrent", svcerr.Unreachable, diskGoneText, download.ErrDiskGone)
			}
			if st.FlushFailures > 0 {
				return nil, svcerr.WithText("Motore torrent", svcerr.Unreachable, flushText(st.FlushFailures), fmt.Errorf("writes to the disk failed: %w", view.ErrAnswers))
			}
			return engineFacts(st), nil
		}}
	}
	prowlarr := view.Check{Name: "Prowlarr", Configured: app.HasProwlarr(cfg), Run: func(ctx context.Context) ([]string, error) {
		px, ok := indexerLister(svc)
		if !ok {
			return nil, svcerr.WithText("Prowlarr", svcerr.Unreachable, view.SearchDownText, errors.New(view.SearchDownText))
		}
		list, err := px.Indexers(ctx)
		if err != nil {
			return nil, asService("Prowlarr", err)
		}
		var names []string
		for _, ix := range list {
			names = append(names, ix.Name)
		}
		facts := []string{fmt.Sprintf("%d indexer per le ricerche", len(list))}
		if len(names) > 0 {
			facts = append(facts, strings.Join(names, ", "))
		}
		return facts, nil
	}}
	if cfg.IndexerMode == "embedded" {
		// Prowlarr is not asked at all with INDEXERS=embedded.
		prowlarr = view.Check{Name: "Prowlarr", Off: notUsed}
	}
	checks := []view.Check{
		{Name: "TMDB", Configured: cfg.TMDBReadToken != "", Run: func(ctx context.Context) ([]string, error) {
			if err := tc.Check(ctx); err != nil {
				return nil, asService("TMDB", err)
			}
			return []string{"token valido"}, nil
		}},
		engine,
		{Name: "Solver", Configured: st != nil || cfg.FlareSolverrURL != "", Off: notUsed, Run: func(ctx context.Context) ([]string, error) {
			// The one in force now: a setting that needs no restart.
			var values map[string]string
			if st != nil {
				var err error
				if values, err = st.Settings(ctx); err != nil {
					return nil, fmt.Errorf("read the settings: %w", err)
				}
			}
			addr := cfg.SolverURL(values)
			if addr == "" {
				return nil, view.ErrCheckOff
			}
			// GET / of the API: who it is (FlareSolverr, Byparr) and the version, when it says them.
			name, version, err := (&solver.FlareSolverr{URL: addr}).About(ctx)
			if err != nil {
				return nil, asService("Solver", err)
			}
			if name == "" && version != "" {
				name = "versione"
			}
			if who := strings.TrimSpace(name + " " + version); who != "" {
				return []string{who}, nil
			}
			return nil, nil
		}},
	}
	if cfg.IndexerMode == "embedded" || cfg.IndexerMode == "both" {
		checks = append(checks, view.Check{Name: view.IndexersCheck, Configured: st != nil, Run: func(ctx context.Context) ([]string, error) {
			list, err := st.Indexers(ctx)
			if err != nil {
				return nil, fmt.Errorf("read the indexers: %w", err)
			}
			return indexerFacts(list), nil
		}}, view.Check{Name: view.CatalogCheck, Configured: st != nil, Run: func(ctx context.Context) ([]string, error) {
			return catalogFacts(ctx, &integrated.Admin{Set: integrated.New(integrated.Options{Store: st}), DataDir: cfg.DataDir})
		}})
	} else {
		checks = append(checks, view.Check{Name: view.IndexersCheck, Off: notUsed})
	}
	return append(checks, prowlarr, qbit)
}

// downloadsSpace reads the disk of the downloads for the Status page: the
// folder of the engine; with qBittorrent the one it says it saves in, and only
// when there is a library, since then the app takes the files from it. nil:
// nothing to read.
func downloadsSpace(cfg config.Config) func() (view.DiskSpace, error) {
	dir := cfg.DownloadDir
	if cfg.Downloader != config.DownloaderEmbedded {
		dir = cfg.QBTSavePath
		if cfg.MoviesDir == "" && cfg.TVDir == "" {
			dir = ""
		}
	}
	if dir == "" {
		return nil
	}
	return func() (view.DiskSpace, error) {
		free, used, err := download.DiskSpace(dir)
		return view.DiskSpace{Free: free, Used: used}, err
	}
}

// memoryInUse reads the memory for the Status page, with either downloader.
func memoryInUse() (view.MemoryUse, bool) {
	used, limit, ok := embedded.MemoryInUse()
	return view.MemoryUse{Used: used, Limit: limit}, ok
}

// catalogFacts is what Stato says of the catalog of the definitions: the
// updates waiting for a confirmation and its last check, or that the last check
// failed (message 463, decision 4): why goes in the log only.
func catalogFacts(ctx context.Context, a *integrated.Admin) ([]string, error) {
	if !catalog.Exists(a.DataDir) {
		return []string{"nessun catalogo scaricato (pagina Indexers)"}, nil
	}
	st, err := a.State()
	if err != nil {
		return nil, err
	}
	us, err := a.Updates(ctx)
	if err != nil {
		return nil, err
	}
	waiting := 0
	for _, u := range us {
		if u.Waiting() {
			waiting++
		}
	}
	facts, failed := view.CatalogFacts(st, waiting, time.Now())
	if failed {
		return nil, svcerr.WithText(view.CatalogCheck, svcerr.Unreachable, view.CatalogFailedText(st), errors.New(st.Error))
	}
	return facts, nil
}

// indexerFacts is what Stato says of the indexers of the table: how many are
// enabled, and how many of those had their last search in error.
func indexerFacts(list []store.Indexer) []string {
	if len(list) == 0 {
		return []string{"nessun indexer aggiunto (pagina Indexers)"}
	}
	var on, failed int
	for _, ix := range list {
		if !ix.Enabled {
			continue
		}
		on++
		if !ix.LastAt.IsZero() && !ix.LastOK {
			failed++
		}
	}
	facts := []string{fmt.Sprintf("%d %s su %d", on, view.Plural(on, "attivo", "attivi"), len(list))}
	if failed > 0 {
		facts = append(facts, fmt.Sprintf("%d in errore all'ultima ricerca", failed))
	}
	return facts
}

type indexersLister interface {
	Indexers(ctx context.Context) ([]indexer.IndexerInfo, error)
}

func indexerLister(svc *requests.Service) (indexersLister, bool) {
	if svc == nil || svc.Indexer == nil {
		return nil, false
	}
	ix := svc.Indexer
	if b, ok := ix.(*indexer.Both); ok {
		// INDEXERS=both: the line is of the Prowlarr inside.
		ix = b.Prowlarr
	}
	l, ok := ix.(indexersLister)
	return l, ok
}

// upcomingSearches is a round of the scheduler that searches and saves
// nothing, for the Status page. It has its own scheduler, so it never waits
// for a real round, and a quiet log, since it runs each time the page opens.
func upcomingSearches(cfg config.Config, st *store.Store, tc *tmdb.Client) func(ctx context.Context) (scheduler.Report, error) {
	quiet := slog.New(slog.NewTextHandler(io.Discard, nil))
	return func(ctx context.Context) (scheduler.Report, error) {
		return app.NewScheduler(cfg, st, tc, nil, quiet).Tick(ctx, true)
	}
}

// roundTook is how a round says how long it took.
func roundTook(start time.Time) time.Duration { return time.Since(start).Round(time.Millisecond) }

// brakeChecks is what the Status page says of the brake on, by its reason
// (embedded.BrakeReason); the disk for one not known.
var brakeChecks = map[string]string{
	"disk":   "download frenati: il disco non tiene il passo della rete",
	"memory": "download frenati: la memoria è vicina al tetto",
	"checks": "download frenati: i controlli dei pezzi sono indietro",
}

// flushText is the notice of an engine that answers while its disk does not take
// the data, n times in a row.
func flushText(n int64) string {
	return fmt.Sprintf("non riesce a scrivere i file sul disco, %d %s di fila (disco pieno o guasto? vedi il log)", n, view.Plural(int(n), "volta", "volte"))
}

// engineFacts is what Stato says of the embedded engine: what it is, its
// torrents and its brake (view.ConnectionTiles puts the port in the middle).
func engineFacts(st app.DownloaderStatus) []string {
	facts := []string{"motore integrato", fmt.Sprintf("%d torrent", st.Torrents)}
	if st.Braked {
		b, ok := brakeChecks[st.BrakeReason]
		if !ok {
			b = brakeChecks["disk"]
		}
		facts = append(facts, b)
	}
	if st.BrakeTightens > 0 {
		facts = append(facts, fmt.Sprintf("freno scattato %d %s dall'avvio", st.BrakeTightens, view.Plural(int(st.BrakeTightens), "volta", "volte")))
	}
	return facts
}
