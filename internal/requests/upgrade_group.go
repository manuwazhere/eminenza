package requests

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/library"
	"github.com/manuwazhere/eminenza/internal/release"
	"github.com/manuwazhere/eminenza/internal/scoring"
	"github.com/manuwazhere/eminenza/internal/search"
	"github.com/manuwazhere/eminenza/internal/store"
)

// The automatic replacement (D48) of a download of several episodes by more
// releases that hold them all together: two episodes alone for a double, or
// E01-E02 and E03-E04 for E01-E04 (message 540, 6).
//
// Nothing of the old one is touched until every one of them is complete: it
// stays as it is, and each new grab has the saved replacement that names it
// (library_replacements), which is what makes them a group. Then they are
// imported one after the other, in one round: a file of the old one goes with
// the swap after which all its episodes are held by the new ones, never
// before. Not all complete in GroupWait: the new ones go, as any replaced
// torrent, and the old one stays. For the ceilings a group is one replacement.

// GroupWait is how long the releases of a group are waited for.
const GroupWait = 7 * 24 * time.Hour

// GroupWaitNote is the note of a complete download that waits for the others
// of its group: it holds no place in the ceilings.
const GroupWaitNote = "completa: aspetta le altre release che con questa sostituiscono quella che c'è"

// GroupWaiting reports whether g is complete and waits for the others of its
// group: one of them may be blocked, and other items need not wait for it.
func GroupWaiting(g store.Grab) bool {
	return g.State == store.GrabCompleted && g.Note == GroupWaitNote
}

// EventGroupDropped is the event of a group given up.
const EventGroupDropped = "upgrade_group_dropped"

const (
	groupDroppedNote = "sostituzione automatica non fatta: non sono arrivate tutte le puntate, resta quella che c'è"
	groupDoneNote    = "sostituito da più release, già importate"
)

// groupOld returns the old grab a grab of the automatic replacement shares
// with others: the one its saved replacement names, still in the library and
// with episodes the grab does not hold. ok is false for any other grab.
func (s *Service) groupOld(ctx context.Context, g store.Grab, grabs []store.Grab) (old store.Grab, ok bool, err error) {
	if g.Method != MethodUpgrade || g.Season <= 0 || g.State == store.GrabReplaced || g.State == store.GrabImported {
		return old, false, nil
	}
	saved, err := s.Store.Replacements(ctx, g.ID)
	if err != nil || len(saved) == 0 {
		return old, false, err
	}
	i := slices.IndexFunc(grabs, func(o store.Grab) bool { _, named := saved[o.ID]; return named && inTheLibrary(o) })
	if i < 0 || holdingOf(g).has(heldWhenSent(grabs[i], saved[grabs[i].ID])) {
		return old, false, nil
	}
	return grabs[i], true, nil
}

// groupOf are the grabs of the group that is to replace old, not imported yet.
func (s *Service) groupOf(ctx context.Context, old store.Grab, grabs []store.Grab) ([]store.Grab, error) {
	var out []store.Grab
	for _, g := range grabs {
		o, ok, err := s.groupOld(ctx, g, grabs)
		if err != nil {
			return nil, err
		}
		if ok && o.ID == old.ID {
			out = append(out, g)
		}
	}
	return out, nil
}

// rowsOf are the imports rows of a grab.
func rowsOf(g store.Grab, imports []store.Import) []store.Import {
	return slices.DeleteFunc(slices.Clone(imports), func(im store.Import) bool { return im.GrabID != g.ID })
}

