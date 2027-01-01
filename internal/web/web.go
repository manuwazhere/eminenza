// Package web is the web interface: pages rendered on the server with
// html/template, fragments swapped by htmx. It decides nothing: it asks the
// same services as the command line and shows what they say.
//
// There is no login: the interface is for the local network and must not be
// exposed on the internet. The pages use only relative links, so that the
// server can sit behind a reverse proxy, also under a path prefix.
package web

import (
	"context"
	"crypto/rand"
	"embed"
	"errors"
	"fmt"
	"html/template"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/manuwazhere/eminenza/internal/config"
	"github.com/manuwazhere/eminenza/internal/firstrun"
	playerweb "github.com/manuwazhere/eminenza/internal/player/web"
	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/scheduler"
	"github.com/manuwazhere/eminenza/internal/scoring"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/tmdb"
	"github.com/manuwazhere/eminenza/internal/view"
)

//go:embed static templates
var assets embed.FS

// TMDB is what the interface asks of TMDB. *tmdb.Cache is the real one.
type TMDB interface {
	requests.Metadata
	requests.TitleSearcher
	SearchPage(ctx context.Context, kind tmdb.Kind, query string, opts tmdb.SearchOptions) (tmdb.SearchPage, error)
	Credits(ctx context.Context, kind tmdb.Kind, id int) (tmdb.Credits, error)
	TrendingPage(ctx context.Context, page int) (tmdb.Page, error)
	TrendingKindPage(ctx context.Context, kind tmdb.Kind, page int) (tmdb.Page, error)
	PopularPage(ctx context.Context, kind tmdb.Kind, page int) (tmdb.Page, error)
	UpcomingPage(ctx context.Context, page int) (tmdb.Page, error)
	RecommendationsPage(ctx context.Context, kind tmdb.Kind, id, page int) (tmdb.Page, error)
	Collection(ctx context.Context, id int) (tmdb.Collection, error)
	DiscoverPage(ctx context.Context, kind tmdb.Kind, opts tmdb.DiscoverOptions) (tmdb.Page, error)
	Genres(ctx context.Context, kind tmdb.Kind) ([]tmdb.Genre, error)
	WatchProviders(ctx context.Context, kind tmdb.Kind, id int) (tmdb.Availability, error)
	Person(ctx context.Context, id int) (tmdb.Person, error)
	PersonCredits(ctx context.Context, id int) (tmdb.Filmography, error)
	Videos(ctx context.Context, kind tmdb.Kind, id int) ([]tmdb.Video, error)
	Backdrops(ctx context.Context, kind tmdb.Kind, id int) ([]tmdb.Image, error)
	Language() string
}

// Searcher runs the search of a request by hand, as `request search` does.
type Searcher interface {
	Search(ctx context.Context, id int64) (requests.Result, error)
	// Kickoff searches what is due now for a request just made, at the pace
	// of the scheduler; it fails when the automatic searches are off.
	Kickoff(ctx context.Context, id int64) (summary string, err error)
	// Research searches again for one entry of the request, the open tab of
	// «Release trovate» (D51): the list only for an entry with a release
	// taken, the best release sent for one never sent. It does not touch the
	// schedule of the automatic searches.
	Research(ctx context.Context, id int64, season, episode int, listOnly bool) (requests.ResearchResult, error)
}

// Refiller plans and starts «Riscarica quello che manca»
// (requests/refill.go). Both look at the disk and the plan at every file.
type Refiller interface {
	PlanRefill(ctx context.Context) (requests.RefillPlan, error)
	StartRefill(ctx context.Context, token string, sure bool) (requests.RefillPlan, error)
}

