package requests

import (
	"context"
	"log/slog"
	"path/filepath"
	"slices"
	"strings"

	"github.com/manuwazhere/eminenza/internal/library"
	"github.com/manuwazhere/eminenza/internal/release"
	"github.com/manuwazhere/eminenza/internal/store"
)

// The item of the library a download is searched again by (D48), for the
// downloads that gave only some of their episodes too (partial, message 548,
// 1): those count for the episodes of their files and for nothing else.

// LibraryEpisode is the episode of the library row of a download that is in
// the library: the one of its item (0: the movie, or a whole season), but a
// partial one is known by the first episode it really has, since the one of
// its item may be another download's. One replaced whose swap is still to come
// is known as it will be if it goes back. ok is false when the files of a
// partial one do not say their episodes: it has no row, and the rounds never
// replace it; nor is one the item that is only a replacement left halfway
// (UpgradeStopped). st may be a transaction.
func LibraryEpisode(ctx context.Context, st *store.Store, g store.Grab) (episode int, ok bool, err error) {
	if UpgradeStopped(g) {
		return 0, false, nil
	}
	if g.Season <= 0 || g.State != store.GrabPartial && g.State != store.GrabReplaced {
		return g.Episode, true, nil
	}
	imports, err := st.Imports(ctx, g.RequestID)
	if err != nil {
		return 0, false, err
	}
	if g.State == store.GrabReplaced {
		listed, err := listedEpisodes(ctx, st, g.RequestID, g.Season)
		if err != nil {
			return 0, false, err
		}
		if libraryState(g, imports, listed) != store.GrabPartial {
			return g.Episode, true, nil
		}
	}
	eps, ok := importedCoverage(imports, g.ID)
	if ok {
		_, ok = oldHolding(g, imports) // what a swap goes by
	}
	if !ok {
		return 0, false, nil
	}
	return eps[0], true, nil
}

// UpgradeStopped reports whether g is an automatic replacement that gave only
// some of its episodes and left the old download in its place: the item is not
// searched until a person acts. One that was imported in place of the old one
// is not, even if it lacks some episode more (those are searched again); nor is
// it when a later choice by hand did not take its place, though the note says
// that then and not the import any more (notReplacedPrefix). The query D48 of
// the deploys (docs/note/progetto.md) goes by the same notes: they change
// together (TestTheQueryOfTheDeploysAgreesWithUpgradeStopped).
func UpgradeStopped(g store.Grab) bool {
	return g.Method == MethodUpgrade && g.State == store.GrabPartial && !isImportNote(g.Note) && !strings.HasPrefix(g.Note, notReplacedPrefix)
}

// heldWhenSent is what the old download of a group held when the group was
// sent: a partial one the episodes of its files of then (dests, those of the
// saved replacement), which go one after the other while the group is imported.
func heldWhenSent(old store.Grab, dests []string) holding {
	if old.State != store.GrabPartial {
		return holdingOf(old)
	}
	h := holding{season: old.Season}
	for _, d := range dests {
		h.eps = append(h.eps, release.Parse(filepath.Base(d)).Episodes...)
	}
	h.eps = sortedCopy(h.eps)
	return h
}

// lackingSwap are the options of the swap of a download g for all the ones it
// replaces, with the files items: one that lacks an episode it was sent or
// chosen for besides those of the old ones is partial, and that episode is
// searched again, or nobody would look for it any more.
func (s *Service) lackingSwap(ctx context.Context, g store.Grab, items []library.Item, log *slog.Logger) (swapOpts, error) {
	if !onlyItsFiles(g) {
		return swapOpts{}, nil
	}
	l, err := lackedBy(ctx, s.Store, g, items, s.now(), nil)
	if err != nil || len(l.short) == 0 {
		return swapOpts{}, err
	}
	log.Info("the new download does not have some episodes", "episodes", l.short, "searched_again", l.lacked, "when_they_air", l.coming)
	return swapOpts{state: store.GrabPartial, extra: func(tx *store.Store) error {
		return searchLackIn(ctx, tx, log, g, l, s.now())
	}}, nil
}

// backNote is the note of the episodes searched again with settleSeasonIn.
const backNote = "da cercare di nuovo: la sostituzione che la conteneva non è stata fatta"

// isImportNote reports whether a note is the one of an import that was done
// (importNote), whatever follows it.
func isImportNote(note string) bool {
	return strings.Contains(note, importedOne) || strings.Contains(note, importedMany)
}

// onlyWithout are the grabs but the one with id.
func onlyWithout(grabs []store.Grab, id int64) []store.Grab {
	return slices.DeleteFunc(slices.Clone(grabs), func(o store.Grab) bool { return o.ID == id })
}
