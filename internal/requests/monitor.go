package requests

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/release"
	"github.com/manuwazhere/eminenza/internal/scoring"
	"github.com/manuwazhere/eminenza/internal/search"
	"github.com/manuwazhere/eminenza/internal/store"
)

// DefaultStallAfter is STALL_HOURS when not set.
const DefaultStallAfter = 6 * time.Hour

// DefaultCheckEvery is MONITOR_INTERVAL when not set.
const DefaultCheckEvery = 5 * time.Minute

// stalled reports whether a download gets no data: stalled, or a magnet
// still fetching its metadata. Paused, queued and checking torrents are not
// stalled: they wait on purpose.
func stalled(s download.State) bool { return s == download.StateStalled || s == download.StateMeta }

// fetchingMeta reports whether a magnet is still fetching its metadata. No
// piece is known yet, so availability says nothing: STALL_HOURS alone makes
// it blocked.
func fetchingMeta(s download.State) bool { return s == download.StateMeta }

// paused reports whether a torrent was stopped on purpose (qBittorrent 5
// says stopped, 4.x says paused). It is waiting, not stalled, and not gone;
// the stall clock restarts when it runs again.
func paused(s download.State) bool { return s == download.StatePaused }

// queued: a download waiting for its turn in the downloader's queue. Like a
// pause, it is no stall however long it waits: the stall clock starts again
// when it leaves the queue.
func queued(s download.State) bool { return s == download.StateQueued }

// QueuedNote is the note of a grab whose torrent waits in the queue.
const QueuedNote = "in coda"

// Event kinds.
const (
	EventStalled   = "stalled"  // blocked, no alternative: the torrent stays
	EventResumed   = "resumed"  // a blocked or missing torrent moves again
	EventReplaced  = "replaced" // blocked torrent removed with its files, release discarded
	EventSent      = "sent"     // the alternative sent in its place
	EventSendError = "send_error"
	EventCompleted = "completed"
	EventMissing   = "missing" // no longer in qBittorrent
	EventImported  = "imported"
	EventImportErr = store.EventImportError
	// EventRemoveFailed: a torrent replaced by hand could not be removed
	// from qBittorrent; it stays there, to remove by hand.
	EventRemoveFailed = "remove_failed"
	// EventFilesKept: a torrent replaced by hand was removed without its
	// files, because the new torrent uses the same ones.
	EventFilesKept = "files_kept"
)

// settling reports whether a torrent at 100% is not done: qBittorrent is
// checking its files or moving them to their final folder. Importing then
// would read the files from the place they are leaving.
func settling(s download.State) bool { return s == download.StateSettling }

// Check is what the monitor saw and did for one torrent.
type Check struct {
	Grab        store.Grab        // as saved after the check
	Torrent     *download.Torrent // nil when not in qBittorrent
	Action      string            // in Italian
	Replacement *store.Grab       // the grab sent in place of a blocked one
}

// CheckReport is one round of the monitor.
type CheckReport struct {
	Checks []Check
	// Busy are the grabs of requests that were busy (a search sending, an
	// adoption, a deletion): left to the next round.
	Busy    []store.Grab
	Orphans []download.Torrent // in our category but grabbed by no request: never touched
	// Refilling: files missing from the library are on their way (refill.go).
	Refilling bool
}

// Check reads the torrents of the app's category from qBittorrent and updates
// the grabs the monitor follows: progress, completion, blocked downloads.
//
// A download is blocked when its state is stalled, it has not progressed for
// StallAfter and its availability is below 1. A blocked torrent is replaced
// only when an accepted alternative exists among the releases of the last
// search (no new search here): then it is removed with its partial files, its
// release discarded for good and the alternative sent. Otherwise it stays as
// it is, marked stalled, and is checked again on the next round.
//
// With dryRun nothing is saved, removed or sent. Each grab is looked at under
// the lock of its request, taken without waiting: a busy request (a search
// sending, an adoption, a deletion) is left to the next round, in Busy.
//
// The files of the alternatives are fetched after the round, one at a time
// and with no lock held (seek.go): here, before Check returns, or by RunSeeks
// when there is a queue (Seeks). Until then the blocked download stays as it
// is, and the rounds leave it alone.
func (s *Service) Check(ctx context.Context, dryRun bool) (CheckReport, error) {
	rep, seeks, err := s.round(ctx, dryRun)
	for _, w := range seeks {
		if s.Seeks != nil {
			s.Seeks.put(w)
			continue
		}
		c, left, serr := s.runSeek(ctx, w)
		switch {
		case serr != nil:
			if err == nil {
				err = serr
			}
		case left:
			rep.Checks[w.check].Action = "cambiato durante la ricerca dell'alternativa"
		default:
			rep.Checks[w.check] = c
		}
	}
	return rep, err
}

