package requests

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/store"
)

// «Annulla sostituzione» (D55): the choice of a release that replaces
// another one (by hand, or by the automatic replacement of D48) is given up
// before it is done. The new grab U goes (its torrent by the one decision of
// every removal, its release discarded for good), and the old grabs it
// replaced come back: the one still in the library is imported again
// (oldImportedState), one whose torrent is still in the client (stopped by
// D38) is taken up again. Nothing is sent: an old one that is gone is not
// sent again, the cancel is refused (decision 1 of the advisor: «il vecchio
// non c'è più: scegli un'altra release, che sostituisce questa»).
//
// It goes through a plan (PlanCancel) and its confirmation
// (CancelReplacement), which makes the plan again under the lock of the
// request and does nothing if it differs (ErrCancelChanged), as an adoption
// does. The grab asked for is the one the person saw: if the monitor has
// replaced it since with an alternative, the plan acts on the grab that holds
// the item now, and says so (Moved).

var (
	// ErrCancelChanged is returned by CancelReplacement when the plan made
	// again differs from the one confirmed: nothing is done, the caller
	// makes the plan again and shows it.
	ErrCancelChanged = errors.New("la situazione è cambiata dopo il piano: niente è stato fatto, guarda il piano nuovo e conferma di nuovo")
	// ErrCancelNothing is returned for a grab that replaces nothing, or whose
	// choice was cancelled already.
	ErrCancelNothing = errors.New("non c'è nessuna sostituzione da annullare")
	// ErrCancelSwap is returned while the swap import of the new grab is
	// under way (library_swaps): recoverSwaps decides, not the person.
	ErrCancelSwap = errors.New("il download nuovo sta per essere importato in libreria al posto di quello di prima (scambio in corso): non si annulla, riprova fra poco")
	// ErrCancelPartial is returned for a new grab that put some of its files
	// in the library already (D42).
	ErrCancelPartial = errors.New("il download nuovo ha già messo in libreria una parte dei suoi file: non si annulla")
	// ErrCancelImported is returned for a new grab that is in the library:
	// the swap is done and the old files are gone.
	ErrCancelImported = errors.New("il download nuovo è già in libreria al posto di quello di prima: la sostituzione è fatta e non si annulla")
	// ErrCancelOldGone is returned when an old grab that would come back is
	// neither in the library nor in the client: nothing would hold the item.
	ErrCancelOldGone = errors.New("il vecchio non c'è più: scegli un'altra release, che sostituisce questa")
	// ErrCancelRetiring is returned when the torrent of an old grab is
	// seeding to the minimum ratio before going away: it cannot be taken up.
	ErrCancelRetiring = errors.New("il torrent di quello di prima sta seminando fino al minimo prima di andare via: non si può riprendere")
	// ErrCancelSending is returned while the new grab is being sent.
	ErrCancelSending = errors.New("il download nuovo si sta inviando: riprova fra poco")
	// ErrCancelBusy is returned when the downloader refuses the removal
	// because files in the same place are being removed (download.ErrBusy):
	// nothing changed, the person tries again.
	ErrCancelBusy = errors.New("i file di un torrent nello stesso posto si stanno togliendo: niente è cambiato, riprova fra poco")
)

// EventReplaceCancelled is the event of a replacement cancelled by hand.
const EventReplaceCancelled = "replace_cancelled"

// replaceCancelledNote starts the note of a grab whose choice was cancelled
// (what happened to its torrent follows) and the note of an old grab taken up
// again by the cancel. IsReplacementNote knows them by this prefix.
const replaceCancelledNote = "sostituzione annullata a mano"

// cancelBackNote is the note of an old grab whose torrent, still in the
// client, is taken up again by a cancel.
const cancelBackNote = replaceCancelledNote + ": torna questa, il suo torrent riparte fra i download"

// cancelDiscardReason is the reason of the discard of a cancelled release.
const cancelDiscardReason = "scelta annullata a mano"