// Options are the services and settings of the interface.
type Options struct {
	Config   config.Config
	Store    *store.Store
	TMDB     TMDB
	Torrents view.Lister // qBittorrent, for the live state of the downloads; nil = saved data only
	Searcher Searcher    // nil: Prowlarr is not configured, the actions that search are off
	// Adopter links torrents and sends the releases chosen by hand; nil when
	// qBittorrent is not set up.
	Adopter Adopter
	// Canceller cancels the choice of a release that replaces another one
	// (D55, «Annulla scelta» in the list of the releases); nil uses the
	// Adopter when it can (*requests.Service does both).
	Canceller Canceller
	// Failed are the ways out of a failed import (message 389, G1-4); nil
	// uses the Adopter when it can (*requests.Service does both).
	Failed FailedResolver
	// Checks are the connections the Status page tries; Rounds is where the
	// loop of the monitor and the scheduler notes its last rounds; Upcoming
	// is a dry round of the scheduler, which lists the next searches (nil:
	// the scheduler is off).
	Checks   []view.Check
	Rounds   *view.Rounds
	Upcoming func(ctx context.Context) (scheduler.Report, error)
	// NewDeleter builds the deletion of a request for a mode. Nil uses no
	// qBittorrent and no library: tests give their own.
	NewDeleter func(mode requests.DeleteMode) (*requests.Deleter, error)
	Log        *slog.Logger
	Now        func() time.Time
	// LiveTTL is how long a reading of the downloader is shared among the
	// pages: by default 4 s with qBittorrent (asked over the network), half
	// a second with the embedded engine (read in the process), so that the
	// panel refreshed every second shows new numbers each time.
	LiveTTL time.Duration
	// DevDir, for development, is the folder internal/web: templates and static
	// files are read from it at every request instead of from the binary, to
	// see a change without building again. Empty in production.
	DevDir string
	// Hostname is the name of the machine, at which the server answers as
	// at its IPs and localhost; os.Hostname when empty. For tests.
	Hostname string
	// Downloads is the torrent client of the Download section (the
	// embedded engine); nil with qBittorrent, whose page points to its
	// WebUI.
	Downloads DownloadClient
	// Settings keeps the settings of the Settings page; Getenv tells a
	// value of the environment from a default (os.Getenv).
	Settings SettingsBackend
	Getenv   func(string) string
	// Interfaces lists the network interfaces with an IPv4 address, the
	// choices of TORRENT_BIND (app.Interfaces); nil: none listed.
	Interfaces func() []view.NetInterface
	// TorrentBrowser is the free search of the page «Cerca torrent» (D49);
	// nil (Prowlarr is not configured): no page, no menu entry.
	TorrentBrowser TorrentBrowser
	// Indexers are the embedded indexers of the Indexer page (M7); nil: no
	// page, no menu entry.
	Indexers IndexerAdmin
	// Origins says which indexer a torrent added by hand comes from
	// (app.Origins, message 485); nil: no «Origine» on its row.
	Origins Origins
	// Boot is the start of the process and the stop before it (app.Restart);
	// nil: the Status page has no «Accesa da» and «Ultimo riavvio».
	Boot func() view.Boot
	// DiskSpace reads the disk of the downloads for the Status page; nil: no
	// «Spazio libero». It may never come back, with a disk that does not
	// answer: the page waits for it only a little.
	DiskSpace func() (view.DiskSpace, error)
	// Memory reads the memory in use for the Status page, each time it is
	// opened; ok is false when it cannot be known. nil: no box.
	Memory func() (use view.MemoryUse, ok bool)
	// Restart starts the program again (cmd/eminenza); nil: no button for it.
	Restart Restarter
	// FirstRun tries and saves the key of TMDB and the folders
	// (*firstrun.Service); nil: no address for it.
	FirstRun FirstRun
	// Backup makes the copies of the data (*backup.Service); nil: no page for
	// them. Restored: this start found data that come from a copy, and runs
	// nothing by itself until the person says so there.
	Backup   Backups
	Restored bool
	// Refill brings back the files missing from the library
	// (*requests.Service); nil: there is no page for it.
	Refill Refiller
	// Restore starts again from a copy (*backup.Restore), only in the page of
	// the first start; nil: it does not offer it.
	Restore Restorer
	// Kept are the folders saved that leave files behind, as the start found
	// them: the Settings page says it next to each.
	Kept []firstrun.Kept
	// Working is how many searches and imports go on now
	// (requests.Service.Working); nil: only the searches of the interface.
	Working func() (searches, imports int)
	// Player is the player in the browser (app.Player, message 634), which
	// answers under player/; nil: no addresses, no section in Stato.
	Player Player
}