// round is one look at every grab; seeks are the blocked ones that wait for
// the file of an alternative.
func (s *Service) round(ctx context.Context, dryRun bool) (rep CheckReport, seeks []*seek, err error) {
	s.checkMu.Lock()
	defer s.checkMu.Unlock()
	s.forgetTouched()

	if !dryRun {
		// Before any way out: a round that does not come to refill stops its time.
		s.refillRound++
		// Before the grabs are read: a swap cut halfway changes the state of
		// its new grab (committed: imported), and no import of a grab with a
		// journal may start (D36).
		if err := s.recoverSwaps(ctx); err != nil {
			return rep, nil, err
		}
	}
	grabs, err := s.Store.ActiveGrabs(ctx)
	if err != nil {
		return rep, nil, err
	}
	if !dryRun {
		s.forgetCompleted(grabs)
	}
	torrents, err := s.Torrents.List(ctx)
	if err != nil {
		if !dryRun {
			s.forgetLooks()
		}
		return rep, nil, fmt.Errorf("list torrents: %w", err)
	}
	if !dryRun {
		if err := s.settleReserved(ctx, torrents); err != nil {
			return rep, nil, err
		}
		s.finishReplacements(ctx)
	}
	followed := map[int]bool{} // indexes of torrents some active grab matched
	for _, g := range grabs {
		var t *download.Torrent
		for i := range torrents {
			if torrents[i].Has(g.IDs()...) {
				t = &torrents[i]
				followed[i] = true
				break
			}
		}
		if s.isTouched(g.ID) {
			continue // replaced by a grab checked before it in this round (D42)
		}
		if s.Seeking(g.ID) {
			rep.Checks = append(rep.Checks, Check{Grab: g, Torrent: t, Action: seekingNote})
			continue
		}
		unlock, ok := s.Store.RequestLocks().TryLock(g.RequestID)
		if !ok {
			rep.Busy = append(rep.Busy, g)
			s.log().Debug("request busy, its torrent is checked on the next round", "request", g.RequestID, "hash", g.InfoHash)
			continue
		}
		// Under the lock, before acting: the grab read above may have been
		// changed or closed since by another action (an adoption, a
		// revival, the cancel of a replacement), and the list of torrents
		// may be older than that change. Such a grab is left as that action
		// left it, and seen again on the next round.
		same, err := s.unchangedGrab(ctx, g)
		if err != nil {
			unlock()
			return rep, seeks, err
		}
		if !same {
			unlock()
			s.log().Debug("grab changed since the round read it, checked on the next round", "request", g.RequestID, "grab", g.ID, "hash", g.InfoHash)
			continue
		}
		w := &seek{check: len(rep.Checks)}
		c, err := s.checkLocked(ctx, g, t, dryRun, w)
		if err == nil && s.startSeek(w, c) {
			seeks = append(seeks, w)
		}
		unlock()
		if err != nil {
			return rep, seeks, err
		}
		rep.Checks = append(rep.Checks, c)
	}
	if !dryRun && importedIn(rep.Checks) {
		// A grab was imported in this round: an old torrent that waited for
		// that import (D36, D42) goes now, not at the round after. The same
		// finishReplacement, so the same decisions; the first pass above
		// stays for the others.
		s.finishReplacements(ctx)
	}
	if !dryRun {
		s.setAsideStuck(ctx, torrents)
		if rep.Refilling, err = s.refill(ctx); err != nil {
			return rep, seeks, err
		}
		if err := s.reopenLost(ctx); err != nil {
			return rep, seeks, err
		}
		if err := s.expireGroups(ctx); err != nil {
			return rep, seeks, err
		}
	}
	for i, t := range torrents {
		if followed[i] {
			continue
		}
		ids, err := s.Store.RequestsWithHashes(ctx, t.IDs()...)
		if err != nil {
			return rep, seeks, err
		}
		if len(ids) == 0 {
			rep.Orphans = append(rep.Orphans, t)
			s.log().Debug("orphan torrent in our category, not touched", "hash", t.Hash, "name", t.Name)
		}
	}
	return rep, seeks, nil
}

// unchangedGrab reads the grab again, under the lock of its request, and
// reports whether it is still followed by the monitor and its row is the
// one read at the start of the round. A grab gone is not an error: it is
// skipped as a changed one.
func (s *Service) unchangedGrab(ctx context.Context, read store.Grab) (bool, error) {
	cur, err := s.Store.Grab(ctx, read.ID)
	if errors.Is(err, store.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("read again grab %d of request %d: %w", read.ID, read.RequestID, err)
	}
	return cur.State.Active() && sameGrabRow(cur, read), nil
}

// sameGrabRow reports whether two readings of a grab have the same row.
func sameGrabRow(a, b store.Grab) bool {
	return a.ID == b.ID && a.RequestID == b.RequestID && a.Season == b.Season && a.Episode == b.Episode &&
		a.ReleaseID == b.ReleaseID && a.InfoHash == b.InfoHash && a.Title == b.Title && a.Indexer == b.Indexer &&
		a.Size == b.Size && a.Score == b.Score && a.Quality == b.Quality && a.Method == b.Method && a.SentAt.Equal(b.SentAt) &&
		a.State == b.State && a.Progress == b.Progress && a.ProgressAt.Equal(b.ProgressAt) && a.CheckedAt.Equal(b.CheckedAt) &&
		a.Note == b.Note && slices.Equal(a.ExtraHashes, b.ExtraHashes) && a.RemovePending == b.RemovePending &&
		a.NoAltSearches == b.NoAltSearches && slices.Equal(a.Gives, b.Gives) && a.SetAside == b.SetAside &&
		slices.Equal(a.Silent, b.Silent) && a.SilentSince.Equal(b.SilentSince) && a.Untaken == b.Untaken
}

// importedIn reports whether one of the checks left its grab imported or
// partial: the condition under which checkLocked finishes a request, and the
// one for the second pass of finishReplacements.
func importedIn(checks []Check) bool {
	return slices.ContainsFunc(checks, func(c Check) bool {
		return c.Grab.State == store.GrabImported || c.Grab.State == store.GrabPartial
	})
}

// checkLocked checks a grab under the lock of its request; a request whose
// last download was just imported may be finished.
func (s *Service) checkLocked(ctx context.Context, g store.Grab, t *download.Torrent, dry bool, w *seek) (Check, error) {
	if !dry && wrongItem(g) {
		var err error
		if g, err = s.rightItem(ctx, g, s.log().With("request", g.RequestID, "grab", g.ID, "release", g.Title)); err != nil {
			return Check{Grab: g, Torrent: t}, fmt.Errorf("grab %d of request %d: %w", g.ID, g.RequestID, err)
		}
	}
	c, err := s.checkGrab(ctx, g, t, dry, w)
	if err != nil {
		return c, fmt.Errorf("check torrent %s of request %d: %w", g.InfoHash, g.RequestID, err)
	}
	if (c.Grab.State == store.GrabImported || c.Grab.State == store.GrabPartial) && !dry {
		if _, err := MarkFinished(ctx, s.Store, s.log(), g.RequestID); err != nil {
			return c, err
		}
	}
	return c, nil
}

// notLooked is the time, before now, in which the monitor did not see a grab
// in the downloader: nobody knows whether it progressed, so it is no stall.
//
// It is so when the app was not running or the downloader could not be read:
// asked at the first look of this process and at the first after a reading
// that failed (forgetLooks), and 0 when the last look is no older than three
// rounds (CheckEvery), so that neither the rounds nor a quick restart move the
// stall clock. A grab blocked already was found so by a look: it stays blocked.
//
// It is so, too, from each look to the next while the torrent (t) is gone from
// the downloader, up to the look that finds it back.
func (s *Service) notLooked(g store.Grab, t *download.Torrent, now time.Time, dry bool) time.Duration {
	s.seenMu.Lock()
	looked := s.looked[g.ID]
	if !looked && !dry {
		if s.looked == nil {
			s.looked = map[int64]bool{}
		}
		s.looked[g.ID] = true
	}
	s.seenMu.Unlock()
	last := g.CheckedAt
	if last.IsZero() {
		last = g.ProgressAt // sent, and never looked at
	}
	away := now.Sub(last)
	if t == nil || g.State == store.GrabMissing {
		return max(away, 0)
	}
	if looked || g.State == store.GrabStalled {
		return 0
	}
	every := s.CheckEvery
	if every <= 0 {
		every = DefaultCheckEvery
	}
	if away > 3*every {
		return away
	}
	return 0
}