// CancelOldHow says how an old grab comes back.
type CancelOldHow string

const (
	// CancelOldImported: it is still in the library, waiting for the new one:
	// it is imported again, its torrent kept as it is.
	CancelOldImported CancelOldHow = "imported"
	// CancelOldInClient: it is not in the library, its torrent is still in
	// the client (stopped while it waited, D38): it is taken up again.
	CancelOldInClient CancelOldHow = "in_client"
	// CancelOldBack: it is back already (a swap that failed restored it).
	CancelOldBack CancelOldHow = "back"
)

// CancelOld is an old grab of a cancel plan.
type CancelOld struct {
	Grab store.Grab
	How  CancelOldHow
	// Paused: its torrent is stopped, and is started. Not compared at the
	// confirmation: the torrent is read again then.
	Paused bool
}

// CancelTorrent says what happens to the torrent of the grab cancelled.
type CancelTorrent string

const (
	// CancelTorrentNone: it is no longer in the client.
	CancelTorrentNone CancelTorrent = "none"
	// CancelTorrentForeign: it is no longer in our category: left as it is.
	CancelTorrentForeign CancelTorrent = "foreign"
	// CancelTorrentShared: another request uses it: it stays.
	CancelTorrentShared CancelTorrent = "shared"
	// CancelTorrentRetire: complete and below the minimum ratio of the
	// engine: it seeds to it, then the engine removes it with its files.
	CancelTorrentRetire CancelTorrent = "retire"
	// CancelTorrentRemove: it goes now, with its files when Files says so.
	CancelTorrentRemove CancelTorrent = "remove"
)

// CancelPlan is what cancelling a replacement will do.
type CancelPlan struct {
	Request store.Request
	// Chosen is the grab the person asked to cancel; Grab is the one that is
	// cancelled: the same, unless the monitor has replaced Chosen since with
	// an alternative (Moved), and Grab holds the item now.
	Chosen store.Grab
	Grab   store.Grab
	Moved  bool
	Olds   []CancelOld // the old grabs that come back, by id
	// What happens to the torrent of Grab.
	Torrent     CancelTorrent
	Files       bool   // CancelTorrentRemove: its files go
	FilesWhy    string // why they stay
	ContentPath string
	// Seed is the state of the torrent as to the ratio, when read: shown,
	// never compared (it changes all the time); Progress the same.
	Seed     SeedState
	Progress float64
}

// Key is what a confirmation stands for: the grabs, their states, how each
// old one comes back and the decision for the torrent. Two plans with the
// same key do the same thing; the ratio and whether a torrent is paused are
// left out (read again at the time).
func (p CancelPlan) Key() string {
	var b strings.Builder
	fmt.Fprintf(&b, "r%d c%d g%d:%s moved=%t", p.Request.ID, p.Chosen.ID, p.Grab.ID, p.Grab.State, p.Moved)
	for _, o := range p.Olds {
		fmt.Fprintf(&b, " o%d:%s:%s", o.Grab.ID, o.Grab.State, o.How)
	}
	fmt.Fprintf(&b, " t=%s files=%t", p.Torrent, p.Files)
	return b.String()
}

// CancelResult is what a cancel did.
type CancelResult struct {
	Grab store.Grab // the grab cancelled, replaced, with its note
	// Restored are the old grabs imported again or taken up again;
	// NotRestored those that could not be now (the monitor tries again:
	// their mark stays).
	Restored    []store.Grab
	NotRestored []store.Grab
}

// GrabStateText is the state of a grab in Italian, as the plans say it.
func GrabStateText(st store.GrabState) string { return stateText(st) }

// SeedText says, in Italian, the state of a torrent that goes as to the
// ratio (empty without a downloader that seeds to a minimum).
func SeedText(s SeedState, progress float64) string { return s.seedText(progress) }

// PlanCancel says what cancelling the replacement made by the grab grabID of
// the request will do, or why it cannot be cancelled. Nothing is changed.
func (s *Service) PlanCancel(ctx context.Context, requestID, grabID int64) (CancelPlan, error) {
	return s.planCancel(ctx, requestID, grabID)
}

