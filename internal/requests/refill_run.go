package requests

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/library"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/tmdb"
)

// EventRefill is what was done for a file that was missing from the library.
const EventRefill = "refill"

// refillSearchNote is the note of an item searched again because its file is
// nowhere any more.
const refillSearchNote = "da cercare di nuovo: il file non c'era più, e neanche il suo torrent"

const (
	refillMine  = "nessuno ha più questo torrent: la release l'avevi scelta tu, quindi resto qui ad aspettare. Se vuoi, scegline un'altra"
	refillSome  = "nessuno ha più questo torrent: resto qui ad aspettare, perché altri file dello stesso download ci sono ancora"
	refillStuck = "fermo: "
	// The same word as in the page of the downloads.
	refillPaused = "in pausa"
)

// refill goes on with what the person confirmed (StartRefill), at each round:
// under the lock of its request, every entry is looked at again, and the next
// step is done. Nothing while the data of a copy wait, while a folder is not
// there, nor while one has lost every file and nobody said that it is the right
// one: the disk may be away. going: some go on.
func (s *Service) refill(ctx context.Context) (going bool, _ error) {
	m, restored, err := readRefill(ctx, s.Store)
	if err != nil || restored || len(m.Entries) == 0 {
		return false, err
	}
	all, err := s.allTorrents(ctx)
	if err != nil {
		return false, fmt.Errorf("list torrents: %w", err)
	}
	about := map[int64]bool{}
	for _, e := range m.Entries {
		for _, id := range e.Imports {
			about[id] = true
		}
	}
	folders, err := s.refillFolders(ctx, all, about)
	if err != nil {
		return false, err
	}
	wait := ""
	var found []string // the folders that have a file again
	for _, f := range folders {
		switch {
		case f.Files == 0:
		case f.Gone:
			wait = cmp.Or(wait, fmt.Sprintf("la cartella %s non c'è: forse il disco è staccato", f.Name()))
		case !f.Empty():
			found = append(found, f.Key)
		case !slices.Contains(m.Sure, f.Key):
			wait = cmp.Or(wait, fmt.Sprintf("la cartella %s si è svuotata: forse il disco è staccato", f.Name()))
		}
	}
	isFound := func(k string) bool { return slices.Contains(found, k) }
	if slices.ContainsFunc(m.Sure, isFound) {
		if err := s.Store.Tx(ctx, func(tx *store.Store) error {
			return changeRefill(ctx, tx, func(m *refillMark) { m.Sure = slices.DeleteFunc(m.Sure, isFound) })
		}); err != nil {
			return false, err
		}
	}
	asked := map[string]bool{} // a torrent of more downloads is asked, and resumed, once
	for _, e := range m.Entries {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		if wait != "" {
			if err := s.noteRefill(ctx, e, wait); err != nil {
				return false, err
			}
			continue
		}
		if err := s.refillEntry(ctx, e, all, asked); err != nil {
			if ctx.Err() != nil || errors.Is(err, errRefillStop) {
				return false, err
			}
			s.log().Error("missing file not back: tried again at the next round", "grab", e.Grab, "err", err)
			if err := s.noteRefill(ctx, e, refillErrorText(err)); err != nil {
				return false, err
			}
		}
	}
	if m, _, err = readRefill(ctx, s.Store); err != nil {
		return false, err
	}
	for _, e := range m.Entries {
		if e.Note != "" {
			continue
		}
		g, err := s.Store.Grab(ctx, e.Grab)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return false, err
		}
		// One in the queue starts when another ends, and that one goes on.
		if t := torrentOfIDs(all, g.IDs()); t == nil || t.Checking || asked[t.Hash] || !queued(t.State) {
			return true, nil
		}
	}
	return false, nil
}

// errRefillStop is a stop asked by a test.
var errRefillStop = errors.New("refill stopped")

func (s *Service) refillAt(step string) error {
	if s.refillStep == nil {
		return nil
	}
	if err := s.refillStep(step); err != nil {
		return fmt.Errorf("%w at %s: %w", errRefillStop, step, err)
	}
	return nil
}

func refillErrorText(err error) string {
	switch {
	case errors.Is(err, library.ErrExists):
		return importErrorText(err)
	case errors.Is(err, download.ErrDiskGone):
		return refillDiskGone
	}
	return "non riuscito, riprovo: il motivo è nel log"
}

const refillDiskGone = "il disco dei download non c'era all'avvio: collegalo e riavvia"