// forgetLooks makes the next look at every grab a first one (notLooked): the
// downloader could not be read.
func (s *Service) forgetLooks() {
	s.seenMu.Lock()
	defer s.seenMu.Unlock()
	clear(s.looked)
}

func (s *Service) stallAfter() time.Duration {
	if s.StallAfter > 0 {
		return s.StallAfter
	}
	return DefaultStallAfter
}

// checkGrab checks one grab. The count of the searches of a blocked pack or
// of one whose torrent is gone without an alternative (no_alt_searches, D42)
// goes back to 0 as soon as the grab is no longer in the state it counted:
// the torrent moves again, comes back, or the grab leaves.
//
// It fetches nothing: w holds the files had for a blocked grab, and is told
// the one that is wanted (seek.go).
func (s *Service) checkGrab(ctx context.Context, g store.Grab, t *download.Torrent, dry bool, w *seek) (Check, error) {
	was, count := g.State, g.NoAltSearches
	if !dry {
		log := s.log().With("request", g.RequestID, "grab", g.ID, "release", g.Title)
		undone, note, ok, again := s.judgeUpgrade(ctx, g, t, log)
		if ok {
			return Check{Grab: undone, Torrent: t, Action: note}, nil
		}
		left, ok, unjudged := s.judgeMagnet(ctx, g, t, log)
		if ok {
			return Check{Grab: left, Torrent: t, Action: left.Note}, nil
		}
		if !again && !unjudged { // what it has inside would be written before it is judged
			g = s.lookInside(ctx, g, t, log)
		}
	}
	c, err := s.checkGrabState(ctx, g, t, dry, w)
	if err == nil && !dry && count > 0 && c.Grab.ID == g.ID && c.Grab.State != was {
		err = s.Store.SetNoAltSearches(ctx, g.ID, 0)
	}
	if err == nil && !dry && c.Grab.Method == MethodUpgrade && inTheLibrary(c.Grab) && was != c.Grab.State {
		// The replacement has arrived (here, whoever checks the grab: the
		// monitor, the first check of an adoption, a refresh): the library row
		// stops saying that it is on its way.
		err = s.clearReplacingNotes(ctx, c.Grab)
	}
	return c, err
}

func (s *Service) checkGrabState(ctx context.Context, g store.Grab, t *download.Torrent, dry bool, w *seek) (Check, error) {
	now := s.now()
	prev := toldState(g)
	c := Check{Torrent: t}
	log := s.log().With("request", g.RequestID, "grab", g.ID, "hash", g.InfoHash, "release", g.Title)

	if g.State == store.GrabHeld {
		// Before t == nil: a held pack gone from the client is discarded at
		// once, not a missing torrent (D42), and a held one present is
		// never rewritten as blocked nor replaced by the search of blocked
		// downloads.
		return s.checkHeld(ctx, g, t, log, dry)
	}

	if away := s.notLooked(g, t, now, dry); away > 0 {
		if t != nil {
			log.Info("the download was not seen for a while (app off, downloader not readable or torrent gone): that time is no stall", "not_looked", away.Round(time.Minute).String())
		}
		g.ProgressAt = g.ProgressAt.Add(away)
		if g.ProgressAt.After(now) {
			g.ProgressAt = now
		}
	}

	if t == nil && prev == store.GrabMissing && !dry {
		if gone, err := s.largerGone(ctx, g, log); err != nil || gone {
			c.Grab, c.Action = s.grabNow(ctx, g), largerGoneNote
			return c, err
		}
	}
	if t == nil {
		g.State, g.Note = store.GrabMissing, "non è più fra i download"
		if err := s.mayChoose(ctx, g.RequestID, ByProgram); errors.Is(err, ErrChoiceByHand) {
			g.Note = missingByHandNote
		} else if err != nil {
			return c, err
		}
		c.Action = g.Note
		if prev != store.GrabMissing {
			log.Warn("torrent no longer in the downloader")
			s.event(ctx, g, EventMissing, "torrent non più fra i download: "+g.Title, dry)
		}
		c.Grab = g
		return c, s.saveGrab(ctx, g, dry)
	}

	if g.AddHashes(t.IDs()...) {
		log.Info("learned more hashes of the torrent", "hashes", g.IDs())
	}
	log = log.With("name", t.Name, "state", t.Detail, "progress", t.Progress, "availability", t.Availability,
		"seeds", t.NumSeeds, "last_activity", unixTime(t.LastActivity))
	if t.Progress > g.Progress {
		g.ProgressAt = now
	}
	g.Progress = t.Progress

	if t.Conflict {
		return s.conflicted(ctx, g, t, prev, log, dry, w)
	}

	if t.Invalid {
		// A magnet whose metadata came with files outside its folder: it
		// can never go on. Blocked at once, without waiting for STALL_HOURS:
		// its release is discarded for good (not for one adopted by hand,
		// never replaced), the next one replaces it as for a blocked one,
		// and the torrent goes never with its files (replace). With no
		// alternative it stays, blocked, as a blocked one: the search of
		// the blocked downloads takes it up again. Removing it at once would
		// leave a grab with no torrent, which the next round calls missing
		// and the search of the blocked downloads no longer takes up.
		if g.Method != MethodAdopted && !dry {
			if err := discardGrab(ctx, s.Store, g, invalidNote); err != nil {
				return c, err
			}
		}
		return s.blocked(ctx, g, t, prev, invalidNote, log, dry, w)
	}

	if t.State == download.StateError {
		// The downloader reports an error (qBittorrent: missingFiles, error):
		// not complete and not imported, even at 100%, since its files may
		// not be there. It waits for the error to go, with a note, and it is
		// no stall however long it waits (the disk of the downloads not
		// there): the stall clock starts again when the error goes.
		note := "file mancanti o errore del client"
		if t.Detail != "" {
			note += " (" + t.Detail + ")"
		}
		if g.Note != note {
			log.Warn("torrent in error: not complete and not imported", "detail", t.Detail)
		}
		g.State, g.Note, g.ProgressAt = store.GrabDownloading, note, now
		c.Action = note
		c.Grab = g
		return c, s.saveGrab(ctx, g, dry)
	}
	if t.Progress >= 1 && (settling(t.State) || t.Checking) {
		// Complete, but the client is still moving or checking the files
		// (the engine checks its pieces paused or queued too: Checking):
		// whether it is complete is not known yet, nothing is imported or
		// marked complete. It is looked at again at the next round, which
		// is soon while it counts as a download in progress.
		g.State, g.Note = store.GrabDownloading, ""
		c.Action = "in completamento (" + t.Detail + ")"
		log.Info("download at 100% but the client is not done with the files", "client_state", t.Detail, "checking", t.Checking)
		c.Grab = g
		return c, s.saveGrab(ctx, g, dry)
	}
	if t.Progress >= 1 {
		g.State = store.GrabCompleted
		c.Action = "scaricato"
		if prev != store.GrabCompleted {
			g.Note = ""
			log.Info("download completed")
			if !s.laterSeasonOfPack(ctx, g) {
				s.event(ctx, g, EventCompleted, "download completato: "+g.Title, dry)
			}
			s.noteCompleted(g, now)
		}
		if s.Library != nil {
			g, c.Action = s.importGrab(ctx, g, t, log, dry)
			if inTheLibrary(g) && prev != store.GrabImported && !dry {
				// How long the import waited for the monitor: the reason for MONITOR_ACTIVE_SECONDS.
				if seen, ok := s.takeCompleted(g); ok {
					log.Info("imported", "seconds_since_completed_seen", int(now.Sub(seen).Seconds()))
				} else {
					log.Info("imported", "seconds_since_completed_seen", "unknown (completed before this process saw it)")
				}
			}
		}
		c.Grab = g
		return c, s.saveGrab(ctx, g, dry)
	}

	if paused(t.State) {
		g.State, g.Note, g.ProgressAt = store.GrabDownloading, "in pausa", now
		c.Action = "in pausa"
		if prev == store.GrabStalled || prev == store.GrabMissing {
			log.Info("download paused")
			s.event(ctx, g, EventResumed, "torrent in pausa: "+g.Title, dry)
		}
		c.Grab = g
		return c, s.saveGrab(ctx, g, dry)
	}

	if queued(t.State) {
		g.State, g.Note, g.ProgressAt = store.GrabDownloading, QueuedNote, now
		c.Action = QueuedNote
		if prev == store.GrabStalled || prev == store.GrabMissing {
			log.Info("download queued")
			s.event(ctx, g, EventResumed, "torrent in coda: "+g.Title, dry)
		}
		c.Grab = g
		return c, s.saveGrab(ctx, g, dry)
	}

	idle := now.Sub(g.ProgressAt)
	log = log.With("idle", idle.Round(time.Minute).String(), "stall_after", s.stallAfter().String())
	if !stalled(t.State) || idle <= s.stallAfter() || (!fetchingMeta(t.State) && t.Availability >= 1) {
		g.State, g.Note = store.GrabDownloading, ""
		c.Action = "in download"
		if prev == store.GrabStalled || prev == store.GrabMissing {
			log.Info("download moving again")
			s.event(ctx, g, EventResumed, "di nuovo in download: "+g.Title, dry)
		}
		c.Grab = g
		return c, s.saveGrab(ctx, g, dry)
	}

	// Blocked.
	blocked := fmt.Sprintf("fermo da %s, availability %.2f", humanDuration(idle), t.Availability)
	if fetchingMeta(t.State) {
		blocked = fmt.Sprintf("metadati non ricevuti da %s", humanDuration(idle))
	}
	return s.blocked(ctx, g, t, prev, blocked, log, dry, w)
}

