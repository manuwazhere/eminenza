package requests

import (
	"context"
	"fmt"
	"log/slog"
	"path/filepath"
	"slices"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/library"
	"github.com/manuwazhere/eminenza/internal/store"
)

// What a download has inside (message 550, 4): the episodes the names of its
// files say, read once, as soon as the downloader knows the files, with the
// code of the import. They are kept in grabs.gives, and from then on the
// download counts for those, chosen by hand or not: what it lacks is searched
// at once. When it is not sure that they are all the torrent has, nothing is
// written and the title counts, as for a download whose files are not known.
// Swaps, and what is imported, go by the files when it is complete, as before.

// episodesInside reads the episodes that the files of g have, those of its
// season it is a download of. why says, for the log, why they are not known:
// a file that does not say what it is, names that say nothing, a matching of
// absolute numbers that a person confirmed (an automatic one is of the names).
func (s *Service) episodesInside(ctx context.Context, req store.Request, g store.Grab, savePath string, files []download.File) (eps []int, why string, err error) {
	if _, how, err := s.mappedFiles(ctx, req.ID, g.InfoHash, savePath); err != nil {
		return nil, "", err
	} else if how == store.MapConfirmed {
		return nil, "matched by absolute numbers", nil
	}
	items, unread, err := s.readItems(ctx, req, g, savePath, files, false)
	switch {
	case ctx.Err() != nil:
		return nil, "", ctx.Err()
	case err != nil:
		return nil, err.Error(), nil
	case len(unread) > 0:
		return nil, fmt.Sprintf("%d files do not say what they are, as %q", len(unread), filepath.Base(unread[0].Path)), nil
	}
	return itemEpisodes(items), "", nil
}

// knownInside reports whether g is on its way and its files say their episodes:
// it holds those, and not what its title says. In the library it is its files
// there that count, and one replaced is known by what it was sent for. One set
// aside (leave.go) holds nothing.
func knownInside(g store.Grab) bool {
	return len(g.Gives) > 0 && !g.SetAside && !inTheLibrary(g) && g.State != store.GrabReplaced && g.State != store.GrabHeld
}

// EpisodesUnder reports whether g is a pack under which the episodes of its
// season are searched one by one, and no other pack: a held one (D42), or one
// on its way whose files say which it has.
func EpisodesUnder(g store.Grab) bool {
	return g.State == store.GrabHeld || g.Season > 0 && g.Episode == 0 && knownInside(g)
}

// lookInside reads what g, a download of a season on its way with the torrent
// t, has inside, and records it with what follows from it: the episodes it was
// taken for and does not have are searched at once, instead of when it is
// complete, and those it has are not. The files are read once: those that do
// not say it are looked at again only when the episodes TMDB lists change, or
// after a restart; what follows is seen to at every round, since the season may
// change under the download (chosen again, or back in place of another). It
// returns g with what was read. A failure is for the next round.
func (s *Service) lookInside(ctx context.Context, g store.Grab, t *download.Torrent, log *slog.Logger) store.Grab {
	if s.Library == nil || t == nil || t.Progress >= 1 || t.Invalid || t.Conflict || t.State == download.StateError ||
		g.Season <= 0 || g.State == store.GrabHeld || !g.State.Active() {
		return g
	}
	if len(g.Gives) == 0 && !onlyItsFiles(g) {
		if !s.sharesTorrent(ctx, g) && !IsSeriesPack(g.Title) {
			return g
		}
		if s.lacksSeason(ctx, g, t) {
			return s.dropSeason(ctx, g, log)
		}
	}
	eps := g.Gives
	if len(eps) == 0 {
		if eps = s.readInside(ctx, g, t, log); len(eps) == 0 {
			return g
		}
	}
	due, err := s.insideDue(ctx, s.Store, g, eps)
	if err != nil {
		log.Warn("season of a download not read: tried again at the next round", "err", err)
		return g
	}
	if len(g.Gives) > 0 && !due.any() {
		return g
	}
	given := g
	given.Gives = eps
	err = s.Store.Tx(ctx, func(tx *store.Store) error {
		if len(g.Gives) == 0 {
			if err := tx.SetGrabGives(ctx, g.ID, eps); err != nil {
				return err
			}
		}
		if due, err = s.insideDue(ctx, tx, given, eps); err != nil || !due.any() {
			return err
		}
		for _, e := range due.held {
			if err := tx.SetItem(ctx, g.RequestID, g.Season, e, store.StateSent, ""); err != nil {
				return err
			}
		}
		if len(due.lacked) == 0 {
			return searchAgainIn(ctx, tx, log, given, nil, "", s.now())
		}
		return searchLackIn(ctx, tx, log, given, due.lack, s.now())
	})
	if err != nil {
		log.Error("episodes of the files not saved: tried again at the next round", "err", err)
		return g
	}
	if len(g.Gives) == 0 || len(due.lacked) > 0 {
		log.Info("the files say their episodes", "episodes", eps, "searched_again", due.lacked, "when_they_air", due.coming)
	}
	return given
}