func (s *Service) planCancel(ctx context.Context, requestID, grabID int64) (CancelPlan, error) {
	var plan CancelPlan
	req, err := s.Store.Request(ctx, requestID)
	if err != nil {
		return plan, err
	}
	plan.Request = req
	grabs, err := s.Store.Grabs(ctx, requestID)
	if err != nil {
		return plan, err
	}
	i := slices.IndexFunc(grabs, func(g store.Grab) bool { return g.ID == grabID })
	if i < 0 {
		return plan, userErrorf("la richiesta %d non ha un download con ID %d", requestID, grabID)
	}
	plan.Chosen, plan.Grab = grabs[i], grabs[i]
	if plan.Chosen.State == store.GrabReplaced {
		cur, ok := currentGrab(grabs, plan.Chosen)
		if !ok || strings.HasPrefix(plan.Chosen.Note, replaceCancelledNote) {
			return plan, fmt.Errorf("%w: la scelta di «%s» è già annullata, o sostituita", ErrCancelNothing, plan.Chosen.Title)
		}
		plan.Grab, plan.Moved = cur, true
	}
	cur := plan.Grab
	switch cur.State {
	case store.GrabDownloading, store.GrabCompleted, store.GrabMissing, store.GrabImportFailed, store.GrabStalled, store.GrabHeld:
	case store.GrabReserved:
		return plan, ErrCancelSending
	case store.GrabPartial:
		return plan, fmt.Errorf("%w: %s", ErrCancelPartial, cur.Title)
	case store.GrabImported:
		return plan, fmt.Errorf("%w: %s", ErrCancelImported, cur.Title)
	default:
		return plan, fmt.Errorf("%w: %s (%s)", ErrCancelNothing, cur.Title, stateText(cur.State))
	}
	if busy, err := s.Store.HasSwapForGrab(ctx, cur.ID); err != nil {
		return plan, err
	} else if busy {
		return plan, fmt.Errorf("%w: %s", ErrCancelSwap, cur.Title)
	}
	if plan.Olds, err = s.cancelOlds(ctx, plan, grabs); err != nil {
		return plan, err
	}
	if err := s.planCancelTorrent(ctx, &plan); err != nil {
		return plan, err
	}
	return plan, nil
}

// currentGrab is the grab that holds the item of g now, when g was replaced:
// the newest grab after it, not replaced, of the same item.
func currentGrab(grabs []store.Grab, g store.Grab) (store.Grab, bool) {
	for i := len(grabs) - 1; i >= 0; i-- {
		n := grabs[i]
		if n.ID > g.ID && n.State != store.GrabReplaced && SameUpgradeItem(n, g) {
			return n, true
		}
	}
	return store.Grab{}, false
}

