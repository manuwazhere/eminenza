// Package scheduler searches by itself, now and then, for what is still
// missing: the movies and seasons with no release found, and the episodes of
// followed shows that have aired. It decides what is due from the
// search_schedule table and the rules of package schedule; the searches are
// done by requests.Service.ProcessItem.
package scheduler

import (
	"context"
	"errors"
	"log/slog"
	"sort"
	"sync"
	"time"

	"github.com/manuwazhere/eminenza/internal/config"
	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/schedule"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/tmdb"
)

// NoteSuspended is the note of an item whose automatic search was given up.
const NoteSuspended = "ricerca automatica sospesa"

// RefusedWarnAfter is how many times in a row qBittorrent may refuse the
// release of an item before the scheduler logs an error about it and
// request show says so. The retry stays every SEARCH_RETRY_MINUTES.
const RefusedWarnAfter = 10

// Processor does the searches.
type Processor interface {
	ProcessItem(ctx context.Context, requestID int64, season, episode int, dryRun bool) (requests.ItemResult, error)
	SendOverLimitPack(ctx context.Context, requestID int64, season int) (requests.ItemResult, error)
	RefreshBlocked(ctx context.Context, requestID, grabID int64) (requests.RefreshResult, error)
}

// AbsoluteMatcher makes the matching of the packs in absolute numbering
// whose import waits for it (deviation 12).
type AbsoluteMatcher interface {
	MatchPending(ctx context.Context)
}

// Scheduler runs rounds of automatic searches. Tick calls are serialised.
type Scheduler struct {
	Store *store.Store
	TMDB  requests.Metadata
	Items Processor // nil: only a dry run is possible
	// Absolute matches the packs in absolute numbering waiting for it
	// (requests.Service.MatchPending), at each round; nil: not done.
	Absolute AbsoluteMatcher

	Episode schedule.Policy // episodes and season packs
	Movie   schedule.Policy // differs from Episode in the give-up limit

	MaxPerTick  int           // searches in one round (SEARCH_MAX_PER_TICK)
	MetadataTTL time.Duration // how often TMDB is read again for a request (METADATA_REFRESH_HOURS)

	// RefreshStalled is how often at most the search of a blocked download is
	// done again (REFRESH_STALLED_HOURS); 0 turns it off.
	RefreshStalled time.Duration

	// Seeking reports whether the file of an alternative for a blocked grab is
	// being fetched (requests.Service.Seeking): that download is not to be
	// searched. Nil: none is.
	Seeking func(grabID int64) bool

	// AutoUpgrade is AUTO_UPGRADE (D48): the items of the library below 1080p
	// have a row of the kind library and are searched again for a better
	// release. Off, the rows of that kind are taken away. UpgradeEvery is
	// AUTO_UPGRADE_INTERVAL_HOURS, the time between two searches of an item
	// (a week when 0).
	AutoUpgrade  bool
	UpgradeEvery time.Duration

	Now func() time.Time // time.Now when nil
	Log *slog.Logger     // slog.Default() when nil

	mu       sync.Mutex
	failedAt map[int64]time.Time    // requests whose last TMDB read failed, and when
	titlesAt map[[2]int64]time.Time // seasons (request, number) whose titles could not be read, and when they are tried again

	blockedFailedAt map[int64]time.Time // grabs whose last new search could not be done, and when
}

// Policies returns the policies of the configuration: the same timing for
// episodes and movies, except the give-up limit.
func Policies(cfg config.Config) (episode, movie schedule.Policy) {
	episode = schedule.Policy{
		Delay: cfg.FollowDelay, Fast: cfg.RetryFast, FastFor: cfg.RetryFastFor, DailyFor: cfg.RetryDailyFor,
		GiveUp: cfg.RetryGiveUp, Retry: cfg.SearchRetry,
	}
	movie = episode
	movie.GiveUp = cfg.RetryGiveUpMovie
	return episode, movie
}

func (s *Scheduler) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s *Scheduler) log() *slog.Logger {
	if s.Log != nil {
		return s.Log
	}
	return slog.Default()
}

func (s *Scheduler) policy(req store.Request) schedule.Policy {
	if req.Kind == string(tmdb.KindMovie) {
		return s.Movie
	}
	return s.Episode
}

