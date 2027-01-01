package requests

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/store"
)

// EventReplaceResumed: a replacement by hand cut halfway (a crash between
// the grab marked replaced and the removal of its torrent) was completed by
// the monitor.
const EventReplaceResumed = "replace_resumed"

// finishReplacements completes, at every round of the monitor (the first
// one at the start too), the replacements by adoption cut halfway: the
// transaction of Adopt marks the old grab replaced with remove_pending set,
// and its torrent is removed after; a crash in between leaves a torrent no
// grab follows, in the category of the app. The mark stays also on purpose,
// when the new torrent has no metadata yet (D38, waitReplaced): then the old
// one waits, stopped, and is removed at a round after the new one has its
// folder, or after the new one went without ever having one. Each is taken
// under the lock of its request (one held: the next round).
//
// The old torrent follows the default decision of a replacement, whatever
// the plan said: complete and below the minimum ratio of the engine it is
// left to seed to it, even if the person had chosen to remove it now
// («-force-now»: that choice is not kept across the crash, and the default
// never loses data; decided with the user on 16 November). Its files go as
// filesVerdict decides, those of the new torrent kept.
func (s *Service) finishReplacements(ctx context.Context) {
	grabs, err := s.Store.RemovePendingGrabs(ctx)
	if err != nil {
		s.log().Warn("replacements cut halfway not read: tried again at the next round", "err", err)
		return
	}
	for _, g := range grabs {
		unlock, ok := s.Store.RequestLocks().TryLock(g.RequestID)
		if !ok {
			continue
		}
		s.finishReplacement(ctx, g)
		unlock()
	}
}

