package requests

import (
	"context"
	"path/filepath"
	"slices"

	"github.com/manuwazhere/eminenza/internal/library"
	"github.com/manuwazhere/eminenza/internal/release"
	"github.com/manuwazhere/eminenza/internal/store"
)

// What a download holds, as a set, and when one takes the place of another in
// the library (message 540, 2): every episode of the old one is among those of
// the new one. CommitSwap deletes every imports row of a grab it replaces, so
// an old grab with one episode more would lose a file.

// holding is the film, a whole season, or some episodes of a season (0: the
// specials).
type holding struct {
	season      int
	film, whole bool
	eps         []int // when neither
}

// has reports whether everything o holds is in h. A whole season is only in a
// whole season, and the film and the specials (both of season 0) are never in
// each other.
func (h holding) has(o holding) bool {
	switch {
	case h.season != o.season || h.film != o.film:
		return false
	case h.film || h.whole:
		return true
	case o.whole || len(o.eps) == 0:
		return false
	}
	return !slices.ContainsFunc(o.eps, func(e int) bool { return !slices.Contains(h.eps, e) })
}

// shares reports whether h and o have an episode in common.
func (h holding) shares(o holding) bool {
	if h.season != o.season || h.film != o.film {
		return false
	}
	return h.film || h.whole || o.whole || slices.ContainsFunc(o.eps, func(e int) bool { return slices.Contains(h.eps, e) })
}

// holdingOf is what a grab is a download of, by its item and its title.
func holdingOf(g store.Grab) holding {
	return holding{season: g.Season, film: g.Season == 0 && g.Episode == 0, whole: g.Season > 0 && g.Episode == 0, eps: GrabEpisodes(g)}
}

// holdingOfTarget is what a target holds.
func holdingOfTarget(tg AdoptTarget) holding {
	return holding{season: tg.Season, film: tg.Movie(), whole: tg.Pack(), eps: sortedCopy(tg.Episodes)}
}

// rowEpisodes are the episodes of a file of the library, by its name; said is
// false when the name says none: then only the first one is known, the one
// recorded. ok is false when that is not known either, or when the name and
// the row do not agree.
func rowEpisodes(im store.Import) (eps []int, said, ok bool) {
	info := release.Parse(filepath.Base(im.Dest))
	if info.TV && len(info.Episodes) > 0 {
		return info.Episodes, true, info.Season == im.Season && im.Episode == slices.Min(info.Episodes)
	}
	return []int{im.Episode}, false, im.Episode > 0
}

// oldHolding is what an old grab holds: the episodes of its files in the
// library, when it has any and their names say them (imports: those of the
// request), else those its files say when it is on its way, else what it is a
// download of. ok is false when the files cannot
// be read, or do not agree with the title: such a grab is never replaced.
func oldHolding(n store.Grab, imports []store.Import) (h holding, ok bool) {
	h = holdingOf(n)
	if h.film {
		return h, true
	}
	titled := !h.whole && len(release.Parse(n.Title).Episodes) > 0
	var eps []int
	all := true
	for _, im := range imports {
		if im.GrabID != n.ID {
			continue
		}
		got, said, ok := rowEpisodes(im)
		if !ok || im.Season != n.Season || titled && slices.ContainsFunc(got, func(e int) bool { return !slices.Contains(h.eps, e) }) {
			return h, false
		}
		eps, all = append(eps, got...), all && said
	}
	if h.whole && !all {
		return h, false // which episodes the pack gave is not known
	}
	if len(eps) == 0 {
		if knownInside(n) {
			return holding{season: n.Season, eps: sortedCopy(n.Gives)}, true
		}
		return h, true
	}
	if !all {
		eps = append(eps, h.eps...) // a file may hold more than the one recorded
	}
	return holding{season: n.Season, eps: sortedCopy(eps)}, true
}

// swapMatches is the criterion of a swap: whether the old grab n is replaced
// by a download that holds h (every episode of n is in it; imports: those of
// the request). The plan of an adoption (importedReplaceable) uses the same
// function: a plan is never accepted that the swap would not match.
func swapMatches(n store.Grab, imports []store.Import, h holding) bool {
	old, ok := oldHolding(n, imports)
	return ok && h.has(old)
}

// share is what an import does with the downloads that have an episode in
// common with it: gone are replaced, every episode of theirs being in items;
// the others stay, and items has no file with an episode of theirs.
type share struct {
	items      []library.Item
	gone, stay []store.Grab
	// gives are the episodes of items; lost those of the torrent that only a
	// file left out holds, and no download that stays: one file with an
	// episode to import and one that stays.
	gives, lost []int
}