// importGroup imports the group of g, complete, when the others are complete
// too; done is false when g is of no group.
func (s *Service) importGroup(ctx context.Context, g store.Grab, log *slog.Logger) (_ store.Grab, action string, done bool) {
	later := func(err error) (store.Grab, string, bool) {
		log.Error("group of an automatic replacement not read: import left to the next round", "err", err)
		return g, "import rimandato: errore nel leggere le altre release", true
	}
	grabs, err := s.Store.Grabs(ctx, g.RequestID)
	if err != nil {
		return later(err)
	}
	old, ok, err := s.groupOld(ctx, g, grabs)
	if err != nil {
		return later(err)
	}
	if !ok {
		return g, "", false
	}
	members, err := s.groupOf(ctx, old, grabs)
	if err != nil {
		return later(err)
	}
	if busy, err := s.Store.HasSwap(ctx, g.RequestID); err != nil {
		return later(err)
	} else if busy {
		return g, "import rimandato: sostituzione in corso", true // of another of them, not finished
	}
	imports, err := s.Store.Imports(ctx, g.RequestID)
	if err != nil {
		return later(err)
	}
	// What each gives, from its files; what the season has besides the old one
	// counts too: the ones of the group imported before a cut.
	items := map[int64][]library.Item{}
	var have []int
	for _, im := range imports {
		if im.GrabID != old.ID && im.Season == old.Season {
			have = append(have, ImportedEpisodes(im)...)
		}
	}
	torrents := make([]download.Torrent, len(members))
	for i, m := range members {
		// One that waits for TMDB to say its numbers is not ready: a day at
		// most, then its own check gives up the group (undoAtImport).
		ready := m.ID == g.ID || m.State == store.GrabCompleted && !waitsForMatch(m)
		if ready {
			t, err := getTorrent(ctx, s.Torrents, m.IDs()...)
			if err != nil {
				return later(err)
			}
			torrents[i] = t
			ready = t.Progress >= 1 && !t.Checking && !settling(t.State) && t.State != download.StateError
		}
		if !ready {
			g.Note = GroupWaitNote
			return g, GroupWaitNote, true
		}
	}
	for i, m := range members {
		if items[m.ID], err = s.planImport(ctx, m, &torrents[i]); err != nil {
			// Given up for what its files are only, and tried again for the
			// rest (the downloader does not answer), until GroupWait ends.
			if !s.misnamed(err, m.ReleaseID, m.InfoHash) && !errors.Is(err, errOnlyComing) {
				return later(err)
			}
			return s.dropGroupOf(ctx, g, old, members, "una non si può importare: "+importErrorText(err), log)
		}
		have = append(have, itemEpisodes(items[m.ID])...)
		// Before any of them is imported: swapWith would refuse this one only.
		if err := oneForMany(items[m.ID], rowsOf(old, imports)); err != nil {
			return s.dropGroupOf(ctx, g, old, members, err.Error(), log)
		}
	}
	left, readable := oldHolding(old, imports)
	if !readable || !(holding{season: old.Season, eps: have}).has(left) {
		return s.dropGroupOf(ctx, g, old, members, "le nuove non hanno tutte le sue puntate", log)
	}
	req, err := s.Store.Request(ctx, g.RequestID)
	if err != nil {
		return later(err)
	}
	for _, m := range members {
		ng, note := s.importMember(ctx, req, m, old, items[m.ID], log.With("grab", m.ID, "release", m.Title))
		if m.ID == g.ID {
			g, action = ng, note
		} else {
			s.touch(ng) // the round has an older copy of it
		}
		// Its files must be in their place before the next one takes away a
		// file of the old one that held their episodes: a swap committed and
		// not finished ends at the next round (recoverSwaps).
		if busy, err := s.Store.HasSwap(ctx, g.RequestID); err != nil || busy || ng.State != store.GrabImported {
			if m.ID != g.ID {
				action = "sostituzione da finire al prossimo giro"
			}
			break
		}
	}
	return g, action, true
}