// finishReplacement completes one replacement cut halfway; on a failure the
// mark stays, and the next round tries again.
func (s *Service) finishReplacement(ctx context.Context, g store.Grab) {
	log := s.log().With("request", g.RequestID, "grab", g.ID, "hash", g.InfoHash)
	done := func(note string) {
		if err := s.Store.SetRemovePending(ctx, g.ID, false); err != nil {
			log.Warn("mark of a replacement cut halfway not cleared: tried again at the next round", "err", err)
			return
		}
		if note == "" {
			return
		}
		g.Note = note
		if err := s.Store.UpdateGrab(ctx, g); err != nil {
			log.Error("save the note of a replaced grab", "err", err)
		}
		s.event(ctx, g, EventReplaceResumed, fmt.Sprintf("%s: %s", note, g.Title), false)
	}
	// The fifth state (D36): an old grab still in the library waits for the
	// import of the new one, whatever its torrent is doing.
	switch s.oldImportedState(ctx, g, log) {
	case oldWaitsForImport:
		return
	case oldRestored:
		return
	}
	if d, ok := s.Torrents.(interface{ DiskGone() bool }); ok && d.DiskGone() {
		// Removed now with its files, the torrent would leave them on the disk
		// that is away, for no one to take: the mark stays.
		log.Debug("replaced torrent left until the disk of the downloads is there")
		return
	}
	checking := false
	defer func() { s.toldChecking(g.ID, checking, log) }()
	t, err := getTorrent(ctx, s.Torrents, g.IDs()...)
	switch {
	case errors.Is(err, download.ErrNoTorrent):
		log.Info("replacement cut halfway: the old torrent is gone already")
		done("")
		return
	case errors.Is(err, download.ErrNotOurs):
		log.Warn("replacement cut halfway: the old torrent is not in our category any more, left as it is")
		done("sostituito; il torrent vecchio non è più nella nostra categoria: toglilo a mano se non serve")
		return
	case err != nil:
		log.Warn("replacement cut halfway: the old torrent not read, tried again at the next round", "err", err)
		return
	}
	if ids, err := s.Store.RequestsWithHashes(ctx, g.IDs()...); err != nil {
		log.Warn("replacement cut halfway: the requests of the torrent not read, tried again at the next round", "err", err)
		return
	} else if len(ids) > 1 {
		log.Info("replacement cut halfway: the old torrent serves another request too, kept")
		done("sostituito; il torrent vecchio resta: serve anche a un'altra richiesta")
		return
	}
	if grabs, err := s.Store.Grabs(ctx, g.RequestID); err != nil {
		log.Warn("replacement cut halfway: the grabs of the request not read, tried again at the next round", "err", err)
		return
	} else if seasons := keptFor(grabs, nil, g); len(seasons) > 0 {
		// A pack of several seasons replaced for some of them only (G2-6c):
		// the others still have it.
		log.Info("replacement cut halfway: the old torrent serves another season too, kept", "seasons", seasons)
		done("sostituito; il torrent vecchio resta: serve anche alla stagione " + joinSeasons(seasons))
		return
	}
	seed := seedDecision(s.Torrents, t, true, RetireInBackground)
	if seed.Checking {
		checking = true
		return
	}
	newPath, st := s.replacementPath(ctx, g)
	s.toldWaiting(g.ID, st == replacementWaiting, log)
	var files bool
	var why string
	switch st {
	case replacementWaiting:
		// The new torrent has no metadata yet (D38): its files might be
		// where the old one's are. Nothing decided, the mark stays.
		return
	case replacementGone:
		// The new torrent went without ever having a path (blocked with
		// no alternative, removed, its release discarded): it wrote
		// nothing, so the decision is the one of any torrent that goes,
		// the other torrents in the same place looked at.
		files, why = filesVerdict(ctx, s.Torrents, s.SavePath, t, nil, log)
	default:
		// Known, or not ours any more (newPath ""): its files are kept
		// then, as they might be the new one's.
		files, why = filesVerdict(ctx, s.Torrents, s.SavePath, t, &newPath, log)
	}
	// A replacement that waited for the metadata of the new torrent (D38),
	// or one cut halfway by a crash.
	how, msg, level := "sostituito (ripreso dopo un'interruzione)", "replacement cut halfway completed", slog.LevelWarn
	which := "torrent vecchio"
	switch {
	case strings.Contains(g.Note, waitingNote):
		// The normal end of D38, not an anomaly.
		how, msg, level = "sostituito (dopo l'attesa dei metadati del torrent nuovo)", "replacement completed after the metadata of the new torrent", slog.LevelInfo
	case g.Note == packReplacedNote:
		// The normal end of D42: the pack was imported in place of the episodes.
		how, msg, level = "sostituito (dopo l'import del pacchetto)", "replacement completed after the import of the new one", slog.LevelInfo
	case isNormalReplacementNote(g.Note):
		// The normal end of D36: the new torrent was imported.
		how, msg, level = "sostituito (dopo l'import del torrent nuovo)", "replacement completed after the import of the new one", slog.LevelInfo
	case strings.HasPrefix(g.Note, upgradeUndonePrefix), g.Note == groupDroppedNote:
		// An automatic replacement undone (upgrade_undo.go): it is the new one
		// that goes, and its note says why.
		how, which, msg, level = g.Note, "torrent nuovo", "torrent of an automatic replacement undone goes", slog.LevelInfo
	case replacedByNobody(g), g.Note == blockedRangeNote:
		how, which, msg, level = g.Note, "torrent", "torrent of a download given up goes", slog.LevelInfo
	}
	r, err := disposeAt(ctx, s.Torrents, t.Hash, seed, files, log, level, msg,
		"content_path", t.ContentPath, "new_content_path", newPath)
	if errors.Is(err, ErrTorrentChecking) {
		// A check started between the look and the removal (the guard of
		// the engine): as above.
		checking = true
		return
	}
	if err != nil {
		log.Warn("replacement cut halfway: the old torrent not removed, tried again at the next round", "err", err)
		return
	}
	if r.kept {
		files, why = false, keptMeanwhile
	}
	switch {
	case r.retired:
		done(how + ": il " + which + " resta a seminare fino al minimo di rapporto, poi si toglie da solo")
	case files:
		done(how + ": " + which + " tolto con i file")
	default:
		done(how + ": " + which + " tolto, file tenuti (" + why + ")")
	}
}

// EventReplaceUndone: the replacement of an imported grab did not happen (the
// new grab was not imported, or is gone): the old one is imported again.
const EventReplaceUndone = "replace_undone"

// notReplacedPrefix starts the notes of an old grab that stays in the library
// because the one chosen in its place did not take it.
const notReplacedPrefix = "sostituzione non fatta: "

// replaceUndoneNote is the note of an old grab that stays in the library.
const replaceUndoneNote = notReplacedPrefix + "il download nuovo non è stato importato, resta quello di prima"

type oldImportedResult int