// due is what is to be written for a download whose files are known.
type due struct {
	lack       // what it was to give and does not have
	held []int // the episodes it has that are still to search
}

func (d due) any() bool { return len(d.lacked)+len(d.coming)+len(d.held) > 0 }

// insideDue is what is to be written for g, whose files have the episodes eps.
func (s *Service) insideDue(ctx context.Context, st *store.Store, g store.Grab, eps []int) (d due, err error) {
	if d.lack, err = lackedBy(ctx, st, g, []library.Item{{Season: g.Season, Episodes: eps}}, s.now(), nil); err != nil {
		return d, err
	}
	if d.lacked, err = notInLibrary(ctx, st, g, d.lacked); err != nil {
		return d, err
	}
	items, err := st.Items(ctx, g.RequestID)
	if err != nil {
		return d, err
	}
	for _, it := range items {
		if it.Season == g.Season && it.State != store.StateSent && slices.Contains(eps, it.Episode) && searchedAlready(items, it.Season, it.Episode) {
			d.held = append(d.held, it.Episode)
		}
	}
	return d, nil
}

// readInside reads the episodes of the files of g, none when they are not known
// for sure.
func (s *Service) readInside(ctx context.Context, g store.Grab, t *download.Torrent, log *slog.Logger) []int {
	known, err := s.knownEpisodes(ctx, g.RequestID, g.Season)
	if err != nil {
		log.Warn("episodes of the season not read: the files are looked at at the next round", "err", err)
		return nil
	}
	mark := fmt.Sprint(g.Episode, known)
	if s.lookedInside(g, "") == mark {
		return nil
	}
	files, err := s.Torrents.Files(ctx, t.Hash)
	if err != nil {
		log.Warn("files of the torrent not read: looked at at the next round", "err", err)
		return nil
	}
	if len(files) == 0 {
		return nil // a magnet with no metadata yet
	}
	req, err := s.Store.Request(ctx, g.RequestID)
	if err != nil {
		log.Warn("request not read: the files are looked at at the next round", "err", err)
		return nil
	}
	eps, why, err := s.episodesInside(ctx, req, g, t.SavePath, files)
	if err != nil {
		log.Warn("episodes of the files not read: tried again at the next round", "err", err)
		return nil
	}
	if why != "" || len(eps) == 0 {
		s.lookedInside(g, mark)
		log.Info("the files do not say for sure which episodes they are: the title counts", "why", why)
		return nil
	}
	return eps
}

// packHoldsIn marks the season sent under the pack g, on its way and with its
// files not known yet, when it was not since those of the pack before it were:
// it covers what was being searched.
func packHoldsIn(ctx context.Context, tx *store.Store, g store.Grab) error {
	if g.Season <= 0 || g.Episode != 0 || !g.State.Active() || EpisodesUnder(g) {
		return nil
	}
	items, err := tx.Items(ctx, g.RequestID)
	if err != nil || seasonIsSent(items, g.Season) || !slices.ContainsFunc(items, func(it store.Item) bool { return it.Season == g.Season && it.Episode == 0 }) {
		return err
	}
	if err := tx.SetItem(ctx, g.RequestID, g.Season, 0, store.StateSent, "pacchetto stagione"); err != nil {
		return err
	}
	return tx.DropUnsentEpisodes(ctx, g.RequestID, g.Season)
}

func seasonIsSent(items []store.Item, season int) bool {
	return slices.ContainsFunc(items, func(it store.Item) bool { return it.Season == season && it.Episode == 0 && it.State == store.StateSent })
}

// insideMark is the mark of a grab whose files said nothing sure, with its hash
// and when it was sent: the id of a grab deleted goes to the next one, which is
// another download (seenComplete, finding 2.3 of review 571).
type insideMark struct {
	hash string
	sent int64
	mark string
}

// lookedInside returns the mark of the last time the files of a grab said
// nothing sure, and sets it when mark is not "".
func (s *Service) lookedInside(g store.Grab, mark string) string {
	s.seenMu.Lock()
	defer s.seenMu.Unlock()
	of := insideMark{hash: g.InfoHash, sent: g.SentAt.Unix(), mark: mark}
	if mark != "" {
		if s.inside == nil {
			s.inside = map[int64]insideMark{}
		}
		s.inside[g.ID] = of
		return mark
	}
	m := s.inside[g.ID]
	of.mark = m.mark
	if m != of {
		return ""
	}
	return m.mark
}

// lookAgainInside makes the next look at the files of a grab a first one.
func (s *Service) lookAgainInside(id int64) {
	s.seenMu.Lock()
	defer s.seenMu.Unlock()
	delete(s.inside, id)
}

// lacksSeason reports whether the files of g, a pack of several seasons, say
// for sure that its season is not there.
func (s *Service) lacksSeason(ctx context.Context, g store.Grab, t *download.Torrent) bool {
	if s.lookedInside(g, "") != "" {
		return false // read already, and they do not say it
	}
	eps, known := s.packGives(ctx, g, g.Season, *t)
	return known && len(eps) == 0
}
