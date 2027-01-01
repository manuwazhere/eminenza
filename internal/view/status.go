package view

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"runtime/debug"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/manuwazhere/eminenza/internal/config"
	"github.com/manuwazhere/eminenza/internal/scheduler"
	"github.com/manuwazhere/eminenza/internal/store"
)

// Check is a connection the Status page tries when it is opened: it names the
// service and says how to reach it. Run returns what it found (a version, a
// count), a fact each; an error means the service does not answer.
type Check struct {
	Name       string
	Configured bool   // false: the service is not set up, nothing is tried
	Off        string // the detail of a check not tried; "" is «non configurato»
	Run        func(ctx context.Context) (facts []string, err error)
}

// ErrCheckOff is what Run returns when the service turns out not to be set up:
// a setting that changes while the app runs.
var ErrCheckOff = errors.New("service not set up")

// ErrAnswers is in the error of a service that answers, and has something wrong
// all the same: a thing to look at, not a service that is down.
var ErrAnswers = errors.New("it answers, with something wrong")

// Connection is the outcome of a Check.
type Connection struct {
	Name   string
	Status string   // "ok", "bad", "look" (it answers, with something wrong: ErrAnswers) or "off"
	Detail string   // why it is not ok
	Facts  []string // what an "ok" one found, a line each on the page
}

// checkTimeout is how long each connection has to answer.
var checkTimeout = 5 * time.Second

// RunChecks tries the connections together, so that a slow one does not hold
// the others. fail says in Italian why an error happened, without anything
// that could carry a secret.
func RunChecks(ctx context.Context, checks []Check, fail func(error) string) []Connection {
	out := make([]Connection, len(checks))
	var wg sync.WaitGroup
	for i, c := range checks {
		out[i] = Connection{Name: c.Name, Status: "off", Detail: "non configurato"}
		if c.Off != "" {
			out[i].Detail = c.Off
		}
		if !c.Configured || c.Run == nil {
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			cctx, cancel := context.WithTimeout(ctx, checkTimeout)
			defer cancel()
			facts, err := c.Run(cctx)
			if errors.Is(err, ErrCheckOff) {
				return
			}
			if err != nil {
				out[i].Status, out[i].Detail = "bad", fail(err)
				if errors.Is(err, ErrAnswers) {
					out[i].Status = "look"
				}
				return
			}
			out[i].Status, out[i].Detail, out[i].Facts = "ok", "", facts
		}()
	}
	wg.Wait()
	return out
}

// SafeURL is a service address without what must not be shown: the user and
// password of the address, the query (an API key can be there) and the
// fragment.
func SafeURL(raw string) string {
	if raw == "" {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return "(indirizzo non valido)"
	}
	return (&url.URL{Scheme: u.Scheme, Host: u.Host, Path: u.Path}).String()
}

// DurationText says a duration the way the settings give it: "6 ore",
// "5 minuti", "30 secondi", "3 giorni".
func DurationText(d time.Duration) string {
	switch {
	case d <= 0:
		return "0"
	case d%(24*time.Hour) == 0:
		n := int(d / (24 * time.Hour))
		return fmt.Sprintf("%d %s", n, Plural(n, "giorno", "giorni"))
	case d%time.Hour == 0:
		n := int(d / time.Hour)
		return fmt.Sprintf("%d %s", n, Plural(n, "ora", "ore"))
	case d%time.Minute == 0:
		n := int(d / time.Minute)
		return fmt.Sprintf("%d %s", n, Plural(n, "minuto", "minuti"))
	}
	n := int(d.Round(time.Second) / time.Second)
	return fmt.Sprintf("%d %s", n, Plural(n, "secondo", "secondi"))
}

// ConfigRow is one setting as the Status page shows it.
type ConfigRow struct {
	Name  string // the variable
	Value string
}

// ConfigGroup is a heading and its settings.
type ConfigGroup struct {
	Title string
	Rows  []ConfigRow
}

// Short is the title where there is little room.
func (g ConfigGroup) Short() string {
	switch g.Title {
	case "Scelta delle release":
		return "Scelta release"
	case "Controllo dei download e ricerche automatiche":
		return "Ricerche"
	}
	return g.Title
}

func isSet(v string) string {
	if v == "" {
		return "non impostato"
	}
	return "impostato"
}

func yesNo(b bool) string {
	if b {
		return "sì"
	}
	return "no"
}

func orNone(v string) string {
	if v == "" {
		return "(vuoto)"
	}
	return v
}