// importMember imports one of a group: the files of the old grab all of whose
// episodes the new ones hold after it go with its swap, and with the last of
// them the old grab is replaced.
func (s *Service) importMember(ctx context.Context, req store.Request, m, old store.Grab, items []library.Item, log *slog.Logger) (store.Grab, string) {
	imports, err := s.Store.Imports(ctx, m.RequestID)
	if err != nil {
		log.Error("imports not read: left to the next round", "err", err)
		return m, "import rimandato: errore nel leggere la libreria"
	}
	have := holding{season: old.Season, eps: itemEpisodes(items)}
	for _, im := range imports {
		if im.GrabID != old.ID && im.Season == old.Season {
			have.eps = append(have.eps, ImportedEpisodes(im)...)
		}
	}
	rows := rowsOf(old, imports)
	var going []string
	for _, im := range rows {
		if eps, said, ok := rowEpisodes(im); ok && said && have.has(holding{season: old.Season, eps: eps}) {
			going = append(going, im.Dest)
		}
	}
	return s.swapWith(ctx, req, m, items, nil, swapOpts{
		going: going,
		note:  "; al posto di quella che c'era, con le altre del gruppo",
		extra: func(tx *store.Store) error {
			if len(going) < len(rows) {
				return nil
			}
			return replaceIn(ctx, tx, []store.Grab{old}, groupDoneNote, "sostituito da più release")
		},
		failed: func(err error) (store.Grab, string) {
			// Tried again at every round, until GroupWait ends.
			log.Error("import of a release of a group failed: the old files stay", "err", err)
			m.Note = GroupWaitNote + " (import non riuscito: " + importErrorText(err) + ")"
			return m, m.Note
		},
	}, log)
}

// dropGroupOf is dropGroup for the import of g, one of members.
func (s *Service) dropGroupOf(ctx context.Context, g, old store.Grab, members []store.Grab, why string, log *slog.Logger) (store.Grab, string, bool) {
	if err := s.dropGroup(ctx, old, members, groupDroppedNote, why, log); err != nil {
		log.Error("group of an automatic replacement not given up: tried again at the next round", "err", err)
		return g, "import rimandato: errore nel salvare", true
	}
	s.touch(members...)
	return s.grabNow(ctx, g), groupDroppedNote, true
}

// dropGroup gives up the replacement of old by members: they are replaced, with
// their release discarded, and their torrents go at a round as any replaced one
// (seedDecision, filesVerdict); the old one was never touched. note is theirs.
func (s *Service) dropGroup(ctx context.Context, old store.Grab, members []store.Grab, note, why string, log *slog.Logger) error {
	err := s.Store.Tx(ctx, func(tx *store.Store) error {
		if err := replaceIn(ctx, tx, members, note, groupDroppedNote); err != nil {
			return err
		}
		for _, m := range members {
			if err := tx.DeleteReplacements(ctx, m.ID); err != nil {
				return err
			}
		}
		if err := clearReplacingNotesIn(ctx, tx, old); err != nil {
			return err
		}
		return tx.AddEvent(ctx, store.Event{RequestID: old.RequestID, GrabID: old.ID, Kind: EventGroupDropped, Message: groupDroppedNote + " (" + why + "): " + old.Title})
	})
	if err != nil {
		return fmt.Errorf("give up the replacement of the grab %d: %w", old.ID, err)
	}
	log.Warn("group of an automatic replacement given up", "why", why, "releases", len(members), "old", old.Title)
	return nil
}

// expireGroups gives up the groups not all complete after GroupWait.
func (s *Service) expireGroups(ctx context.Context) error {
	all, err := s.Store.GrabsOfMethod(ctx, MethodUpgrade)
	if err != nil {
		return err
	}
	for _, g := range all {
		if !g.State.Active() || s.now().Sub(g.SentAt) < GroupWait {
			continue
		}
		unlock, ok := s.Store.RequestLocks().TryLock(g.RequestID)
		if !ok {
			continue
		}
		err := s.dropGroupWith(ctx, g, "non tutte arrivate in 7 giorni")
		unlock()
		if err != nil {
			return err
		}
	}
	return nil
}