// Player answers under player/, behind the guard of the interface, and says
// how it is.
type Player interface {
	http.Handler
	Status() view.PlayerStatus
	// Files are the videos of a request it can open; none when it does not
	// work, and then the pages have no button.
	Files(ctx context.Context, req store.Request) ([]view.WatchFile, error)
}

// Origins are the indexers a torrent added by hand comes from, by the
// hosts of its trackers, comment and source (app.Origins).
type Origins interface {
	GrabOrigins(ctx context.Context, g store.Grab) ([]string, error)
}

// Server is the web interface.
type Server struct {
	profile    *scoring.Profile // of SCORING_FILE, as the server started; nil when it cannot be read
	opt        Options
	log        *slog.Logger
	live       *view.LiveCache
	jobs       *jobs
	plans      plans
	cancels    plans // the plans of «Annulla scelta» (D55), apart from those of a link
	orph       orphanCache
	orphN      orphanCount
	pages      map[string]*template.Template // nil in development: parsed at every request
	files      fs.FS                         // templates/ and static/: the binary's, or the disk's in development
	choiceWait time.Duration                 // how long a change of the choice waits (choiceWait)
	hosts      hosts                         // where the app answers
	static     fs.FS                         // static/ of files
	demo       bool                          // the prototype of cmd/uidemo: fake data, two sections only
	first      bool                          // the page of the first start: no other page to go to
	dlSnap     dlSnapshot                    // the shared reading of the torrents of the Download section
	dlStats    snapshot[*view.EngineStats]   // the shared reading of its totals and signals
	disk       snapshot[view.DiskSpace]      // the shared reading of the disk of the downloads (page Status)

	waits     atomic.Pointer[waitsRead] // the files missing after a restore, as last looked for
	waitsBusy atomic.Bool

	lastTheme atomic.Pointer[string] // the last theme read from the settings (theme)

	specials specialsReads // the readings of season 0 started by the page of a show

	bootID     string     // of this start of the program, another at each (restart.go)
	restarting restarting // the restart asked from the Settings page

	looking  chan struct{} // the one look at the files of the library at a time (refill.go)
	lookWait time.Duration

	ixJobs ixJobs // the downloads of the catalog and the test searches of the Indexer page

	browse      browseJobs     // the free searches of «Cerca torrent», in memory
	browseBurst requests.Burst // the searches by hand of that page: 5 s apart, see Burst

	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup
}

// New builds the interface.
func New(opt Options) (*Server, error) {
	if opt.Store == nil || opt.TMDB == nil {
		return nil, errors.New("web: the store and TMDB are required")
	}
	return newServer(opt)
}

