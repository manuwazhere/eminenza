package web

import (
	"context"
	"errors"
	"io/fs"
	"net/http"
	"os"
	"runtime/debug"
	"sync"
	"sync/atomic"
	"time"

	"github.com/manuwazhere/eminenza/internal/build"
	"github.com/manuwazhere/eminenza/internal/config"
	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/view"
)

// roundView is a box of «Giri automatici».
type roundView struct {
	Name    string
	None    bool   // none yet since the start
	When    string // "" for none yet, or a round that is off
	Summary string
	Failed  bool
	Off     bool // no round will run: Summary says why
}

type upcomingView struct {
	RequestID int64
	Title     string
	Item      string
	When      string
	Note      string
}

type statusPage struct {
	base
	Health       view.Health
	Clock        string // when the page was made
	Facts        []view.Fact
	Connections  []view.ConnectionTile
	Rounds       []roundView
	Upcoming     []upcomingView
	UpcomingRest []upcomingView // after the first, folded: a long list would leave the other column empty
	UpcomingMore int
	UpcomingNote string
	// App is the program: the version, how big it and its data are, the
	// library of the torrents and the Go of the binary.
	App []engineRow
	// The player in the browser: how it is, who is watching, what is missing.
	Player      []view.ConfigRow
	PlayerNotes []string
	Config      []view.ConfigGroup
	SettingsOn  bool
}

type engineRow struct{ Name, Value string }

// upcomingShown are the searches on the page, the first upcomingOpen of them
// not folded.
const upcomingShown, upcomingOpen = 15, 8

// statusDiskWait is how long the page waits for the disk of the downloads.
var statusDiskWait = downloadsTimeout

// appRows are the version and the sizes; one that cannot be read is not there.
func (s *Server) appRows() []engineRow {
	rows := []engineRow{{"Versione", build.Short()}}
	if d := build.Day(); d != "" {
		rows = append(rows, engineRow{"Data", d})
	}
	if exe, err := os.Executable(); err == nil {
		if fi, err := os.Stat(exe); err == nil {
			rows = append(rows, engineRow{"Programma", requests.SizeText(fi.Size())})
		}
	}
	if fi, err := os.Stat(s.opt.Store.Path()); err == nil {
		rows = append(rows, engineRow{"Database", requests.SizeText(fi.Size())})
	}
	if s.opt.Config.Downloader == config.DownloaderEmbedded {
		info, ok := debug.ReadBuildInfo()
		if line := view.LibraryLine(info, ok); line != "" {
			rows = append(rows, engineRow{"Libreria torrent", line})
		}
		if ok && info.GoVersion != "" {
			rows = append(rows, engineRow{"Compilato con", info.GoVersion})
		}
	}
	return append(rows, engineRow{"Ora dell'app", s.opt.Now().In(time.Local).Format("15:04 MST")})
}

// within is f, waited for until ctx ends: f may not come back (a disk that
// does not answer keeps who reads it, whatever the context says).
func within[T any](ctx context.Context, f func() (T, error)) (T, error) {
	type answer struct {
		v   T
		err error
	}
	c := make(chan answer, 1)
	go func() {
		v, err := f()
		c <- answer{v, err}
	}()
	select {
	case a := <-c:
		return a.v, a.err
	case <-ctx.Done():
		var zero T
		return zero, ctx.Err()
	}
}

// downloadsDisk reads the disk of the downloads: its space, or what is wrong
// with it. Both empty: nothing is known, and nothing is said.
func (s *Server) downloadsDisk(ctx context.Context) (space *view.DiskSpace, wrong string) {
	if s.opt.DiskSpace == nil {
		return nil, ""
	}
	ctx, cancel := context.WithTimeout(ctx, statusDiskWait)
	defer cancel()
	d, err := within(ctx, func() (view.DiskSpace, error) {
		return s.disk.get(ctx, func(context.Context) (view.DiskSpace, error) { return s.opt.DiskSpace() }, false)
	})
	switch {
	case err == nil:
		return &d, ""
	case errors.Is(err, download.ErrFreeSpaceUnknown), errors.Is(err, context.Canceled):
		return nil, ""
	}
	s.log.Warn("status: disk of the downloads not read", "err", err)
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return nil, "non risponde"
	case errors.Is(err, fs.ErrNotExist):
		return nil, "la cartella dei download non c'è: guarda se il disco è collegato"
	}
	return nil, "non si riesce a leggere"
}

// engineNow reads the torrents and the signals of the engine from the readings
// the Download page shares; ok is false without them.
func (s *Server) engineNow(ctx context.Context) (items []view.DownloadItem, stats *view.EngineStats, ok bool) {
	c := s.opt.Downloads
	if c == nil {
		return nil, nil, false
	}
	ctx, cancel := context.WithTimeout(ctx, downloadsTimeout)
	defer cancel()
	items, err := within(ctx, func() ([]view.DownloadItem, error) { return s.dlSnap.get(ctx, c.Items, false) })
	if err != nil {
		return nil, nil, false // the check of the engine says why
	}
	// It reads the space of the disk too, so it may not come back either.
	stats, err = within(ctx, func() (*view.EngineStats, error) { return s.dlStats.get(ctx, c.Stats, false) })
	if err != nil {
		s.log.Warn("status: signals of the engine not read", "err", err)
	}
	return items, stats, true
}