// Entry is a scheduled item in a Report.
type Entry struct {
	Request  store.Request
	Row      store.Schedule // after the round
	New      bool           // not in the table yet: in a dry run, what the first round would add
	Due      bool           // was due when the round started
	Selected bool           // due and within MaxPerTick: searched, or to be searched in a dry run
	Searched bool
	Result   *requests.ItemResult
	Err      error  // an error of the search that is not a result
	Action   string // in Italian: what happened to the row
}

// BlockedEntry is a blocked download in a Report: one whose search is done
// again, at most once every REFRESH_STALLED_HOURS, to find an alternative.
type BlockedEntry struct {
	Request    store.Request
	Grab       store.Grab
	LastSearch time.Time // when the item was last searched; zero when never
	Due        bool
	Selected   bool
	Searched   bool
	Result     *requests.RefreshResult
	Err        error
	Action     string
}

// Report is what a round saw and did.
type Report struct {
	Now     time.Time
	Entries []Entry
	Blocked []BlockedEntry
	// Library are the rows of the items of the library searched again for a
	// better release (D48), after the round; never among Entries.
	Library  []LibraryEntry
	Unread   []store.Request // dry run: requests with something to search whose TMDB data is not read yet
	Searches int             // all searches of the round, blocked downloads included
	Stopped  string          // why the round ended before the end of its list, if it did
}

// The values of Report.Stopped: the round was cut (an error, the server
// shutting down), a search failed and the rest waits for the next round, or
// (the round of a request just made, TickRequest) a delete of the request
// stopped a search, and nothing else of it is searched: the next round reads
// its rows again, without those the delete took away (R21e).
const (
	StoppedCut     = "interrotto"
	StoppedFailed  = "ricerca non riuscita: le voci rimaste saranno riprovate al prossimo giro"
	StoppedDeleted = "una ricerca è stata fermata da un'eliminazione: il resto al prossimo giro"
)

// Left is how many items of a request were due in the round and were not
// searched: beyond the budget of the round (MaxPerTick) or waiting for the
// pack of their season; they follow in the next rounds. A row the round
// took off (a pack sent covers its episodes) does not count.
func (r Report) Left(requestID int64) int {
	n := 0
	for _, e := range r.Entries {
		if e.Row.RequestID == requestID && e.Due && !e.Searched && e.Action != ActionGone {
			n++
		}
	}
	return n
}

// job is one search of a round: a blocked download or a row of the schedule.
type job struct {
	blocked bool
	library bool
	i       int // index in Report.Blocked, Report.Library or Report.Entries
}

// Tick runs one round: it reads TMDB again where the metadata is old
// (Refresh), completes the shows that are over and sent (Complete), brings the
// table up to date with the requests, then searches.
//
// The searches of a round share one budget: at most MaxPerTick in all. A row
// of the library that has nothing to ask now (a download of its season on its
// way, a replacement open) takes no place of it: the next one is tried. The
// pause between two searches (SEARCH_PAUSE) is not the round's: it is the
// one pace of every search of the app, kept by the service that searches
// (requests.Pacer). First the blocked downloads that are due
// for a new search (see RefreshStalled), then the rows of the schedule that
// are due, the oldest first. With dryRun nothing is searched, saved or
// deleted: the report says what would be.
//
// The round ends early when a search could not be done (Prowlarr or TMDB are
// down: the next items would fail the same way) and when ctx is done. In the
// second case the search in progress is canceled and its row left as it was,
// and Tick returns ctx's error.
func (s *Scheduler) Tick(ctx context.Context, dryRun bool) (Report, error) {
	return s.tick(ctx, dryRun, 0)
}

// TickRequest is a round for one request only, for a request that was just
// made: what is due for it is searched now, within the same budget as a round
// (MaxPerTick searches, at the one pace of every search), and the other requests are left
// to their own pace, round after round. What of it is not searched now (more
// than MaxPerTick items) is due at the next round, as always.
func (s *Scheduler) TickRequest(ctx context.Context, requestID int64) (Report, error) {
	return s.tick(ctx, false, requestID)
}

