package requests

import (
	"context"
	"fmt"
	"log/slog"
	"slices"

	"github.com/manuwazhere/eminenza/internal/library"
	"github.com/manuwazhere/eminenza/internal/release"
	"github.com/manuwazhere/eminenza/internal/scoring"
	"github.com/manuwazhere/eminenza/internal/store"
)

// The end of a download that has episodes in common with others (message 540,
// 3): a larger release, taken for the episodes that were missing, and the
// ones the season had or was downloading. Until it is complete they do not
// know of each other; when it is, it is decided for each episode in common:
//
//   - a release of 1080p or more takes the place of all it covers, a better
//     episode too: the same threshold as the automatic replacement (D48);
//   - one below 1080p does so only when nothing there is better, else it gives
//     only the episodes that were missing;
//   - an episode chosen or linked by hand always stays, the others do not
//     stay with it.
//
// It is done with the swap of D36: the replaced grabs go in the transaction of
// its commit, and their torrents after it, as any replaced one.

const (
	// EventLargerSent: a larger release was sent, with episodes that are there.
	EventLargerSent = "larger_sent"
	// EventOverlapSwapped: a larger release was imported in place of the
	// episodes there were.
	EventOverlapSwapped = "larger_swapped"
	// EventOverlapPartial: it gave only the episodes that were missing.
	EventOverlapPartial = "larger_partial"
	// EventOverlapUseless: it had nothing to give any more, and went.
	EventOverlapUseless = "larger_useless"
)

const (
	largerReplacedNote = "sostituito da una release più grande, già importata"
	largerUselessNote  = "non serve più: le sue puntate ci sono già"
)

// errOneFile: an episode to import is in one file with one that stays.
type errOneFile struct{ lost, stay []int }

func (e *errOneFile) Error() string {
	return fmt.Sprintf("%s %s in un file solo con %s, che resta quella che c'è (migliore, o scelta a mano)",
		episodesLabel(e.lost), plural(len(e.lost), "è", "sono"), episodesLabel(e.stay))
}

// overlapping are the downloads that a complete automatic grab g, with the
// files items, decides about: those with an episode of items in the library,
// and those not in it that hold nothing more than g, or that were chosen by
// hand. A larger one still on its way decides about g when it is complete. A
// held pack is never one: it decides by itself.
func overlapping(g store.Grab, items []library.Item, grabs []store.Grab, imports []store.Import) []store.Grab {
	mine := holding{season: g.Season, eps: itemEpisodes(items)}
	var out []store.Grab
	for _, o := range grabs {
		if o.ID == g.ID || o.Season != g.Season || o.State == store.GrabHeld || o.SetAside {
			continue
		}
		inLibrary := slices.ContainsFunc(imports, func(im store.Import) bool { return im.GrabID == o.ID })
		h, ok := oldHolding(o, imports)
		switch {
		case !inLibrary && (o.State == store.GrabReplaced || o.State == store.GrabPartial):
		case !ok:
			out = append(out, o) // not known what it holds: it stays
		case !mine.shares(h):
		case inLibrary, byHand(o), holdingOf(g).has(h):
			out = append(out, o)
		}
	}
	return out
}

// worseThanThere says why the larger release g leaves the episodes there are
// (olds) in their place, "" when it takes it. One of 1080p or more does, and
// one chosen by hand; one below only when it is not worse than any of them.
// Those chosen by hand do not count: they stay in any case. Nor do those that
// are not there: failed to be imported, or gone from the downloader, with no
// file in the library (imports: those of the request). One that the profile of
// today refuses never does. For a title marked 2160p (scoring.Target.Prefer)
// one below it leaves the episodes of 2160p there are, whatever it is.
func worseThanThere(p *scoring.Profile, t scoring.Target, g store.Grab, olds []store.Grab, imports []store.Import) string {
	if byHand(g) {
		return ""
	}
	if !decideToday(p, t, g).Accepted() {
		return "il profilo, che oggi non la accetta"
	}
	if res := release.Parse(g.Title).Quality.Resolution; res >= UpgradeMinResolution {
		if res < t.Prefer && slices.ContainsFunc(olds, func(o store.Grab) bool {
			return !byHand(o) && !notThere(o, imports) && release.Parse(o.Title).Quality.Resolution >= t.Prefer
		}) {
			return fmt.Sprintf("la qualità scelta per la serie, %dp, che c'è già", t.Prefer)
		}
		return ""
	}
	for _, o := range olds {
		if byHand(o) || notThere(o, imports) {
			continue
		}
		if worse, why := packWorseThan(p, t, g, o); worse {
			return why
		}
	}
	return ""
}

