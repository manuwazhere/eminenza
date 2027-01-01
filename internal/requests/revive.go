package requests

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/library"
	"github.com/manuwazhere/eminenza/internal/release"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/tmdb"
)

// «Usa questa» on a release whose grab was replaced (D40): the release is
// chosen again by hand, and the grab it already has (the row is unique per
// request and release) comes back instead of a new one being made. It goes
// through the same plan and the same confirmation as any adoption
// (AdoptRequest.Revive), and what it does depends on the torrent of the
// replaced grab (reviveState):
//
//   - still in the client (paused by D38, or left there): that very torrent
//     is taken up again, no new download. The grab goes back to downloading
//     (imported if it still has imports rows), its mark of removal is off,
//     the torrent is resumed if it is paused;
//   - gone, but the grab still has imports rows (it is in the library): the
//     grab goes back to imported, nothing is sent;
//   - gone, no imports: the release is sent again on the same row, which
//     takes the identity of the new torrent and is checked from scratch.
//
// A release whose import failed is chosen again the same way (message 589, 2): its
// download is the one the request has, so what it takes the place of is planned
// again on what is there now, and the import starts again once confirmed. This is
// where the notes of a replacement not valid any more send the person.
//
// In every case the grabs that now cover the item go through the usual
// replacement («sostituire»), and the library replacement saved for them is
// forgotten (otherwise the swap would still start when they complete). The
// release stays discarded: the automatic searches keep skipping it.
//
// A replacer already in the library is replaced in turn (D54, a swap in
// reverse): the replacement logic takes the older grab of two to be the one
// replaced, which a revived row (the lower id) is not, so oldGrabsIn and
// replacementTarget also take a newer grab when the replacement saved for the
// revived one names exactly it. What is refused: the old torrent retiring
// (seeding to the minimum before going away), a re-send while the grab that
// replaced it is still active (downloading), a library that mixes files of
// the two releases (ErrReviveMixed), a replacer that holds more than the
// release brought back (ErrRevivePack), and a replacement of the item that
// already waits (ErrReviveWaiting).
var (
	// ErrReviveMixed is returned when the library holds files of the release
	// to bring back and of the one that replaced it, or only part of the
	// season of the latter: the swap would not know what to take away.
	ErrReviveMixed = errors.New("non si può tornare a questa release: in libreria ci sono file di più release mescolati")
	// ErrRevivePack is returned when the grab that replaced the release is in
	// the library and holds more than the release to bring back would put
	// there: the swap would take files away with nothing in their place.
	ErrRevivePack = errors.New("non si può tornare a questa release: quella in libreria copre più puntate")
	// ErrReviveWaiting is returned when the item already has a replacement
	// that waits for its new download to be imported.
	ErrReviveWaiting = errors.New("per questa voce c'è già una sostituzione in attesa")
	// ErrReviveRetiring is returned when the torrent of the replaced grab is
	// retiring: it seeds to the minimum ratio, then the engine removes it.
	ErrReviveRetiring = errors.New("il torrent di questa release sta seminando fino al minimo prima di andare via: riprova quando è finito")
	// ErrReviveReplacerActive is returned for a release that would have to
	// be sent again (its torrent is gone) while the grab that replaced it
	// is not imported (downloading, blocked, missing...): one in the
	// library is replaced by a swap instead (D54). The way out is to cancel
	// the choice of that grab (D55); the message names it.
	ErrReviveReplacerActive = errors.New("annulla prima la scelta della release che l'ha sostituita")
	// ErrReviveHalfway is returned for a release whose own swap import stopped
	// halfway: a person looks at the library first, as for a retry.
	ErrReviveHalfway = errors.New("lo scambio di questa release nella libreria si è fermato a metà: va controllato prima di sceglierla di nuovo")
	// ErrReviveSwap is returned while a swap import of a grab to be
	// replaced is under way.
	ErrReviveSwap = errors.New("la release che la sostituirebbe sta per essere importata in libreria (scambio in corso): riprova fra poco")
)

// EventRevived is the event of a replaced grab taken up again by hand.
const EventRevived = "revived"

// ReviveHow says what bringing the grab back does.
type ReviveHow string