// tick is Tick; only is the request alone to search for, 0 for all of them.
func (s *Scheduler) tick(ctx context.Context, dryRun bool, only int64) (Report, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	now := s.now()
	rep := Report{Now: now}
	if !dryRun {
		// Metadata first, from TMDB; everything after works from the
		// database, so a dry run (and a TMDB that is off) still has a plan.
		if err := s.Refresh(ctx, now); err != nil {
			return rep, err
		}
		if err := s.Complete(ctx, now); err != nil {
			return rep, err
		}
		if only == 0 {
			if err := s.readTitles(ctx, now); err != nil {
				return rep, err
			}
		}
		// From TMDB with no lock; a pack that fails waits for the next round.
		if s.Absolute != nil && only == 0 {
			s.Absolute.MatchPending(ctx)
		}
	}
	var before map[key]bool
	if dryRun {
		// What the table holds now, to tell what the round would add.
		held, err := s.Store.Schedules(ctx, 0)
		if err != nil {
			return rep, err
		}
		before = map[key]bool{}
		for _, r := range held {
			if r.Kind != store.ScheduleLibrary {
				before[key{r.RequestID, r.Season, r.Episode}] = true
			}
		}
	}
	rows, reqs, err := s.reconcile(ctx, now, !dryRun)
	if err != nil {
		return rep, err
	}
	libRows, err := s.reconcileLibrary(ctx, now, !dryRun, reqs)
	if err != nil {
		return rep, err
	}
	if dryRun {
		if rep.Unread, err = s.unread(ctx, reqs); err != nil {
			return rep, err
		}
	}
	blocked, err := s.blocked(ctx, now, reqs)
	if err != nil {
		return rep, err
	}
	rep.Blocked = blocked

	var jobs []job
	for i, b := range rep.Blocked {
		if b.Due && only == 0 { // a blocked download is for the rounds, not for a request just made
			jobs = append(jobs, job{blocked: true, i: i})
		}
	}
	var due []int
	packs, err := s.waitingPacks(ctx, rows)
	if err != nil {
		return rep, err
	}
	for i, row := range rows {
		rep.Entries = append(rep.Entries, Entry{Request: reqs[row.RequestID], Row: row, New: dryRun && !before[key{row.RequestID, row.Season, row.Episode}]})
		if row.State == store.ScheduleActive && !row.NextAt.After(now) {
			rep.Entries[i].Due = true
			if row.Episode > 0 && packs[key{row.RequestID, row.Season, 0}] {
				rep.Entries[i].Action = ActionWaitsForPack // the pack of its season is tried again first
				continue
			}
			if only == 0 || row.RequestID == only {
				due = append(due, i)
			}
		}
	}
	sort.SliceStable(due, func(a, b int) bool {
		ra, rb := rows[due[a]], rows[due[b]]
		if !ra.NextAt.Equal(rb.NextAt) {
			return ra.NextAt.Before(rb.NextAt)
		}
		return rowLess(ra, rb)
	})
	for _, i := range packsFirst(rows, due) {
		jobs = append(jobs, job{i: i})
	}
	// The library rows come last: a search for a better release waits for
	// the searches of what is still missing.
	var libDue []int
	for i, lr := range libRows {
		row := lr.Row
		rep.Library = append(rep.Library, LibraryEntry{Request: reqs[row.RequestID], Row: row, New: lr.New})
		if row.State == store.ScheduleActive && !row.NextAt.After(now) {
			rep.Library[i].Due = true
			if only == 0 || row.RequestID == only {
				libDue = append(libDue, i)
			}
		}
	}
	sort.SliceStable(libDue, func(a, b int) bool {
		return rep.Library[libDue[a]].Row.NextAt.Before(rep.Library[libDue[b]].Row.NextAt)
	})
	for _, i := range libDue {
		jobs = append(jobs, job{library: true, i: i})
	}
	wanted := len(jobs)
	selected := jobs // beyond them only the library rows after one that searched nothing
	if s.MaxPerTick > 0 && len(jobs) > s.MaxPerTick {
		selected = jobs[:s.MaxPerTick]
	}
	for _, j := range selected {
		switch {
		case j.blocked:
			rep.Blocked[j.i].Selected = true
		case j.library:
			rep.Library[j.i].Selected = true
		default:
			rep.Entries[j.i].Selected = true
		}
	}
	s.log().Info("scheduler round", "rows", len(rows), "blocked_downloads", len(rep.Blocked), "due", wanted, "selected", len(selected), "dry_run", dryRun)
	if dryRun {
		return rep, nil
	}
	if s.Items == nil {
		return rep, errors.New("scheduler has no way to search")
	}

	// A delete of a request stops its search; the rest of that request waits
	// for the next round, which reads its rows again (R21e): a season being
	// deleted is not searched meanwhile. The other requests of the round go
	// on; the round of a request just made ends there.
	stoppedBy := map[int64]bool{}
	libraryFull := false // a ceiling of the replacement is full: no other library row of the round is tried
	free := 0            // places of the budget given back by the library rows that searched nothing
	for n, j := range jobs {
		if n >= len(selected)+free {
			break
		}
		var id int64
		switch {
		case j.blocked:
			id = rep.Blocked[j.i].Request.ID
		case j.library:
			id = rep.Library[j.i].Request.ID
		default:
			id = rep.Entries[j.i].Request.ID
		}
		if stoppedBy[id] || (j.library && libraryFull) {
			continue
		}
		// Look again just before: an earlier search of this round may have
		// removed the row (a pack sent covers the episodes of its season) or
		// moved the download.
		var ready bool
		switch {
		case j.blocked:
			ready, err = s.stillBlocked(ctx, &rep.Blocked[j.i])
		case j.library:
			ready, err = s.stillLibraryDue(ctx, &rep.Library[j.i], now)
		default:
			ready, err = s.stillDue(ctx, &rep.Entries[j.i], now)
		}
		if err != nil {
			return rep, err
		}
		if !ready {
			if j.library {
				free++
			}
			continue
		}
		if err := ctx.Err(); err != nil {
			rep.Stopped = StoppedCut
			return rep, err
		}
		var stop bool
		switch {
		case j.blocked:
			rep.Searches++
			stop, err = s.refreshBlocked(ctx, &rep.Blocked[j.i])
			if !rep.Blocked[j.i].Searched {
				rep.Searches-- // its alternative came to be fetched just now
			}
		case j.library:
			var searched bool
			searched, stop, err = s.upgradeLibrary(ctx, &rep.Library[j.i])
			if searched {
				rep.Searches++
			}
			libraryFull = libraryFull || rep.Library[j.i].Full
			rep.Library[j.i].Selected = true
			if !searched && !rep.Library[j.i].Searched && rep.Library[j.i].Action != ActionStopped {
				free++
			}
		default:
			rep.Searches++
			rep.Entries[j.i].Searched = true
			stop, err = s.search(ctx, &rep.Entries[j.i])
		}
		if err != nil {
			rep.Stopped = StoppedCut
			return rep, err
		}
		if stop {
			rep.Stopped = StoppedFailed
			break
		}
		var action string
		switch {
		case j.blocked:
			action = rep.Blocked[j.i].Action
		case j.library:
			action = rep.Library[j.i].Action
		default:
			action = rep.Entries[j.i].Action
		}
		if action == ActionStopped {
			if only != 0 {
				rep.Stopped = StoppedDeleted
				break
			}
			stoppedBy[id] = true
		}
	}
	return rep, nil
}

