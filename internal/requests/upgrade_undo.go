package requests

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/library"
	"github.com/manuwazhere/eminenza/internal/store"
)

// An automatic replacement (D48) is undone by itself for any reason that is in
// its files (messages 562, 2 and 564, 1): nobody asked for it, and it never leaves
// a question. The reasons are in misread: names that do not say the episodes, an
// episode of the old one that is not there, one file in the place of many, seasons
// outside the request. Such a release is not sent (AdoptPlan.unfit, sendGroup);
// found out later, as soon as a magnet says its files (judgeUpgrade) or only at the
// import (undoAtImport), it is undone. Its torrent goes as any replaced one (finishReplacement:
// seedDecision, filesVerdict), what it was to replace is again as it was, and
// its release, which is not discarded, is not taken again for an automatic
// replacement: its grab stays (upgradeAmong.pick). Any other failure (the disk, a
// file already there, the engine) stays as it was, and so does a choice by hand.

// EventUpgradeUndone is the event of such a replacement.
const EventUpgradeUndone = "upgrade_undone"

// upgradeUndonePrefix begins its note.
const upgradeUndonePrefix = "sostituzione automatica non fatta, resta quello che c'è: "

// upgradeSentNote is the note an item has from an automatic replacement on its
// way (Adopt).
const upgradeSentNote = "release scelta dalla sostituzione automatica"

// upgradeMatchNote is the note of a complete one whose files have numbers with
// no season, until TMDB says which episodes they are (matchComing).
const upgradeMatchNote = "completa: le puntate dei suoi file si cercano su TMDB"

// upgradeMatchWait is how long it waits for that, when TMDB does not answer.
const upgradeMatchWait = 24 * time.Hour

// errSomeUnread: the names of some files say no episode, and one that is to be
// replaced is not among the others.
var errSomeUnread = errors.New("i nomi di alcuni file non dicono le puntate")

// errLacks: the files do not have some episodes of the ones to be replaced.
type errLacks struct{ eps []int }

func (e *errLacks) Error() string { return "non ha " + episodesLabel(e.eps) }

func undoneText(g store.Grab, why error) string {
	var lacks *errLacks
	var match *library.MatchError
	var outside *errOutside
	_, apart := isTitles(why)
	switch {
	case apart:
		return "i numeri e i titoli dei file sono di puntate diverse"
	case errors.As(why, &outside):
		return fmt.Sprintf("ha anche %s, che non %s nella richiesta", seasonsLabel(outside.outside), plural(len(outside.outside), "è", "sono"))
	case g.Season == 0, errors.As(why, &lacks), errors.As(why, &match), errors.Is(why, errManyForOne):
		return why.Error()
	}
	return "i nomi dei file non dicono le puntate"
}

// waitsForMatch reports whether g waits for TMDB with upgradeMatchNote.
func waitsForMatch(g store.Grab) bool {
	return g.Method == MethodUpgrade && g.State == store.GrabCompleted && g.Note == upgradeMatchNote
}

// canMatch reports whether TMDB can be asked for the episodes of numbers with no
// season (matchComing).
func (s *Service) canMatch() bool {
	_, ok := s.TMDB.(EpisodeOrders)
	return ok
}

// misnamed reports whether err, of the import of a release, is of what its files
// are: numbers with no season only once TMDB does not say them.
func (s *Service) misnamed(err error, releaseID, hash string) bool {
	if err == nil {
		return false
	}
	if _, apart := isTitles(err); apart {
		return true
	}
	if awaitsMatching(err.Error()) {
		return !s.canMatch() || s.notMatched(releaseID, hash, nil)
	}
	var names *library.FilesError
	var match *library.MatchError
	return errors.As(err, &names) || errors.As(err, &match) || isOutside(err)
}

// unfitFor is why a release with the files items, and unread that say nothing,
// cannot take the place of olds by itself; nil when it can. of are the episodes
// it is to give, of those of olds: all of them when there is none. What it has
// besides does not count.
func unfitFor(items []library.Item, unread []library.File, olds []store.Grab, imports []store.Import, of []int) error {
	if err := oneForMany(items, rowsOfAll(olds, imports)); err != nil {
		return err
	}
	has := itemEpisodes(items)
	var lacked []int
	for _, o := range olds {
		h, ok := oldHolding(o, imports)
		if !ok {
			continue // not of the files of the new one: the swap refuses it
		}
		for _, e := range h.eps {
			if !slices.Contains(has, e) && (len(of) == 0 || slices.Contains(of, e)) {
				lacked = append(lacked, e)
			}
		}
	}
	switch {
	case len(lacked) == 0:
		return nil
	case len(unread) > 0:
		return errSomeUnread
	}
	return &errLacks{sortedCopy(lacked)}
}

