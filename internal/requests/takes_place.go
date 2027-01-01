package requests

import (
	"context"
	"slices"
	"strings"

	"github.com/manuwazhere/eminenza/internal/store"
)

// Who takes the place of whom in the library (message 585). A download that
// nobody chose replaces only what the replacement saved for it names
// (library_replacements): by its title and its id alone, a pack sent for the
// missing episodes would have those of the library too, and take for itself the
// old download that waits for another. Whatever else is there it decides about
// at its import, by its files (importOverlap). One chosen by hand replaces
// every older one that it covers, saved or not.

// takesPlace reports whether n was sent to take the place of old, a download
// with files in the library. That n holds all that old has is for swapMatches.
func (s *Service) takesPlace(ctx context.Context, st *store.Store, n, old store.Grab) (bool, error) {
	if n.ID > old.ID && byHand(n) {
		return true, nil
	}
	saved, err := st.Replacements(ctx, n.ID)
	_, named := saved[old.ID]
	return named, err
}

// replacementTarget says whether n is the grab that the old grab waits for, or
// that has taken its place: used by oldImportedState, packWaitedByReplacement,
// CloseUpgrade, the cancel of a choice and the revival. n is not replaced and
// covers what the old one covers (swapMatches). A held or a partial pack (D42)
// is never one that is waited for: callers that can meet them skip those.
//
// With files in the library it is takesPlace: so one older grab counts too
// (D54, a replacement in reverse), named by its saved replacement. An old grab
// whose files another has replaced already waits for nobody that is not there.
// One that never was in the library (stopped until the new torrent has its
// metadata, D38) has no saved replacement, and goes by the item.
func (s *Service) replacementTarget(ctx context.Context, old, n store.Grab) (bool, error) {
	if n.ID == old.ID || n.State == store.GrabReplaced || n.Season != old.Season {
		return false, nil
	}
	imports, err := s.Store.Imports(ctx, old.RequestID)
	if err != nil || !swapMatches(old, imports, holdingOf(n)) {
		return false, err
	}
	switch {
	case slices.ContainsFunc(imports, func(im store.Import) bool { return im.GrabID == old.ID }), n.ID < old.ID:
		return s.takesPlace(ctx, s.Store, n, old)
	case leftLibrary(old):
		return byHand(n) || inTheLibrary(n), nil
	}
	return true, nil
}

// leftLibrary reports whether old, a replaced grab with no files in the library
// (the caller knows), had them until another one took its place: its note is one
// of those written when it was there, or by the one that replaced it.
func leftLibrary(old store.Grab) bool {
	return strings.Contains(old.Note, keptInLibraryNote) || isWaitingNote(old.Note) ||
		old.Note == packReplacedNote || old.Note == largerReplacedNote || old.Note == groupDoneNote
}

// inherited is an old grab in the library that a download was to replace, with
// the files that were to go.
type inherited struct {
	old   store.Grab
	dests []string
}

// inheritance are the old grabs that wait in the library for g and that to, the
// download that takes the place of g, covers: they are for it to replace.
func (s *Service) inheritance(ctx context.Context, st *store.Store, g, to store.Grab) ([]inherited, error) {
	olds, err := s.oldGrabsFrom(ctx, st, g, store.GrabReplaced)
	if err != nil || len(olds) == 0 {
		return nil, err
	}
	saved, err := st.Replacements(ctx, g.ID)
	if err != nil {
		return nil, err
	}
	imports, err := st.Imports(ctx, g.RequestID)
	if err != nil {
		return nil, err
	}
	var out []inherited
	for _, o := range olds {
		if !swapMatches(o, imports, holdingOf(to)) {
			continue
		}
		dests := saved[o.ID]
		if len(dests) == 0 { // chosen by hand over another that was to replace it
			for _, im := range rowsOf(o, imports) {
				if !slices.Contains(dests, im.Dest) {
					dests = append(dests, im.Dest)
				}
			}
		}
		out = append(out, inherited{o, dests})
	}
	return out, nil
}

// inheritIn saves for to, in the transaction tx that records it, what g was to
// replace in the library, and forgets it for g, which goes. One that a person
// chose needs nothing saved.
func (s *Service) inheritIn(ctx context.Context, tx *store.Store, g, to store.Grab) error {
	olds, err := s.inheritance(ctx, tx, g, to)
	if err != nil {
		return err
	}
	if err := tx.DeleteReplacements(ctx, g.ID); err != nil {
		return err
	}
	for _, in := range olds {
		if byHand(to) || to.ID < in.old.ID {
			continue
		}
		if err := tx.SaveReplacement(ctx, g.RequestID, to.ID, in.old.ID, in.dests); err != nil {
			return err
		}
	}
	return nil
}