// dropGroupWith gives up the group of g, if it is of one; the lock of the
// request is held.
func (s *Service) dropGroupWith(ctx context.Context, g store.Grab, why string) error {
	grabs, err := s.Store.Grabs(ctx, g.RequestID)
	if err != nil {
		return err
	}
	i := slices.IndexFunc(grabs, func(o store.Grab) bool { return o.ID == g.ID })
	if i < 0 {
		return nil
	}
	old, ok, err := s.groupOld(ctx, grabs[i], grabs)
	if err != nil || !ok {
		return err
	}
	members, err := s.groupOf(ctx, old, grabs)
	if err != nil {
		return err
	}
	for _, m := range members {
		if has, err := s.Store.HasSwapForGrab(ctx, m.ID); err != nil || has {
			return err // being imported
		}
	}
	return s.dropGroup(ctx, old, members, groupDroppedNote, why, s.log().With("request", old.RequestID, "grab", old.ID))
}

// groupCandidate is a release of a group, with the episodes it is for.
type groupCandidate struct {
	d   scoring.Decision
	rel indexer.Release
	eps []int
}

// pickGroup chooses releases that hold together every episode of eps, each in
// one of them only: from the first episode, the one that holds more, then the
// order of the ranking. nil when there is no such set of two or more.
func pickGroup(cands []groupCandidate, eps []int) []groupCandidate {
	left := slices.Clone(eps)
	var out []groupCandidate
	for len(left) > 0 {
		best := -1
		for i, c := range cands {
			if !slices.Contains(c.eps, left[0]) || slices.ContainsFunc(c.eps, func(e int) bool { return !slices.Contains(left, e) }) {
				continue
			}
			if best < 0 || len(c.eps) > len(cands[best].eps) {
				best = i
			}
		}
		if best < 0 {
			return nil
		}
		out = append(out, cands[best])
		left = slices.DeleteFunc(left, func(e int) bool { return slices.Contains(cands[best].eps, e) })
	}
	if len(out) < 2 {
		return nil
	}
	return out
}

// groupCandidates are the releases of a search that may be of a group: as
// upgradePick, but holding some of the episodes only.
func groupCandidates(rep search.Report, old store.Grab, eps []int, tried map[string]bool) []groupCandidate {
	var out []groupCandidate
	for _, d := range rep.Decisions {
		info := release.Parse(rep.Releases[d.ID].Title)
		if !d.Accepted() || d.OverLimit || info.Quality.Resolution < UpgradeMinResolution || tried[d.ID] || tried[rep.Releases[d.ID].InfoHash] ||
			info.MultiSeason() || info.Season != old.Season || len(info.Episodes) == 0 {
			continue
		}
		if holds := sortedCopy(info.Episodes); !slices.ContainsFunc(holds, func(e int) bool { return !slices.Contains(eps, e) }) {
			out = append(out, groupCandidate{d, rep.Releases[d.ID], holds})
		}
	}
	return out
}