// outsideNow is checkOutside for a torrent that is not complete, or not sent;
// one matched with TMDB has no such seasons, as at the import.
func (s *Service) outsideNow(ctx context.Context, g store.Grab, files []download.File, savePath string) error {
	if _, how, err := s.mappedFiles(ctx, g.RequestID, g.InfoHash, savePath); err != nil || how != "" {
		return err
	}
	lf, err := libraryFiles(savePath, files, false)
	if err != nil {
		return nil // the import tells it
	}
	return s.checkOutside(ctx, g, lf)
}

// misread is why the automatic replacement g cannot take the place of olds for
// what its files are, nil when it is not so; part: with others of a group, each
// for its own episodes. waits reports that TMDB has still to say it.
func (s *Service) misread(ctx context.Context, g store.Grab, files []download.File, savePath string, olds []store.Grab, part, done bool) (why error, waits bool, err error) {
	req, err := s.Store.Request(ctx, g.RequestID)
	if err != nil {
		return nil, false, err
	}
	imports, err := s.Store.Imports(ctx, g.RequestID)
	if err != nil {
		return nil, false, err
	}
	if !done {
		if err := s.outsideNow(ctx, g, files, savePath); err != nil {
			if isOutside(err) {
				return err, false, nil
			}
			return nil, false, err
		}
	}
	items, unread, rerr := s.readItems(ctx, req, g, savePath, files, done)
	switch {
	case ctx.Err() != nil:
		return nil, false, ctx.Err()
	case rerr == nil:
		var of []int
		if part {
			of = GrabEpisodes(g)
		}
		return unfitFor(items, unread, olds, imports, of), false, nil
	case s.misnamed(rerr, g.ReleaseID, g.InfoHash):
		return rerr, false, nil
	case awaitsMatching(rerr.Error()):
		return rerr, true, nil
	}
	return nil, false, nil
}

// takesPlaceOf are the downloads g is to take the place of: olds, or the one it
// replaces with the others of its group (part).
func (s *Service) takesPlaceOf(ctx context.Context, g store.Grab, olds []store.Grab) (_ []store.Grab, part bool, err error) {
	if len(olds) > 0 {
		return olds, false, nil
	}
	grabs, err := s.Store.Grabs(ctx, g.RequestID)
	if err != nil {
		return nil, false, err
	}
	old, ok, err := s.groupOld(ctx, g, grabs)
	if err != nil || !ok {
		return nil, false, err
	}
	return []store.Grab{old}, true, nil
}

// againByHand reports whether g, sent by the program, was chosen again by a
// person while its torrent was still there (revive.go): it is theirs. It is for
// the grabs brought back before that wrote MethodManual (message 630) and for
// those in the library, which keep their method.
func (s *Service) againByHand(ctx context.Context, g store.Grab) (bool, error) {
	events, err := s.Store.Events(ctx, g.RequestID)
	return slices.ContainsFunc(events, func(e store.Event) bool { return e.Kind == EventRevived && e.GrabID == g.ID }), err
}

// judgeUpgrade undoes g, an automatic replacement on its way whose files t has
// just told, when it cannot take the place of what is there for what they are.
// again reports a failure: the next round looks at them first of all.
func (s *Service) judgeUpgrade(ctx context.Context, g store.Grab, t *download.Torrent, log *slog.Logger) (_ store.Grab, note string, undone, again bool) {
	if g.Method != MethodUpgrade || s.Library == nil || t == nil || t.Progress >= 1 || t.Invalid || t.Conflict || t.State == download.StateError ||
		!g.State.Active() || len(g.Gives) > 0 || s.lookedInside(g, "") != "" {
		return g, "", false, false
	}
	failed := func(err error) (store.Grab, string, bool, bool) {
		log.Warn("files of an automatic replacement not judged: looked at at the next round", "err", err)
		return g, "", false, true
	}
	files, err := s.Torrents.Files(ctx, t.Hash)
	if err != nil {
		return failed(err)
	}
	if len(files) == 0 {
		return g, "", false, false // a magnet with no metadata yet
	}
	if theirs, err := s.againByHand(ctx, g); err != nil {
		return failed(err)
	} else if theirs {
		return g, "", false, false
	}
	olds, err := s.oldGrabsToReplace(ctx, g)
	if err != nil {
		return failed(err)
	}
	place, part, err := s.takesPlaceOf(ctx, g, olds)
	if err != nil {
		return failed(err)
	}
	why, waits, err := s.misread(ctx, g, files, t.SavePath, place, part, false)
	if err != nil {
		return failed(err)
	}
	if why == nil || waits {
		if g.Season == 0 {
			s.lookedInside(g, "film") // lookInside does it for a show
		}
		return g, "", false, false
	}
	ng, note, undone, err := s.undoUpgrade(ctx, g, olds, why, log)
	if err != nil {
		return failed(err)
	}
	return ng, note, undone, false
}