const (
	// ReviveInClient: its torrent is still in the client, taken up again.
	ReviveInClient ReviveHow = "in_client"
	// ReviveImported: its torrent is gone, but it has imports rows: it goes
	// back to imported.
	ReviveImported ReviveHow = "imported"
	// ReviveResend: its torrent is gone and nothing was imported: the
	// release is sent again on the same row.
	ReviveResend ReviveHow = "resend"
)

// RevivePlan is the plan of bringing a replaced grab back.
type RevivePlan struct {
	Grab store.Grab // the replaced grab as planned
	How  ReviveHow
	// Paused: its torrent is paused, and is resumed. Not compared at the
	// confirmation: the torrent is read again at that time.
	Paused bool
}

// resumer is a downloader that can start a stopped torrent again (the
// embedded engine, download.Controller); qBittorrent's adapter cannot, and a
// torrent it holds was never stopped by us.
type resumer interface {
	Resume(ctx context.Context, hash string) error
}

// allLister is a downloader that lists every torrent, whatever its role.
type allLister interface {
	ListAll(ctx context.Context) ([]download.Torrent, error)
}

// reviveInfo is what is known of the grab to bring back.
type reviveInfo struct {
	grab    store.Grab
	grabs   []store.Grab // every grab of the request
	target  AdoptTarget  // what the grab holds
	how     ReviveHow
	torrent *download.Torrent // its torrent, for ReviveInClient
}

// reviveTarget is what a grab holds, as the target of an adoption.
func reviveTarget(g store.Grab, show bool) AdoptTarget {
	return targetOf(show, g.Season, GrabEpisodes(g))
}

// canComeBack reports whether «Usa questa» takes up again the grab g: one
// replaced, one whose import failed or, for a title whose releases the person
// chooses (hand), one whose torrent is gone from the downloader: nobody else
// would send it again.
func canComeBack(g store.Grab, hand bool) bool {
	return g.State == store.GrabReplaced || g.State == store.GrabImportFailed || hand && g.State == store.GrabMissing
}

// reviveState finds the replaced grab and says how it comes back, or why it
// does not: ErrAdoptChanged when it is not a replaced grab of the request
// (any more), the three refusals, and ErrReviveSwap. Nothing is changed.
func (s *Service) reviveState(ctx context.Context, requestID, grabID int64) (reviveInfo, error) {
	var rv reviveInfo
	grabs, err := s.Store.Grabs(ctx, requestID)
	if err != nil {
		return rv, err
	}
	req, err := s.Store.Request(ctx, requestID)
	if err != nil {
		return rv, err
	}
	i := slices.IndexFunc(grabs, func(g store.Grab) bool { return g.ID == grabID })
	if i < 0 || !canComeBack(grabs[i], req.ByHand) {
		return rv, ErrAdoptChanged
	}
	if grabs[i].State == store.GrabImportFailed {
		if half, err := s.Store.HasSwapForGrab(ctx, grabID); err != nil {
			return rv, err
		} else if half {
			return rv, ErrReviveHalfway
		}
	}
	rv.grabs, rv.grab = grabs, grabs[i]
	rv.target = reviveTarget(rv.grab, req.Kind == string(tmdb.KindShow))

	imports, err := importsIfPartial(ctx, s.Store, grabs)
	if err != nil {
		return rv, err
	}
	// The grabs that came after it for the same item: the one that replaced it.
	var later []store.Grab
	for _, n := range grabs {
		if n.ID > rv.grab.ID && n.State != store.GrabReplaced && coversGrab(n, imports, rv.target) {
			later = append(later, n)
		}
	}
	if err := s.reviveMixed(ctx, rv, later); err != nil {
		return rv, err
	}
	if err := s.reviveWaiting(ctx, rv, imports); err != nil {
		return rv, err
	}
	// A swap under way for a grab this will replace: nothing starts now.
	for _, c := range coveringGrabs(grabs, imports, rv.target, rv.grab.ReleaseID) {
		if busy, err := s.Store.HasSwapForGrab(ctx, c.ID); err != nil {
			return rv, err
		} else if busy {
			return rv, fmt.Errorf("%w: %s", ErrReviveSwap, c.Title)
		}
	}

	t, err := getTorrent(ctx, s.Torrents, rv.grab.IDs()...)
	switch {
	case err == nil:
		rv.how, rv.torrent = ReviveInClient, &t
		return rv, nil
	case errors.Is(err, download.ErrNotOurs):
		return rv, s.notOursRevive(ctx, rv.grab)
	case !errors.Is(err, download.ErrNoTorrent):
		return rv, err
	}
	imports, err = s.Store.Imports(ctx, requestID)
	if err != nil {
		return rv, err
	}
	if slices.ContainsFunc(imports, func(im store.Import) bool { return im.GrabID == rv.grab.ID }) {
		rv.how = ReviveImported
		return rv, nil
	}
	rv.how = ReviveResend
	// A replacer in the library (imported) is replaced by a swap (D54); one
	// still active would be left without its torrent being the one sent again.
	for _, n := range later {
		if n.State != store.GrabImported {
			return rv, fmt.Errorf("%w: «%s» (%s)", ErrReviveReplacerActive, n.Title, stateText(n.State))
		}
	}
	return rv, nil
}