// notThere reports whether a download gives nothing of what it is for: gone
// from the downloader or failed to be imported, with no file in the library.
func notThere(o store.Grab, imports []store.Import) bool {
	return (o.State == store.GrabMissing || o.State == store.GrabImportFailed) &&
		!slices.ContainsFunc(imports, func(im store.Import) bool { return im.GrabID == o.ID })
}

// overlap is what a complete download does with those it has episodes in
// common with.
type overlap struct {
	share
	worse string // why nothing that was there goes
	lack         // what g was to give and does not
}

// overlapOf decides for g, whose files are items, about olds; worse is why g
// leaves them all in their place (worseThanThere). Those of own, which it was
// sent to replace, go whatever they are, if it has all of theirs.
func (s *Service) overlapOf(ctx context.Context, g store.Grab, items []library.Item, olds, own []store.Grab, imports []store.Import, worse string) (overlap, error) {
	ov := overlap{worse: worse}
	ov.share = shareOut(items, olds, imports, func(o store.Grab) bool {
		return !oneOf(own, o) && (ov.worse != "" && !notThere(o, imports) || byHand(o) && !byHand(g))
	})
	var err error
	ov.lack, err = lackedBy(ctx, s.Store, g, ov.items, s.now(), ov.gone)
	return ov, err
}

// oneOf reports whether g is one of grabs.
func oneOf(grabs []store.Grab, g store.Grab) bool {
	return slices.ContainsFunc(grabs, func(o store.Grab) bool { return o.ID == g.ID })
}