// ConfigGroups lists the settings the app runs with. Tokens, passwords and API
// keys are only said to be set or not; addresses lose their user, password
// and query. Nothing here is a secret, so it can be shown on a page and
// copied into a message.
func ConfigGroups(c config.Config) []ConfigGroup {
	indexers := "tutti quelli torrent abilitati"
	if len(c.ProwlarrIndexers) > 0 {
		var ids []string
		for _, id := range c.ProwlarrIndexers {
			ids = append(ids, fmt.Sprint(id))
		}
		indexers = strings.Join(ids, ", ")
	}
	scoring := c.ScoringFile
	if scoring == "" {
		scoring = "(incorporato)"
	}
	row := func(n, v string) ConfigRow { return ConfigRow{n, v} }
	folders := []ConfigRow{
		row("DATA_DIR", c.DataDir),
		row("QBT_SAVE_PATH", orNone(c.QBTSavePath)),
		row("MOVIES_DIR", orNone(c.MoviesDir)),
		row("TV_DIR", orNone(c.TVDir)),
		row("BACKUP_DIR", orNone(c.BackupDir)),
		row("MOVIE_FORMAT", orDefault(c.MovieFormat)),
		row("EPISODE_FORMAT", orDefault(c.EpisodeFormat)),
	}
	// Only when set: the box of the player says the versions alone.
	if c.FFmpegPath != "" {
		folders = append(folders, row("FFMPEG_PATH", c.FFmpegPath))
	}
	if c.FFprobePath != "" {
		folders = append(folders, row("FFPROBE_PATH", c.FFprobePath))
	}
	return []ConfigGroup{
		{"Servizi", []ConfigRow{
			row("TMDB_READ_TOKEN", isSet(c.TMDBReadToken)),
			row("DOWNLOADER", c.Downloader),
			row("QBT_URL", orNone(SafeURL(c.QBTURL))),
			row("QBT_USER", orNone(c.QBTUser)),
			row("QBT_PASS", isSet(c.QBTPass)),
			row("QBT_CATEGORY", c.QBTCategory),
			row("PROWLARR_URL", orNone(SafeURL(c.ProwlarrURL))),
			row("PROWLARR_API_KEY", isSet(c.ProwlarrAPIKey)),
			row("PROWLARR_INDEXERS", indexers),
			row("INDEXER_TIMEOUT", DurationText(c.IndexerTimeout)),
			row("SEARCH_TIMEOUT", DurationText(c.SearchTimeout)),
			row("FLARESOLVERR_URL", orNone(SafeURL(c.FlareSolverrURL))),
		}},
		{"Cartelle", folders},
		{"Scelta delle release", []ConfigRow{
			row("SCORING_FILE", scoring),
			row("MIN_SCORE", fmt.Sprint(c.MinScore)),
			row("MIN_SEEDERS", fmt.Sprint(c.MinSeeders)),
			row("ALLOW_REMUX", yesNo(c.AllowRemux)),
			row("MAX_REMUX_GB", fmt.Sprint(c.MaxRemuxGB)),
			row("ALLOW_NO_YEAR", c.AllowNoYear),
			row("ALLOW_SD", yesNo(c.AllowSD)),
			row("GRAB_PREFER", c.GrabPrefer),
		}},
		{"Controllo dei download e ricerche automatiche", []ConfigRow{
			row("MONITOR_INTERVAL", DurationText(c.MonitorInterval)),
			row("MONITOR_ACTIVE_SECONDS", DurationText(c.MonitorActive)),
			row("STALL_HOURS", DurationText(c.StallAfter)),
			row("SCHEDULER", yesNo(c.Scheduler)),
			row("FOLLOW_DELAY_HOURS", DurationText(c.FollowDelay)),
			row("RETRY_FAST_HOURS", DurationText(c.RetryFast)),
			row("RETRY_FAST_DAYS", DurationText(c.RetryFastFor)),
			row("RETRY_DAILY_DAYS", DurationText(c.RetryDailyFor)),
			row("RETRY_GIVE_UP_DAYS", DurationText(c.RetryGiveUp)),
			row("RETRY_GIVE_UP_DAYS_MOVIE", DurationText(c.RetryGiveUpMovie)),
			row("SEARCH_PAUSE", DurationText(c.SearchPause)),
			row("SEARCH_RETRY_MINUTES", DurationText(c.SearchRetry)),
			row("SEARCH_MAX_PER_TICK", fmt.Sprint(c.SearchMaxPerTick)),
			row("METADATA_REFRESH_HOURS", DurationText(c.MetadataRefresh)),
			row("REFRESH_STALLED_HOURS", DurationText(c.RefreshStalledEach)),
			row("RETRY_SEND_MAX_AGE_HOURS", DurationText(c.SendMaxAge)),
		}},
		{"Interfaccia", []ConfigRow{
			row("LISTEN_ADDR", c.ListenAddr),
			row("ALLOWED_HOSTS", orNone(strings.Join(c.AllowedHosts, ", "))),
			row("LOG_LEVEL", c.LogLevel.String()),
			row("UI_DEV_DIR", orNone(c.UIDevDir)),
		}},
	}
}