// reviveMixed refuses the revival of a grab over a replacer that is in the
// library (D54) when the swap could not do it cleanly: the replacer is a
// partial pack (D42, only some episodes of the season are its), the release
// to bring back has files of its own in the library too (they would be
// mixed with the replacer's), or the replacer holds more than the target of
// the release brought back (importedReplaceable). Nothing is changed.
func (s *Service) reviveMixed(ctx context.Context, rv reviveInfo, later []store.Grab) error {
	var imported []store.Grab
	for _, n := range later {
		switch n.State {
		case store.GrabPartial:
			return fmt.Errorf("%w: «%s» è in libreria solo in parte (alcune puntate della stagione sono di altre release): decidi prima su quella dalla pagina della richiesta, poi riprova", ErrReviveMixed, n.Title)
		case store.GrabImported:
			imported = append(imported, n)
		}
	}
	if len(imported) == 0 {
		return nil
	}
	imports, err := s.Store.Imports(ctx, rv.grab.RequestID)
	if err != nil {
		return err
	}
	if slices.ContainsFunc(imports, func(im store.Import) bool { return im.GrabID == rv.grab.ID }) {
		return fmt.Errorf("%w: «%s» ha già dei file suoi in libreria e anche «%s» è in libreria: la sostituzione li mescolerebbe; decidi prima su una delle due dalla pagina della richiesta, poi riprova", ErrReviveMixed, rv.grab.Title, imported[0].Title)
	}
	for _, n := range imported {
		if importedReplaceable(n, imports, rv.target) {
			continue
		}
		what := "è il pacchetto di tutta la stagione"
		if eps := GrabEpisodes(n); len(eps) > 0 {
			what = "ha anche altre puntate"
		}
		return fmt.Errorf("%w: «%s» copre meno di «%s», che in libreria %s: per tornare indietro elimina la stagione, rifai la ricerca e scegli un'altra release", ErrRevivePack, rv.grab.Title, n.Title, what)
	}
	return nil
}

// reviveWaiting refuses the revival of a grab when the item already has a
// replacement that waits (a replaced grab still in the library, with its
// mark of removal, waiting for the new grab to be imported: D48, or by
// hand): bringing the grab back would replace that new grab and leave the
// waiting one halfway. Nothing is changed. The item is freed by cancelling
// the choice of the new grab (CancelReplacement, D55), and the texts say so;
// a replacement of the automatic kind (D48) that stalls or whose torrent is
// gone is also closed by the round of the library (CloseUpgrade).
func (s *Service) reviveWaiting(ctx context.Context, rv reviveInfo, partials []store.Import) error {
	var waiting []store.Grab
	for _, o := range rv.grabs {
		if o.ID != rv.grab.ID && o.State == store.GrabReplaced && o.RemovePending && coversGrab(o, partials, rv.target) {
			waiting = append(waiting, o)
		}
	}
	if len(waiting) == 0 {
		return nil
	}
	imports, err := s.Store.Imports(ctx, rv.grab.RequestID)
	if err != nil {
		return err
	}
	for _, o := range waiting {
		if !slices.ContainsFunc(imports, func(im store.Import) bool { return im.GrabID == o.ID }) {
			continue
		}
		for _, n := range rv.grabs {
			if n.ID == o.ID || n.ID == rv.grab.ID || n.State == store.GrabHeld || n.State == store.GrabPartial {
				continue
			}
			target, err := s.replacementTarget(ctx, o, n)
			if err != nil {
				return err
			}
			if !target {
				continue
			}
			// Three texts, by what the replacement waits for, each an
			// invitation to cancel the choice of the new one (D55). Only
			// the automatic one (D48) is also closed by the round of the
			// library, so only it says it ends by itself too.
			switch {
			case n.Method == MethodUpgrade:
				return fmt.Errorf("%w: «%s» aspetta l'import di «%s» (sostituzione automatica): annulla prima la scelta di «%s», oppure aspetta che sia importata o scartata", ErrReviveWaiting, o.Title, n.Title, n.Title)
			case n.State == store.GrabMissing:
				return fmt.Errorf("%w: «%s» aspetta l'import di «%s», che non è più fra i download: annulla prima la scelta di «%s»", ErrReviveWaiting, o.Title, n.Title, n.Title)
			default:
				return fmt.Errorf("%w: «%s» aspetta l'import di «%s»: annulla prima la scelta di «%s», altrimenti la sostituzione resta in attesa finché non è importata", ErrReviveWaiting, o.Title, n.Title, n.Title)
			}
		}
	}
	return nil
}

