package scheduler

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/manuwazhere/eminenza/internal/release"
	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/store"
)

// The library rows (D48): when AUTO_UPGRADE is on, each library item held by
// an imported grab of a known resolution below 1080p has a row of the kind
// library in the schedule, with the key of the grab (the movie 0/0, an
// episode, or the season 0 episode for a pack; a grab that holds several
// episodes has the key of its first, and one that gave only some of them the
// first it has: requests.LibraryEpisode), and its next search an interval after
// the last one (after the import, for a new row). The round searches it again
// for a better release and replaces the item as D36 does.

// UpgradeEveryDefault is the interval between two searches of a library item
// when the scheduler is not given one (AUTO_UPGRADE_INTERVAL_HOURS: a week).
const UpgradeEveryDefault = 168 * time.Hour

// The LastResult of a library row (never "refused": nothing is refused).
const (
	ResultLibraryChecked = "library_checked" // searched; nothing better, or not applied (the note says)
	ResultLibraryFailed  = "library_failed"  // the search could not be done
	// ResultLibraryRetry: searched again for the quality of its title, in bands
	// and also with AUTO_UPGRADE off (requests/retry.go); the note says for what.
	ResultLibraryRetry = "library_retry"
)

// TextLibraryNext is the line of a library row on the status page and in the
// command line, before the date.
const TextLibraryNext = "in libreria: prossima ricerca di una versione migliore (1080p o più): "

// ActionLibraryOpenPartial is the action of a library row whose item has an
// automatic replacement that gave only some of its episodes (partial): it is
// not closed by the rounds and the item is not searched until a person acts.
const ActionLibraryOpenPartial = "sostituzione automatica ferma: ha dato solo una parte degli episodi, la voce non si cerca"

// Actions of a library row of a round.
const (
	actionLibraryOpenBusy  = "sostituzione automatica in corso: la voce non si cerca"
	actionLibraryNotClosed = "sostituzione automatica aperta non chiudibile ora: la voce non si cerca in questo giro"
	actionLibraryGone      = "rimossa: la voce non è più in libreria"
)

// Upgrader is what a Processor can do besides the ordinary searches, for the
// library rows: the replacement of an item (requests.Service.UpgradeItem)
// and the closing of an automatic replacement left open
// (requests.Service.CloseUpgrade). It is optional: a Processor without it
// (a test double) leaves the library rows alone.
type Upgrader interface {
	UpgradeItem(ctx context.Context, requestID int64, season, episode int) (requests.UpgradeResult, error)
	CloseUpgrade(ctx context.Context, requestID, grabID int64) (closed bool, err error)
}

// LibraryEntry is a row of the library in a Report.
type LibraryEntry struct {
	Request  store.Request
	Row      store.Schedule // after the round
	New      bool           // not in the table yet: in a dry run, what the first round would add
	Due      bool
	Selected bool
	Searched bool
	Result   *requests.UpgradeResult
	Err      error
	Action   string
	// Full: a ceiling of the replacement is full (one under way, or two in
	// the last 24 hours): the other library rows of the round are not tried.
	Full bool
}

// libRow is a library row of the table, as reconcileLibrary leaves it.
type libRow struct {
	Row store.Schedule
	New bool
}

func (s *Scheduler) upgradeEvery() time.Duration {
	if s.UpgradeEvery > 0 {
		return s.UpgradeEvery
	}
	return UpgradeEveryDefault
}