// upgradeByGroup replaces old, which holds the episodes eps, by a group, when
// the search of it (rep) has no release that holds them all: the other
// episodes are searched one by one, only while what is found so far can be
// the start of one, and never one of skipped. sent is false when there is none; res says how it went.
func (s *Service) upgradeByGroup(ctx context.Context, res *UpgradeResult, r *run, rep search.Report, skipped map[string]bool, old store.Grab, eps []int, log *slog.Logger) (sent bool, err error) {
	grabs, err := s.Store.Grabs(ctx, old.RequestID)
	if err != nil {
		return false, err
	}
	tried := discardedHashes(r.excluded, grabs)
	maps.Copy(tried, skipped)
	for _, g := range grabs {
		tried[g.ReleaseID] = true
		for _, id := range g.IDs() {
			tried[id] = true
		}
	}
	cands := groupCandidates(rep, old, eps, tried)
	r.noSave = true // the list of the item stays the one of its own search
	defer func() { r.noSave = false }()
	found := func(e int) bool {
		return slices.ContainsFunc(cands, func(c groupCandidate) bool { return slices.Contains(c.eps, e) })
	}
	for _, e := range eps {
		if found(e) {
			continue
		}
		if e == eps[0] {
			return false, nil // nothing for the first one: no group
		}
		item := old
		item.Episode = e
		more, err := r.searchAgain(ctx, item)
		var u *unavailable
		if errors.As(err, &u) || err == nil && allFailed(more.Indexers) {
			return false, nil // tried again at the next interval
		}
		if err != nil {
			return false, err
		}
		for _, c := range groupCandidates(more, old, eps, tried) {
			if !slices.ContainsFunc(cands, func(x groupCandidate) bool { return x.d.ID == c.d.ID }) {
				cands = append(cands, c)
			}
		}
		if !found(e) {
			return false, nil // the others are not searched for nothing
		}
	}
	had := map[string]indexer.Payload{}
	for {
		group := pickGroup(cands, eps)
		if group == nil {
			return false, nil
		}
		unfit := ""
		if sent, err := s.sendGroup(ctx, res, r, old, group, had, &unfit, log); unfit == "" {
			return sent, err
		}
		if len(had) >= maxFilesTried {
			return false, nil // the others at the next search
		}
		cands = slices.DeleteFunc(cands, func(c groupCandidate) bool { return c.d.ID == unfit })
	}
}