// notOursRevive is the refusal for a torrent that is in the client but not
// among ours: retiring (the engine seeds it to the minimum and then removes
// it) says so; any other (another category, added by hand) says where it is.
func (s *Service) notOursRevive(ctx context.Context, g store.Grab) error {
	if l, ok := s.Torrents.(allLister); ok {
		all, err := l.ListAll(ctx)
		if err != nil {
			return fmt.Errorf("leggere i torrent: %w", err)
		}
		if i := slices.IndexFunc(all, func(t download.Torrent) bool { return t.Has(g.IDs()...) }); i >= 0 && all[i].Role == download.RoleRetiring {
			return ErrReviveRetiring
		}
	}
	return userErrorf("il torrent %s è %s: non lo tocco", strings.ToLower(g.InfoHash), download.Elsewhere(s.Torrents))
}

// reviveLinked returns ErrAdoptLinked when a grab of the request other than
// the one to bring back has any of the hashes: that one may share its
// torrent with itself only.
func reviveLinked(grabs []store.Grab, except int64, ids []string) error {
	var back store.Grab
	if i := slices.IndexFunc(grabs, func(g store.Grab) bool { return g.ID == except }); i >= 0 {
		back = grabs[i]
	}
	for _, g := range grabs {
		if g.ID == except || back.Season > 0 && back.Episode == 0 && g.Season > 0 && g.Season != back.Season && g.Episode == 0 && release.Parse(g.Title).MultiSeason() {
			continue // itself, or the same pack for another season
		}
		for _, id := range g.IDs() {
			if slices.ContainsFunc(ids, func(x string) bool { return strings.EqualFold(x, id) }) {
				return ErrAdoptLinked
			}
		}
	}
	return nil
}

// planRevive is planAdopt for a grab that comes back in place (its torrent
// in the client, or gone with its imports): there is no file to read and
// nothing to send. The grabs that cover the item are replaced by the usual
// replacedBy, the torrent taken up again being the new one.
func (s *Service) planRevive(ctx context.Context, req store.Request, ar AdoptRequest, plan AdoptPlan, rv reviveInfo) (AdoptPlan, error) {
	g, tg := rv.grab, rv.target
	plan.Target = &tg
	plan.Revive = &RevivePlan{Grab: g, How: rv.how}
	plan.InfoHash, plan.Title, plan.Name, plan.Quality, plan.Size = strings.ToLower(g.InfoHash), g.Title, g.Title, g.Quality, g.Size
	plan.ExtraHashes = slices.Clone(g.ExtraHashes)
	newPath := ""
	if t := rv.torrent; t != nil {
		plan.InQBT, plan.Name, plan.Size, plan.Complete = true, t.Name, t.Size, t.Progress >= 1
		plan.Revive.Paused = t.State == download.StatePaused
		newPath = t.ContentPath
	}
	if err := reviveLinked(rv.grabs, g.ID, g.IDs()); err != nil {
		return plan, err
	}
	var err error
	if plan.Replaces, err = s.replacedBy(ctx, req, tg, g.ID, ar.Replace, ar.ForceNow, newPath); err != nil {
		return plan, err
	}
	chosenWarnings(&plan)
	return plan, nil
}