func orDefault(v string) string {
	if v == "" {
		return "(predefinito)"
	}
	return v
}

// Round is what the last round of the monitor or of the scheduler did.
type Round struct {
	At      time.Time
	Took    time.Duration
	Summary string // in Italian
	Failed  bool
}

// Rounds keeps the last round of the download monitor and of the scheduler,
// for the Status page. The loop that runs them writes it; it lives in memory
// and starts empty with the process.
type Rounds struct {
	mu        sync.Mutex
	monitor   *Round
	scheduler *Round
	stopped   NoRounds
}

// NoRounds is why no round will ever run in this process, the zero value when
// they run.
type NoRounds struct {
	Why    string // in Italian
	Failed bool   // an error at the start; false: nothing is set up for them
}

// Stop notes that no round will run.
func (r *Rounds) Stop(why NoRounds) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.stopped = why
}

// Stopped is what Stop noted.
func (r *Rounds) Stopped() NoRounds {
	if r == nil {
		return NoRounds{}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.stopped
}

// RecordMonitor notes the last round of the download monitor.
func (r *Rounds) RecordMonitor(rd Round) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.monitor = &rd
}

// RecordScheduler notes the last round of the scheduler.
func (r *Rounds) RecordScheduler(rd Round) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.scheduler = &rd
}

// Last returns the last rounds, nil when there was none yet.
func (r *Rounds) Last() (monitor, sched *Round) {
	if r == nil {
		return nil, nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.monitor, r.scheduler
}

// Upcoming is an item that the scheduler will search.
type Upcoming struct {
	RequestID int64
	Title     string
	Item      string
	Next      time.Time
	Due       bool // already due: it goes at the next round
	Note      string
}

// UpcomingSearches lists what the scheduler will search, the soonest first,
// from a report of a dry run. A suspended item is left out: it is searched
// when someone asks for it.
func UpcomingSearches(rep scheduler.Report) []Upcoming {
	var out []Upcoming
	for _, e := range rep.Entries {
		if e.Row.State == store.ScheduleSuspended {
			continue
		}
		u := Upcoming{RequestID: e.Request.ID, Title: NameYear(e.Request), Item: ScheduleItemName(e.Request, e.Row.Season, e.Row.Episode), Next: e.Row.NextAt, Due: e.Due}
		if e.New {
			u.Note = "non ancora in programma"
		}
		out = append(out, u)
	}
	for _, b := range rep.Blocked {
		out = append(out, Upcoming{RequestID: b.Request.ID, Title: NameYear(b.Request), Item: ScheduleItemName(b.Request, b.Grab.Season, b.Grab.Episode),
			Due: b.Due, Note: "download bloccato: cerca un'alternativa"})
	}
	byTime := func(s []Upcoming) {
		sort.SliceStable(s, func(i, j int) bool {
			if s[i].Due != s[j].Due {
				return s[i].Due
			}
			return s[i].Next.Before(s[j].Next)
		})
	}
	byTime(out)
	// The library items come after what is still to be found: they would
	// fill the list when the switch is turned on.
	var lib []Upcoming
	for _, e := range rep.Library {
		lib = append(lib, Upcoming{RequestID: e.Request.ID, Title: NameYear(e.Request), Item: ScheduleItemName(e.Request, e.Row.Season, e.Row.Episode),
			Next: e.Row.NextAt, Due: e.Due, Note: LibraryRowText(e.Row)})
	}
	byTime(lib)
	return append(out, lib...)
}

// LibraryLine says which version of the torrent library the binary has,
// read from the build information and not written by hand, so that it
// follows the next update: «anacrolix v1.66.0 + patch» when
// the module is replaced by a local directory (third_party). Empty when the
// information has no such module (a binary built without module data).
func LibraryLine(info *debug.BuildInfo, ok bool) string {
	if !ok || info == nil {
		return ""
	}
	const path = "github.com/anacrolix/torrent"
	for _, d := range info.Deps {
		if d.Path != path {
			continue
		}
		line := "anacrolix " + d.Version
		if r := d.Replace; r != nil {
			// A replacement by a directory has Version "(devel)" in a real binary, not "":
			// it is told by its path (./, ../ or absolute), whatever the version says.
			if strings.HasPrefix(r.Path, "./") || strings.HasPrefix(r.Path, "../") || strings.HasPrefix(r.Path, "/") {
				line += "\u00a0+\u00a0patch" // never a «+» alone at the end of a line
			} else {
				line += ", sostituita da " + r.Path + " " + r.Version
			}
		}
		return line
	}
	return ""
}