// notNow says why g cannot be decided about olds now: one of them is being
// sent, or has a swap under way.
func (s *Service) notNow(ctx context.Context, olds []store.Grab) (string, error) {
	for _, o := range olds {
		if o.State == store.GrabReserved {
			return "un invio della stagione è in corso", nil
		}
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

// overlapNow is what g, complete with the files items, does with the downloads
// it has episodes in common with (olds; none: nothing is decided). wait says
// why it cannot be decided now. own are the grabs of the library it was sent to
// replace (the alternative of a blocked choice by hand, inheritIn): alone, they
// are for swapWhatIsThere, and nothing is decided here.
func (s *Service) overlapNow(ctx context.Context, g store.Grab, items []library.Item, own []store.Grab) (ov overlap, olds []store.Grab, imports []store.Import, wait string, err error) {
	if g.Season <= 0 || byHand(g) || g.Method == MethodUpgrade {
		return ov, nil, nil, "", nil
	}
	grabs, err := s.Store.Grabs(ctx, g.RequestID)
	if err != nil {
		return ov, nil, nil, "", err
	}
	if imports, err = s.Store.Imports(ctx, g.RequestID); err != nil {
		return ov, nil, nil, "", err
	}
	olds = overlapping(g, items, grabs, imports)
	others := slices.DeleteFunc(slices.Clone(olds), func(o store.Grab) bool { return oneOf(own, o) })
	if len(others) == 0 {
		return ov, nil, nil, "", nil
	}
	if wait, err = s.notNow(ctx, olds); err != nil || wait != "" {
		return ov, olds, imports, wait, err
	}
	req, err := s.Store.Request(ctx, g.RequestID)
	if err != nil {
		return ov, olds, imports, "", err
	}
	eps, err := s.Store.Episodes(ctx, g.RequestID)
	if err != nil {
		return ov, olds, imports, "", err
	}
	worse := "nessun profilo per confrontarla con le puntate"
	profile, err := s.profileNow(ctx)
	if err != nil {
		return ov, olds, imports, "", err
	}
	if profile != nil {
		worse = worseThanThere(profile, seasonTarget(profile, req, eps, g.Season), g, others, imports)
	}
	ov, err = s.overlapOf(ctx, g, items, olds, own, imports, worse)
	if err != nil || len(ov.items)+len(ov.lost) > 0 {
		return ov, olds, imports, "", err
	}
	// Nothing to give: it goes, so every episode of it must be held for sure.
	// What only may have them is left out, and it is decided again.
	sure := slices.DeleteFunc(slices.Clone(olds), func(o store.Grab) bool { return !surelyHolds(o, imports) })
	if len(sure) == len(olds) {
		return ov, olds, imports, "", nil
	}
	if slices.ContainsFunc(olds, func(o store.Grab) bool {
		return byHand(o) && o.State != store.GrabStalled && !surelyHolds(o, imports) && !notThere(o, imports)
	}) {
		// It has the last word on its episodes, once its files say which they
		// are: imported now, g would be in its way. A blocked one may never say
		// them, and is not waited for.
		return overlap{}, olds, imports, "la release scelta a mano non dice ancora quali puntate ha", nil
	}
	if len(sure) == 0 {
		return overlap{}, nil, nil, "", nil
	}
	ov, err = s.overlapOf(ctx, g, items, sure, own, imports, worse)
	return ov, sure, imports, "", err
}

// surelyHolds reports whether the download o has for sure the episodes of its
// holding: files in the library, or it is on its way and its files or its
// title name them. A pack that has not said its files may have any episode of
// the season, and one gone from the downloader or not imported gives none.
func surelyHolds(o store.Grab, imports []store.Import) bool {
	if slices.ContainsFunc(imports, func(im store.Import) bool { return im.GrabID == o.ID }) {
		return true
	}
	h, _ := oldHolding(o, imports)
	return !h.whole && !notThere(o, imports)
}

// oneFile is the error of an import with nothing to give but an episode in one
// file with one that stays; nil when it is not so.
func (ov overlap) oneFile(items []library.Item) error {
	if len(ov.items) > 0 || len(ov.lost) == 0 {
		return nil
	}
	return &errOneFile{ov.lost, slices.DeleteFunc(itemEpisodes(items), func(e int) bool { return slices.Contains(ov.lost, e) })}
}

// importOverlap imports a complete automatic grab with episodes in common with
// others, and with those of the library it was sent to replace (own), all in one
// swap. done is false when there is none, or own only: g is imported as any other.
func (s *Service) importOverlap(ctx context.Context, g store.Grab, items []library.Item, own []store.Grab, log *slog.Logger, dry bool) (_ store.Grab, action string, done bool) {
	ov, olds, imports, wait, err := s.overlapNow(ctx, g, items, own)
	var req store.Request
	if err == nil && len(olds) > 0 {
		req, err = s.Store.Request(ctx, g.RequestID)
	}
	switch {
	case err != nil:
		log.Error("downloads with the same episodes not read: import left to the next round", "err", err)
		return g, "import rimandato: errore nel leggere gli altri download", true
	case len(olds) == 0:
		return g, "", false
	case wait != "":
		return g, "import rimandato: " + wait, true
	}
	failed := func(err error) (store.Grab, string) {
		if len(own) > 0 {
			return s.swapFailed(ctx, g, own, err, log)
		}
		return s.importFailed(ctx, g, err, log, dry)
	}
	log.Info("complete, with episodes in common with other downloads", "worse_than", ov.worse, "imported", ov.gives, "replaced", len(ov.gone), "kept", len(ov.stay), "one_file", ov.lost)
	if err := ov.oneFile(items); err != nil {
		g, action = failed(err)
		return g, action, true
	}
	if dry {
		return g, fmt.Sprintf("verrebbero importate %s, %d download sostituiti", episodesLabel(ov.gives), len(ov.gone)), true
	}
	if len(ov.items) == 0 && len(own) > 0 {
		g, action = failed(errNotTheOldOnes)
		return g, action, true
	}
	if len(ov.items) == 0 {
		mine, err := lackedBy(ctx, s.Store, g, items, s.now(), nil)
		if err != nil {
			log.Error("episodes a download does not have not read: import left to the next round", "err", err)
			return g, "import rimandato: errore nel leggere le puntate", true
		}
		g, action = s.dropUseless(ctx, g, len(mine.short) > 0, log)
		return g, action, true
	}
	opts := s.overlapSwap(ctx, g, ov, own, imports, log)
	opts.failed = failed
	ng, action := s.swapWith(ctx, req, g, ov.items, inLibraryOf(ov.gone, imports), opts, log)
	if ng.State == store.GrabImported || ng.State == store.GrabPartial {
		s.touch(ov.gone...)
		s.touch(own...)
	}
	return ng, action, true
}

// inLibraryOf are the grabs with files in the library.
func inLibraryOf(grabs []store.Grab, imports []store.Import) []store.Grab {
	return slices.DeleteFunc(slices.Clone(grabs), func(o store.Grab) bool {
		return !slices.ContainsFunc(imports, func(im store.Import) bool { return im.GrabID == o.ID })
	})
}

// overlapSwap are the options of the swap of g for what ov decided: the grabs
// it replaces are replaced with their release discarded and their torrent to
// go, and what it lacks is searched again, in the transaction of the commit.
// It is partial, the episodes of its files only, unless it is whole. Those of own
// (overlapNow) that it does not replace go back to the library.
func (s *Service) overlapSwap(ctx context.Context, g store.Grab, ov overlap, own []store.Grab, imports []store.Import, log *slog.Logger) swapOpts {
	var gone []int
	for _, o := range ov.gone {
		h, _ := oldHolding(o, imports)
		gone = append(gone, h.eps...)
	}
	gone = sortedCopy(gone)
	opts := swapOpts{event: EventOverlapSwapped, note: "; importa" + plural(len(ov.gives), "ta ", "te ") + episodesLabel(ov.gives) + ", al posto di " + plural(len(gone), "quella", "quelle") + " che c'" + plural(len(gone), "era", "erano")}
	switch {
	case len(ov.stay) > 0 && ov.worse != "":
		opts.event, opts.note = EventOverlapPartial, "; "+onlyMissingText(ov.gives)+": le altre che hai sono migliori"
	case len(ov.stay) > 0 && len(ov.gone) == 0:
		opts.event, opts.note = EventOverlapPartial, "; "+onlyMissingText(ov.gives)+": le altre restano quelle che hai"
	case len(ov.stay) > 0:
		opts.note += "; le altre che hai restano: scelte a mano, o di una release che ha anche altre puntate"
	case len(ov.gone) == 0:
		opts.event, opts.note = EventImported, ""
	}
	if len(ov.stay) > 0 || len(ov.short) > 0 {
		opts.state = store.GrabPartial
	}
	back := s.backInLibrary(ctx, slices.DeleteFunc(slices.Clone(own), func(o store.Grab) bool { return oneOf(ov.gone, o) }))
	opts.extra = func(tx *store.Store) error {
		if err := replaceIn(ctx, tx, ov.gone, largerReplacedNote, "sostituito da una release più grande"); err != nil {
			return err
		}
		if len(back) == 0 {
			return searchLackIn(ctx, tx, log, g, ov.lack, s.now())
		}
		if err := staysIn(ctx, tx, back); err != nil {
			return err
		}
		l, err := lackedBy(ctx, tx, g, ov.items, s.now(), ov.gone) // they cover what is theirs again
		if err != nil {
			return err
		}
		return searchLackIn(ctx, tx, log, g, l, s.now())
	}
	return opts
}

// onlyMissingText is «importata solo la puntata 1», «importate solo le puntate
// 1 e 3».
func onlyMissingText(eps []int) string {
	return plural(len(eps), "importata", "importate") + " solo " + episodesLabel(eps)
}

// replaceIn marks grabs replaced by a download now in the library, in the
// transaction tx: their release is discarded, and their torrent goes at a
// round (finishReplacement: seedDecision and filesVerdict).
func replaceIn(ctx context.Context, tx *store.Store, grabs []store.Grab, note, reason string) error {
	for _, o := range grabs {
		if err := retireIn(ctx, tx, o, note); err != nil {
			return err
		}
		if err := discardGrab(ctx, tx, o, reason); err != nil {
			return err
		}
	}
	return nil
}

// retireIn is replaceIn for one grab whose release is not discarded. What it was
// to replace itself is forgotten: it never will.
func retireIn(ctx context.Context, tx *store.Store, o store.Grab, note string) error {
	o.State, o.Note = store.GrabReplaced, note
	if err := tx.UpdateGrab(ctx, o); err != nil {
		return err
	}
	if err := tx.DeleteReplacements(ctx, o.ID); err != nil {
		return err
	}
	return tx.SetRemovePending(ctx, o.ID, true)
}

// dropUseless ends a download with nothing left to give: every episode of it
// is held by one that stays. Its release is discarded only when it is at fault
// (it was blocked, or lacks an episode it was to give): it would be taken again
// for that episode, for nothing. Else it may be the only one that has an
// episode the others lose later.
func (s *Service) dropUseless(ctx context.Context, g store.Grab, atFault bool, log *slog.Logger) (store.Grab, string) {
	err := s.Store.Tx(ctx, func(tx *store.Store) error {
		if err := retireIn(ctx, tx, g, largerUselessNote); err != nil {
			return err
		}
		if atFault {
			if err := discardGrab(ctx, tx, g, largerUselessNote); err != nil {
				return err
			}
		}
		// What it was to give and nothing holds: its files were others.
		if err := searchGoneIn(ctx, tx, log, g, notGivenNote, s.now()); err != nil {
			return err
		}
		return tx.AddEvent(ctx, store.Event{RequestID: g.RequestID, GrabID: g.ID, Kind: EventOverlapUseless, Message: largerUselessNote + ": " + g.Title})
	})
	if err != nil {
		log.Error("download with nothing to give not closed: tried again at the next round", "err", err)
		return g, "import rimandato: errore nel salvare"
	}
	log.Info("the download has nothing left to give: it goes")
	s.touch(g)
	g.State, g.Note, g.RemovePending = store.GrabReplaced, largerUselessNote, true
	return g, largerUselessNote
}
