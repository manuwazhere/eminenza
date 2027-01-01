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
	"github.com/manuwazhere/eminenza/internal/scoring"
	"github.com/manuwazhere/eminenza/internal/store"
)

// The end of a held pack (D42, C4-B). A held pack stays in the downloader
// while the episodes of its season are searched one by one; what happens to
// it from then on:
//
//   - it completes: of 1080p or more, or not worse than any episode grab of
//     the season as the profile ranks them today, it replaces the whole season
//     with the swap of D36, but for the episodes chosen by hand. Worse than
//     some: it gives only the episodes the library lacks, and goes (it becomes
//     partial). It is the rule of any larger release (overlap.go);
//   - every episode of the season is imported before it completes: it goes
//     with its partial files;
//   - its torrent is broken (files outside its folder, in conflict): it goes
//     without files, as any torrent.
//
// Its torrent goes only through dispose (seedDecision and filesVerdict), the
// library files of the replaced episodes only through the swap.

// Event kinds of the end of a held pack.
const (
	// EventHeldSwapped: the pack, not worse than any episode, replaced the
	// whole season in the library.
	EventHeldSwapped = "held_swapped"
	// EventHeldPartial: the pack, worse than some episode, gave the episodes
	// the library lacked.
	EventHeldPartial = "held_partial"
	// EventHeldDropped: every episode was imported before the pack
	// completed, or it is no use any more: it went.
	EventHeldDropped = "held_dropped"
)

// heldWaitPrefix starts the notes of a held pack that waits for something
// (an import that failed, an error of the client): the next round that finds
// nothing to wait for writes heldNote again.
const heldWaitPrefix = "pacchetto in sospeso: "

// heldAloneText ends the note of a held pack that cannot be imported.
const heldAloneText = "le puntate si cercano una per una"

// heldImportText is why a held pack cannot be imported, without the way out of a
// failed import («Risolvi…»), which a held one does not have.
func heldImportText(err error) string {
	text := err.Error()
	for _, mark := range []string{titlesMark, absoluteToMatch} {
		text = strings.ReplaceAll(text, ": "+mark, "")
	}
	return text + "; " + heldAloneText
}

// heldStay keeps a held pack as it is, with the reason in its note.
func (s *Service) heldStay(ctx context.Context, g store.Grab, c Check, note string, log *slog.Logger, dry bool) (Check, error) {
	g.State = store.GrabHeld
	note = heldWaitPrefix + note
	if g.Note != note {
		log.Warn("held pack waits", "why", note)
	}
	g.Note = note
	c.Grab, c.Action = g, note
	return c, s.saveGrab(ctx, g, dry)
}

// seasonTarget is what the ranking of a season needs of the profile of
// today: the original language, the usual length of an episode (the most
// common one in the season, the longest on a tie, else the one of the
// request, else the profile's) and the number of episodes.
func seasonTarget(p *scoring.Profile, req store.Request, eps []store.Episode, season int) scoring.Target {
	counts := map[int]int{}
	n := 0
	for _, e := range eps {
		if e.Season != season {
			continue
		}
		n++
		if e.Runtime > 0 {
			counts[e.Runtime]++
		}
	}
	best, bestN := 0, 0
	for m, c := range counts {
		if c > bestN || c == bestN && m > best {
			best, bestN = m, c
		}
	}
	if best == 0 {
		best = req.Runtime
	}
	minutes, _ := p.Runtime(best, true)
	return scoring.Target{Original: req.OriginalLanguage, Italian: ItalianTitles(req), Minutes: minutes, Episodes: n, Prefer: scoring.PreferOf(req.Quality)}
}

// decideToday ranks one grab alone with the profile of today, from its title
// and size (never from the score saved when it was sent). Seeders are the
// minimum for both sides of a comparison: they are not known for a grab, and
// a tie there means "not worse".
func decideToday(p *scoring.Profile, t scoring.Target, g store.Grab) scoring.Decision {
	return p.RankTarget([]scoring.Candidate{{Name: g.Title, Size: g.Size, Seeders: p.MinSeeders}}, t)[0]
}