// sendGroup sends the releases of a group: their files are fetched first (had
// are those of the groups before), then all are sent or none is, and all are
// recorded together. unfit is set to the ID of one that is no good for what its
// files are (misread): nothing was sent, and another group is to be tried.
func (s *Service) sendGroup(ctx context.Context, res *UpgradeResult, r *run, old store.Grab, group []groupCandidate, had map[string]indexer.Payload, unfit *string, log *slog.Logger) (bool, error) {
	var size int64
	for _, c := range group {
		size += c.rel.Size
	}
	postponed := func(note string, err error) (bool, error) {
		res.Status, res.Note = UpgradePostponed, note
		log.Info("library upgrade by more releases postponed", "size", size, "err", err)
		return true, nil
	}
	if s.UpgradeMinFree > 0 {
		free, err := s.freeSpace()
		if err != nil {
			return postponed(upgradeFreeUnreadable, err)
		}
		if free-size < s.UpgradeMinFree {
			return postponed(upgradePostponedText(free, size, s.UpgradeMinFree), nil)
		}
	}
	type member struct {
		g    store.Grab
		opts download.AddOptions
	}
	var members []member
	for _, c := range group {
		p := &Pick{Season: old.Season, Episode: c.eps[0], Decision: c.d, Release: c.rel}
		payload, ok := had[c.d.ID]
		var err error
		if !ok {
			payload, err = r.fetch(ctx, p)
		}
		var fe *fetchError
		if errors.As(err, &fe) || errors.Is(err, errDiscardedTorrent) {
			res.Status, res.Note = UpgradeNotDone, "sostituzione automatica non partita: il file di una delle release non è scaricabile"
			return true, nil
		}
		if err != nil {
			return true, err
		}
		had[c.d.ID] = payload
		ids := torrentIDs(c.rel, payload)
		if len(ids) == 0 {
			res.Status, res.Note = UpgradeNotDone, "sostituzione automatica non partita: una delle release non dice quale torrent è"
			return true, nil
		}
		if why, err := s.knownTorrent(ctx, old.RequestID, ids); err != nil {
			return true, err
		} else if why != "" {
			res.Status, res.Note = UpgradeNone, upgradeAllKnown
			return true, s.Store.Discard(ctx, old.RequestID, c.d.ID, c.d.Name, why)
		}
		g := store.Grab{RequestID: old.RequestID, Season: old.Season, Episode: c.eps[0], ReleaseID: c.rel.ID(), InfoHash: ids[0], ExtraHashes: otherIDs(ids[0], ids),
			Title: c.rel.Title, Indexer: c.rel.Indexer, Size: c.rel.Size, Score: c.d.Score, Quality: c.d.Quality, Method: MethodUpgrade}
		files, known := layoutOf(payload)
		if !known {
			files, _ = s.layoutOfRelease(g.ReleaseID, g.InfoHash)
		}
		if len(files) > 0 && s.Library != nil {
			why, waits, err := s.misread(ctx, g, files, s.SavePath, []store.Grab{old}, true, false)
			if err != nil {
				return true, err
			}
			if why != nil && !waits {
				log.Info("library upgrade by more releases: one left out", "release", g.Title, "reason", why)
				*unfit = c.d.ID
				return false, nil
			}
		}
		m := member{g: g}
		if len(payload.Torrent) > 0 {
			m.opts.Files = []download.TorrentFile{{Name: torrentFileName(c.rel.Title), Data: payload.Torrent}}
		} else {
			m.opts.URLs = []string{payload.Magnet}
		}
		members = append(members, m)
	}

	// The lock was let go meanwhile: the old one must be as it was, and the
	// place free.
	cur, err := s.Store.Grab(ctx, old.ID)
	if err != nil || !sameGrabRow(cur, old) {
		res.Status, res.Note = UpgradeNone, "la voce è cambiata durante la ricerca: si riprova alla ricerca dopo"
		return true, nil
	}
	if room, note, err := s.upgradeRoom(ctx); err != nil {
		return true, err
	} else if !room {
		res.Status, res.Note, res.Ceiling = UpgradeWaits, note, true
		return true, nil
	}
	dests, err := s.libraryFilesOf(ctx, old)
	if err != nil {
		return true, err
	}
	since := s.now()
	// The first n go, and the one after them when its send had no answer: at
	// the same time, for a stop of the service to wait undoTime once.
	undo := func(n int, silent bool) {
		var wg sync.WaitGroup
		for i, m := range members {
			if i < n || i == n && silent {
				wg.Go(func() { s.takeBack(ctx, m.g.IDs(), since, i < n, log) })
			}
		}
		wg.Wait()
	}
	for i, m := range members {
		if err := s.handOver(ctx, old.RequestID, ByProgram, m.opts); err != nil {
			undo(i, noAnswer(ctx, err))
			res.Status, res.Note = UpgradeNotDone, "sostituzione automatica non partita: "+sendNote(err)
			log.Warn("library upgrade by more releases: one was refused, none stays", "release", m.g.Title, "err", err)
			return true, nil
		}
	}
	err = s.Store.Tx(ctx, func(tx *store.Store) error {
		for _, m := range members {
			g, err := tx.AddGrab(ctx, m.g)
			if err != nil {
				return err
			}
			if err := tx.SaveReplacement(ctx, old.RequestID, g.ID, old.ID, dests); err != nil {
				return err
			}
			s.eventIn(ctx, tx, g, EventUpgradeSent, fmt.Sprintf("sostituzione automatica con %d release: %s", len(members), g.Title))
		}
		return postponeAfterUpgradeSent(ctx, tx, old.RequestID, old.ID, s.now())
	})
	if err != nil {
		undo(len(members), false)
		return true, fmt.Errorf("record the group that replaces the grab %d: %w", old.ID, err)
	}
	s.Wake()
	res.Status, res.Release = UpgradeSent, members[0].g.Title
	res.Note = fmt.Sprintf("sostituzione automatica partita con %d release: %s e le altre", len(members), members[0].g.Title)
	log.Info("library upgrade sent, by more releases", "releases", len(members), "size", size)
	return true, nil
}

// sameSending reports whether two grabs of the automatic replacement were sent
// together, as a group: for the ceilings they are one.
func sameSending(a, b store.Grab) bool {
	d := a.SentAt.Sub(b.SentAt)
	return a.RequestID == b.RequestID && a.Season == b.Season && a.Season > 0 && a.Episode != b.Episode && d.Abs() < time.Minute
}