const (
	// oldNotImported: the old grab has no imports rows (or the new one is
	// imported already): the torrent goes on as in the other states.
	oldNotImported oldImportedResult = iota
	// oldWaitsForImport: the new grab is not imported yet (or the answer
	// cannot be read now): nothing decided, the mark stays.
	oldWaitsForImport
	// oldRestored: the new grab failed its import or is gone: the old grab
	// is imported again, its mark off, its torrent kept.
	oldRestored
)

// oldImportedState is the fifth state of a replacement (D36, «old imported:
// wait for the import of the new»). An old grab with imports rows is in the
// library, so neither its torrent nor anything of it goes while the grab that
// replaces it (swapMatches, the criterion of the swap) is not imported: the
// swap import deletes the rows, so after it the old grab has none and goes
// as always. The new grab failing its import, or being gone, undoes the
// replacement: the old one is imported again with a note, its torrent kept.
func (s *Service) oldImportedState(ctx context.Context, g store.Grab, log *slog.Logger) oldImportedResult {
	imports, err := s.Store.Imports(ctx, g.RequestID)
	if err != nil {
		log.Warn("replacement of an imported grab: imports not read, tried again at the next round", "err", err)
		return oldWaitsForImport
	}
	if !slices.ContainsFunc(imports, func(im store.Import) bool { return im.GrabID == g.ID }) {
		return oldNotImported
	}
	grabs, err := s.Store.Grabs(ctx, g.RequestID)
	if err != nil {
		log.Warn("replacement of an imported grab: grabs not read, tried again at the next round", "err", err)
		return oldWaitsForImport
	}
	imported, missing := false, false
	// The saved replacements that end with this one: of a lower id that was the
	// new grab of a swap in reverse (D54), and of those replaced themselves.
	var over []int64
	for _, n := range grabs {
		if n.State == store.GrabReplaced && n.ID != g.ID {
			over = append(over, n.ID)
		}
		target, err := s.replacementTarget(ctx, g, n)
		if err != nil {
			log.Warn("replacement of an imported grab: saved replacements not read, tried again at the next round", "err", err)
			return oldWaitsForImport
		}
		if !target {
			continue
		}
		if n.ID < g.ID {
			over = append(over, n.ID)
		}
		if n.State == store.GrabHeld || n.State == store.GrabPartial {
			// A held pack (D42) replaces nothing, and a partial one has given
			// its files already: neither is the new grab this one waits for.
			// A blocked pack that this grab waits for never becomes held
			// (packWaitedByReplacement: it is not counted), so a held one is
			// never a replacement waiting.
			continue
		}
		switch n.State {
		case store.GrabImportFailed:
		case store.GrabImported:
			imported = true
		case store.GrabMissing:
			missing = true
		default:
			s.waitingAgain(ctx, g, log)
			return oldWaitsForImport
		}
	}
	if imported {
		return oldNotImported
	}
	if missing {
		s.waitingMissing(ctx, g, log)
		return oldWaitsForImport
	}
	g.State, g.Note = s.goesBack(ctx, g), replaceUndoneNote
	err = s.Store.Tx(ctx, func(tx *store.Store) error {
		if err := tx.UpdateGrab(ctx, g); err != nil {
			return err
		}
		if err := tx.SetRemovePending(ctx, g.ID, false); err != nil {
			return err
		}
		// A grab that was the new one of a swap in reverse is not the one this
		// waits for any more: its saved replacement would still say so, as that
		// of one that is replaced (what it was to replace is here to stay).
		for _, id := range over {
			if err := tx.DeleteReplacements(ctx, id); err != nil {
				return err
			}
		}
		// An automatic replacement may have been sent for more episodes than
		// those of this one, and nobody chose it: they are searched again.
		if slices.ContainsFunc(grabs, func(n store.Grab) bool {
			return n.ID > g.ID && n.Method == MethodUpgrade && n.State == store.GrabReplaced && swapMatches(g, imports, holdingOf(n))
		}) {
			if err := settleSeasonIn(ctx, tx, log, g.RequestID, g.Season, backNote, s.now()); err != nil {
				return err
			}
		}
		return tx.AddEvent(ctx, store.Event{RequestID: g.RequestID, GrabID: g.ID, Kind: EventReplaceUndone, Message: replaceUndoneNote + ": " + g.Title})
	})
	if err != nil {
		log.Warn("replacement of an imported grab not undone: tried again at the next round", "err", err)
		return oldWaitsForImport
	}
	log.Warn("the grab that replaces an imported one failed or is gone: the old one stays")
	return oldRestored
}