// packWorseThan reports whether a larger release (a held pack) ranks after the
// grab o of an episode of its season, and why in Italian. A grab chosen by hand (adopted,
// or taken from a search by hand) is better than any automatic pack; a pack
// chosen by hand (adopted or manual) is never worse than anything, not even
// than grabs chosen by hand: the person chose it over them (D36), so the swap
// is made. Both sides are
// ranked with the profile of today: a pack that today's profile rejects is
// worse than anything; an episode it rejects is worse than any accepted
// pack. Two accepted ones go by scoring.Compare, and a tie is "not worse".
func packWorseThan(p *scoring.Profile, t scoring.Target, pack, o store.Grab) (worse bool, why string) {
	if pack.Method == MethodAdopted || pack.Method == MethodManual {
		return false, ""
	}
	if o.Method == MethodAdopted || o.Method == MethodManual {
		return true, o.Title + " (scelta a mano)"
	}
	pd := decideToday(p, t, pack)
	if !pd.Accepted() {
		return true, "il pacchetto oggi non è accettato dal profilo"
	}
	od := decideToday(p, t, o)
	if !od.Accepted() {
		return false, ""
	}
	if scoring.Compare(pd, od) > 0 {
		return true, o.Title
	}
	return false, ""
}

// heldSeason is what a held pack is compared with.
type heldSeason struct {
	others   []store.Grab // grabs of the season, not replaced (but with their files still in the library), held or partial: compared
	partials []store.Grab // downloads of the season that gave some episodes: replaced by a pack not worse, compared too
	imports  []store.Import
	byGrab   map[int64][]store.Import
}

func (s *Service) heldSeasonOf(ctx context.Context, g store.Grab) (heldSeason, error) {
	var hs heldSeason
	grabs, err := s.Store.Grabs(ctx, g.RequestID)
	if err != nil {
		return hs, err
	}
	if hs.imports, err = s.Store.Imports(ctx, g.RequestID); err != nil {
		return hs, err
	}
	hs.byGrab = map[int64][]store.Import{}
	for _, im := range hs.imports {
		hs.byGrab[im.GrabID] = append(hs.byGrab[im.GrabID], im)
	}
	for _, o := range grabs {
		if o.ID == g.ID || o.Season != g.Season {
			continue
		}
		switch o.State {
		case store.GrabHeld:
		case store.GrabReplaced:
			if len(hs.byGrab[o.ID]) > 0 { // it waits for another, and is there until that comes
				hs.others = append(hs.others, o)
			}
		case store.GrabPartial:
			hs.partials = append(hs.partials, o)
		default:
			hs.others = append(hs.others, o)
		}
	}
	return hs, nil
}

// heldBusy says what keeps a held pack from being decided now: a grab of its
// season being sent, or one with a swap under way.
func (s *Service) heldBusy(ctx context.Context, g store.Grab, hs heldSeason) (string, error) {
	for _, o := range hs.others {
		if o.State == store.GrabReserved {
			return "un invio della stagione è in corso", nil
		}
	}
	for _, o := range append(append([]store.Grab{g}, hs.others...), hs.partials...) {
		has, err := s.Store.HasSwapForGrab(ctx, o.ID)
		if err != nil {
			return "", err
		}
		if has {
			return "sostituzione in corso", nil
		}
	}
	return "", nil
}

// completeHeld decides a held pack whose torrent is complete (the client is
// not checking or moving its files) and imports it as D42 says.
func (s *Service) completeHeld(ctx context.Context, g store.Grab, t *download.Torrent, log *slog.Logger, dry bool) (Check, error) {
	c := Check{Torrent: t}
	profile, err := s.profileNow(ctx)
	if err != nil {
		return c, err
	}
	if profile == nil {
		return s.heldStay(ctx, g, c, "nessun profilo per confrontare il pacchetto con le puntate", log, dry)
	}
	req, err := s.Store.Request(ctx, g.RequestID)
	if err != nil {
		return c, err
	}
	eps, err := s.Store.Episodes(ctx, g.RequestID)
	if err != nil {
		return c, err
	}
	hs, err := s.heldSeasonOf(ctx, g)
	if err != nil {
		return c, err
	}
	if busy, err := s.heldBusy(ctx, g, hs); err != nil {
		return c, err
	} else if busy != "" {
		return s.heldStay(ctx, g, c, busy, log, dry)
	}
	items, err := s.planImport(ctx, g, t)
	if err != nil {
		return s.heldStay(ctx, g, c, "import non possibile: "+heldImportText(err), log, dry)
	}

	// The same rule as any larger release (overlap.go), but below 1080p it
	// must not be worse than any episode of the season.
	olds := overlapping(g, items, append(slices.Clone(hs.others), hs.partials...), hs.imports)
	if why := worseThanThere(profile, seasonTarget(profile, req, eps, g.Season), g, append(slices.Clone(hs.others), hs.partials...), hs.imports); why != "" {
		return s.heldGivesMissing(ctx, req, g, c, hs, items, why, log, dry)
	}
	return s.heldReplacesSeason(ctx, req, g, c, hs, items, olds, log, dry)
}