// packsFirst puts the pack of a season, when it is due, before the episodes of
// that season that are due too, whatever was due first: for something missing
// of a season over the pack is the first choice (message 540, 4), and an
// episode sent before it would be downloaded twice.
func packsFirst(rows []store.Schedule, due []int) []int {
	pack := map[key]int{}
	for _, i := range due {
		if r := rows[i]; r.Season > 0 && r.Episode == 0 {
			pack[key{r.RequestID, r.Season, 0}] = i
		}
	}
	var out []int
	done := map[int]bool{}
	for _, i := range due {
		if p, ok := pack[key{rows[i].RequestID, rows[i].Season, 0}]; ok && !done[p] {
			out, done[p] = append(out, p), true
		}
		if !done[i] {
			out, done[i] = append(out, i), true
		}
	}
	return out
}

// stillDue reloads the row of e and reports whether it is still to be searched.
func (s *Scheduler) stillDue(ctx context.Context, e *Entry, now time.Time) (bool, error) {
	cur, err := s.Store.Schedule(ctx, e.Row.RequestID, e.Row.Season, e.Row.Episode)
	if errors.Is(err, store.ErrNotFound) {
		e.Action = ActionGone
		return false, nil
	}
	if err != nil {
		return false, err
	}
	e.Row = cur
	if cur.Kind == store.ScheduleLibrary || cur.State != store.ScheduleActive || cur.NextAt.After(now) {
		return false, nil // a library row (D48) is not an item to search
	}
	// The pack of its season may have just failed to be fetched, in this
	// round: then the episodes wait for its next try.
	waits, err := s.waitsForPack(ctx, cur)
	if err != nil {
		return false, err
	}
	if waits {
		e.Action = ActionWaitsForPack
		return false, nil
	}
	return true, nil
}