// reconcileLibrary makes the library rows match the grabs and returns them,
// in order of request, season and episode. With AUTO_UPGRADE off there are
// only those of the titles marked 2160p (retryAt): the others are deleted. A row is kept while its item is held
// by an imported grab or by a replaced one waiting for its swap (the library
// still has its files), and while the item is below 1080p with a known
// resolution. The next search of every row is recomputed from the interval of
// now, so a new interval moves them all. With persist false nothing is written.
func (s *Scheduler) reconcileLibrary(ctx context.Context, now time.Time, persist bool, reqs map[int64]store.Request) ([]libRow, error) {
	all, err := s.Store.Schedules(ctx, 0)
	if err != nil {
		return nil, err
	}
	existing := map[key]store.Schedule{}
	for _, row := range all {
		existing[key{row.RequestID, row.Season, row.Episode}] = row
	}
	keep := map[key]bool{}
	var out []libRow

	grabs, err := s.Store.LibraryGrabs(ctx)
	if err != nil {
		return nil, err
	}
	if s.AutoUpgrade || slices.ContainsFunc(grabs, func(g store.Grab) bool { return g.SearchedAgain() }) {
		times, err := s.Store.GrabImportTimes(ctx)
		if err != nil {
			return nil, err
		}
		// The latest grab of an item holds it.
		latest := map[key]store.Grab{}
		for _, g := range grabs {
			if _, ok := reqs[g.RequestID]; !ok {
				continue
			}
			if g.Season == 0 && g.Episode > 0 {
				continue // a special is searched by hand only: never a library row
			}
			episode, ok, err := requests.LibraryEpisode(ctx, s.Store, g)
			if err != nil {
				return nil, err
			}
			if !ok {
				continue // the episodes it gave cannot be read: it is never replaced
			}
			latest[key{g.RequestID, g.Season, episode}] = g // oldest first: the last wins
		}
		every := s.upgradeEvery()
		for k, g := range latest {
			row, have := existing[k]
			retryAt, retry, err := s.retryAt(ctx, reqs[k.request], g, row, now)
			if err != nil {
				return nil, err
			}
			if g.SearchedAgain() && !retry && persist {
				if err := s.Store.SetGrabSilent(ctx, g.ID, nil, ""); err != nil {
					return nil, err
				}
			}
			r := release.Parse(g.Title).Quality.Resolution
			better := s.AutoUpgrade && r > 0 && r < requests.UpgradeMinResolution
			if !better && !retry {
				continue
			}
			if have && row.Kind != store.ScheduleLibrary {
				continue // an item of the request has this key: it is not ours to take
			}
			isNew := !have
			if isNew {
				last := times[g.ID]
				if last.IsZero() {
					last = now
				}
				row = store.Schedule{RequestID: k.request, Season: k.season, Episode: k.episode, AnchorAt: now, LastAt: last, State: store.ScheduleActive, Kind: store.ScheduleLibrary}
			} else if row.LastAt.IsZero() {
				row.LastAt = times[g.ID]
				if row.LastAt.IsZero() {
					row.LastAt = now
				}
			}
			next, was := row.LastAt.Add(every), row
			if retry {
				if !better || retryAt.Before(next) {
					next = retryAt
				}
				if g.State != store.GrabReplaced { // else its replacement is on its way, and the row says so
					row.LastResult, row.LastNote = ResultLibraryRetry, requests.RetryText(g)
				}
			} else if row.LastResult == ResultLibraryRetry {
				row.LastResult, row.LastNote = ResultLibraryChecked, ""
			}
			if isNew || !row.NextAt.Equal(next) || row.LastResult != was.LastResult || row.LastNote != was.LastNote {
				row.NextAt = next
				if persist {
					if err := s.Store.SaveSchedule(ctx, row); err != nil {
						return nil, err
					}
				}
			}
			keep[k] = true
			out = append(out, libRow{Row: row, New: isNew})
		}
	}
	for k, row := range existing {
		if row.Kind == store.ScheduleLibrary && !keep[k] && persist {
			if err := s.Store.DeleteSchedule(ctx, row.RequestID, row.Season, row.Episode); err != nil {
				return nil, err
			}
		}
	}
	slices.SortFunc(out, func(a, b libRow) int {
		switch {
		case rowLess(a.Row, b.Row):
			return -1
		case rowLess(b.Row, a.Row):
			return 1
		}
		return 0
	})
	return out, nil
}