// upgradeNoAltWhy is why a blocked grab of the automatic replacement (D48)
// looks for no alternative: the search of its interval is the alternative.
const upgradeNoAltWhy = "sostituzione automatica: nessuna alternativa"

// conflictNote says why a torrent stopped by the engine because its files
// would land on another torrent's is a send that failed
// (download.Torrent.Conflict).
const conflictNote = "i suoi file finirebbero su file che non sono suoi"

// conflicted handles a torrent the engine stopped because its files would
// land on another torrent's (a magnet: found when its metadata came). A send
// that failed, never a release at fault: with an accepted alternative it
// is replaced at once as a blocked one, its release not discarded; with
// none it goes, without its files, its grab too, and the item is a search
// that could not be done (SendFailed: the next search after
// SEARCH_RETRY_MINUTES, which may find the same release again). A torrent
// adopted by hand is never replaced nor removed: it stays, blocked.
func (s *Service) conflicted(ctx context.Context, g store.Grab, t *download.Torrent, prev store.GrabState, log *slog.Logger, dry bool, w *seek) (Check, error) {
	c := Check{Torrent: t}
	if g.Method == MethodAdopted || g.Method == MethodUpgrade || errors.Is(s.mayChoose(ctx, g.RequestID, ByProgram), ErrChoiceByHand) {
		// Nor is anything of a title by hand (message 684). An automatic replacement (D48) is never removed with its grab
		// either: its voice is searched again at the interval, not here.
		return s.blocked(ctx, g, t, prev, conflictNote, log, dry, w)
	}
	alts, why, err := s.alternatives(ctx, g, log)
	if err != nil {
		return c, err
	}
	if len(alts) > 0 {
		c, done, err := s.replace(ctx, g, t, prev, alts, conflictNote, false, log, dry, w)
		if err != nil || done {
			return c, err
		}
		why = cmp.Or(c.Action, "nessuna alternativa scaricabile")
	}
	note := "invio non riuscito: " + conflictNote + "; " + why + "; si riprova più tardi"
	c.Action = note
	if dry {
		c.Grab = g
		return c, nil
	}
	if _, err := dispose(ctx, s.Torrents, t.Hash, SeedState{}, false, log, "torrent in conflict gone, release kept, no alternative",
		"reason", why); err != nil {
		log.Warn("torrent in conflict not removed, tried again at the next round", "err", err)
		g.State, g.Note = store.GrabStalled, "bloccato: "+conflictNote+"; rimozione non riuscita: "+removeReason(err)
		c.Grab, c.Action = g, g.Note
		return c, s.saveGrab(ctx, g, dry)
	}
	if err := s.Store.DeleteGrab(ctx, g.ID); err != nil {
		return c, err
	}
	if err := s.reopenItems(ctx, g, store.StateChosen, note); err != nil {
		log.Error("save item state", "err", err)
	}
	s.event(ctx, g, EventSendError, fmt.Sprintf("invio di %s non riuscito: %s; torrent tolto senza file, release non scartata", g.Title, conflictNote), dry)
	if s.SendFailed != nil {
		episodes := []int{g.Episode}
		if g.Episode > 0 {
			episodes = GrabEpisodes(g)
		}
		s.SendFailed(ctx, g.RequestID, g.Season, episodes, note)
	}
	return c, nil
}

// invalidNote says why a torrent with files outside its folder, or onto
// another torrent's files, is blocked (download.Torrent.Invalid).
const invalidNote = "torrent non valido: i suoi file uscirebbero dalla sua cartella o finirebbero sui file di un altro torrent"