// EventReplaceWaiting: the swap of an imported grab waits for a new download
// that is no longer in the client.
const EventReplaceWaiting = "replace_waiting"

// replaceWaitingNote is the note of an old grab whose new grab is missing: it
// keeps waiting (nothing is restored on its own), but the person is told,
// and told the way out: cancelling the choice of the new one (D55).
const replaceWaitingNote = "sostituzione in attesa: il download nuovo non è più nel client; annulla la scelta del nuovo oppure riprova"

// replaceWaitingNoteLegacy is the note replaceWaitingNote had before D55:
// rows of the database still carry it, and it is recognised as the same
// note. The message of the event replace_waiting keeps this text.
const replaceWaitingNoteLegacy = "sostituzione in attesa: il download nuovo non è più nel client; toglilo o riprovalo"

// NoteText is a note of a grab as a person reads it. The one of a new download that is
// missing speaks of a choice, and the download may have started by itself (message 608):
// the text saved stays the same, which the rules and the rows of before know, and only
// what is read changes.
func NoteText(note string) string {
	if isWaitingNote(note) {
		return "sostituzione in attesa: il download nuovo non è più nel client; per tenere questo usa «Annulla scelta» sulla riga del nuovo, oppure riprova"
	}
	return note
}

// isWaitingNote says whether note is the note of an old grab whose new grab
// is missing, in its text of today or in the one before D55.
func isWaitingNote(note string) bool {
	return note == replaceWaitingNote || note == replaceWaitingNoteLegacy
}

// IsReplacementNote says whether the note of a grab is one of those that tell
// the person a replacement of an imported grab waits or did not happen
// (D36), or was cancelled by hand (D55): the request panel shows these and no
// other note of a grab.
func IsReplacementNote(note string) bool {
	switch {
	case isWaitingNote(note), note == replaceUndoneNote, strings.HasPrefix(note, swapUndoneNote), note == lackedOldNote:
		return true
	}
	return strings.HasPrefix(note, replaceCancelledNote)
}

// waitingMissing writes, once, the note and the event of an old imported
// grab whose replacement is missing from the client: only when the note is
// not that text already, so the rounds that follow change nothing.
func (s *Service) waitingMissing(ctx context.Context, g store.Grab, log *slog.Logger) {
	if isWaitingNote(g.Note) {
		return
	}
	g.Note = replaceWaitingNote
	err := s.Store.Tx(ctx, func(tx *store.Store) error {
		if err := tx.UpdateGrab(ctx, g); err != nil {
			return err
		}
		// The message of the event keeps the text before D55.
		return tx.AddEvent(ctx, store.Event{RequestID: g.RequestID, GrabID: g.ID, Kind: EventReplaceWaiting, Message: replaceWaitingNoteLegacy + ": " + g.Title})
	})
	if err != nil {
		log.Warn("note of a replacement waiting for a missing download not saved: tried again at the next round", "err", err)
	}
}

// waitingAgain puts back the usual note of an old imported grab that waits,
// when the new grab is no longer missing.
func (s *Service) waitingAgain(ctx context.Context, g store.Grab, log *slog.Logger) {
	if !isWaitingNote(g.Note) {
		return
	}
	g.Note = keptInLibraryNote
	if err := s.Store.UpdateGrab(ctx, g); err != nil {
		log.Warn("note of a replacement not saved: tried again at the next round", "err", err)
	}
}

// toldChecking tells, once for a grab, that the old torrent of its
// replacement cut halfway is being checked (checking): whether it is
// complete is not known yet, so nothing is decided, the mark stays and the
// next round looks again; nothing counts as a failure. A round that finds
// it no longer being checked forgets it.
func (s *Service) toldChecking(grab int64, checking bool, log *slog.Logger) {
	s.checkingMu.Lock()
	defer s.checkingMu.Unlock()
	switch {
	case !checking:
		delete(s.checkingTold, grab)
	case !s.checkingTold[grab]:
		if s.checkingTold == nil {
			s.checkingTold = map[int64]bool{}
		}
		s.checkingTold[grab] = true
		log.Info("replacement cut halfway: the old torrent is being checked, decided at a round after the check")
	}
}