// cancelOlds finds the old grabs the grab of the plan replaced, and how each
// comes back: those of its saved library replacement (D36, and the reverse
// of D54), and the replaced ones still waiting for it (their mark of removal
// on, replacementTarget: one in the library, or one stopped in the client by
// D38). An old grab that is neither in the library nor in the client refuses
// the cancel (ErrCancelOldGone), unless another download has taken its place in
// the library and some other old one comes back (replacedThere); one retiring too (ErrCancelRetiring). With
// none, a replaced grab of the item before it means the old one is gone; no
// such grab means there is nothing to cancel.
func (s *Service) cancelOlds(ctx context.Context, plan CancelPlan, grabs []store.Grab) ([]CancelOld, error) {
	cur := plan.Grab
	saved := []int64{cur.ID}
	if plan.Moved {
		saved = append(saved, plan.Chosen.ID)
	}
	ids, err := s.linkedOlds(ctx, cur, saved, grabs)
	if err != nil {
		return nil, err
	}
	if len(ids) == 0 && cur.State == store.GrabImportFailed {
		// A swap that failed restored the old grab already, and may have
		// forgotten the saved replacement (swapFailed does, for one in
		// reverse, D54): the grab of the same item in the library is the old
		// one, back already, whatever its id. The cancel takes the torrent
		// of the new one away.
		back, err := s.importedOfItem(ctx, cur, grabs)
		if err != nil || len(back) > 0 {
			return back, err
		}
	}
	imports, err := s.Store.Imports(ctx, cur.RequestID)
	if err != nil {
		return nil, err
	}
	if len(ids) == 0 {
		for _, o := range grabs {
			if o.ID < cur.ID && o.ID != plan.Chosen.ID && o.State == store.GrabReplaced && swapMatches(o, imports, holdingOf(cur)) {
				return nil, fmt.Errorf("%w: «%s»", ErrCancelOldGone, o.Title)
			}
		}
		return nil, fmt.Errorf("%w: «%s» non sostituisce nessun download", ErrCancelNothing, cur.Title)
	}
	var olds []CancelOld
	gone := ""
	for _, o := range grabs { // by id
		if !ids[o.ID] {
			continue
		}
		if o.State != store.GrabReplaced {
			olds = append(olds, CancelOld{Grab: o, How: CancelOldBack})
			continue
		}
		if slices.ContainsFunc(imports, func(im store.Import) bool { return im.GrabID == o.ID }) {
			olds = append(olds, CancelOld{Grab: o, How: CancelOldImported})
			continue
		}
		t, err := getTorrent(ctx, s.Torrents, o.IDs()...)
		switch {
		case err == nil:
			olds = append(olds, CancelOld{Grab: o, How: CancelOldInClient, Paused: t.State == download.StatePaused})
		case errors.Is(err, download.ErrNoTorrent) && replacedThere(o, cur, grabs, imports):
			gone = o.Title // nothing to bring back, and nothing to wait for
		case errors.Is(err, download.ErrNoTorrent):
			return nil, fmt.Errorf("%w: «%s»", ErrCancelOldGone, o.Title)
		case errors.Is(err, download.ErrNotOurs):
			if s.retiring(ctx, o) {
				return nil, fmt.Errorf("%w: «%s»", ErrCancelRetiring, o.Title)
			}
			return nil, userErrorf("il torrent di «%s», quello di prima, è %s: non lo tocco", o.Title, download.Elsewhere(s.Torrents))
		default:
			return nil, fmt.Errorf("read the torrent of the old grab %d: %w", o.ID, err)
		}
	}
	if len(olds) == 0 {
		return nil, fmt.Errorf("%w: «%s»", ErrCancelOldGone, gone)
	}
	return olds, nil
}

// replacedThere reports whether what o had is in the library, of a download that
// took its place meanwhile and is not cur: a pack chosen over three episodes, one of
// them chosen again since. That one is settled, and the others can still come back
// by a cancel of cur (message 599, the seed 928).
func replacedThere(o, cur store.Grab, grabs []store.Grab, imports []store.Import) bool {
	had, ok := oldHolding(o, imports)
	return ok && slices.ContainsFunc(grabs, func(n store.Grab) bool {
		if n.ID == o.ID || n.ID == cur.ID || !inTheLibrary(n) || len(rowsOf(n, imports)) == 0 {
			return false
		}
		has, ok := oldHolding(n, imports)
		return ok && has.has(had)
	})
}

// linkedOlds are the ids of the old grabs still linked to the grab cur that
// replaced them: those named by the library replacement saved for any of the
// grabs saved (cur, and the grab the monitor moved the choice from), and the
// replaced ones with their mark of removal on that wait for cur
// (replacementTarget). Nothing is checked about them: whether they can come
// back is cancelOlds' to say.
func (s *Service) linkedOlds(ctx context.Context, cur store.Grab, saved []int64, grabs []store.Grab) (map[int64]bool, error) {
	ids := map[int64]bool{}
	for _, id := range saved {
		rows, err := s.Store.Replacements(ctx, id)
		if err != nil {
			return nil, err
		}
		for old := range rows {
			ids[old] = true
		}
	}
	for _, o := range grabs {
		if o.State != store.GrabReplaced || !o.RemovePending || ids[o.ID] {
			continue
		}
		target, err := s.replacementTarget(ctx, o, cur)
		if err != nil {
			return nil, err
		}
		if target {
			ids[o.ID] = true
		}
	}
	return ids, nil
}