// chosenWarnings adds to a plan what the search said about the release chosen.
func chosenWarnings(plan *AdoptPlan) {
	if c := plan.Chosen; c != nil {
		if c.Refused != "" {
			plan.Warnings = append(plan.Warnings, "la ricerca aveva scartato questa release ("+c.Refused+"): la scegli tu")
		}
		if c.OverLimit {
			plan.Warnings = append(plan.Warnings, "la release è sopra il limite di dimensione")
		}
	}
}

// sameRevive reports whether the plan made again brings the grab back the
// same way as the one confirmed.
func sameRevive(a, b *RevivePlan) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.Grab.ID == b.Grab.ID && a.Grab.State == b.Grab.State && a.How == b.How
}

// recordReplaced records, in the transaction tx, that the grab g takes the
// place of the grabs of plan.Replaces: each is marked replaced (with the mark
// of removal when its torrent goes or waits for the new import), its release
// discarded, its event written. When g is a grab brought back (D40), the
// library replacement saved for each of them is forgotten, and none may have
// a swap under way.
func (s *Service) recordReplaced(ctx context.Context, tx *store.Store, plan AdoptPlan, g store.Grab, by, replaced string) error {
	why, how := "sostituito a mano da un torrent "+by, "sostituito a mano"
	if plan.Chosen != nil && plan.Chosen.Method == MethodUpgrade {
		why, how = "sostituito da un torrent "+by, "sostituito dalla sostituzione automatica"
	}
	return s.markReplaced(ctx, tx, replacedMarks{
		RequestID: plan.Request.ID, Plans: plan.Replaces, Revive: plan.Revive != nil, Auto: plan.Chosen != nil && plan.Chosen.Method == MethodUpgrade,
		NewGrab: func(store.Grab) int64 { return g.ID }, Replaced: replaced, Why: why, How: how,
	})
}

// replacedMarks is what markReplaced writes for the old grabs of a
// confirmation, for one target or several.
type replacedMarks struct {
	RequestID int64
	Plans     []ReplacePlan
	// Auto: by the automatic replacement (D48), not by a person.
	Auto bool
	// Revive: the new grab is a grab brought back (D40).
	Revive bool
	// NewGrab is the id of the grab that takes the place of old (the one
	// its library replacement is saved for).
	NewGrab func(old store.Grab) int64
	// Replaced is the note of an old grab, Why the reason its release is
	// discarded, How the start of its event.
	Replaced, Why, How string
}

// markReplaced records, in the transaction tx, that the grabs of m.Plans are
// replaced: each is marked replaced (with the mark of removal when its
// torrent goes or waits for the new import), its release discarded, its
// event written. What each was to replace itself is forgotten, or saved for the
// new one when that is not a choice by hand (inheritIn): a row left behind
// would be a right to replace. With m.Revive, none may have a swap under way.
func (s *Service) markReplaced(ctx context.Context, tx *store.Store, m replacedMarks) error {
	grabs, err := tx.Grabs(ctx, m.RequestID)
	if err != nil {
		return err
	}
	for _, rp := range m.Plans {
		old := rp.Grab
		if !m.Auto {
			if err := tx.SetGrabSilent(ctx, old.ID, nil, ""); err != nil { // a person chose for its item
				return err
			}
		}
		if m.Revive {
			if busy, err := tx.HasSwapForGrab(ctx, old.ID); err != nil {
				return err
			} else if busy {
				return fmt.Errorf("%w: %s", ErrReviveSwap, old.Title)
			}
		}
		by := slices.IndexFunc(grabs, func(g store.Grab) bool { return g.ID == m.NewGrab(old) })
		if by >= 0 && !rp.Imported {
			err = s.inheritIn(ctx, tx, old, grabs[by])
		} else {
			err = tx.DeleteReplacements(ctx, old.ID)
		}
		if err != nil {
			return err
		}
		old.State, old.Note = store.GrabReplaced, m.Replaced
		if rp.Remove {
			old.Note = "in sostituzione (" + m.Replaced + "): il torrent va ancora tolto"
		}
		if rp.Imported {
			old.Note = m.Replaced + "; " + keptInLibraryNote
		}
		if err := tx.UpdateGrab(ctx, old); err != nil {
			return err
		}
		if rp.Imported {
			// What was confirmed, kept for a retry of a failed swap.
			if err := tx.SaveReplacement(ctx, m.RequestID, m.NewGrab(old), old.ID, rp.LibraryFiles); err != nil {
				return err
			}
		}
		if rp.Remove || rp.Imported {
			// Cleared once its removal is tried, after; a crash before
			// leaves it set, and the monitor completes the removal
			// (finishReplacements).
			if err := tx.SetRemovePending(ctx, old.ID, true); err != nil {
				return err
			}
		}
		if err := discardGrab(ctx, tx, old, m.Why); err != nil {
			return err
		}
		s.eventIn(ctx, tx, old, EventReplaced, fmt.Sprintf("%s: %s (%s)", m.How, old.Title, rp.Note))
	}
	return nil
}