// status is the page of how the app is: one judgment, the numbers, the
// connections, the last rounds of the monitor and of the scheduler, what will
// be searched next, and the settings the app runs with (the secrets are never
// in it). It works without JavaScript.
func (s *Server) status(w http.ResponseWriter, r *http.Request) {
	ctx, now := r.Context(), s.opt.Now()
	cfg := s.opt.Config
	if db, err := s.savedSettings(ctx); err == nil {
		cfg.FlareSolverrURL = cfg.SolverURL(db) // in force since the save, not since the start
	}
	pg := statusPage{base: base{Title: "Stato", Root: root(r), Nav: "stato"}, Config: view.ConfigGroups(cfg), Clock: view.MomentText(now, now),
		SettingsOn: s.opt.Settings != nil}

	// What waits for somebody is read together: the slowest one is the wait.
	var (
		wg        sync.WaitGroup
		conns     []view.Connection
		diskGone  atomic.Bool
		space     *view.DiskSpace
		diskWrong string
		items     []view.DownloadItem
		stats     *view.EngineStats
		engineOn  bool
	)
	wg.Go(func() {
		conns = view.RunChecks(ctx, s.opt.Checks, func(err error) string {
			if errors.Is(err, download.ErrDiskGone) {
				diskGone.Store(true)
			}
			msg, _ := userMessage(err)
			s.log.Warn("connection check failed", "err", err)
			return msg
		})
	})
	wg.Go(func() { space, diskWrong = s.downloadsDisk(ctx) })
	wg.Go(func() { items, stats, engineOn = s.engineNow(ctx) })
	wg.Go(func() { s.upcoming(ctx, &pg, now) })
	wg.Wait()
	if diskGone.Load() {
		diskWrong = "" // the engine says it, with what to do
	}

	mon, sch := s.opt.Rounds.Last()
	pg.Rounds = []roundView{roundOf("Download", mon, now), roundOf("Ricerche", sch, now)}
	stopped := s.opt.Rounds.Stopped()
	if stopped.Why != "" {
		for i := range pg.Rounds {
			pg.Rounds[i] = roundView{Name: pg.Rounds[i].Name, Summary: stopped.Why, Off: true, Failed: stopped.Failed}
		}
	}
	if !s.opt.Config.Scheduler {
		sch = nil
		pg.Rounds[1] = roundView{Name: "Ricerche", Summary: "ricerche automatiche spente (SCHEDULER=false)"}
	}
	noCopy := ""
	if s.opt.Backup != nil {
		noCopy = s.opt.Backup.Status().Error
	}
	pg.Health = view.JudgeHealth(view.HealthInput{Copy: noCopy, Restored: s.opt.Restored, Connections: conns, Disk: diskWrong, Monitor: mon, Scheduler: sch, Rounds: stopped, Now: now})
	pg.Connections = view.ConnectionTiles(conns, view.PortState(stats, now))

	if s.opt.Boot != nil {
		b := s.opt.Boot()
		pg.Facts = append(pg.Facts, view.UptimeFact(b, now), view.RestartFact(b, engineOn))
	}
	if s.opt.Memory != nil {
		if m, ok := s.opt.Memory(); ok {
			pg.Facts = append(pg.Facts, view.MemoryFact(m))
		}
	}
	if space != nil {
		pg.Facts = append(pg.Facts, view.SpaceFact(*space))
	}
	if engineOn {
		pg.Facts = append(pg.Facts, view.TorrentsFact(items))
	}
	pg.App = s.appRows()
	if s.opt.Backup != nil {
		pg.App = append(pg.App, copyRows(s.opt.Backup.Status(), now)...)
	}
	if s.opt.Player != nil {
		pg.Player, pg.PlayerNotes = view.PlayerRows(s.opt.Player.Status())
	}
	w.Header().Set("Cache-Control", "no-store") // «Ricontrolla» asks again
	s.render(w, http.StatusOK, "status", "", pg)
}

func roundOf(name string, rd *view.Round, now time.Time) roundView {
	if rd == nil {
		return roundView{Name: name, None: true}
	}
	return roundView{Name: name, When: view.MomentText(rd.At, now), Summary: rd.Summary, Failed: rd.Failed}
}

// upcoming fills what will be searched next.
func (s *Server) upcoming(ctx context.Context, pg *statusPage, now time.Time) {
	if s.opt.Upcoming == nil || s.opt.Rounds.Stopped().Why != "" {
		pg.UpcomingNote = "Le ricerche automatiche sono spente."
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	rep, err := s.opt.Upcoming(ctx)
	if err != nil {
		s.log.Warn("upcoming searches not read", "err", err)
		pg.UpcomingNote = "Non riesco a leggere le prossime ricerche."
		return
	}
	up := view.UpcomingSearches(rep)
	if len(up) == 0 {
		pg.UpcomingNote = "Niente in programma."
	}
	for i, u := range up {
		if i >= upcomingShown {
			pg.UpcomingMore = len(up) - i
			break
		}
		v := upcomingView{RequestID: u.RequestID, Title: u.Title, Item: u.Item, Note: u.Note, When: view.MomentText(u.Next, now)}
		if u.Due {
			v.When = "al prossimo giro"
		}
		pg.Upcoming = append(pg.Upcoming, v)
	}
	if len(pg.Upcoming) > upcomingOpen+1 { // one alone is not worth a fold
		pg.Upcoming, pg.UpcomingRest = pg.Upcoming[:upcomingOpen], pg.Upcoming[upcomingOpen:]
	}
}