// ActionGone is the action of a row taken off before its search (a pack
// sent covers its episodes).
const ActionGone = "non più in programma"

// ActionSent is the action of a search that sent a release.
const ActionSent = "inviata"

// ActionStopped is the action of a search stopped by a delete of its request
// (which may then not happen).
const ActionStopped = "interrotta da un'eliminazione della richiesta"

// search searches for the item of e and updates its row. stop is true when
// the round should end. A non-nil error is the cancellation of ctx.
func (s *Scheduler) search(ctx context.Context, e *Entry) (stop bool, err error) {
	row, req := e.Row, e.Request
	read := row
	if row.Kind == store.ScheduleLibrary {
		return false, nil // not an item: ProcessItem would say it is sent and the row would go (D48)
	}
	log := s.log().With("request", req.ID, "title", req.Title, "season", row.Season, "episode", row.Episode, "attempts", row.Attempts, "failures", row.Failures)
	log.Info("automatic search")
	res, perr := s.Items.ProcessItem(ctx, req.ID, row.Season, row.Episode, false)
	if ctx.Err() != nil {
		log.Info("automatic search canceled")
		return true, ctx.Err()
	}
	e.Result, e.Err = &res, perr
	pol := s.policy(req)
	now := s.now()

	switch {
	case perr != nil && (errors.Is(perr, requests.ErrAlreadySent) || errors.Is(perr, requests.ErrNoSuchItem) || errors.Is(perr, requests.ErrNotPackable)):
		// The row no longer matches the request; it is rebuilt next round if it should exist.
		log.Info("row no longer applies, removed", "reason", perr)
		e.Action = "rimossa: " + explain(perr)
		return false, s.Store.DeleteSchedule(ctx, req.ID, row.Season, row.Episode)

	case errors.Is(perr, requests.ErrSearchStopped):
		// A delete of the request stopped it: neither an error nor an attempt.
		log.Info("automatic search stopped by a delete of the request")
		e.Action = ActionStopped
		return false, nil

	case perr != nil:
		log.Error("automatic search error", "err", perr)
		e.Action = s.failure(ctx, &row, pol, now, "error", "errore: "+explain(perr))
		e.Row = row
		return true, s.saveSearched(ctx, read, row)

	case res.Status == requests.ItemSent:
		log.Info("automatic search sent a release", "release", res.Pick.Release.Title)
		e.Action = ActionSent
		if row.Season > 0 && (row.Episode == 0 || res.Pick.For > 0) { // the pack, also when an episode was searched
			err = s.deleteSeason(ctx, req.ID, row.Season)
		} else {
			err = s.Store.DeleteSchedule(ctx, req.ID, row.Season, row.Episode)
		}
		return false, err

	case res.Status == requests.ItemChosen && errors.Is(res.Err, requests.ErrNotFetched) && row.Episode == 0 && row.Season > 0:
		// A pack found and not fetched: tried again shortly from the saved
		// list, the episodes waiting (packFetchRetries); after the last try
		// the episodes are searched.
		at, retrying := s.packNotFetched(&row, req, now, res.Note)
		note := res.Note + ": riprovo alle " + at.Local().Format("15:04")
		e.Action = "pacchetto non scaricabile, riprovo alle " + at.Local().Format("2006-01-02 15:04")
		if !retrying {
			note, e.Action = row.LastNote, "pacchetto non scaricabile dopo i tentativi: cerco le puntate"
		}
		if err := s.Store.SetItem(ctx, req.ID, row.Season, 0, store.StateChosen, note); err != nil {
			log.Error("save item state", "err", err)
		}
		e.Row = row
		return false, s.saveSearched(ctx, read, row)

	case res.Silence != nil && row.LastResult != requests.ResultSilent:
		// A release over the size limit waits for an indexer that did not
		// answer: once more soon, for the short troubles, and the band stays.
		// Still silent then, it is an ordinary attempt.
		s.waitSilent(&row, now, *res.Silence)
		e.Action, e.Row = "aspetto gli indexer che non hanno risposto, riprovo "+row.NextAt.Format("2006-01-02 15:04"), row
		if err := s.saveSearched(ctx, read, row); err != nil {
			return false, err
		}
		s.noteSilent(ctx, row, *res.Silence, now)
		return false, nil

	case res.Status == requests.ItemNotFound, res.Status == requests.ItemChosen && errors.Is(res.Err, requests.ErrNotFetched):
		// An ordinary attempt: the band moves on.
		row.Attempts++
		row.Failures = 0
		row.LastAt = now
		// Still silent after the first new search: no other soon.
		still := false
		if row.LastResult == requests.ResultSilent {
			last, err := s.Store.ItemSearch(ctx, req.ID, row.Season, row.Episode)
			if err != nil {
				return false, err
			}
			still = len(last.Silent) > 0
		}
		row.LastResult, row.LastNote = "not_found", res.Note
		if res.Silence != nil || still {
			row.LastResult = requests.ResultSilent
		}
		next, ok := pol.Next(row.AirAt, row.AnchorAt, now)
		if !ok && row.LastResult == requests.ResultSilent && now.Before(pol.Reference(row.AirAt, row.AnchorAt).Add(pol.DailyFor)) {
			ok = true // once more, with the daily band over: what is there is taken before giving up
		}
		if res.ToChoose > 0 {
			// Found, for the person to choose: only to keep the list fresh.
			row.LastResult = requests.ResultToChoose
			if later := now.Add(requests.ToChooseEvery); ok && next.Before(later) {
				next = later
			}
		}
		row.NextAt = next
		e.Action = "nessuna release, prossima ricerca " + next.Format("2006-01-02 15:04")
		if res.ToChoose > 0 {
			e.Action = "da scegliere, prossima ricerca " + next.Format("2006-01-02 15:04")
		}
		if !ok {
			s.suspend(ctx, &row, req, res.Note)
			e.Action = NoteSuspended
		}
		e.Row = row
		log.Info("automatic search found nothing", "next", next, "suspended", !ok)
		if res.Silence != nil && ok {
			row.LastNote = res.Silence.Note(next, now)
			e.Row = row
		}
		if err := s.saveSearched(ctx, read, row); err != nil {
			return false, err
		}
		if res.Silence != nil && ok {
			s.noteSilent(ctx, row, *res.Silence, now)
			return false, nil
		}
		if row.Episode > 0 && res.Status == requests.ItemNotFound {
			if s.overLimitPack(ctx, req, row.Season, log) {
				e.Action += "; inviato il pacchetto sopra il limite"
			}
		}
		return false, nil

	default:
		// Failed, or qBittorrent refused the release: temporary, not an attempt.
		cause := "failed"
		note := res.Note
		if res.Status == requests.ItemChosen {
			cause = "refused"
		}
		e.Action = s.failure(ctx, &row, pol, now, cause, note)
		e.Row = row
		return true, s.saveSearched(ctx, read, row)
	}
}