// undoAtImport is judgeUpgrade for a replacement that is complete, with done
// false when the import goes on.
func (s *Service) undoAtImport(ctx context.Context, g store.Grab, t *download.Torrent, olds []store.Grab, log *slog.Logger) (_ store.Grab, action string, done bool) {
	files, err := s.Torrents.Files(ctx, t.Hash)
	if err != nil {
		return g, "", false // the import tells it
	}
	theirs, err := s.againByHand(ctx, g)
	if err == nil && theirs {
		return g, "", false
	}
	var place []store.Grab
	var part bool
	if err == nil {
		place, part, err = s.takesPlaceOf(ctx, g, olds)
	}
	var why error
	var waits bool
	if err == nil {
		why, waits, err = s.misread(ctx, g, files, t.SavePath, place, part, true)
	}
	switch {
	case err != nil:
		log.Error("files of an automatic replacement not read: import left to the next round", "err", err)
		return g, "import rimandato: errore nel leggere i file", true
	case why == nil:
		return g, "", false
	case waits && s.now().Sub(g.ProgressAt) < upgradeMatchWait:
		g.Note = upgradeMatchNote
		return g, upgradeMatchNote, true
	}
	ng, note, undone, err := s.undoUpgrade(ctx, g, olds, why, log)
	if err != nil {
		log.Error("automatic replacement not undone: tried again at the next round", "err", err)
		return g, "import rimandato: errore nel salvare", true
	}
	return ng, note, undone
}

// undoUpgrade gives up g, for what its files are: with its group, if it is of
// one. olds are the downloads it was to replace. undone is false for a movie with
// nothing to go back to. The lock of the request is held.
func (s *Service) undoUpgrade(ctx context.Context, g store.Grab, olds []store.Grab, why error, log *slog.Logger) (_ store.Grab, note string, undone bool, err error) {
	grabs, err := s.Store.Grabs(ctx, g.RequestID)
	if err != nil {
		return g, "", false, err
	}
	text := undoneText(g, why)
	if old, ok, err := s.groupOld(ctx, g, grabs); err != nil {
		return g, "", false, err
	} else if ok {
		members, err := s.groupOf(ctx, old, grabs)
		if err != nil {
			return g, "", false, err
		}
		if busy, err := s.Store.HasSwap(ctx, g.RequestID); err != nil {
			return g, "", false, err
		} else if busy {
			return g, "", false, errors.New("one of its group is being imported")
		}
		note = upgradeUndonePrefix + "una delle release che dovevano sostituirlo insieme non va bene: " + text
		if err := s.dropGroup(ctx, old, members, note, text, log); err != nil {
			return g, "", false, err
		}
		s.touch(members...)
		return s.grabNow(ctx, g), note, true, nil
	}
	if g.Season == 0 && len(olds) == 0 {
		return g, "", false, nil
	}
	note = upgradeUndonePrefix + text
	err = s.Store.Tx(ctx, func(tx *store.Store) error {
		o := g
		o.State, o.Note = store.GrabReplaced, note
		if err := tx.UpdateGrab(ctx, o); err != nil {
			return err
		}
		if err := tx.SetRemovePending(ctx, g.ID, true); err != nil {
			return err
		}
		if err := tx.DeleteReplacements(ctx, g.ID); err != nil {
			return err
		}
		if err := tx.AddEvent(ctx, store.Event{RequestID: g.RequestID, GrabID: g.ID, Kind: EventUpgradeUndone, Message: note + ": " + g.Title}); err != nil {
			return err
		}
		if err := clearReplacingNotesIn(ctx, tx, g); err != nil {
			return err
		}
		items, err := tx.Items(ctx, g.RequestID)
		if err != nil {
			return err
		}
		for _, it := range items {
			if it.Season == g.Season && it.State == store.StateSent && it.Note == upgradeSentNote {
				if err := tx.SetItem(ctx, g.RequestID, it.Season, it.Episode, it.State, ""); err != nil {
					return err
				}
			}
		}
		if len(olds) == 0 { // what was there went another way
			return searchGoneIn(ctx, tx, log, o, note, s.now())
		}
		return nil
	})
	if err != nil {
		return g, "", false, fmt.Errorf("undo the automatic replacement: %w", err)
	}
	log.Info("automatic replacement undone for what its files are: what was there stays", "reason", why.Error())
	s.touch(g)
	restored := false
	for _, o := range olds { // not done here, a round does it (finishReplacements)
		restored = s.oldImportedState(ctx, o, log) == oldRestored || restored
	}
	if restored {
		if _, err := MarkFinished(ctx, s.Store, s.log(), g.RequestID); err != nil {
			log.Warn("request not marked as finished", "err", err)
		}
	}
	return s.grabNow(ctx, g), note, true, nil
}