// newServer builds the interface from options already checked.
func newServer(opt Options) (*Server, error) {
	s := &Server{opt: opt, log: opt.Log, choiceWait: choiceWait, looking: make(chan struct{}, 1), lookWait: lookWait}
	if s.log == nil {
		s.log = slog.Default()
	}
	if s.opt.Now == nil {
		s.opt.Now = time.Now
	}
	// The profile the searches use, read once as they do: its limits are the
	// default of MAX_BITRATE. Without it the page has no table.
	profile, err := scoring.Load(opt.Config.ScoringFile, opt.Config.MinScore)
	if err != nil {
		s.log.Warn("settings: the scoring profile", "err", err)
	}
	s.profile = profile
	ttl := opt.LiveTTL
	if ttl == 0 {
		ttl = 4 * time.Second
		if opt.Config.Downloader == config.DownloaderEmbedded {
			ttl = 500 * time.Millisecond
		}
	}
	if opt.Torrents != nil {
		s.live = &view.LiveCache{Source: opt.Torrents, TTL: ttl, Now: s.opt.Now}
	}
	s.ctx, s.cancel = context.WithCancel(context.Background())
	s.bootID = rand.Text()
	s.jobs = newJobs(s.opt.Now)
	s.plans.now = s.opt.Now
	s.cancels.now = s.opt.Now
	machine := opt.Hostname
	if machine == "" {
		machine, _ = os.Hostname() // unknown: only the IPs, localhost and ALLOWED_HOSTS
	}
	s.hosts = newHosts(opt.Config.AllowedHosts, machine)
	s.files = assets
	if opt.DevDir != "" {
		s.files = os.DirFS(opt.DevDir)
		s.log.Warn("web interface in development mode: templates and static files are read from disk", "dir", opt.DevDir)
	}
	static, err := fs.Sub(s.files, "static")
	if err != nil {
		return nil, fmt.Errorf("web: static files: %w", err)
	}
	s.static = static
	// Parsed once, so that a broken template stops the start; in development
	// they are parsed again for each page, and this one only checks them.
	pages, err := loadTemplates(s.files, s.look, s.opt.Settings != nil, s.opt.TorrentBrowser != nil, s.opt.Indexers != nil, s.opt.Player != nil)
	if err != nil {
		return nil, err
	}
	if opt.DevDir == "" {
		s.pages = pages
	}
	return s, nil
}

// Close cancels the searches running in the background and waits for them.
func (s *Server) Close() {
	s.cancel()
	s.wg.Wait()
}

// Guard refuses the requests whose Host is not one of the app's names (see
// hosts), for a handler that is not one of the interface's: Handler already
// has it.
func (s *Server) Guard(h http.Handler) http.Handler { return s.hosts.guard(h) }

// staticRoutes are the files of the pages and the icons.
func (s *Server) staticRoutes(mux *http.ServeMux) {
	static := s.static
	if s.opt.DevDir != "" {
		mux.Handle("GET /static/", http.StripPrefix("/static/", noStore(http.FileServerFS(static))))
	} else {
		mux.Handle("GET /static/", http.StripPrefix("/static/", cacheFor(5*time.Minute, http.FileServerFS(static))))
	}
	if s.opt.Player != nil {
		mux.Handle("GET /static/player/", http.StripPrefix("/static/player/", cacheFor(5*time.Minute, http.FileServerFS(playerweb.Static()))))
	}
	for _, p := range []string{"/icona.svg", "/favicon-32.png", "/favicon.ico", "/apple-touch-icon.png", "/apple-touch-icon-precomposed.png",
		"/icona-192.png", "/icona-512.png", "/icona-512-maskable.png", "/manifest.webmanifest"} {
		mux.HandleFunc("GET "+p, s.icons)
	}
}