// refillStuckText says why the client holds a torrent in error. Its own words
// are for the log.
func refillStuckText(t *download.Torrent) string {
	switch t.Detail {
	case "missing files", "missingFiles":
		return refillStuck + "mancano di nuovo dei file del torrent"
	case "write failed":
		return refillStuck + "il disco non riesce a scrivere"
	case "check failed":
		return refillStuck + "il controllo dei file non è riuscito"
	case "disk missing":
		return refillDiskGone
	}
	return refillStuck + "il torrent è in errore"
}

// saveRefill writes what the round changed of an entry (was, as it was read) and
// nothing else: the person may have confirmed it again meanwhile.
func saveRefill(ctx context.Context, tx *store.Store, was, now refillEntry) error {
	return changeRefill(ctx, tx, func(m *refillMark) {
		i := slices.IndexFunc(m.Entries, was.is)
		if i < 0 {
			return
		}
		e := &m.Entries[i]
		if now.Asked != was.Asked {
			e.Asked = now.Asked
		}
		if now.Started != was.Started {
			e.Started = now.Started
		}
		if now.Note != was.Note {
			e.Note = now.Note
		}
	})
}

// closeRefill takes away an entry that is done; one confirmed again meanwhile for
// other files stays.
func closeRefill(ctx context.Context, tx *store.Store, e refillEntry) error {
	return changeRefill(ctx, tx, func(m *refillMark) {
		m.Entries = slices.DeleteFunc(m.Entries, func(o refillEntry) bool { return o.is(e) && slices.Equal(o.Imports, e.Imports) })
	})
}

// noteRefill says why an entry does not go on ("": it does).
func (s *Service) noteRefill(ctx context.Context, e refillEntry, note string) error {
	if e.Note == note {
		return nil
	}
	now := e
	now.Note = note
	return s.Store.Tx(ctx, func(tx *store.Store) error { return saveRefill(ctx, tx, e, now) })
}

// dropRefill closes an entry, with an event when there is something to say.
func (s *Service) dropRefill(ctx context.Context, e refillEntry, g store.Grab, says string) error {
	delete(s.refillSeen, e.Grab)
	return s.Store.Tx(ctx, func(tx *store.Store) error {
		if says != "" {
			if err := tx.AddEvent(ctx, store.Event{RequestID: g.RequestID, GrabID: g.ID, Kind: EventRefill, Message: says + ": " + g.Title}); err != nil {
				return err
			}
		}
		return closeRefill(ctx, tx, e)
	})
}

func (s *Service) refillEntry(ctx context.Context, e refillEntry, all []download.Torrent, asked map[string]bool) error {
	g, err := s.Store.Grab(ctx, e.Grab)
	if errors.Is(err, store.ErrNotFound) {
		return s.dropRefill(ctx, e, g, "") // the request was deleted
	}
	if err != nil {
		return err
	}
	unlock, ok := s.Store.RequestLocks().TryLock(g.RequestID)
	if !ok {
		t := torrentOfIDs(all, g.IDs())
		// Busy: the next round. Nothing is known against the torrent, its time goes on.
		if seen, ok := s.refillSeen[e.Grab]; ok && seen.round == s.refillRound-1 && t != nil && stalled(t.State) {
			seen.round = s.refillRound
			s.refillSeen[e.Grab] = seen
		}
		return nil
	}
	defer unlock()
	log := s.log().With("request", g.RequestID, "grab", g.ID, "release", g.Title)
	if g, err = s.Store.Grab(ctx, e.Grab); errors.Is(err, store.ErrNotFound) {
		return s.dropRefill(ctx, e, g, "")
	} else if err != nil {
		return err
	}
	grabs, err := s.Store.Grabs(ctx, g.RequestID)
	if err != nil {
		return err
	}
	if coming, err := s.refillComing(ctx, g, grabs); err != nil {
		return err
	} else if coming {
		log.Info("missing files left: something else brings them")
		return s.dropRefill(ctx, e, g, "")
	}
	imports, err := s.Store.Imports(ctx, g.RequestID)
	if err != nil {
		return err
	}
	mine := slices.DeleteFunc(rowsOf(g, imports), func(im store.Import) bool { return !slices.Contains(e.Imports, im.ID) })
	t := torrentOfIDs(all, g.IDs())
	var files []download.File
	if t != nil {
		if files, err = s.filesOf(ctx, t.Hash); err != nil {
			return err
		}
	}
	rows, err := refillRows(mine, t, files, all)
	if err != nil {
		return err
	}
	whole := !slices.ContainsFunc(rows, func(r refillRow) bool { return !r.whole })
	lost, _ := splitRows(rows, func(r refillRow) bool { return r.lost })
	switch {
	case len(lost) == 0 && !e.Asked:
		// They came back by themselves (the disk is on again): nothing to
		// download. One that is another file stays as it is, and it is said.
		if _, other := splitRows(rows, func(r refillRow) bool { return !r.other }); len(other) > 0 {
			return s.dropRefill(ctx, e, g, "nel frattempo in libreria è arrivato un file diverso, che non viene toccato")
		}
		log.Info("missing files are in the library again by themselves")
		return s.dropRefill(ctx, e, g, "")
	case e.Kind == RefillSearch && t == nil:
		every, err := refillRows(rowsOf(g, imports), nil, nil, all)
		if err != nil {
			return err
		}
		return s.refillSearch(ctx, e, g, every, lost, log)
	case e.Kind == RefillSearch:
		return s.dropRefill(ctx, e, g, "il torrent c'è di nuovo, non si cerca: guarda di nuovo i file della libreria")
	case t == nil && e.Kind == RefillFetch:
		return s.dropRefill(ctx, e, g, "il torrent è stato tolto, il file non torna in libreria")
	case t != nil && (t.Invalid || t.Conflict):
		return s.dropRefill(ctx, e, g, refillNotOurs)
	case t != nil && beingChecked(t):
		return s.noteRefill(ctx, e, "")
	}
	ready := !slices.ContainsFunc(rows, func(r refillRow) bool { return !r.ready })
	switch {
	case ready && (t == nil || wholeTorrent(t)), e.Kind == RefillLink && whole:
		return s.refillPlace(ctx, e, g, rows, log)
	case e.Kind == RefillLink:
		return s.dropRefill(ctx, e, g, "il file non c'è più neanche fra i download: guarda di nuovo i file della libreria")
	}
	return s.refillFetch(ctx, e, g, t, files, grabs, imports, lost, asked, log)
}