// LinkedOlds are the old grabs that the grab grabID of the request replaced
// and is still linked to, by id: the same search as the old grabs of a
// cancel plan (PlanCancel), without asking whether they can come back, and
// without reading the downloader. A grab that is replaced itself has none.
// The list of the releases shows them right under the choice (D55).
func (s *Service) LinkedOlds(ctx context.Context, requestID, grabID int64) ([]store.Grab, error) {
	grabs, err := s.Store.Grabs(ctx, requestID)
	if err != nil {
		return nil, err
	}
	i := slices.IndexFunc(grabs, func(g store.Grab) bool { return g.ID == grabID })
	if i < 0 {
		return nil, userErrorf("la richiesta %d non ha un download con ID %d", requestID, grabID)
	}
	cur := grabs[i]
	if cur.State == store.GrabReplaced {
		return nil, nil
	}
	ids, err := s.linkedOlds(ctx, cur, []int64{cur.ID}, grabs)
	if err != nil {
		return nil, err
	}
	var out []store.Grab
	for _, g := range grabs { // by id
		if ids[g.ID] && g.ID != cur.ID {
			out = append(out, g)
		}
	}
	return out, nil
}

// importedOfItem are the grabs other than g, imported with imports rows, of
// the same item as g (swapMatches), as old grabs back already.
func (s *Service) importedOfItem(ctx context.Context, g store.Grab, grabs []store.Grab) ([]CancelOld, error) {
	imports, err := s.Store.Imports(ctx, g.RequestID)
	if err != nil {
		return nil, err
	}
	var out []CancelOld
	for _, o := range grabs {
		if o.ID == g.ID || !inTheLibrary(o) || !swapMatches(o, imports, holdingOf(g)) ||
			!slices.ContainsFunc(imports, func(im store.Import) bool { return im.GrabID == o.ID }) {
			continue
		}
		out = append(out, CancelOld{Grab: o, How: CancelOldBack})
	}
	return out, nil
}

// retiring reports whether the torrent of g is in the client, retiring (it
// seeds to the minimum ratio, then the engine removes it).
func (s *Service) retiring(ctx context.Context, g store.Grab) bool {
	l, ok := s.Torrents.(allLister)
	if !ok {
		return false
	}
	all, err := l.ListAll(ctx)
	if err != nil {
		return false
	}
	i := slices.IndexFunc(all, func(t download.Torrent) bool { return t.Has(g.IDs()...) })
	return i >= 0 && all[i].Role == download.RoleRetiring
}

// planCancelTorrent fills in what happens to the torrent of the grab of the
// plan: the one decision of every removal (decideChosenTorrent).
func (s *Service) planCancelTorrent(ctx context.Context, plan *CancelPlan) error {
	cur := plan.Grab
	plan.Torrent = CancelTorrentNone
	if cur.State == store.GrabMissing {
		return nil
	}
	t, err := getTorrent(ctx, s.Torrents, cur.IDs()...)
	switch {
	case errors.Is(err, download.ErrNoTorrent):
		return nil
	case errors.Is(err, download.ErrNotOurs):
		plan.Torrent = CancelTorrentForeign
		return nil
	case err != nil:
		return fmt.Errorf("read the torrent of the grab %d: %w", cur.ID, err)
	}
	d, err := s.decideChosenTorrent(ctx, cur, t, s.log())
	if err != nil {
		return err
	}
	plan.ContentPath, plan.Seed, plan.Progress = t.ContentPath, d.seed, t.Progress
	switch {
	case d.shared:
		plan.Torrent = CancelTorrentShared
	case d.seed.Retire:
		plan.Torrent = CancelTorrentRetire
	default:
		plan.Torrent, plan.Files, plan.FilesWhy = CancelTorrentRemove, d.files, d.why
	}
	return nil
}