// blocked replaces a blocked grab with the best alternative, or keeps it
// blocked with the reason; prev is its state before this round.
func (s *Service) blocked(ctx context.Context, g store.Grab, t *download.Torrent, prev store.GrabState, blocked string, log *slog.Logger, dry bool, w *seek) (Check, error) {
	c := Check{Torrent: t}
	hand := s.mayChoose(ctx, g.RequestID, ByProgram)
	if hand != nil && !errors.Is(hand, ErrChoiceByHand) {
		return c, hand
	}
	if useless, err := s.uselessNow(ctx, g); err != nil {
		return c, err
	} else if useless && !dry && hand == nil {
		c.Grab, c.Action = s.dropUseless(ctx, g, true, log)
		return c, nil
	}
	alts, why, err := s.alternatives(ctx, g, log)
	if err != nil {
		return c, err
	}
	if len(alts) > 0 {
		c, done, err := s.replace(ctx, g, t, prev, alts, blocked, true, log, dry, w)
		if err != nil || done {
			return c, err
		}
		why = cmp.Or(c.Action, "nessuna alternativa scaricabile")
	}
	g.State, g.Note = store.GrabStalled, "bloccato: "+blocked+"; "+why
	c.Action = g.Note
	if prev != store.GrabStalled {
		log.Warn("download blocked, kept in the downloader", "reason", why)
		s.event(ctx, g, EventStalled, "download bloccato ("+blocked+"), resta fra i download: "+why, dry)
	} else {
		log.Info("download still blocked", "reason", why)
	}
	c.Grab = g
	return c, s.saveGrab(ctx, g, dry)
}

// alternatives returns the releases that may replace a blocked grab, best
// first: the accepted releases of the last search for its item, not
// discarded and never grabbed. A season pack is replaced by a pack only, and
// by one over the size limit only if the blocked one was over it too. An
// episode release only by one with every episode of the blocked one. A
// torrent adopted by hand is never replaced. When there are none, why says
// so in Italian.
func (s *Service) alternatives(ctx context.Context, g store.Grab, log *slog.Logger) (alts []store.FoundRelease, why string, err error) {
	if g.Method == MethodAdopted {
		return nil, "torrent adottato a mano: non viene mai sostituito", nil
	}
	if g.Method == MethodUpgrade {
		return nil, upgradeNoAltWhy, nil
	}
	if err := s.mayChoose(ctx, g.RequestID, ByProgram); errors.Is(err, ErrChoiceByHand) {
		return nil, byHandAltWhy, nil
	} else if err != nil {
		return nil, "", err
	}
	ids, err := s.Store.RequestsWithHashes(ctx, g.IDs()...)
	if err != nil {
		return nil, "", err
	}
	if others := slices.DeleteFunc(ids, func(id int64) bool { return id == g.RequestID }); len(others) > 0 {
		return nil, fmt.Sprintf("torrent condiviso con la richiesta %d, non rimosso", others[0]), nil
	}
	episode, err := SearchedEpisode(ctx, s.Store, g)
	if err != nil {
		return nil, "", err
	}
	found, err := s.Found(ctx, g.RequestID, g.Season, episode)
	if err != nil {
		return nil, "", err
	}
	if len(found) == 0 {
		log.Info("no saved search to pick an alternative from")
		return nil, "nessuna ricerca salvata", nil
	}
	discarded, err := s.Store.Discarded(ctx, g.RequestID)
	if err != nil {
		return nil, "", err
	}
	grabs, err := s.Store.Grabs(ctx, g.RequestID)
	if err != nil {
		return nil, "", err
	}
	// A release is known by its ID, which is its hash or a "guid:" when the
	// indexer gave none: what was grabbed or discarded is compared by both,
	// so the same torrent from another indexer is not an alternative to
	// itself.
	grabbed := map[string]bool{}
	for _, gr := range grabs {
		grabbed[gr.ReleaseID] = true
		for _, id := range gr.IDs() {
			grabbed[id] = true
		}
	}
	known := func(m map[string]bool, f store.FoundRelease) bool {
		return m[f.ReleaseID] || (f.InfoHash != "" && m[strings.ToLower(f.InfoHash)])
	}
	req, err := s.Store.Request(ctx, g.RequestID)
	if err != nil {
		return nil, "", err
	}
	// The last packs (splitPacks) are the alternatives of one of them only.
	last := lastFound(found, req.Quality, func(f store.FoundRelease) bool { return known(discarded, f) || known(grabbed, f) })
	blockedLast := lastFound(found, req.Quality, func(store.FoundRelease) bool { return false })[g.ReleaseID]
	// The blocked download (stalled, or about to be) and the ones blocked
	// before: a twin of one of them with no info hash is the same torrent
	// (twin.go).
	twins, err := blockedCopies(ctx, s.Store, g.RequestID)
	if err != nil {
		return nil, "", err
	}
	size := g.Size
	for _, f := range found {
		if size <= 0 && f.ReleaseID == g.ReleaseID {
			size = f.Size
		}
	}
	twins = append(twins, search.Copy{Title: g.Title, Size: size})
	var v *seasonView
	need, wanted := GrabEpisodes(g), g.Episode
	if g.Season > 0 {
		if v, err = s.viewWithout(ctx, g); err != nil {
			return nil, "", err
		}
		// The episodes other downloads hold are not needed (choice.go).
		if g.Episode > 0 {
			need = slices.DeleteFunc(need, func(e int) bool { return len(v.holders([]int{e}, "")) > 0 })
			if len(need) == 0 {
				return nil, "le sue puntate ci sono già", nil
			}
			if !slices.Contains(need, wanted) {
				wanted = need[0]
			}
		}
	}
	others := 0
	for _, f := range found {
		switch {
		case f.Status != store.FoundAccepted, known(discarded, f), known(grabbed, f):
			continue
		case g.Season > 0 && g.Episode == 0 && last[f.ReleaseID] && !blockedLast:
			continue
		case g.Episode > 0 && !coversAll(release.Parse(f.Title), g.Season, need):
			continue
		case search.BlockedTwin(f.Title, f.InfoHash, f.Size, twins):
			log.Info("twin of a blocked download skipped: the same torrent", "release", f.Title, "indexer", f.Indexer)
			continue
		}
		if v != nil {
			// Before the blocked torrent is touched: it would go for a
			// release that cannot be sent (leftForNow).
			p := pickFor(g.Season, wanted, f)
			err := (&run{Service: s, req: req}).fits(ctx, p, v)
			if err == nil && g.Episode == 0 && p.fit.group == fitWorse {
				// The last choice: the pack is held first, and the episodes
				// searched (D42).
				err = errors.New("a pack worse than what the season has")
			}
			if err != nil {
				others++
				log.Info("alternative left for this time", "alternative", f.Title, "reason", err.Error())
				continue
			}
		}
		alts = append(alts, f)
	}
	age := s.now().Sub(found[0].FoundAt)
	log.Info("looked for an alternative in the last search", "search_age", age.Round(time.Minute).String(),
		"searched_at", found[0].FoundAt, "found", len(found), "alternatives", len(alts))
	if len(alts) == 0 && others > 0 {
		return nil, otherEpisodeAltNote, nil
	}
	if len(alts) == 0 {
		return nil, fmt.Sprintf("nessuna alternativa accettata nell'ultima ricerca (di %s fa)", humanDuration(age)), nil
	}
	if v != nil {
		sorted := make([]store.FoundRelease, 0, len(alts))
		for _, i := range v.ordered(len(alts), wanted, func(i int) *Pick { return pickFor(g.Season, wanted, alts[i]) }) {
			sorted = append(sorted, alts[i])
		}
		alts = sorted
	}
	return s.answered(ctx, req, g.Season, episode, alts)
}

