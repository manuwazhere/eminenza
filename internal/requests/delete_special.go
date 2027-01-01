package requests

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/manuwazhere/eminenza/internal/library"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/tmdb"
)

// ErrNoSuchSpecial is returned by PlanSpecial for a request that is not a
// show, an episode that is not a special, and a special with nothing to
// delete (no item, no torrent, no file in the library).
var ErrNoSuchSpecial = &UserError{errors.New("la richiesta non ha questo speciale, o non c'è niente da eliminare")}

// ErrLastSpecial is returned by PlanSpecial for the only item of a request:
// deleting it is deleting the request (Plan).
var ErrLastSpecial = &UserError{errors.New("è l'unica cosa della richiesta: usa «Elimina tutto»")}

// SpecialCode is the code of a special: S00E05.
func SpecialCode(episode int) string { return fmt.Sprintf("S00E%02d", episode) }

// specialGrabCovers reports whether g is a grab of a special that holds
// episode n of season 0 (a multi-episode torrent holds several).
func specialGrabCovers(g store.Grab, n int) bool {
	return g.Season == 0 && g.Episode > 0 && slices.Contains(GrabEpisodes(g), n)
}

// specialImportCovers is the same for a file of the library.
func specialImportCovers(im store.Import, n int) bool {
	return im.Season == 0 && slices.Contains(ImportedEpisodes(im), n)
}

// checkSpecial says whether a special of a request can be deleted on its own:
// ErrNoSuchSpecial when there is nothing of it, ErrLastSpecial when it is the
// only item of the request. It is the one rule of PlanSpecial and of the link
// «Elimina» of the list of the specials.
func checkSpecial(items []store.Item, grabs []store.Grab, imports []store.Import, n int) error {
	if n <= 0 {
		return ErrNoSuchSpecial
	}
	has, others := false, 0
	for _, it := range items {
		if it.Season == 0 && it.Episode == n {
			has = true
		} else {
			others++
		}
	}
	if !has {
		has = slices.ContainsFunc(grabs, func(g store.Grab) bool { return specialGrabCovers(g, n) }) ||
			slices.ContainsFunc(imports, func(im store.Import) bool { return specialImportCovers(im, n) })
	}
	switch {
	case !has:
		return ErrNoSuchSpecial
	case others == 0:
		return ErrLastSpecial
	}
	return nil
}

// CanDeleteSpecial reports whether PlanSpecial would not refuse the special
// n of a show with these rows: the list of its specials offers «Elimina»
// only then.
func CanDeleteSpecial(items []store.Item, grabs []store.Grab, imports []store.Import, n int) bool {
	return checkSpecial(items, grabs, imports, n) == nil
}

// SpecialHasWork reports whether the special n has a grab or an import: the
// list of the specials offers «Elimina» only then, and «Cerca torrent» for a
// bare item that nothing was sent or imported for.
func SpecialHasWork(grabs []store.Grab, imports []store.Import, n int) bool {
	return slices.ContainsFunc(grabs, func(g store.Grab) bool { return specialGrabCovers(g, n) }) ||
		slices.ContainsFunc(imports, func(im store.Import) bool { return specialImportCovers(im, n) })
}