// failure records a search that could not be done: errors in a row go up, the
// attempts and the time of the last search stay, and the next try is soon.
func (s *Scheduler) failure(ctx context.Context, row *store.Schedule, pol schedule.Policy, now time.Time, result, note string) string {
	row.Failures++
	row.LastResult, row.LastNote = result, note
	next, ok := pol.NextAfterFailure(row.AirAt, row.AnchorAt, now)
	row.NextAt = next
	s.log().Warn("automatic search could not be done", "request", row.RequestID, "season", row.Season, "episode", row.Episode,
		"failures", row.Failures, "retry_at", next, "reason", note)
	// qBittorrent refusing the same item again and again is not going away
	// by itself: say so loudly, at the eleventh time and once a day after.
	if result == "refused" && row.Failures > RefusedWarnAfter && (row.Failures-RefusedWarnAfter-1)%48 == 0 {
		s.log().Error("the downloader keeps refusing the release of an item", "request", row.RequestID, "season", row.Season, "episode", row.Episode,
			"times_in_a_row", row.Failures, "reason", note)
	}
	if !ok {
		s.suspend(ctx, row, store.Request{ID: row.RequestID}, note)
		return NoteSuspended
	}
	return "non riuscita, riprovo " + next.Format("2006-01-02 15:04")
}