// viewWithout is the season of the download g as if g were not there: what a
// release to take its place is chosen for.
func (s *Service) viewWithout(ctx context.Context, g store.Grab) (*seasonView, error) {
	req, err := s.Store.Request(ctx, g.RequestID)
	if err != nil {
		return nil, err
	}
	return (&run{Service: s, req: req, auto: true}).viewOf(ctx, g.Season, g.ID)
}

// uselessNow reports whether every episode of g, an automatic download not
// complete, is held by others smaller than it: a larger release whose missing
// episodes came another way. A larger one still on its way does not count: it
// is decided when it is complete.
func (s *Service) uselessNow(ctx context.Context, g store.Grab) (bool, error) {
	if g.Season <= 0 || byHand(g) || g.Method == MethodUpgrade {
		return false, nil
	}
	v, err := s.viewWithout(ctx, g)
	if err != nil {
		return false, err
	}
	eps := GrabEpisodes(g)
	if g.Episode == 0 {
		// Every episode aired, not those the request owed alone: a pack sent
		// by «Cerca ora» is for the ones that came out since too.
		saved, err := s.Store.Episodes(ctx, g.RequestID)
		if err != nil {
			return false, err
		}
		for _, e := range saved {
			if e.Season == g.Season && e.Episode > 0 && EpisodeAired(e, s.now()) {
				eps = append(eps, e.Episode)
			}
		}
	}
	mine := holdingOf(g)
	v.grabs = slices.DeleteFunc(v.grabs, func(o store.Grab) bool {
		return !mine.has(holdingOf(o)) || holdingOf(o).has(mine)
	})
	return len(eps) > 0 && !slices.ContainsFunc(eps, func(e int) bool { return len(v.holders([]int{e}, "")) == 0 }), nil
}

func coversAll(info release.Info, season int, episodes []int) bool {
	for _, e := range episodes {
		if !info.Covers(season, e) {
			return false
		}
	}
	return true
}