// heldReplacesSeason: the pack takes the place of the episodes of its season.
// It is imported with a swap that replaces those in the library; the grabs of
// the episodes (imported or not) become replaced, with their release discarded
// and their torrent still to go (remove_pending: the next round removes them
// as any replaced grab, with seedDecision and filesVerdict), and the season is
// sent. All or nothing, in the transaction of the commit of the swap. An
// episode chosen by hand stays (unless the pack was too), and so does one the
// pack lacks: the pack is partial then, and the season what everyone gives
// (settleSeasonIn).
func (s *Service) heldReplacesSeason(ctx context.Context, req store.Request, g store.Grab, c Check, hs heldSeason, items []library.Item, olds []store.Grab, log *slog.Logger, dry bool) (Check, error) {
	ov, err := s.overlapOf(ctx, g, items, olds, nil, hs.imports, "")
	if err != nil {
		return c, err
	}
	if len(ov.items) == 0 {
		return s.heldGivesMissing(ctx, req, g, c, hs, items, "quello che c'è, scelto a mano", log, dry)
	}
	if dry {
		c.Grab = g
		c.Action = fmt.Sprintf("pacchetto completo, non peggiore delle puntate: verrebbe importato al loro posto (%d file, %d grab sostituiti)", len(ov.items), len(ov.gone))
		return c, nil
	}
	failed := false
	opts := swapOpts{
		event: EventHeldSwapped,
		note:  "; il pacchetto sostituisce le puntate della stagione",
		extra: func(tx *store.Store) error {
			if err := replaceIn(ctx, tx, ov.gone, packReplacedNote, "sostituito dal pacchetto della stagione"); err != nil {
				return err
			}
			if len(ov.lacked)+len(ov.coming) > 0 {
				return searchLackIn(ctx, tx, log, g, ov.lack, s.now())
			}
			if err := tx.SetItem(ctx, g.RequestID, g.Season, 0, store.StateSent, "pacchetto importato al posto delle puntate"); err != nil {
				return err
			}
			// A pack of a part lacks nothing it said it had, and is not the season.
			return settleSeasonIn(ctx, tx, log, g.RequestID, g.Season, heldItemNote, s.now())
		},
		failed: func(err error) (store.Grab, string) {
			failed = true
			cc, _ := s.heldStay(ctx, g, c, "import della stagione non riuscito, resta in sospeso: "+err.Error(), log, false)
			return cc.Grab, cc.Action
		},
	}
	if len(ov.stay) > 0 || len(ov.short) > 0 {
		opts.state = store.GrabPartial
	}
	done, action := s.swapWith(ctx, req, g, ov.items, inLibraryOf(ov.gone, hs.imports), opts, log)
	c.Grab, c.Action = done, action
	if !failed && (done.State == store.GrabImported || done.State == store.GrabPartial) {
		// The grabs replaced are settled in the database: the rest of this
		// round must not save its older copy of them.
		s.touch(ov.gone...)
		log.Info("held pack complete and not worse than the episodes: it replaces the season", "replaced", len(ov.gone), "kept", len(ov.stay), "files", len(ov.items))
	}
	return c, nil
}