// refillPlace puts the files in the library, by the same step as an import: one
// that is there already stays (the same bytes) or stops here (others).
func (s *Service) refillPlace(ctx context.Context, e refillEntry, g store.Grab, rows []refillRow, log *slog.Logger) error {
	if s.Library == nil {
		return errors.New("no library")
	}
	defer during(&s.working.imports)()
	if err := s.refillAt("before the links"); err != nil {
		return err
	}
	imports, err := s.Store.Imports(ctx, g.RequestID)
	if err != nil {
		return err
	}
	n, other := 0, 0
	for _, r := range rows {
		it := library.Item{Source: r.source, Dest: r.im.Dest, Season: r.im.Season, Episodes: ImportedEpisodes(r.im), Subtitle: library.IsSubtitle(r.im.Dest), Size: r.im.Size,
			Show: s.refillRoot(r.im.Dest) != s.Library.MoviesDir}
		method, err := s.place(ctx, g, imports, it)
		if errors.Is(err, library.ErrExists) {
			other++
			log.Warn("another file came in the library meanwhile: not touched", "dest", r.im.Dest)
			continue
		}
		if err != nil {
			return err
		}
		if method != "existing" {
			n++
		}
		log.Info("missing file back in the library", "source", r.source, "dest", r.im.Dest, "method", method)
		if err := s.refillAt("link"); err != nil {
			return err
		}
	}
	says := ""
	switch {
	case other > 0:
		says = fmt.Sprintf("di nuovo in libreria: %d file; per %d c'è già un file diverso, che non viene toccato", n, other)
	case n > 0:
		says = fmt.Sprintf("di nuovo in libreria: %d file", n)
	}
	return s.dropRefill(ctx, e, g, says)
}