// shareOut decides what of items is imported and which of olds goes. An old
// grab stays when keep says so, when its episodes cannot be read, or when one
// of them is in no file imported; a file with an episode that stays is left
// out, which may make another old grab stay, and so on. No file of the library
// can go without its episode among items.
func shareOut(items []library.Item, olds []store.Grab, imports []store.Import, keep func(store.Grab) bool) share {
	sh := share{items: items, gives: itemEpisodes(items)}
	all := sh.gives
	left := map[int]bool{}
	for _, o := range olds {
		h, ok := oldHolding(o, imports)
		if !ok || h.whole || keep != nil && keep(o) {
			sh.stay = append(sh.stay, o)
			if h.whole {
				h.eps = all
			}
			for _, e := range h.eps {
				left[e] = true
			}
			continue
		}
		sh.gone = append(sh.gone, o)
	}
	for {
		sh.items = slices.DeleteFunc(slices.Clone(items), func(it library.Item) bool {
			return slices.ContainsFunc(it.Episodes, func(e int) bool { return left[e] })
		})
		sh.gives = itemEpisodes(sh.items)
		i := slices.IndexFunc(sh.gone, func(o store.Grab) bool {
			h, _ := oldHolding(o, imports)
			return !holding{season: o.Season, eps: sh.gives}.has(h)
		})
		if i < 0 {
			break
		}
		h, _ := oldHolding(sh.gone[i], imports)
		for _, e := range h.eps {
			left[e] = true
		}
		sh.stay = append(sh.stay, sh.gone[i])
		sh.gone = slices.Delete(sh.gone, i, i+1)
	}
	for _, e := range all {
		if !left[e] && !slices.Contains(sh.gives, e) {
			sh.lost = append(sh.lost, e)
		}
	}
	return sh
}

// itemEpisodes are the episodes of the files of an import.
func itemEpisodes(items []library.Item) []int {
	var eps []int
	for _, it := range items {
		eps = append(eps, it.Episodes...)
	}
	return sortedCopy(eps)
}

// inTheLibrary reports whether g has given files to the library: imported, or
// partial, which holds the episodes of its files only.
func inTheLibrary(g store.Grab) bool {
	return g.State == store.GrabImported || g.State == store.GrabPartial
}

// libraryState is the state an old grab goes back to when the one that was to
// replace it does not: partial when its files (imports: those of the request)
// do not hold all it is a download of (aired: the episodes of its season on
// TMDB, none when they are not known), or it would hold episodes that nobody
// has.
func libraryState(g store.Grab, imports []store.Import, aired []int) store.GrabState {
	h, ok := oldHolding(g, imports)
	if !ok || h.film || h.whole {
		return store.GrabImported
	}
	mine := holdingOf(g)
	for _, e := range aired {
		if (mine.whole || slices.Contains(mine.eps, e)) && !slices.Contains(h.eps, e) {
			return store.GrabPartial
		}
	}
	return store.GrabImported
}

// goesBack is libraryState read from the database.
func (s *Service) goesBack(ctx context.Context, g store.Grab) store.GrabState {
	imports, err := s.Store.Imports(ctx, g.RequestID)
	if err != nil {
		return store.GrabImported
	}
	eps, err := s.knownEpisodes(ctx, g.RequestID, g.Season)
	if err != nil {
		return store.GrabImported
	}
	return libraryState(g, imports, eps)
}

// heldBy are the grabs a target takes the place of: those that cover it
// (coveringGrabs), and for a whole season the partial ones of it too, which
// cover their episodes only.
func heldBy(grabs []store.Grab, imports []store.Import, tg AdoptTarget, ignore string) []store.Grab {
	out := coveringGrabs(grabs, imports, tg, ignore)
	if tg.Pack() {
		for _, g := range partialsOf(grabs, tg.Season, ignore) {
			if !slices.ContainsFunc(out, func(o store.Grab) bool { return o.ID == g.ID }) {
				out = append(out, g)
			}
		}
	}
	return out
}

// partialsOf are the downloads of a season that gave some episodes only.
func partialsOf(grabs []store.Grab, season int, ignore string) []store.Grab {
	return slices.DeleteFunc(slices.Clone(grabs), func(o store.Grab) bool {
		return o.State != store.GrabPartial || o.Season != season || o.ReleaseID == ignore
	})
}