// heldGivesMissing: the pack is worse than at least one episode: the
// episodes stay. Before it goes it imports the episodes the library lacks
// (no imports and no grab of an episode of its own): a file with several
// episodes only when all are missing. With nothing missing it goes at once.
func (s *Service) heldGivesMissing(ctx context.Context, req store.Request, g store.Grab, c Check, hs heldSeason, items []library.Item, worseThan string, log *slog.Logger, dry bool) (Check, error) {
	// C4-B 2: an episode whose import failed is no episode the library has,
	// and the pack is its only other copy: it stays as a reserve (as
	// dropHeldIfAllImported keeps it) until that import succeeds or the grab
	// goes. Nothing is imported or removed meanwhile.
	if n := failedEpisodeInPack(hs, g.Season, items); n > 0 {
		return s.heldStay(ctx, g, c, fmt.Sprintf("la puntata %d non è stata importata: tengo il pacchetto come riserva", n), log, dry)
	}
	have := map[int]bool{}
	for _, im := range hs.imports {
		if im.Season == g.Season {
			for _, e := range ImportedEpisodes(im) {
				have[e] = true
			}
		}
	}
	for _, o := range hs.others {
		if o.State == store.GrabMissing && !byHand(o) && notThere(o, hs.imports) {
			continue // its torrent is gone: the pack has the episode
		}
		for _, e := range GrabEpisodes(o) {
			have[e] = true
		}
	}
	var wanted []library.Item
	for _, it := range items {
		if len(it.Episodes) > 0 && !slices.ContainsFunc(it.Episodes, func(e int) bool { return have[e] }) {
			wanted = append(wanted, it)
		}
	}
	if dry {
		c.Grab = g
		c.Action = fmt.Sprintf("pacchetto completo, peggiore di %s: verrebbero importati %d file mancanti e il pacchetto tolto", worseThan, len(wanted))
		return c, nil
	}
	if len(wanted) > 0 {
		failed := false
		opts := swapOpts{
			state: store.GrabHeld,
			event: EventHeldPartial,
			note:  "; il pacchetto è peggiore di " + worseThan + ": importate solo le puntate mancanti",
			extra: func(tx *store.Store) error { // they were searched one by one
				return settleSeasonIn(ctx, tx, log, g.RequestID, g.Season, heldItemNote, s.now())
			},
			failed: func(err error) (store.Grab, string) {
				failed = true
				cc, _ := s.heldStay(ctx, g, c, "import delle puntate mancanti non riuscito, resta in sospeso: "+err.Error(), log, false)
				return cc.Grab, cc.Action
			},
		}
		done, action := s.swapWith(ctx, req, g, wanted, nil, opts, log)
		if failed {
			c.Grab, c.Action = done, action
			return c, nil
		}
		if has, err := s.Store.HasSwapForGrab(ctx, g.ID); err != nil {
			return c, err
		} else if has {
			// Committed and not finished: the next round finishes it, and
			// then the pack goes (its files are the source of the swap until
			// then).
			c.Grab, c.Action = done, action
			return c, nil
		}
		g = done
		log.Info("held pack complete and worse than an episode: its missing episodes imported", "worse_than", worseThan, "files", len(wanted))
	}
	imports, err := s.Store.Imports(ctx, g.RequestID)
	if err != nil {
		return c, err
	}
	hasImports := slices.ContainsFunc(imports, func(im store.Import) bool { return im.GrabID == g.ID })
	return s.heldAway(ctx, g, c, hasImports, EventHeldPartial,
		"pacchetto peggiore di "+worseThan+": tenute le puntate", log)
}