// suspend gives up the automatic search of a row and says so on the item.
func (s *Scheduler) suspend(ctx context.Context, row *store.Schedule, req store.Request, note string) {
	row.State = store.ScheduleSuspended
	row.LastNote = NoteSuspended
	s.log().Warn("automatic search suspended", "request", row.RequestID, "season", row.Season, "episode", row.Episode, "attempts", row.Attempts)
	if row.Episode == 0 && row.Season > 0 {
		return // a pack has no item of its own
	}
	items, err := s.Store.Items(ctx, row.RequestID)
	if err != nil {
		return
	}
	for _, it := range items {
		if it.Season == row.Season && it.Episode == row.Episode && it.State == store.StateNotFound {
			if err := s.Store.SetItem(ctx, row.RequestID, row.Season, row.Episode, it.State, joinNote(it.Note, NoteSuspended)); err != nil {
				s.log().Error("save item note", "err", err)
			}
		}
	}
}

// explain says in Italian what an error of a search means; the error itself
// is in the log.
func explain(err error) string {
	switch {
	case errors.Is(err, requests.ErrAlreadySent):
		return "voce già inviata"
	case errors.Is(err, requests.ErrNoSuchItem):
		return "la voce non esiste più"
	case errors.Is(err, requests.ErrNotPackable):
		return "la stagione non si può scaricare come pacchetto"
	case errors.Is(err, requests.ErrNotBlocked):
		return "il download non è più bloccato"
	}
	return "errore imprevisto (vedi il log)"
}

func joinNote(note, add string) string {
	if note == "" {
		return add
	}
	return note + "; " + add
}

func (s *Scheduler) save(ctx context.Context, row store.Schedule) error {
	return s.Store.SaveSchedule(ctx, row)
}

// saveSearched saves a row after its search, unless somebody wrote it while the
// search went on (read is the row as it was then): the monitor goes on
// meanwhile, and a send that failed (SendFailed) asks for a new search soon,
// or an adoption takes the row away. Then the row stays as they left it. So does
// one with something to choose of a title given back to the program meanwhile: it
// is still due, and the next round takes it.
func (s *Scheduler) saveSearched(ctx context.Context, read, row store.Schedule) error {
	return s.Store.Tx(ctx, func(tx *store.Store) error {
		cur, err := tx.Schedule(ctx, row.RequestID, row.Season, row.Episode)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return err
		}
		if err != nil || !sameRow(cur, read) {
			s.log().Info("row of the schedule changed during its search, left as it is now", "request", row.RequestID, "season", row.Season, "episode", row.Episode, "gone", err != nil)
			return nil
		}
		if row.LastResult == requests.ResultToChoose {
			if req, err := tx.Request(ctx, row.RequestID); err != nil || !req.ByHand {
				return err
			}
		}
		return tx.SaveSchedule(ctx, row)
	})
}

// sameRow reports whether two readings of a row are the same, to the second.
func sameRow(a, b store.Schedule) bool {
	for _, t := range [][2]time.Time{{a.AirAt, b.AirAt}, {a.AnchorAt, b.AnchorAt}, {a.LastAt, b.LastAt}, {a.NextAt, b.NextAt}} {
		if t[0].Unix() != t[1].Unix() {
			return false
		}
	}
	return a.Attempts == b.Attempts && a.Failures == b.Failures && a.State == b.State && a.LastResult == b.LastResult && a.LastNote == b.LastNote && a.Kind == b.Kind
}

// deleteSeason removes the rows of a season: its pack and its episodes.
func (s *Scheduler) deleteSeason(ctx context.Context, requestID int64, season int) error {
	rows, err := s.Store.Schedules(ctx, requestID)
	if err != nil {
		return err
	}
	for _, r := range rows {
		if r.Season == season {
			if err := s.Store.DeleteSchedule(ctx, requestID, r.Season, r.Episode); err != nil {
				return err
			}
		}
	}
	return nil
}