// refillFetch asks the torrent its data again, once, and waits for it. Its place
// in the queue is the one of every download (TORRENT_MAX_ACTIVE).
func (s *Service) refillFetch(ctx context.Context, e refillEntry, g store.Grab, t *download.Torrent, files []download.File, grabs []store.Grab, imports []store.Import, lost []refillRow, asked map[string]bool, log *slog.Logger) error {
	c, ok := s.Torrents.(download.Controller)
	if !ok {
		return s.dropRefill(ctx, e, g, "")
	}
	if !wholeTorrent(t) && (!e.Asked || !e.Started) {
		// Again, just before the torrent writes: it may have been changed after the plan.
		if edited, err := refillWouldRewrite(t, files); err != nil {
			return err
		} else if edited {
			return s.dropRefill(ctx, e, g, refillEdited)
		}
	}
	was := e
	switch {
	case wholeTorrent(t):
		return nil // its files are not there and the engine has not seen it yet
	case !e.Asked:
		if t.State == download.StateError && !asked[t.Hash] {
			if err := c.Redownload(ctx, t.Hash); err != nil {
				return err
			}
			asked[t.Hash] = true
			log.Info("torrent of missing files downloaded again", "hash", t.Hash)
			if err := s.refillAt("asked"); err != nil {
				return err
			}
		}
		e.Asked, e.Note = true, ""
	case asked[t.Hash]:
		return nil // read before it was asked
	case t.State == download.StateError:
		if e.Note = refillStuckText(t); e.Note != was.Note {
			log.Warn("torrent of missing files in error", "hash", t.Hash, "detail", t.Detail)
		}
	default:
		// Paused as it was when its files were lost: the person wants it now. A
		// pause that comes later is theirs.
		if again := "resume " + t.Hash; !e.Started && paused(t.State) && !asked[again] {
			if err := c.Resume(ctx, t.Hash); err != nil {
				return err
			}
			asked[again] = true
		}
		pausedNow := e.Started && paused(t.State)
		e.Started = true
		if s.refillIdle(g, t) {
			return s.refillNoSources(ctx, e, g, t, grabs, imports, lost, log)
		}
		e.Note = ""
		if pausedNow {
			e.Note = refillPaused
		}
	}
	if e.Asked == was.Asked && e.Started == was.Started && e.Note == was.Note {
		return nil
	}
	return s.Store.Tx(ctx, func(tx *store.Store) error { return saveRefill(ctx, tx, was, e) })
}

// refillIdle reports whether t is blocked, by the rule of the monitor. The time
// counts from when this process saw it first, and only while it could have been
// downloaded: after a round that did not come here (the disk away, the torrent in
// error or being checked, the engine that does not answer) it starts again, and
// so it does after a pause (message 695).
func (s *Service) refillIdle(g store.Grab, t *download.Torrent) bool {
	now := s.now()
	seen, ok := s.refillSeen[g.ID]
	if !ok || seen.round < s.refillRound-1 || t.Progress > seen.progress || !stalled(t.State) || t.Availability >= 1 {
		if s.refillSeen == nil {
			s.refillSeen = map[int64]refillSeen{}
		}
		s.refillSeen[g.ID] = refillSeen{t.Progress, now, s.refillRound}
		return false
	}
	seen.round = s.refillRound
	s.refillSeen[g.ID] = seen
	return now.Sub(seen.at) > s.stallAfter()
}

// refillShared reports whether the torrent t of g is of another download too, of
// its request (grabs) or of another one.
func (s *Service) refillShared(ctx context.Context, g store.Grab, t *download.Torrent, grabs []store.Grab) (bool, error) {
	ids, err := s.Store.RequestsWithHashes(ctx, g.IDs()...)
	if err != nil {
		return false, err
	}
	return len(ids) > 1 || slices.ContainsFunc(grabs, func(o store.Grab) bool { return o.ID != g.ID && t.Has(o.IDs()...) }), nil
}

// refillNoSources: nobody has the torrent any more. A release that the program
// chose becomes an ordinary download that is blocked, and the monitor looks for
// another as for any; one of the person, or with files that are still in the
// library or of other downloads, stays and says it.
func (s *Service) refillNoSources(ctx context.Context, e refillEntry, g store.Grab, t *download.Torrent, grabs []store.Grab, imports []store.Import, lost []refillRow, log *slog.Logger) error {
	hand := s.mayChoose(ctx, g.RequestID, ByProgram)
	if hand != nil && !errors.Is(hand, ErrChoiceByHand) {
		return hand
	}
	if hand != nil || byHand(g) {
		return s.noteRefill(ctx, e, refillMine)
	}
	shared, err := s.refillShared(ctx, g, t, grabs)
	if err != nil {
		return err
	}
	if shared || g.State != store.GrabImported || len(lost) != len(rowsOf(g, imports)) {
		return s.noteRefill(ctx, e, refillSome)
	}
	since := s.refillSeen[g.ID].at
	err = s.Store.Tx(ctx, func(tx *store.Store) error {
		for _, r := range lost {
			if err := tx.ForgetImport(ctx, r.im.ID); err != nil {
				return err
			}
		}
		if g.Method == MethodUpgrade { // there is nothing to replace any more
			if err := tx.SetGrabMethod(ctx, g.ID, "torrent"); err != nil {
				return err
			}
		}
		g.State, g.Progress, g.ProgressAt, g.Note = store.GrabDownloading, t.Progress, since, ""
		if err := tx.UpdateGrab(ctx, g); err != nil {
			return err
		}
		if err := tx.AddEvent(ctx, store.Event{RequestID: g.RequestID, GrabID: g.ID, Kind: EventRefill, Message: "nessuno ha più questo torrent, se ne cerca un altro: " + g.Title}); err != nil {
			return err
		}
		return closeRefill(ctx, tx, e)
	})
	if err != nil {
		return err
	}
	delete(s.refillSeen, g.ID)
	log.Warn("torrent of missing files without sources: an ordinary blocked download from now on")
	return nil
}