// replace sends the first alternative that can be fetched in place of a
// blocked grab. One whose file is not in w is asked for there (seek.want) and
// the grab stays blocked, with its note: done is true, and the check is made
// again with the file (runSeek). The blocked torrent is removed, with its partial files, only
// once the alternative's .torrent or magnet is in hand. done is false when
// no alternative could be fetched, or the ones fetched are torrents the
// request has or discarded (c.Action says so): then nothing changed.
// With discard false (a torrent in conflict, conflicted) the release of the
// grab is not discarded: only this send failed.
func (s *Service) replace(ctx context.Context, g store.Grab, t *download.Torrent, prev store.GrabState, alts []store.FoundRelease, blocked string, discard bool, log *slog.Logger, dry bool, w *seek) (c Check, done bool, err error) {
	c = Check{Torrent: t}
	req, err := s.Store.Request(ctx, g.RequestID)
	if err != nil {
		return c, false, err
	}
	if req.ByHand { // meanwhile: before the blocked torrent is touched
		c.Action = byHandAltWhy
		return c, false, nil
	}
	r := &run{Service: s, req: req, dry: dry, auto: true}
	var view *seasonView
	if g.Season > 0 {
		if view, err = s.viewWithout(ctx, g); err != nil {
			return c, false, err
		}
	}
	if !dry && w.asked == 0 && s.waitsForRetry(g, alts) {
		return c, false, nil
	}
	for _, f := range alts {
		if w.failed[f.ReleaseID] {
			continue
		}
		pick := pickOf(g, f)
		if view != nil {
			if g.Episode > 0 && len(view.holders([]int{g.Episode}, "")) > 0 {
				pick = pickFor(g.Season, firstFree(view, GrabEpisodes(g)), f)
			}
			if err := r.fits(ctx, pick, view); err != nil {
				continue // told by alternatives
			}
			if pick.fit.group >= fitLarger && len(w.failed) > 0 {
				break // one that touches nothing is there: its file is waited for
			}
		}
		if dry {
			g.Note = fmt.Sprintf("bloccato: %s; verrebbe sostituito da %s", blocked, f.Title)
			c.Grab, c.Action = g, g.Note
			return c, true, nil
		}
		payload, had := w.files[f.ReleaseID]
		if !had {
			if len(w.failed) >= maxDownloadTries || w.asked >= maxFilesTried {
				break
			}
			if s.fileLimit(w.spent) <= 0 {
				log.Warn("no more alternatives tried for now", "err", errFilesTime)
				break
			}
			w.want, w.wantID = pick, f.ReleaseID
			note := seekingNote
			if prev == store.GrabStalled {
				note = seekingAgainNote
			}
			g.State, g.Note = store.GrabStalled, "bloccato: "+blocked+"; "+note
			c.Grab, c.Action = g, g.Note
			return c, true, s.saveGrab(ctx, g, dry)
		}
		// Which torrent it is comes out only now, for a release found with
		// no hash: one that cannot be sent is left before the blocked
		// torrent is touched, or that one would go for nothing (or for
		// itself, from scratch).
		ids := torrentIDs(pick.Release, payload)
		if len(ids) == 0 {
			w.fail(f.ReleaseID)
			log.Warn("no info hash in the alternative, trying the next one", "alternative", pick.Release)
			continue
		}
		why, err := s.knownTorrent(ctx, g.RequestID, ids)
		if err != nil {
			return c, false, err
		}
		if why != "" {
			w.known++
			log.Info("alternative skipped: its torrent is one the request has or discarded", "alternative", pick.Release, "reason", why)
			if err := s.Store.Discard(ctx, g.RequestID, f.ReleaseID, f.Title, why); err != nil {
				return c, false, err
			}
			continue
		}

		if err := r.lookAgain(ctx, pick, payload, g.ID); leftForNow(err) {
			log.Info("alternative left, its files looked at", "alternative", pick.Release, "reason", err.Error())
			continue
		} else if err != nil {
			return c, false, err
		}

		// The alternative is in hand: the blocked torrent goes, with its
		// partial files only as filesVerdict decides (inside QBT_SAVE_PATH,
		// no other torrent in the same place; Delete checks again that it
		// is in our category). With no one in front, a complete one below
		// the minimum ratio of the engine is never removed by force: it
		// seeds on to the minimum (disposal.go).
		withFiles, why := filesVerdict(ctx, s.Torrents, s.SavePath, *t, nil, log)
		seed := seedDecision(s.Torrents, *t, true, RetireInBackground)
		gone := "blocked torrent gone, release discarded"
		if !discard {
			gone = "torrent in conflict gone, release kept"
		}
		done, err := dispose(ctx, s.Torrents, t.Hash, seed, withFiles, log, gone,
			"content_path", t.ContentPath, "save_path", s.SavePath, "alternative", pick.Release, "alternative_score", f.Score, "alternative_quality", f.Quality)
		if done.kept {
			withFiles, why = false, keptMeanwhile
		}
		if errors.Is(err, ErrTorrentChecking) {
			// Whether it is complete is not known yet (with the engine a
			// blocked torrent is never being checked: a guard). Nothing is
			// discarded or sent, nothing counts as a failure, and the next
			// round looks again; told once.
			note := "bloccato: " + blocked + "; " + checkingNote
			if g.Note != note {
				log.Info("blocked torrent being checked: nothing decided until the check is over")
			}
			g.State, g.Note = store.GrabStalled, note
			c.Grab, c.Action = g, g.Note
			return c, true, s.saveGrab(ctx, g, dry)
		}
		if err != nil {
			// Not ours any more, gone, or qBittorrent failing: nothing is
			// discarded or sent, and the next round tries again.
			log.Warn("blocked torrent not removed, alternative not sent", "err", err, "not_ours", errors.Is(err, download.ErrNotOurs))
			g.Note = "bloccato: " + blocked + "; rimozione non riuscita: " + removeReason(err)
			g.State, c.Grab, c.Action = store.GrabStalled, g, g.Note
			return c, true, s.saveGrab(ctx, g, dry)
		}
		reason := blockedReason + blocked
		if discard {
			if err := discardGrab(ctx, s.Store, g, reason); err != nil {
				return c, true, err
			}
		}
		removed := "rimosso con i file parziali"
		switch {
		case done.retired && done.completed:
			removed = "lasciato a seminare fino al minimo di rapporto (completato nel frattempo)"
		case done.retired:
			removed = "lasciato a seminare fino al minimo di rapporto (" + seed.seedText(t.Progress) + ")"
		case !withFiles:
			removed = "rimosso senza toccare i file (" + why + ")"
		}
		g.State, g.Note = store.GrabReplaced, "bloccato ("+blocked+"), "+removed+" e sostituito da "+f.Title
		if !discard {
			g.Note = "invio non riuscito (" + blocked + "), " + removed + " e sostituito da " + f.Title
		}
		if err := s.saveGrab(ctx, g, dry); err != nil {
			return c, true, err
		}
		if discard {
			s.event(ctx, g, EventReplaced, fmt.Sprintf("bloccato (%s): %s, release scartata per sempre: %s", blocked, removed, g.Title), dry)
		} else {
			s.event(ctx, g, EventSendError, fmt.Sprintf("invio non riuscito (%s): %s, release non scartata: %s", blocked, removed, g.Title), dry)
		}
		c.Grab, c.Action = g, g.Note

		// What the blocked one was to replace in the library is for the
		// alternative to replace: nobody chose it, so it is saved with it.
		ng, err := r.add(ctx, pick, payload, func(ctx context.Context, tx *store.Store, ng store.Grab) error {
			if ng.Season != g.Season {
				return nil
			}
			if err := s.inheritIn(ctx, tx, g, ng); err != nil {
				return err
			}
			// The alternative may hold more than the blocked one did, or less:
			// a choice by hand of some episodes, and the pack of the season.
			sent := ng
			sent.State = store.GrabDownloading // only reserved until the downloader takes it, or it is taken back
			if err := packHoldsIn(ctx, tx, sent); err != nil {
				return err
			}
			return settleSeasonIn(ctx, tx, log, ng.RequestID, ng.Season, alternativeLacksNote, s.now())
		})
		if err != nil {
			note := sendNote(err)
			log.Error("cannot send the alternative", "alternative", pick.Release, "err", err)
			if errors.Is(err, ErrItemCovered) {
				// Covered meanwhile (an adoption by hand): the item is done,
				// but of several episodes only those of that grab.
				if g.Episode > 0 {
					err = s.reopenItems(ctx, g, store.StateChosen, note)
				} else {
					// Of a season the downloads there may hold only some.
					err = s.Store.Tx(ctx, func(tx *store.Store) error {
						return settleSeasonIn(ctx, tx, log, g.RequestID, g.Season, notGivenNote, s.now())
					})
				}
				if err != nil {
					log.Error("save item state", "err", err)
				}
				return c, true, nil
			}
			s.event(ctx, g, EventSendError, fmt.Sprintf("invio di %s non riuscito: %s", f.Title, sendNote(err)), dry)
			if err := s.reopenItems(ctx, g, store.StateChosen, note); err != nil {
				log.Error("save item state", "err", err)
			}
			return c, true, nil
		}
		c.Replacement = &ng
		s.event(ctx, ng, EventSent, fmt.Sprintf("inviata al posto della release bloccata: %s (%s, %+d punti)", f.Title, f.Quality, f.Score), dry)
		return c, true, nil
	}
	if len(w.failed) > 0 {
		s.noteNotHad(g, alts)
	}
	if w.known > 0 && len(w.failed) == 0 {
		c.Action = "le alternative trovate sono torrent già scartati o già scaricati"
	}
	return c, false, nil
}

// alternativeLacksNote is the note of an episode of a blocked download that
// the one sent in its place does not have.
const alternativeLacksNote = "da cercare di nuovo: il download bloccato l'aveva, quello inviato al suo posto no"

// discardGrab discards the release of a grab for good, by its ID and by every
// hash of its torrent: found again from another indexer, with or without
// the hash, it is never proposed again.
func discardGrab(ctx context.Context, st *store.Store, g store.Grab, reason string) error {
	for _, id := range append([]string{g.ReleaseID}, g.IDs()...) {
		if id == "" {
			continue
		}
		if err := st.Discard(ctx, g.RequestID, id, g.Title, reason); err != nil {
			return err
		}
	}
	return nil
}

// pickOf rebuilds the release of a saved search result for the item of g.
func pickOf(g store.Grab, f store.FoundRelease) *Pick { return pickFor(g.Season, g.Episode, f) }