// CancelReplacement carries out a cancel plan. It takes the lock of the
// request (waiting for it, as an adoption does: a person is in front of it),
// makes the plan again and does nothing if it differs from the confirmed one
// (ErrCancelChanged). Then, in this order:
//
//   - the torrent of the grab goes, by the one decision of every removal,
//     outside any transaction (a torrent being checked: ErrTorrentChecking,
//     nothing done; files being removed in the same place: ErrCancelBusy,
//     nothing done);
//   - in one transaction: no swap under way (again), the grab replaced with
//     its note, its saved library replacement forgotten, its release
//     discarded for good, the event; the old grabs still in the client go
//     back to downloading with their mark off (in the same transaction: a
//     crash after it never leaves an old one marked with no replacer, which
//     the monitor would remove); for a season pack, the season and its
//     episodes are again what the other grabs hold (reopenSeasonIn); for a
//     grab of the automatic replacement (D48), the library row of the item
//     starts again an interval from now;
//   - after it, the old grabs in the library are imported again
//     (oldImportedState) and the torrents taken up again are started.
//
// A known exception to «no lock during the calls to a network service»
// (approved, 255 §7.2): the lock of the request stays held during the calls
// to the client (Delete, Resume), as in Adopt and CloseUpgrade, so that
// nothing of the request changes between the plan made again and its
// effects; never inside a transaction.
func (s *Service) CancelReplacement(ctx context.Context, requestID, grabID int64, confirmed CancelPlan) (CancelResult, error) {
	unlock, err := s.Store.RequestLocks().Lock(ctx, requestID)
	if err != nil {
		return CancelResult{}, err
	}
	defer unlock()
	plan, err := s.planCancel(ctx, requestID, grabID)
	if err != nil {
		return CancelResult{}, err
	}
	if plan.Key() != confirmed.Key() {
		return CancelResult{}, ErrCancelChanged
	}
	cur := plan.Grab
	log := s.log().With("request", requestID, "grab", cur.ID, "hash", cur.InfoHash, "title", cur.Title)

	note, err := s.cancelTorrent(ctx, plan, log)
	if err != nil {
		return CancelResult{}, err
	}

	now := s.now()
	var res CancelResult
	err = s.Store.Tx(ctx, func(tx *store.Store) error {
		grabs, err := tx.Grabs(ctx, requestID)
		if err != nil {
			return err
		}
		i := slices.IndexFunc(grabs, func(g store.Grab) bool { return g.ID == cur.ID })
		if i < 0 || grabs[i].State != cur.State {
			return ErrCancelChanged
		}
		if busy, err := tx.HasSwapForGrab(ctx, cur.ID); err != nil {
			return err
		} else if busy {
			return fmt.Errorf("%w: %s", ErrCancelSwap, cur.Title)
		}
		g := grabs[i]
		g.State, g.Note = store.GrabReplaced, note
		if err := closeGrabIn(ctx, tx, g, EventReplaceCancelled, cancelDiscardReason); err != nil {
			return err
		}
		res.Grab = g
		if plan.Moved {
			if err := tx.DeleteReplacements(ctx, plan.Chosen.ID); err != nil {
				return err
			}
		}
		for _, o := range plan.Olds {
			if cur.Method == MethodUpgrade {
				// A person said no: the program does not send another one by itself.
				if err := tx.SetGrabSilent(ctx, o.Grab.ID, nil, ""); err != nil {
					return err
				}
			}
			if o.How != CancelOldInClient {
				continue
			}
			j := slices.IndexFunc(grabs, func(x store.Grab) bool { return x.ID == o.Grab.ID })
			if j < 0 || grabs[j].State != store.GrabReplaced {
				return ErrCancelChanged
			}
			og := grabs[j]
			// The clock of a stall starts now, as for a grab brought back.
			og.State, og.Note, og.ProgressAt = store.GrabDownloading, cancelBackNote, now
			if err := tx.UpdateGrab(ctx, og); err != nil {
				return err
			}
			if err := tx.SetRemovePending(ctx, og.ID, false); err != nil {
				return err
			}
		}
		// A season pack chosen over episodes (D42) had put its season to
		// sent and dropped the episodes not sent: the season is again what
		// the other grabs hold (D55, 2b). So are the episodes of a release
		// of episodes (message 583).
		if err := reopenSeasonIn(ctx, tx, s.log(), plan, now); err != nil {
			return err
		}
		if cur.Method == MethodUpgrade {
			keys, err := libraryKeys(ctx, tx, plan)
			if err != nil {
				return err
			}
			for _, k := range keys {
				if err := PostponeLibraryRow(ctx, tx, requestID, k[0], k[1], now); err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil {
		// The torrent was dealt with already: told in the log. The grab is
		// still what it was, and a cancel made again finds it so.
		log.Error("cancel of a replacement not recorded after its torrent was dealt with", "note", note, "err", err)
		if errors.Is(err, ErrCancelChanged) || errors.Is(err, ErrCancelSwap) {
			return CancelResult{}, err // read by the person as it is
		}
		return CancelResult{}, fmt.Errorf("cancel the replacement of the grab %d: %w", cur.ID, err)
	}
	log.Info("replacement cancelled by hand: its release is discarded", "note", note, "moved", plan.Moved)

	grabs, err := s.Store.Grabs(ctx, requestID)
	if err != nil {
		return res, err
	}
	byID := func(id int64) store.Grab {
		i := slices.IndexFunc(grabs, func(g store.Grab) bool { return g.ID == id })
		if i < 0 {
			return store.Grab{ID: id}
		}
		return grabs[i]
	}
	imported := false
	for _, o := range plan.Olds {
		og := byID(o.Grab.ID)
		switch o.How {
		case CancelOldImported:
			if s.oldImportedState(ctx, og, log) == oldRestored {
				imported = true
				res.Restored = append(res.Restored, byIDAfter(ctx, s, og))
			} else {
				res.NotRestored = append(res.NotRestored, og)
			}
		case CancelOldInClient:
			s.resumeRevived(ctx, og, log)
			res.Restored = append(res.Restored, byIDAfter(ctx, s, og))
		}
	}
	if imported {
		if _, err := MarkFinished(ctx, s.Store, s.log(), requestID); err != nil {
			return res, err
		}
	}
	s.Wake()
	return res, nil
}

// byIDAfter reads g again (its note may have changed); g itself if it cannot.
func byIDAfter(ctx context.Context, s *Service, g store.Grab) store.Grab {
	grabs, err := s.Store.Grabs(ctx, g.RequestID)
	if err != nil {
		return g
	}
	if i := slices.IndexFunc(grabs, func(x store.Grab) bool { return x.ID == g.ID }); i >= 0 {
		return grabs[i]
	}
	return g
}

// cancelTorrent deals with the torrent of the grab of the plan, as the plan
// decided, and returns the note of the grab cancelled.
func (s *Service) cancelTorrent(ctx context.Context, plan CancelPlan, log *slog.Logger) (string, error) {
	cur := plan.Grab
	gone := replaceCancelledNote + ": il torrent non c'è più"
	if plan.Torrent == CancelTorrentNone {
		return gone, nil
	}
	foreign := replaceCancelledNote + ": il torrent non è più nella nostra categoria, lasciato com'è"
	if plan.Torrent == CancelTorrentForeign {
		return foreign, nil
	}
	t, err := getTorrent(ctx, s.Torrents, cur.IDs()...)
	switch {
	case errors.Is(err, download.ErrNoTorrent):
		return gone, nil
	case errors.Is(err, download.ErrNotOurs):
		return foreign, nil
	case err != nil:
		return "", fmt.Errorf("read the torrent of the grab %d: %w", cur.ID, err)
	}
	note, err := s.removeChosenTorrent(ctx, cur, t, replaceCancelledNote, "a cancelled replacement", log)
	if errors.Is(err, download.ErrBusy) {
		log.Info("torrent of a cancelled replacement not removed: files in the same place are being removed", "err", err)
		return "", ErrCancelBusy
	}
	return note, err
}

// libraryKeys are the keys of the library rows (D48) of the items of a plan:
// those of the old grabs that are in the library, or that of the grab
// cancelled when there is none.
func libraryKeys(ctx context.Context, tx *store.Store, plan CancelPlan) ([][2]int, error) {
	var keys [][2]int
	for _, o := range plan.Olds {
		if o.How != CancelOldImported && o.How != CancelOldBack {
			continue
		}
		episode, ok, err := LibraryEpisode(ctx, tx, o.Grab)
		if err != nil {
			return nil, err
		}
		if k := [2]int{o.Grab.Season, episode}; ok && !slices.Contains(keys, k) {
			keys = append(keys, k)
		}
	}
	if len(keys) == 0 {
		keys = append(keys, [2]int{plan.Grab.Season, plan.Grab.Episode})
	}
	return keys, nil
}

// upgradeIntervalMin is the shortest interval between two searches of a
// library item (AUTO_UPGRADE_INTERVAL_HOURS starts at 24): the next search
// of a row PostponeLibraryRow creates, until the scheduler puts its own.
const upgradeIntervalMin = 24 * time.Hour

// PostponeLibraryRow makes the library row (D48) of an item start again from
// now: its last search is now, so that the round of the scheduler, which
// recomputes the next one from the last one and its interval, searches it
// again an interval from now and not at once (the row made again after a
// replacement has the time of the import of the old grab, long past). The
// next search keeps the interval the row had; a row that is not there is
// made, with the shortest interval, and the round puts its own (or takes the
// row away, with AUTO_UPGRADE off or an item at 1080p). A row of another
// kind at that key is left alone.
func PostponeLibraryRow(ctx context.Context, tx *store.Store, requestID int64, season, episode int, now time.Time) error {
	return postponeLibraryRowNoted(ctx, tx, requestID, season, episode, now, "")
}

// ResultLibraryReplacing is the last result of a library row whose item has
// an automatic replacement on its way (D48): its note says since when.
const ResultLibraryReplacing = "library_replacing"

// postponeLibraryRowNoted is PostponeLibraryRow that also, when note is not
// empty, writes it on the row as the reason of the wait (the last result is
// ResultLibraryReplacing). It only writes to the database.
func postponeLibraryRowNoted(ctx context.Context, tx *store.Store, requestID int64, season, episode int, now time.Time, note string) error {
	if season == 0 && episode > 0 {
		return nil // a special has no library row: it is never replaced by the rounds
	}
	row, err := tx.Schedule(ctx, requestID, season, episode)
	switch {
	case errors.Is(err, store.ErrNotFound):
		row = store.Schedule{RequestID: requestID, Season: season, Episode: episode, AnchorAt: now, State: store.ScheduleActive,
			Kind: store.ScheduleLibrary, NextAt: now.Add(upgradeIntervalMin)}
	case err != nil:
		return err
	case row.Kind != store.ScheduleLibrary:
		return nil
	case !row.LastAt.IsZero() && row.NextAt.After(row.LastAt):
		row.NextAt = now.Add(row.NextAt.Sub(row.LastAt))
	default:
		row.NextAt = now.Add(upgradeIntervalMin)
	}
	row.LastAt = now
	if note != "" {
		row.LastResult, row.LastNote = ResultLibraryReplacing, note
	}
	if err := tx.SaveSchedule(ctx, row); err != nil {
		return fmt.Errorf("postpone the library row %d/%d/%d: %w", requestID, season, episode, err)
	}
	return nil
}