// toldWaiting tells, once for a grab, that the old torrent of its
// replacement waits for the new one to have its metadata (waiting); a round
// that finds it no longer waiting forgets it.
func (s *Service) toldWaiting(grab int64, waiting bool, log *slog.Logger) {
	s.checkingMu.Lock()
	defer s.checkingMu.Unlock()
	switch {
	case !waiting:
		delete(s.waitingTold, grab)
	case !s.waitingTold[grab]:
		if s.waitingTold == nil {
			s.waitingTold = map[int64]bool{}
		}
		s.waitingTold[grab] = true
		log.Info("replacement: the old torrent waits for the new one to have its metadata")
	}
}

// What is known of the torrent that replaced a grab (replacementPath).
type replacementState int

const (
	// replacementKnown: its content path is known.
	replacementKnown replacementState = iota
	// replacementWaiting: it has no path yet (no metadata: its files might
	// be where the old one's are), or it cannot be read now.
	replacementWaiting
	// replacementGone: there is no such torrent any more, and none had a
	// path: nothing replaces the files of the old one.
	replacementGone
	// replacementForeign: it is not in our category any more (qBittorrent):
	// its path is not looked at, the files of the old one stay.
	replacementForeign
)

// replacedByNobody reports whether g, a replaced grab, went for itself and no
// other took its place: one of no use, an automatic replacement undone, a
// magnet left for its files.
func replacedByNobody(g store.Grab) bool {
	return g.Note == largerUselessNote || g.Note == groupDroppedNote ||
		strings.HasPrefix(g.Note, upgradeUndonePrefix) || strings.HasPrefix(g.Note, magnetLeftNote)
}

// replacementPath is where the files of the torrent that replaced g are. For a
// g that was in the library (leftLibrary) that is one in the library now, with
// something in common: whatever the others of the season are doing, a magnet
// with no metadata among them, they did not replace it. For any other it is
// the content path of a grab of the same request that came after it, not
// replaced, for the same item (or the season holding it), and what is known
// of it. When no grab came after it, the older ones not replaced for the
// same item count: that is a replaced grab brought back by hand (D40, the
// lower id), which replaces the grab that had replaced it; a held or partial
// pack (D42) is never one of those older ones.
//
// A g that nobody replaced (replacedByNobody) waits for no metadata: a magnet
// of the season has nothing to do with it, and one that turns out to have the
// same files fetches them (message 587). filesVerdict looks at all the others.
func (s *Service) replacementPath(ctx context.Context, g store.Grab) (path string, st replacementState) {
	grabs, err := s.Store.Grabs(ctx, g.RequestID)
	if err != nil {
		return "", replacementWaiting
	}
	var candidates, later, there []store.Grab
	for _, n := range grabs {
		if n.ID == g.ID || n.State == store.GrabReplaced || n.Season != g.Season {
			continue
		}
		if !holdingOf(n).shares(holdingOf(g)) {
			continue
		}
		if inTheLibrary(n) {
			there = append(there, n)
		}
		if n.ID < g.ID && (n.State == store.GrabHeld || n.State == store.GrabPartial) {
			// Never the fallback (D42): a held pack is older than the episodes
			// sent after it and replaces none of them, a partial one has no
			// torrent and holds only the files of its imports.
			continue
		}
		candidates = append(candidates, n)
		if n.ID > g.ID {
			later = append(later, n)
		}
	}
	if len(later) > 0 {
		candidates = later
	}
	if leftLibrary(g) && len(there) > 0 {
		candidates = there
	}
	foreign := false
	for _, n := range candidates {
		t, err := getTorrent(ctx, s.Torrents, n.IDs()...)
		switch {
		case errors.Is(err, download.ErrNoTorrent):
			continue
		case errors.Is(err, download.ErrNotOurs):
			foreign = true
		case err == nil && strings.TrimSpace(t.ContentPath) == "" && replacedByNobody(g):
			continue
		case err != nil || strings.TrimSpace(t.ContentPath) == "":
			return "", replacementWaiting
		case path == "":
			path = t.ContentPath
		}
	}
	switch {
	case foreign:
		return "", replacementForeign
	case path == "":
		return "", replacementGone
	}
	return path, replacementKnown
}