// refillSearch forgets the files that are nowhere, and the download they came
// from with them, and puts the title back to search: the scheduler does it at its
// pace, and for a title by hand leaves the release to choose.
func (s *Service) refillSearch(ctx context.Context, e refillEntry, g store.Grab, rows, lost []refillRow, log *slog.Logger) error {
	held, lost := refillHeld(rows, lost)
	gone, back := splitRows(lost, func(r refillRow) bool { return !r.ready })
	if !slices.ContainsFunc(gone, func(r refillRow) bool { return !library.IsSubtitle(r.im.Dest) }) {
		if len(held) > 0 {
			return s.dropRefill(ctx, e, g, refillSubLeft)
		}
		return s.dropRefill(ctx, e, g, "")
	}
	if len(back) > 0 {
		log.Info("some of the missing files are among the downloads again: left to another look", "files", len(back))
	}
	if err := s.refillAt("before the search"); err != nil {
		return err
	}
	now := s.now()
	err := s.Store.Tx(ctx, func(tx *store.Store) error {
		for _, r := range gone {
			if err := tx.ForgetImport(ctx, r.im.ID); err != nil {
				return err
			}
			for _, ep := range append(ImportedEpisodes(r.im), 0) { // the row of a search for a better one goes, it would hold the place of this
				if err := tx.DeleteSchedule(ctx, g.RequestID, g.Season, ep); err != nil && !errors.Is(err, store.ErrNotFound) {
					return err
				}
			}
		}
		imports, err := tx.Imports(ctx, g.RequestID)
		if err != nil {
			return err
		}
		if err := tx.AddEvent(ctx, store.Event{RequestID: g.RequestID, GrabID: g.ID, Kind: EventRefill,
			Message: "il file non c'è più, e neanche il suo torrent: si cerca di nuovo: " + g.Title}); err != nil {
			return err
		}
		if len(held) > 0 {
			if err := tx.AddEvent(ctx, store.Event{RequestID: g.RequestID, GrabID: g.ID, Kind: EventRefill, Message: refillSubLeft + ": " + g.Title}); err != nil {
				return err
			}
		}
		if len(rowsOf(g, imports)) > 0 {
			g.State = store.GrabPartial // it holds the files that are left, and no more
			err = tx.UpdateGrab(ctx, g)
		} else {
			err = tx.DeleteGrab(ctx, g.ID)
		}
		if err != nil {
			return err
		}
		if err := refillReopenIn(ctx, tx, log, g, now); err != nil {
			return err
		}
		return closeRefill(ctx, tx, e)
	})
	if err != nil {
		return err
	}
	log.Info("files nowhere any more: searched again", "files", len(gone))
	return nil
}

// refillReopenIn puts back to search what g held and nobody holds now.
func refillReopenIn(ctx context.Context, tx *store.Store, log *slog.Logger, g store.Grab, now time.Time) error {
	req, err := tx.Request(ctx, g.RequestID)
	if err != nil {
		return err
	}
	if req.Kind != string(tmdb.KindShow) {
		if err := tx.SetItem(ctx, g.RequestID, 0, 0, store.StateRequested, refillSearchNote); err != nil {
			return err
		}
		return tx.AddEvent(ctx, store.Event{RequestID: g.RequestID, Kind: EventReopened, Message: "ricerca riaperta: il film non c'è più"})
	}
	if g.Episode > 0 {
		grabs, err := tx.Grabs(ctx, g.RequestID)
		if err != nil {
			return err
		}
		if err := reopenItemsIn(ctx, tx, log, g, grabs, store.StateRequested, refillSearchNote, now); err != nil {
			return err
		}
	} else {
		if err := settleSeasonIn(ctx, tx, log, g.RequestID, g.Season, refillSearchNote, now); err != nil {
			return err
		}
		eps, err := tx.Episodes(ctx, g.RequestID)
		if err != nil {
			return err
		}
		if !slices.ContainsFunc(eps, func(x store.Episode) bool { return x.Season == g.Season && x.Episode > 0 }) {
			if err := tx.SetItem(ctx, g.RequestID, g.Season, 0, store.StateRequested, refillSearchNote); err != nil {
				return err
			}
		}
	}
	if req, err = tx.Request(ctx, g.RequestID); err != nil {
		return err
	}
	_, err = SettleCompleted(ctx, tx, log, req, now)
	return err
}