// retryAt is when g, the download of a library item, is searched next for the
// quality of its title (requests/retry.go), and whether it still is. row is the
// one it has, zero when there is none. A new row is of a download never searched
// again, but the one that took the place of another: that search was the last.
func (s *Scheduler) retryAt(ctx context.Context, req store.Request, g store.Grab, row store.Schedule, now time.Time) (time.Time, bool, error) {
	if !g.SearchedAgain() {
		return time.Time{}, false, nil
	}
	grabs, err := s.Store.Grabs(ctx, req.ID)
	if err != nil {
		return time.Time{}, false, err
	}
	g.SilentSince = requests.LastSend(grabs, g)
	pol := s.policy(req)
	if !requests.Retried(req, g, pol, now) {
		return time.Time{}, false, nil
	}
	if row.Kind == store.ScheduleLibrary && row.Failures > 0 && row.NextAt.After(now) {
		return row.NextAt, true, nil
	}
	var searched time.Time
	if row.Kind == store.ScheduleLibrary && (row.Attempts > 0 || row.LastResult == requests.ResultLibraryReplacing) {
		searched = row.LastAt
	}
	if g.Method == requests.MethodUpgrade && searched.Before(g.SentAt) {
		searched = g.SentAt
	}
	at := requests.RetryAt(g, pol, searched)
	return at, requests.Retried(req, g, pol, at), nil
}

// stillLibraryDue reloads the row of e and reports whether it is still a
// library row to be searched.
func (s *Scheduler) stillLibraryDue(ctx context.Context, e *LibraryEntry, now time.Time) (bool, error) {
	cur, err := s.Store.Schedule(ctx, e.Row.RequestID, e.Row.Season, e.Row.Episode)
	if errors.Is(err, store.ErrNotFound) {
		e.Action = ActionGone
		return false, nil
	}
	if err != nil {
		return false, err
	}
	e.Row = cur
	if cur.Kind != store.ScheduleLibrary || cur.State != store.ScheduleActive || cur.NextAt.After(now) {
		return false, nil
	}
	return true, nil
}