// heldAway removes the torrent of a held pack that is no use any more, as
// any torrent that goes (seedDecision, filesVerdict; complete and below the
// minimum it seeds on to it), and the grab goes with it: partial when some
// files of the pack are in the library (its imports stay), replaced
// otherwise, its release discarded for good in both. If the torrent cannot
// go now the pack stays held, and the next round tries again.
func (s *Service) heldAway(ctx context.Context, g store.Grab, c Check, hasImports bool, kind, what string, log *slog.Logger) (Check, error) {
	t := c.Torrent
	files, why := filesVerdict(ctx, s.Torrents, s.SavePath, *t, nil, log)
	seed := seedDecision(s.Torrents, *t, true, RetireInBackground)
	r, err := dispose(ctx, s.Torrents, t.Hash, seed, files, log, "held pack gone: "+what, "content_path", t.ContentPath, "save_path", s.SavePath)
	if errors.Is(err, ErrTorrentChecking) {
		return s.heldStay(ctx, g, c, checkingNote, log, false)
	}
	if err != nil {
		return s.heldStay(ctx, g, c, "rimozione non riuscita: "+removeReason(err), log, false)
	}
	if r.kept {
		files, why = false, keptMeanwhile
	}
	removed := "rimosso con i file parziali"
	if t.Progress >= 1 {
		removed = "rimosso con i suoi file" // a complete pack: its files are not partial
	}
	switch {
	case r.retired && r.completed:
		removed = "lasciato a seminare fino al minimo di rapporto (completato nel frattempo)"
	case r.retired:
		removed = "lasciato a seminare fino al minimo di rapporto (" + seed.seedText(t.Progress) + ")"
	case !files:
		removed = "rimosso senza toccare i file (" + why + ")"
	}
	g.State, g.Note = store.GrabReplaced, what+", "+removed
	if hasImports {
		g.State = store.GrabPartial
	}
	err = s.Store.Tx(ctx, func(tx *store.Store) error {
		if err := tx.UpdateGrab(ctx, g); err != nil {
			return err
		}
		if err := discardGrab(ctx, tx, g, what); err != nil {
			return err
		}
		return tx.AddEvent(ctx, store.Event{RequestID: g.RequestID, GrabID: g.ID, Kind: kind, Message: g.Note + ": " + g.Title})
	})
	if err != nil {
		return c, fmt.Errorf("save the end of the held pack %d: %w", g.ID, err)
	}
	c.Grab, c.Action = g, g.Note
	return c, nil
}

// dropHeldIfAllImported: every episode of the season is imported before the
// pack completes (and none is still in download or failed, which keeps the
// pack as a reserve): it goes with its partial files. It reports whether it
// did anything (or, with dry, would).
func (s *Service) dropHeldIfAllImported(ctx context.Context, g store.Grab, c Check, log *slog.Logger, dry bool) (Check, bool, error) {
	eps, err := s.Store.Episodes(ctx, g.RequestID)
	if err != nil {
		return c, false, err
	}
	var season []int
	for _, e := range eps {
		if e.Season == g.Season {
			season = append(season, e.Episode)
		}
	}
	if len(season) == 0 {
		return c, false, nil
	}
	hs, err := s.heldSeasonOf(ctx, g)
	if err != nil {
		return c, false, err
	}
	state := map[int64]store.GrabState{}
	for _, o := range append(slices.Clone(hs.others), hs.partials...) {
		state[o.ID] = o.State
		if o.State != store.GrabImported && o.State != store.GrabPartial {
			return c, false, nil // in download, blocked, failed: the pack stays as a reserve
		}
	}
	have := map[int]bool{}
	for _, im := range hs.imports {
		if _, ok := state[im.GrabID]; im.Season != g.Season || !ok && im.GrabID != g.ID {
			continue // another season, or the files of a grab that is going
		}
		for _, e := range ImportedEpisodes(im) {
			have[e] = true
		}
	}
	for _, e := range season {
		if !have[e] {
			return c, false, nil
		}
	}
	if dry {
		c.Grab = g
		c.Action = "tutte le puntate sono importate: il pacchetto verrebbe tolto con i file parziali"
		if c.Torrent != nil && c.Torrent.Progress >= 1 {
			c.Action = "tutte le puntate sono importate: il pacchetto verrebbe tolto con i suoi file"
		}
		return c, true, nil
	}
	if busy, err := s.heldBusy(ctx, g, hs); err != nil {
		return c, false, err
	} else if busy != "" {
		return c, false, nil
	}
	log.Info("every episode of the season is imported: the held pack goes with its partial files")
	hasImports := len(hs.byGrab[g.ID]) > 0
	cc, err := s.heldAway(ctx, g, c, hasImports, EventHeldDropped, "tutte le puntate della stagione sono già importate: pacchetto tolto", log)
	return cc, true, err
}