// pickFor is pickOfFound for a release sent on its own, as the pack of the
// season when it is one.
func pickFor(season, episode int, f store.FoundRelease) *Pick {
	p := pickOfFound(season, episode, f)
	p.asPack()
	return p
}

// firstFree is the first of eps that no download holds.
func firstFree(v *seasonView, eps []int) int {
	for _, e := range eps {
		if len(v.holders([]int{e}, "")) == 0 {
			return e
		}
	}
	return 0
}

// asPack makes the pick of a pack found for an episode the one of its season.
func (p *Pick) asPack() {
	if e := episodeOf(p.Season, p.Episode, p.Release.Title); e != p.Episode {
		p.Episode, p.For = e, p.Episode
	}
}

// pickOfFound rebuilds the release of a saved search result for an item.
func pickOfFound(season, episode int, f store.FoundRelease) *Pick {
	return &Pick{
		Season: season, Episode: episode,
		Decision: scoring.Decision{Quality: f.Quality, OverLimit: f.OverLimit, Result: scoring.Result{Score: f.Score}},
		Release: indexer.Release{
			Indexer: f.Indexer, Title: f.Title, GUID: f.GUID, InfoHash: f.InfoHash,
			DownloadURL: f.DownloadURL, MagnetURL: f.MagnetURL, Size: f.Size, Seeders: f.Seeders,
		},
	}
}

func (s *Service) saveGrab(ctx context.Context, g store.Grab, dry bool) error {
	if dry {
		return nil
	}
	return s.Store.UpdateGrab(ctx, g)
}

// laterSeasonOfPack reports whether g is the grab of a season of a pack of
// several seasons that has a grab of an earlier one on the same torrent
// (deviation 13): its download is told once, by the first.
func (s *Service) laterSeasonOfPack(ctx context.Context, g store.Grab) bool {
	if g.Season <= 0 || g.Episode != 0 || g.InfoHash == "" {
		return false
	}
	grabs, err := s.Store.Grabs(ctx, g.RequestID)
	if err != nil {
		return false
	}
	return slices.ContainsFunc(grabs, func(o store.Grab) bool {
		return o.ID != g.ID && o.InfoHash == g.InfoHash && o.Episode == 0 && o.Season > 0 && o.Season < g.Season && o.State != store.GrabReplaced
	})
}

func (s *Service) event(ctx context.Context, g store.Grab, kind, msg string, dry bool) {
	if dry {
		return
	}
	if err := s.Store.AddEvent(ctx, store.Event{RequestID: g.RequestID, GrabID: g.ID, Kind: kind, Message: msg}); err != nil {
		s.log().Error("save event", "request", g.RequestID, "kind", kind, "err", err)
	}
}

func unixTime(n int64) time.Time {
	if n <= 0 {
		return time.Time{}
	}
	return time.Unix(n, 0)
}

// humanDuration writes a duration in Italian: "7 ore", "2 giorni", "40 minuti".
func humanDuration(d time.Duration) string {
	switch {
	case d >= 48*time.Hour:
		return fmt.Sprintf("%d giorni", int(d.Hours()/24))
	case d >= 2*time.Hour:
		return fmt.Sprintf("%d ore", int(d.Hours()))
	case d >= time.Hour:
		return "1 ora"
	}
	return fmt.Sprintf("%d minuti", int(d.Minutes()))
}

// seenComplete is when the monitor first saw the torrent of a grab complete,
// with the hash of that grab: the database gives the id of a grab deleted
// with its request to the next grab, which is another download.
type seenComplete struct {
	hash string
	at   time.Time
}

// noteCompleted remembers when a download was first seen complete.
func (s *Service) noteCompleted(g store.Grab, at time.Time) {
	s.seenMu.Lock()
	defer s.seenMu.Unlock()
	if s.completedSeen == nil {
		s.completedSeen = map[int64]seenComplete{}
	}
	if old, ok := s.completedSeen[g.ID]; !ok || old.hash != g.InfoHash {
		s.completedSeen[g.ID] = seenComplete{hash: g.InfoHash, at: at}
	}
}

// takeCompleted returns and forgets when the download of the grab was first
// seen complete; false when it was not seen, or the id was of another grab.
func (s *Service) takeCompleted(g store.Grab) (time.Time, bool) {
	s.seenMu.Lock()
	defer s.seenMu.Unlock()
	seen, ok := s.completedSeen[g.ID]
	delete(s.completedSeen, g.ID)
	return seen.at, ok && seen.hash == g.InfoHash
}

// forgetCompleted keeps only the grabs still followed by the monitor: those
// of a deleted request, failed or replaced are not imported by it, and their
// ids may come back with other grabs.
func (s *Service) forgetCompleted(active []store.Grab) {
	s.seenMu.Lock()
	defer s.seenMu.Unlock()
	if len(s.completedSeen) == 0 {
		return
	}
	keep := make(map[int64]string, len(active))
	for _, g := range active {
		keep[g.ID] = g.InfoHash
	}
	for id, seen := range s.completedSeen {
		if hash, ok := keep[id]; !ok || hash != seen.hash {
			delete(s.completedSeen, id)
		}
	}
}

// Active reports whether a round saw a download in progress: one the monitor
// should look at often, so that its import follows its end closely. A blocked
// download is not one (it is not going anywhere), nor is a torrent that is
// complete and waiting for an import that failed, nor one in error (it waits
// for someone to fix it), nor one queued (it starts when another download
// ends, and that one is in progress). One being checked is, whatever its
// state: the check goes on in the queue too, and its end may be the import.
// A held pack (D42) is not one: the episodes of its season are what is wanted.
func Active(rep CheckReport) bool {
	if len(rep.Busy) > 0 || rep.Refilling {
		return true // not looked at: soon
	}
	for _, c := range rep.Checks {
		switch {
		case c.Torrent != nil && c.Torrent.Checking:
			return true
		case c.Torrent != nil && (c.Torrent.State == download.StateError || queued(c.Torrent.State)):
		case c.Grab.State == store.GrabDownloading:
			return true
		case c.Torrent != nil && c.Torrent.Progress < 1 && c.Grab.State != store.GrabStalled && c.Grab.State != store.GrabHeld:
			return true
		}
	}
	return false
}

// Wake asks the monitor loop to look now: a torrent was just sent, and the
// loop should start watching it closely. It never blocks.
func (s *Service) Wake() {
	select {
	case s.wakeChan() <- struct{}{}:
	default:
	}
}

// Woken is closed-over channel the loop waits on, with the timer.
func (s *Service) Woken() <-chan struct{} { return s.wakeChan() }

func (s *Service) wakeChan() chan struct{} {
	s.wakeOnce.Do(func() { s.wake = make(chan struct{}, 1) })
	return s.wake
}