// reviveInPlace carries out a plan that brings a replaced grab back without
// sending anything (ReviveInClient, ReviveImported): under the lock of the
// request, plan already made again and matched with the confirmed one. read is
// the count of the episodes of the season of the target when it was read before
// the lock (see adopt): TMDB is not asked under the lock.
func (s *Service) reviveInPlace(ctx context.Context, plan AdoptPlan, read *int) (AdoptResult, error) {
	var res AdoptResult
	req, tg, rv := plan.Request, *plan.Target, plan.Revive
	log := s.log().With("request", req.ID, "grab", rv.Grab.ID, "hash", plan.InfoHash, "target", tg.String())
	total := 0
	if len(tg.Episodes) > 0 {
		if read != nil {
			total = *read
		} else {
			total, _ = s.seasonEpisodes(ctx, req, tg.Season) // 0 when unknown
		}
	}
	by, note := "scelto di nuovo a mano", "release scelta di nuovo a mano"
	replaced := "sostituito a mano da un torrent " + by + ": " + rv.Grab.Title
	var g store.Grab
	err := s.Store.Tx(ctx, func(tx *store.Store) error {
		grabs, err := tx.Grabs(ctx, req.ID)
		if err != nil {
			return err
		}
		i := slices.IndexFunc(grabs, func(x store.Grab) bool { return x.ID == rv.Grab.ID })
		if i < 0 || grabs[i].State != rv.Grab.State || !canComeBack(grabs[i], req.ByHand) {
			return ErrAdoptChanged
		}
		g = grabs[i]
		retried := g.State == store.GrabImportFailed && rv.How == ReviveInClient
		if err := tx.DeleteReplacements(ctx, g.ID); err != nil { // of an earlier confirmation
			return err
		}
		partials, err := importsIfPartial(ctx, tx, grabs)
		if err != nil {
			return err
		}
		for _, c := range coveringGrabs(grabs, partials, tg, g.ReleaseID) {
			if !slices.ContainsFunc(plan.Replaces, func(rp ReplacePlan) bool { return rp.Grab.ID == c.ID }) {
				return fmt.Errorf("%w: %s (%s); per sostituirlo usa -replace", ErrAdoptCovered, c.Title, stateText(c.State))
			}
		}
		imports, err := tx.Imports(ctx, req.ID)
		if err != nil {
			return err
		}
		inLibrary := slices.ContainsFunc(imports, func(im store.Import) bool { return im.GrabID == g.ID }) && !retried
		if rv.How == ReviveImported && !inLibrary {
			return ErrAdoptChanged
		}
		g.State, g.Note = store.GrabDownloading, ""
		wasUpgrade := g.Method == MethodUpgrade
		if !inLibrary && !byHand(g) && (plan.Chosen == nil || plan.Chosen.Method != MethodUpgrade) {
			// A person's from now on, as when it is sent again (adopt): its
			// import, its files and what takes its place go by that (findings
			// 1.7 and 1.8 of review 571). One in the library stays what it was:
			// nothing is decided for it any more.
			g.Method = MethodManual
			if err := tx.SetGrabMethod(ctx, g.ID, g.Method); err != nil {
				return err
			}
		}
		if plan.Chosen == nil || plan.Chosen.Method != MethodUpgrade {
			if err := tx.SetGrabSilent(ctx, g.ID, nil, ""); err != nil { // theirs: not searched again
				return err
			}
		}
		if retried {
			g.State, g.Note = store.GrabCompleted, "import da riprovare"
		}
		if inLibrary {
			g.State, g.Note = store.GrabImported, revivedNote(g, imports)
		}
		// A grab that stalled and was replaced would be seen stalled again
		// by the next round: the clock of the stall starts now.
		g.ProgressAt = s.now()
		if err := tx.UpdateGrab(ctx, g); err != nil {
			return err
		}
		if err := tx.SetRemovePending(ctx, g.ID, false); err != nil {
			return err
		}
		if err := s.recordReplaced(ctx, tx, plan, g, by, replaced); err != nil {
			return err
		}
		if err := markAdopted(ctx, tx, req, tg, total, note); err != nil {
			return err
		}
		if err := s.searchReplacedIn(ctx, tx, plan); err != nil {
			return err
		}
		if h, ok := oldHolding(g, imports); inLibrary && ok && !h.whole && onlyItsFiles(g) {
			// Back for the files it has: what it lacks is searched, as after
			// its import (message 550).
			l, err := lackedBy(ctx, tx, g, []library.Item{{Season: g.Season, Episodes: h.eps}}, s.now(), nil)
			if err != nil {
				return err
			}
			if len(l.short) > 0 {
				g.State = store.GrabPartial
				if err := tx.UpdateGrab(ctx, g); err != nil {
					return err
				}
				if err := searchLackIn(ctx, tx, log, g, l, s.now()); err != nil {
					return err
				}
			}
		}
		if wasUpgrade && !inLibrary {
			// An automatic replacement brought back and downloading: the library row of each grab it replaces starts from now;
			// only of one that is in the library (the row is made of an import,
			// and none is invented for a grab that has none).
			for _, rp := range plan.Replaces {
				if !rp.Imported {
					continue
				}
				if err := postponeAfterUpgradeSent(ctx, tx, req.ID, rp.Grab.ID, s.now()); err != nil {
					return err
				}
			}
		}
		s.eventIn(ctx, tx, g, EventRevived, fmt.Sprintf("%s: %s (%s, %s)", note, g.Title, tg, stateText(g.State)))
		return nil
	})
	if err != nil {
		return res, err
	}
	res.Grab, res.Revived = g, true
	s.Wake()
	log.Info("replaced grab brought back", "how", string(rv.How), "state", string(g.State), "title", g.Title)
	if testCrashAfterReplaceRecorded() {
		return res, nil // a stop here, for a test: the marks stay
	}

	if rv.How == ReviveInClient {
		s.resumeRevived(ctx, g, log)
	}
	if rv.How == ReviveImported {
		// No torrent of the new grab to wait for or to share files with:
		// the marks stay and the monitor decides at its next round, for
		// each, as for any replacement left halfway (finishReplacement).
		for _, rp := range plan.Replaces {
			res.LeftToMonitor = append(res.LeftToMonitor, strings.ToLower(rp.Grab.InfoHash))
		}
	} else {
		s.disposeReplaced(ctx, plan, replaced, log, &res)
	}
	if inTheLibrary(g) {
		if _, err := MarkFinished(ctx, s.Store, s.log(), req.ID); err != nil {
			return res, err
		}
		res.Imported = true
	}
	return res, nil
}