// heldBroken ends a held pack whose torrent is broken, as a torrent that
// cannot go on: it goes without its files, never with them (they are not its
// own). invalid: its files would be outside its folder, so the release is
// discarded for good, and the grab stays replaced; otherwise (conflict: its
// files would land on another torrent's) only this send failed, the release
// is not at fault and the grab goes, so that the pack may be found again.
// Nothing is looked for in place of it: the episodes of the season are
// searched already.
func (s *Service) heldBroken(ctx context.Context, g store.Grab, c Check, invalid bool, log *slog.Logger, dry bool) (Check, error) {
	why := conflictNote
	if invalid {
		why = invalidNote
	}
	if dry {
		c.Grab, c.Action = g, "pacchetto in sospeso con un torrent che non può andare avanti ("+why+"): verrebbe tolto senza file"
		return c, nil
	}
	if err := s.mayChoose(ctx, g.RequestID, ByProgram); errors.Is(err, ErrChoiceByHand) {
		return s.heldStay(ctx, g, c, why, log, false) // of a title by hand nothing broken goes by itself
	} else if err != nil {
		return c, err
	}
	if _, err := dispose(ctx, s.Torrents, c.Torrent.Hash, SeedState{}, false, log, "held pack with a broken torrent gone, without files", "reason", why); err != nil {
		return s.heldStay(ctx, g, c, "torrent non valido, rimozione non riuscita: "+removeReason(err), log, false)
	}
	if !invalid {
		if err := s.Store.DeleteGrab(ctx, g.ID); err != nil {
			return c, err
		}
		s.event(ctx, g, EventSendError, fmt.Sprintf("pacchetto in sospeso con un torrent in conflitto (%s): tolto senza file, release non scartata: %s", why, g.Title), false)
		c.Grab, c.Action = g, "pacchetto in sospeso tolto: "+why
		return c, nil
	}
	g.State, g.Note = store.GrabReplaced, "pacchetto in sospeso tolto senza file: "+why
	err := s.Store.Tx(ctx, func(tx *store.Store) error {
		if err := tx.UpdateGrab(ctx, g); err != nil {
			return err
		}
		if err := discardGrab(ctx, tx, g, invalidNote); err != nil {
			return err
		}
		return tx.AddEvent(ctx, store.Event{RequestID: g.RequestID, GrabID: g.ID, Kind: EventReplaced, Message: g.Note + ", release scartata per sempre: " + g.Title})
	})
	if err != nil {
		return c, fmt.Errorf("discard the held pack %d: %w", g.ID, err)
	}
	c.Grab, c.Action = g, g.Note
	return c, nil
}

// touch remembers grabs changed under the lock of their request during this
// round of Check: the round skips them (its list of grabs is older than the
// change, and saving it would bring back what was replaced).
func (s *Service) touch(grabs ...store.Grab) {
	s.touchedMu.Lock()
	defer s.touchedMu.Unlock()
	if s.touched == nil {
		s.touched = map[int64]bool{}
	}
	for _, g := range grabs {
		s.touched[g.ID] = true
	}
}

// isTouched reports whether a grab was changed since the round began (touch).
func (s *Service) isTouched(grab int64) bool {
	s.touchedMu.Lock()
	defer s.touchedMu.Unlock()
	return s.touched[grab]
}

// forgetTouched begins a round: its list of grabs is read after it.
func (s *Service) forgetTouched() {
	s.touchedMu.Lock()
	defer s.touchedMu.Unlock()
	s.touched = nil
}

// heldNoteIsWait reports whether a held pack waits for something.
func heldNoteIsWait(note string) bool { return strings.HasPrefix(note, heldWaitPrefix) }

// failedEpisodeInPack returns the first episode of the pack (a file of items)
// that a grab of the season in import_failed holds and no import of the
// library has (an import of another season does not count), or 0.
func failedEpisodeInPack(hs heldSeason, season int, items []library.Item) int {
	inPack := map[int]bool{}
	for _, it := range items {
		for _, e := range it.Episodes {
			inPack[e] = true
		}
	}
	imported := map[int]bool{}
	for _, im := range hs.imports {
		if im.Season != season { // the imports are those of the whole request
			continue
		}
		for _, e := range ImportedEpisodes(im) {
			imported[e] = true
		}
	}
	for _, o := range hs.others {
		if o.State != store.GrabImportFailed {
			continue
		}
		for _, e := range GrabEpisodes(o) {
			if inPack[e] && !imported[e] {
				return e
			}
		}
	}
	return 0
}