// Handler returns the handler of every page.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	s.staticRoutes(mux)
	s.downloadRoutes(mux)
	s.indexerRoutes(mux)
	mux.HandleFunc("GET /{$}", s.home)
	mux.HandleFunc("GET /home/mie", s.homeMine)
	mux.HandleFunc("GET /home/continua", s.homeContinue)
	mux.HandleFunc("GET /home/continua/adesso", s.homeContinueNow)
	mux.HandleFunc("POST /home/continua/togli", s.homeContinueHide)
	mux.HandleFunc("GET /home/hero", s.homeHero)
	mux.HandleFunc("GET /home/righe", s.homeMoreRows)
	mux.HandleFunc("GET /home/riga/{key}", s.homeRow)
	mux.HandleFunc("GET /esplora/{$}", s.exploreHome)
	mux.HandleFunc("GET /esplora", s.exploreHome)
	mux.HandleFunc("GET /esplora/{key}", s.explore)
	mux.HandleFunc("GET /lista", s.watchList)
	if s.browseOn() {
		mux.HandleFunc("GET /cerca-torrent", s.browsePageHandler)
		mux.HandleFunc("GET /cerca-torrent/risultati", s.browseFragment)
		mux.HandleFunc("GET /cerca-torrent/copie", s.browseCopiesFragment)
		mux.HandleFunc("POST /cerca-torrent/scarica", s.browseDownload)
		mux.HandleFunc("POST /cerca-torrent/usa", s.browseUse)
		mux.HandleFunc("POST /cerca-torrent/pulisci", s.browseClear)
		mux.HandleFunc("POST /cerca-torrent/chiudi", s.browseClose)
	}
	mux.HandleFunc("POST /titolo/{kind}/{id}/lista/aggiungi", s.listChange(true))
	mux.HandleFunc("POST /titolo/{kind}/{id}/lista/togli", s.listChange(false))
	mux.HandleFunc("GET /persone/{id}", s.person)
	mux.HandleFunc("GET /cerca", s.search)
	mux.HandleFunc("GET /titolo/{kind}/{id}", s.title)
	mux.HandleFunc("POST /titolo/{kind}/{id}/richiedi", s.requestTitle)
	mux.HandleFunc("POST /titolo/{kind}/{id}/qualita", s.titleQuality)
	mux.HandleFunc("POST /titolo/{kind}/{id}/scelta", s.titleChoice)
	mux.HandleFunc("POST /titolo/tv/{id}/segui", s.followTitle)
	mux.HandleFunc("GET /titolo/tv/{id}/riepilogo", s.seasonSummary)
	mux.HandleFunc("GET /titolo/tv/{id}/speciali", s.titleSpecials)
	mux.HandleFunc("GET /titolo/tv/{id}/stagione/{n}/episodi", s.titleSeason)
	mux.HandleFunc("GET /titolo/tv/{id}/esplora", s.titleExplore)
	mux.HandleFunc("GET /titolo/{kind}/{id}/riga/{key}", s.relatedRow)
	mux.HandleFunc("GET /richieste", s.requestList)
	mux.HandleFunc("GET /richieste/griglia", s.requestGrid)
	mux.HandleFunc("GET /richieste/{id}", s.requestRedirect)
	mux.HandleFunc("GET /richieste/{id}/stato", s.requestStatus)
	mux.HandleFunc("GET /richieste/{id}/stagione/{n}/episodi", s.seasonEpisodes)
	mux.HandleFunc("GET /richieste/{id}/guarda", s.requestWatch)
	mux.HandleFunc("POST /richieste/{id}/cerca", s.requestSearchNow)
	mux.HandleFunc("POST /richieste/{id}/segui", s.requestFollow(true))
	mux.HandleFunc("POST /richieste/{id}/non-seguire", s.requestFollow(false))
	mux.HandleFunc("GET /richieste/{id}/release", s.releases)
	mux.HandleFunc("GET /richieste/{id}/release/schede", s.releaseTabsFragment)
	mux.HandleFunc("POST /richieste/{id}/release/scegli", s.chooseRelease)
	mux.HandleFunc("POST /richieste/{id}/release/rifai", s.researchRelease)
	mux.HandleFunc("POST /richieste/{id}/release/annulla", s.cancelChoice)
	mux.HandleFunc("POST /richieste/{id}/release/annulla/conferma", s.cancelConfirm)
	mux.HandleFunc("POST /richieste/{id}/import/risolvi", s.failedChoices)
	mux.HandleFunc("GET /richieste/{id}/import/risolvi", s.failedChoices)
	mux.HandleFunc("POST /richieste/{id}/release/serie", s.seriesPlan)
	mux.HandleFunc("POST /richieste/{id}/release/serie/conferma", s.seriesConfirm)
	mux.HandleFunc("POST /richieste/{id}/import/piano", s.failedPlan)
	mux.HandleFunc("POST /richieste/{id}/import/conferma", s.failedConfirm)
	mux.HandleFunc("GET /richieste/{id}/torrent", s.requestTorrentForm)
	mux.HandleFunc("POST /richieste/{id}/torrent", s.requestTorrent)
	mux.HandleFunc("POST /richieste/{id}/collega/sostituisci", s.linkReplace)
	mux.HandleFunc("POST /richieste/{id}/collega/subito", s.linkNow)
	mux.HandleFunc("POST /richieste/{id}/collega/conferma", s.linkConfirm)
	// The same three for a plan of a title with no request (the id of the path
	// is the TMDB id): the plan lives under its token, the path is not read.
	mux.HandleFunc("POST /titolo/{kind}/{id}/collega/sostituisci", s.linkReplace)
	mux.HandleFunc("POST /titolo/{kind}/{id}/collega/subito", s.linkNow)
	mux.HandleFunc("POST /titolo/{kind}/{id}/collega/conferma", s.linkConfirm)
	mux.HandleFunc("GET /titolo/{kind}/{id}/torrent", s.titleTorrentForm)
	mux.HandleFunc("POST /titolo/{kind}/{id}/torrent", s.titleTorrent)
	mux.HandleFunc("GET /orfani", s.orphans)
	mux.HandleFunc("GET /orfani/punto", s.orphanDot)
	mux.HandleFunc("GET /ingranaggio/punto", s.gearDot)
	mux.HandleFunc("GET /orfani/{hash}/rimuovi", s.orphanRemovePlan)
	mux.HandleFunc("POST /orfani/{hash}/rimuovi", s.orphanRemove)
	mux.HandleFunc("GET /orfani/{hash}/collega", s.orphanLink)
	mux.HandleFunc("GET /stato", s.status)
	s.backupRoutes(mux)
	mux.HandleFunc("GET /richieste/{id}/elimina", s.deletePage)
	mux.HandleFunc("POST /richieste/{id}/elimina", s.deleteDo)
	if s.opt.Player != nil {
		mux.Handle("/player/", s.opt.Player)
	}
	// The page of the first start is over: whoever still has it open, or
	// loads again the one that waits for the restart, goes to the home; a button
	// of it does nothing else.
	for _, p := range []string{"GET /benvenuto", "POST /benvenuto", "GET /benvenuto/{rest...}"} {
		mux.HandleFunc(p, func(w http.ResponseWriter, r *http.Request) { redirect(w, r, "") })
	}
	mux.HandleFunc("/", s.notFound)
	return s.hosts.guard(secure(s.hosts.sameOrigin(mux)))
}

func noStore(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		h.ServeHTTP(w, r)
	})
}

func cacheFor(d time.Duration, h http.Handler) http.Handler {
	v := fmt.Sprintf("public, max-age=%d", int(d.Seconds()))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", v)
		h.ServeHTTP(w, r)
	})
}

// root is the relative path from the page being served back to the root of
// the site: "./", "../", "../../"... It is the <base> of every page, so that
// links and htmx requests stay under whatever prefix a reverse proxy adds.
func root(r *http.Request) string {
	depth := strings.Count(r.URL.Path, "/") - 1
	if depth <= 0 {
		return "./"
	}
	return strings.Repeat("../", depth)
}

// isHTMX reports whether the request comes from htmx and wants a fragment.
func isHTMX(r *http.Request) bool {
	return r.Header.Get("HX-Request") == "true" && r.Header.Get("HX-Boosted") != "true"
}

// redirect answers a form that was not sent by htmx: back to a page, with a
// relative address, so that no host is ever written into it.
func redirect(w http.ResponseWriter, r *http.Request, to string) {
	w.Header().Set("Location", root(r)+to)
	w.WriteHeader(http.StatusSeeOther)
}