// otherSpecials lists the specials of the request, other than n, among the
// episodes given: the ones a torrent or a file of n keeps with it.
func otherSpecials(items []store.Item, episodes []int, n int) []int {
	var out []int
	for _, e := range episodes {
		if e != n && slices.ContainsFunc(items, func(it store.Item) bool { return it.Season == 0 && it.Episode == e }) {
			out = append(out, e)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// specialGrabsOf splits the grabs of a request into the ones that hold the
// special n and the other grabs that share a torrent with them.
func specialGrabsOf(grabs []store.Grab, n int) (own, sharing []store.Grab) {
	ids := map[string]bool{}
	for _, g := range grabs {
		if specialGrabCovers(g, n) {
			own = append(own, g)
			for _, id := range g.IDs() {
				ids[id] = true
			}
		}
	}
	for _, g := range grabs {
		if !specialGrabCovers(g, n) && slices.ContainsFunc(g.IDs(), func(id string) bool { return ids[id] }) {
			sharing = append(sharing, g)
		}
	}
	return own, sharing
}

// takeSpecialSnapshot is takeSnapshot for the delete of a special: the grabs
// that hold it and the ones that share a torrent with them (they keep it),
// and the imports that hold it. Anything else of the request may change
// meanwhile.
func takeSpecialSnapshot(ctx context.Context, st *store.Store, requestID int64, n int) (snapshot, error) {
	var sn snapshot
	grabs, err := st.Grabs(ctx, requestID)
	if err != nil {
		return sn, err
	}
	own, sharing := specialGrabsOf(grabs, n)
	for _, g := range append(own, sharing...) {
		sn.grabs = append(sn.grabs, g.ID)
		if g.State == store.GrabReserved {
			sn.reserved = append(sn.reserved, g.ID)
		}
	}
	imports, err := st.Imports(ctx, requestID)
	if err != nil {
		return sn, err
	}
	for _, im := range imports {
		if specialImportCovers(im, n) {
			sn.imports = append(sn.imports, im.ID)
		}
	}
	slices.Sort(sn.grabs)
	slices.Sort(sn.imports)
	slices.Sort(sn.reserved)
	return sn, nil
}

// PlanSpecial is Plan for one special of a show (the episode of season 0): its
// torrents and its files in the library, and its rows. A torrent that another
// grab of the request has too (another special in the same torrent, a season)
// stays, and so does a file of the library that holds another special too
// (nothing is lost with a file of several episodes). Nothing of a season is
// touched: the grabs, imports and items of the seasons are never in the plan.
// The saved list of the specials (the episodes of season 0) stays. The torrents
// are decided by planTorrent, as for the delete of a request or a season, so
// every rule about files and seeding is the same. It refuses a request that is
// not a show, a special with nothing to delete (ErrNoSuchSpecial) and the
// only item of the request (ErrLastSpecial).
func (d *Deleter) PlanSpecial(ctx context.Context, requestID int64, episode int, mode DeleteMode) (DeletePlan, error) {
	req, err := d.Store.Request(ctx, requestID)
	if err != nil {
		return DeletePlan{}, err
	}
	if req.Kind != string(tmdb.KindShow) {
		return DeletePlan{}, ErrNoSuchSpecial
	}
	items, err := d.Store.Items(ctx, requestID)
	if err != nil {
		return DeletePlan{}, err
	}
	all, err := d.Store.Grabs(ctx, requestID)
	if err != nil {
		return DeletePlan{}, err
	}
	imports, err := d.Store.Imports(ctx, requestID)
	if err != nil {
		return DeletePlan{}, err
	}
	if err := checkSpecial(items, all, imports, episode); err != nil {
		return DeletePlan{}, err
	}
	plan := DeletePlan{Request: req, Special: episode, Mode: mode, BelowMinimum: d.BelowMinimum}
	if plan.seen, err = takeSpecialSnapshot(ctx, d.Store, requestID, episode); err != nil {
		return DeletePlan{}, err
	}
	root, key := d.libraryRoot(req)
	var removing []string
	for _, im := range imports {
		if !specialImportCovers(im, episode) {
			continue
		}
		lp := LibraryPlan{Path: im.Dest, Season: 0}
		others := otherSpecials(items, ImportedEpisodes(im), episode)
		switch {
		case len(others) > 0:
			lp.Note = "tenuto: contiene anche " + specialCodes(others)
		case mode == DBOnly:
			lp.Note = "tenuto (-db-only)"
		case mode == KeepFiles:
			lp.Note = "tenuto (-keep-files)"
		case root == "":
			lp.Note = "tenuto: " + key + " non impostata"
		case !library.Inside(root, im.Dest):
			lp.Note = fmt.Sprintf("tenuto: non è dentro %s (%s)", key, root)
		default:
			lp.Remove = true
			removing = append(removing, im.Dest)
		}
		if len(others) == 0 { // the row of a file another special holds stays with it
			plan.dropImports = append(plan.dropImports, im.ID)
		}
		plan.Library = append(plan.Library, lp)
	}
	plan.Leftovers = library.Leftovers(root, removing)
	plan.Junk = library.Junk(root, removing)

	own, sharing := specialGrabsOf(all, episode)
	seen := map[string]bool{}
	for _, g := range own {
		if slices.ContainsFunc(g.IDs(), func(id string) bool { return seen[id] }) {
			// The same torrent as an earlier grab of the special: its row goes too.
			plan.dropGrabs = append(plan.dropGrabs, g.ID)
			continue
		}
		for _, id := range g.IDs() {
			seen[id] = true
		}
		others := otherSpecials(items, GrabEpisodes(g), episode)
		if why := sharedWith(g, sharing, others); why != "" {
			plan.Torrents = append(plan.Torrents, TorrentPlan{Season: 0, Hash: strings.ToLower(g.InfoHash), IDs: g.IDs(), Title: g.Title, Adopted: g.Method == MethodAdopted,
				Note: "tenuto: serve anche a " + why})
			// The row of a grab that another special holds stays with it (it
			// is how the request knows the torrent); one that only another
			// grab shares goes.
			if len(others) == 0 {
				plan.dropGrabs = append(plan.dropGrabs, g.ID)
			}
			continue
		}
		plan.dropGrabs = append(plan.dropGrabs, g.ID)
		tp, err := d.planTorrent(ctx, requestID, mode, g)
		if err != nil {
			return DeletePlan{}, err
		}
		plan.Torrents = append(plan.Torrents, tp)
	}
	return plan, nil
}

// sharedWith says, in a sentence, what else the torrent of g serves: the other
// specials in it (others) or in a grab of the request that has the same
// torrent, and the seasons of such grabs ("S00E06", "S00E06, alla stagione 2");
// empty when nothing.
func sharedWith(g store.Grab, sharing []store.Grab, others []int) string {
	specials := slices.Clone(others)
	var seasons []int
	for _, o := range sharing {
		if !slices.ContainsFunc(o.IDs(), func(id string) bool { return slices.Contains(g.IDs(), id) }) {
			continue
		}
		if o.Season > 0 {
			seasons = append(seasons, o.Season)
		} else {
			specials = append(specials, GrabEpisodes(o)...)
		}
	}
	slices.Sort(specials)
	slices.Sort(seasons)
	var parts []string
	if specials = slices.Compact(specials); len(specials) > 0 {
		parts = append(parts, specialCodes(specials))
	}
	for _, s := range slices.Compact(seasons) {
		parts = append(parts, fmt.Sprintf("alla stagione %d", s))
	}
	if len(parts) == 0 && slices.ContainsFunc(sharing, func(o store.Grab) bool {
		return slices.ContainsFunc(o.IDs(), func(id string) bool { return slices.Contains(g.IDs(), id) })
	}) {
		parts = append(parts, "un'altra parte della richiesta") // e.g. a grab of season 0 with no episode
	}
	return strings.Join(parts, ", ")
}

func specialCodes(eps []int) string {
	out := make([]string, len(eps))
	for i, e := range eps {
		out[i] = SpecialCode(e)
	}
	return strings.Join(out, ", ")
}