// upgradeLibrary does the round's work for a library row that is due: it
// closes an automatic replacement of the item that stayed open (blocked, held
// or its torrent gone), then searches the item again for a better release
// and replaces it. searched is whether the indexers were asked (or could not
// be); stop is true when the round should end; a non-nil error is the
// cancellation of ctx.
func (s *Scheduler) upgradeLibrary(ctx context.Context, e *LibraryEntry) (searched, stop bool, err error) {
	up, ok := s.Items.(Upgrader)
	if !ok {
		return false, false, nil
	}
	row, req := e.Row, e.Request
	read := row
	log := s.log().With("request", req.ID, "title", req.Title, "season", row.Season, "episode", row.Episode)
	item := store.Grab{Season: row.Season, Episode: row.Episode}

	grabs, err := s.Store.Grabs(ctx, req.ID)
	if err != nil {
		return false, false, err
	}
	for _, g := range grabs {
		if g.Method != requests.MethodUpgrade || !requests.SameUpgradeItem(g, item) {
			continue
		}
		switch g.State {
		case store.GrabStalled, store.GrabHeld, store.GrabMissing:
			// Left open: closed now, so that the item is searched again.
			closed, cerr := up.CloseUpgrade(ctx, req.ID, g.ID)
			if ctx.Err() != nil {
				return false, true, ctx.Err()
			}
			if cerr != nil && !errors.Is(cerr, requests.ErrTorrentChecking) {
				log.Error("automatic replacement left open not closed", "grab", g.ID, "err", cerr)
			}
			if cerr != nil || !closed {
				e.Action = actionLibraryNotClosed
				return false, false, nil
			}
			log.Info("automatic replacement left open closed by the round", "grab", g.ID)
		case store.GrabPartial:
			if !requests.UpgradeStopped(g) {
				continue // imported in place of the old one
			}
			e.Action = ActionLibraryOpenPartial
			return false, false, nil
		case store.GrabReserved, store.GrabDownloading, store.GrabCompleted:
			e.Action, e.Full = actionLibraryOpenBusy, !requests.GroupWaiting(g)
			return false, false, nil
		}
	}

	// Every row of the season waits for the same download: told from here, with
	// no lock taken and nothing written round after round (UpgradeItem looks again).
	if row.LastResult == ResultLibraryRetry && requests.SeasonBusy(grabs, item, s.now()) {
		e.Action = requests.RetrySeasonBusy
		return false, false, nil
	}

	log.Info("automatic search of a library item")
	res, uerr := up.UpgradeItem(ctx, req.ID, row.Season, row.Episode)
	if ctx.Err() != nil {
		log.Info("automatic search of a library item canceled")
		return true, true, ctx.Err()
	}
	e.Result, e.Err = &res, uerr
	now := s.now()
	switch {
	case errors.Is(uerr, requests.ErrNoSuchItem):
		log.Info("library row no longer applies, removed", "reason", uerr)
		e.Action = actionLibraryGone
		return false, false, s.Store.DeleteSchedule(ctx, req.ID, row.Season, row.Episode)
	case errors.Is(uerr, requests.ErrSearchStopped):
		log.Info("automatic search of a library item stopped by a delete of the request")
		e.Action = ActionStopped
		return false, false, nil
	case uerr != nil:
		log.Error("automatic search of a library item failed", "err", uerr)
		e.Action = "errore: " + explain(uerr)
		s.libraryFailure(ctx, &row, now, e.Action)
		e.Row = row
		return true, true, s.saveSearched(ctx, read, row)
	}

	e.Searched = res.Searched
	switch res.Status {
	case requests.UpgradeSent:
		// The adoption took the row away (markAdopted); the round rebuilds
		// the row from the new release if it is still below 1080p.
		e.Action = res.Note
		return true, false, nil
	case requests.UpgradeWaits:
		e.Action, e.Full = res.Note, res.Ceiling
		return false, false, nil
	case requests.UpgradeFailed:
		e.Action = "ricerca non riuscita, riprovo più tardi"
		log.Warn("automatic search of a library item could not be done", "reason", res.Note)
		s.libraryFailure(ctx, &row, now, res.Note)
		e.Row = row
		return true, true, s.saveSearched(ctx, read, row)
	}
	// An ordinary search: a week (the interval) to the next one, whatever
	// came of it; the note says why nothing was replaced.
	row.Attempts++
	row.Failures = 0
	row.LastAt = now
	row.LastResult, row.LastNote = ResultLibraryChecked, res.Note
	row.NextAt = now.Add(s.upgradeEvery())
	again := store.Grab{Season: row.Season, Silent: res.Silent, SilentSince: res.SilentSince, Untaken: res.Untaken}
	if res.Retry && again.SearchedAgain() {
		at, ok, err := s.retryAt(ctx, req, again, row, now)
		if err != nil {
			return true, true, err
		}
		if ok && (!res.Below || at.Before(row.NextAt)) {
			row.NextAt = at
		}
	}
	e.Row = row
	if res.Retry && !again.SearchedAgain() && !res.Below {
		e.Action = res.Note + "; hanno risposto tutti gli indexer: non si cerca più"
		log.Info("item of a title marked 2160p not searched again: every indexer answered", "status", res.Status, "found", res.Found, "note", res.Note)
		return res.Searched, false, s.Store.DeleteSchedule(ctx, req.ID, row.Season, row.Episode)
	}
	e.Action = res.Note + "; prossima ricerca " + row.NextAt.Format("2006-01-02 15:04")
	log.Info("automatic search of a library item done", "status", res.Status, "found", res.Found, "note", res.Note, "next", row.NextAt)
	return res.Searched, false, s.saveSearched(ctx, read, row)
}

// libraryFailure records on a library row a search that could not be done:
// the next try is after SEARCH_RETRY_MINUTES, and the last search stays.
func (s *Scheduler) libraryFailure(ctx context.Context, row *store.Schedule, now time.Time, note string) {
	row.Failures++
	row.LastResult, row.LastNote = ResultLibraryFailed, note
	retry := s.Episode.Retry
	if retry <= 0 {
		retry = 30 * time.Minute
	}
	row.NextAt = now.Add(retry)
}