// overLimitPack sends the season pack over the size limit once every aired
// episode of a finished season has been searched without success: a pack over
// the limit is used only when no episode can be found. It reports whether
// the pack was sent.
func (s *Scheduler) overLimitPack(ctx context.Context, req store.Request, season int, log *slog.Logger) bool {
	rows, err := s.Store.Schedules(ctx, req.ID)
	if err != nil {
		return false
	}
	for _, r := range rows {
		switch {
		case r.Kind == store.ScheduleLibrary:
			// An item of the library (D48): not one of the episodes searched.
		case r.Season != season:
		case r.Episode == 0:
		case r.Attempts == 0:
			return false // an episode not searched yet
		}
	}
	res, err := s.Items.SendOverLimitPack(ctx, req.ID, season)
	switch {
	case errors.Is(err, requests.ErrNotPackable):
		return false
	case err != nil && !errors.Is(err, requests.ErrNoSuchItem):
		log.Warn("pack over the limit not sent", "err", err)
		return false
	case err == nil && res.Silence != nil:
		s.seasonWaits(ctx, req.ID, season, res, log)
		return false
	case err != nil, res.Status != requests.ItemSent:
		return false
	}
	log.Info("no episode found: sent the pack over the size limit", "release", res.Pick.Release.Title)
	if res.Pick.Episode > 0 {
		return true // the rows of its episodes go at the next round (reconcile)
	}
	if err := s.deleteSeason(ctx, req.ID, season); err != nil {
		log.Error("remove the rows of the season", "err", err)
	}
	return true
}

// Restart starts the rows of a request over after a search by hand: that
// moment is the new reference of every row and the last search, so what was
// given up gets another period and the fast band again.
func (s *Scheduler) Restart(ctx context.Context, requestID int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	req, err := s.Store.Request(ctx, requestID)
	if err != nil {
		return err
	}
	rows, err := s.Store.Schedules(ctx, requestID)
	if err != nil {
		return err
	}
	now := s.now()
	pol := s.policy(req)
	choices, err := (&requests.Service{Store: s.Store}).ToChoose(ctx, req)
	if err != nil {
		return err
	}
	for _, row := range rows {
		if row.Kind == store.ScheduleLibrary {
			continue // a library row is not restarted by a search of the request (D48)
		}
		if row.LastResult == requests.ResultNotFetched {
			// A pack being tried again (packFetchRetries): its next try
			// stays, and so does the wait of the episodes.
			continue
		}
		row.AnchorAt, row.LastAt, row.Attempts, row.Failures = now, now, 0, 0
		row.State, row.LastResult, row.LastNote = store.ScheduleActive, "manual", "ricerca a mano"
		next, ok := pol.Next(row.AirAt, now, now)
		row.NextAt = next
		if c, choose := choices[requests.ItemKey{Season: row.Season, Episode: row.Episode}]; choose && ok {
			row.LastResult, row.LastNote = requests.ResultToChoose, c.Note()
			if later := now.Add(requests.ToChooseEvery); next.Before(later) {
				row.NextAt = later
			}
			err := s.Store.Tx(ctx, func(tx *store.Store) error {
				if req, err := tx.Request(ctx, requestID); err != nil {
					return err
				} else if !req.ByHand { // given back to the program meanwhile
					row.LastResult, row.LastNote, row.NextAt = "manual", "ricerca a mano", now
				}
				return tx.SaveSchedule(ctx, row)
			})
			if err != nil {
				return err
			}
			continue
		}
		if !ok {
			row.State = store.ScheduleSuspended
		}
		w, err := s.silentByHand(ctx, row)
		if err != nil {
			return err
		}
		if w != nil && ok {
			s.waitSilent(&row, now, *w)
		}
		if err := s.Store.SaveSchedule(ctx, row); err != nil {
			return err
		}
		if w != nil && ok {
			s.noteSilent(ctx, row, *w, now)
		}
	}
	return nil
}

func rowLess(a, b store.Schedule) bool {
	if a.RequestID != b.RequestID {
		return a.RequestID < b.RequestID
	}
	if a.Season != b.Season {
		return a.Season < b.Season
	}
	return a.Episode < b.Episode
}