// revivedNote is the note of a grab that is in the library again: what it has
// there, as after its import (isImportNote), and that a person chose it again.
func revivedNote(g store.Grab, imports []store.Import) string {
	rows, methods := rowsOf(g, imports), map[string]int{}
	for _, im := range rows {
		methods[im.Method]++
	}
	return importNote(len(rows), methods) + "; scelta di nuovo a mano"
}

// resumeRevived starts again the torrent of a grab brought back, when it was
// stopped (D38 stops a replaced one that waits) and the downloader can. A
// torrent that does not start is told in the note of the grab: the grab is
// back already, and the Download page starts it.
func (s *Service) resumeRevived(ctx context.Context, g store.Grab, log *slog.Logger) {
	t, err := getTorrent(ctx, s.Torrents, g.IDs()...)
	if err != nil || t.State != download.StatePaused {
		return
	}
	r, ok := s.Torrents.(resumer)
	if !ok {
		log.Warn("revived torrent is paused and the downloader cannot resume it")
		return
	}
	if err := r.Resume(ctx, t.Hash); err != nil {
		log.Warn("revived torrent not resumed", "err", err)
		g.Note = "ripresa a mano, ma il torrent non è ripartito (" + removeReason(err) + "): riavvialo dalla pagina Download"
		if err := s.Store.UpdateGrab(ctx, g); err != nil {
			log.Error("save the note of a revived grab", "err", err)
		}
		return
	}
	log.Info("revived torrent resumed", "content_path", t.ContentPath)
}
