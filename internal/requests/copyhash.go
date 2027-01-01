package requests

import (
	"cmp"
	"context"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/search"
	"github.com/manuwazhere/eminenza/internal/store"
)

// MaxHashChecks is how many candidate copies of the torrents of an item a
// search downloads the .torrent of, one at a time, whatever the torrents
// (messages 485, B, and 492).
const MaxHashChecks = 3

// hashCheckTimeout bounds each of those downloads: the search on the
// indexers is over and a send may be waiting, so the checks of a search last
// at most MaxHashChecks times it (90 s). INDEXER_TIMEOUT alone, for each
// request of a download, allows minutes for each.
var hashCheckTimeout = 30 * time.Second

// liveHandGrab reports whether g is a torrent added by hand that holds its
// item now: adopted, recorded and not replaced.
func liveHandGrab(g store.Grab) bool {
	hand := g.Method == MethodAdopted || strings.HasPrefix(g.ReleaseID, "adopted:")
	return hand && g.State != store.GrabReplaced && g.State != ""
}

// confirmCopies gives a hash to the releases found without one that are
// candidate copies of a torrent of the item, sent or added by hand in any
// state, or discarded (the same name and size, search.SameCopy): the hash of
// their .torrent, downloaded with the integrated indexer of the release, of
// the copy a merge left out for it (indexer.Release.Twin, message 496) or of
// another row with the same page (never from Prowlarr), so that the hash
// decides whether it is that torrent (messages 485, B, and 492). The hash
// goes to every row with the same page, and to the other titles a merge left
// out for it (indexer.Release.Others), any of which makes it a candidate
// (message 502). A candidate whose page has a hash in
// the saved search is not downloaded again; at most MaxHashChecks are, and
// an error leaves the rows without a hash until the next search. The order:
// copies of a live torrent added by hand, of a blocked one, of the others
// sent, of the replaced and discarded ones. A row that is itself the release
// of a grab or of a discard (its ID) stays as it is: it is known already,
// and its ID is what ties it to them. Called with no lock of the request:
// it waits for the indexers.
//
// It returns the releases, merged again by ID when a hash was given
// (message 488): two rows of the same torrent from the two sources are one,
// with both indexers, the most seeders and the most leechers, and the one
// left out goes to the Dropped of the status of its indexer as a duplicate.
func (r *run) confirmCopies(ctx context.Context, log *slog.Logger, season, episode int, rels []indexer.Release, statuses []indexer.Status) []indexer.Release {
	given := false
	r.checkCopies(ctx, log, season, episode, rels, func() { given = true })
	if !given {
		return rels
	}
	return mergeBySameID(rels, statuses)
}

// mergeBySameID is indexer.Merge with the most leechers of each group: the
// kept release has the most seeders, not always the most leechers.
func mergeBySameID(rels []indexer.Release, statuses []indexer.Status) []indexer.Release {
	most := map[string]int{}
	for _, rel := range rels {
		if n, ok := most[rel.ID()]; rel.Leechers != nil && (!ok || n < *rel.Leechers) {
			most[rel.ID()] = *rel.Leechers
		}
	}
	out := indexer.Merge(rels, statuses)
	for i := range out {
		if n, ok := most[out[i].ID()]; ok {
			out[i].Leechers = &n
		}
	}
	return out
}

// The tiers of the torrents whose copies are checked, first to last.
const (
	tierHand    = iota // a live torrent added by hand
	tierBlocked        // blocked now, or discarded because blocked
	tierSent           // any other sent and not replaced, in the library too
	tierGone           // replaced or discarded
	tierNone           // no copy of a torrent of the item
)

// itemTorrent is a torrent of an item as its copies are looked for.
type itemTorrent struct {
	search.Copy
	tier int
}

// itemTorrents are the torrents of an item, sent or discarded, whose size
// is known: the one of the grab, else of its row in the saved search or
// among rels.
func itemTorrents(grabs []store.Grab, reasons map[string]string, saved []store.FoundRelease, rels []indexer.Release, season, episode int) []itemTorrent {
	rows := map[string]search.Copy{}
	for _, rel := range rels {
		rows[rel.ID()] = search.Copy{Title: rel.Title, Size: rel.Size}
	}
	for _, f := range saved {
		rows[f.ReleaseID] = search.Copy{Title: f.Title, Size: f.Size}
	}
	var out []itemTorrent
	ofGrab := map[string]bool{}
	for _, g := range grabs {
		ofGrab[g.ReleaseID] = true
		for _, id := range g.IDs() {
			ofGrab[id] = true
		}
		if g.Season != season || g.Episode != episode {
			continue
		}
		reason, gone := reasons[g.ReleaseID]
		t := itemTorrent{Copy: search.Copy{Title: g.Title, Size: g.Size}, tier: tierSent}
		switch {
		case liveHandGrab(g):
			t.tier = tierHand
		case g.State == store.GrabStalled || strings.HasPrefix(reason, blockedReason):
			t.tier = tierBlocked
		case gone || g.State == store.GrabReplaced:
			t.tier = tierGone
		}
		if t.Size <= 0 {
			t.Size = rows[g.ReleaseID].Size
		}
		out = append(out, t)
	}
	for id := range reasons {
		// A discard with no grab, known by its page only, has no hash to
		// compare the one of a copy with: nothing to check.
		if strings.HasPrefix(id, "guid:") || strings.HasPrefix(id, "title:") {
			continue
		}
		if c, ok := rows[id]; ok && !ofGrab[id] {
			out = append(out, itemTorrent{Copy: c, tier: tierGone})
		}
	}
	return slices.DeleteFunc(out, func(t itemTorrent) bool { return t.Size <= 0 })
}

// discardedHashes adds to the IDs of the releases discarded the hashes of
// the grabs whose release is among them: a discard saved with the ID of the
// page only excludes every copy of its torrent by the hash too.
func discardedHashes(excluded map[string]bool, grabs []store.Grab) map[string]bool {
	out := maps.Clone(excluded)
	for _, g := range grabs {
		if !excluded[g.ReleaseID] {
			continue
		}
		for _, id := range g.IDs() {
			if id != "" {
				out[id] = true
			}
		}
	}
	return out
}

// checkCopies is confirmCopies without the merge: given is called for each
// hash it gives.
func (r *run) checkCopies(ctx context.Context, log *slog.Logger, season, episode int, rels []indexer.Release, given func()) {
	hc, ok := r.Indexer.(indexer.HashChecker)
	if !ok || r.dry {
		return
	}
	grabs, err := r.Store.Grabs(ctx, r.req.ID)
	if err != nil {
		log.Warn("copies of the torrents of the item not checked: grabs not read", "err", err)
		return
	}
	reasons, err := r.Store.DiscardedReasons(ctx, r.req.ID)
	if err != nil {
		log.Warn("copies of the torrents of the item not checked: discarded releases not read", "err", err)
		return
	}
	if len(grabs) == 0 && len(reasons) == 0 {
		return
	}
	saved, err := r.Store.Found(ctx, r.req.ID, season, episode)
	if err != nil {
		log.Warn("copies of the torrents of the item not checked: saved search not read", "err", err)
		return
	}
	torrents := itemTorrents(grabs, reasons, saved, rels, season, episode)
	known := func(rel indexer.Release) bool {
		id := rel.ID()
		_, gone := reasons[id]
		return gone || slices.ContainsFunc(grabs, func(g store.Grab) bool { return g.ReleaseID == id })
	}
	tier := func(rel indexer.Release) int {
		out := tierNone
		if rel.InfoHash != "" || known(rel) {
			return out
		}
		for _, t := range torrents {
			if t.tier < out && slices.ContainsFunc(rel.Names(), func(n indexer.Release) bool { return search.SameCopy(t.Title, t.Size, n.Title, n.Size) }) {
				out = t.tier
			}
		}
		return out
	}
	same := func(a, b indexer.Release) bool {
		return indexer.SamePage(a, b) || a.GUID != "" && a.GUID == b.GUID && a.Indexer == b.Indexer
	}
	setHash := func(of int, h string) {
		src := rels[of]
		for i := range rels {
			if rels[i].InfoHash == "" && !known(rels[i]) && (i == of || same(src, rels[i])) {
				rels[i].InfoHash = h
				// Its other titles are the same page: the choice may take one
				// of them (message 502).
				rels[i].Others = slices.Clone(rels[i].Others)
				for k := range rels[i].Others {
					if rels[i].Others[k].InfoHash == "" {
						rels[i].Others[k].InfoHash = h
					}
				}
				given()
			}
		}
	}
	// The hash the last search has for the page of a release, whatever its
	// name, when it is a torrent of the item (message 500): a copy with
	// another name of a torrent sent or discarded is that torrent.
	pages := pageHashes(saved)
	for i, rel := range rels {
		if rel.InfoHash != "" || known(rel) {
			continue
		}
		h := pages.of(rel)
		if h == "" {
			continue
		}
		_, ours := reasons[h]
		if ours || slices.ContainsFunc(grabs, func(g store.Grab) bool { return slices.Contains(g.IDs(), h) }) {
			setHash(i, h)
		}
	}
	var cands []int
	tiers := make([]int, len(rels))
	for i, rel := range rels {
		if tiers[i] = tier(rel); tiers[i] != tierNone {
			cands = append(cands, i)
		}
	}
	slices.SortStableFunc(cands, func(a, b int) int { return cmp.Compare(tiers[a], tiers[b]) })
	checks, left := 0, 0
	for _, i := range cands {
		rel := rels[i]
		if rel.InfoHash != "" {
			continue // the page of a candidate already checked
		}
		if j := slices.IndexFunc(saved, func(f store.FoundRelease) bool {
			return f.InfoHash != "" && same(rel, indexer.Release{Indexer: f.Indexer, GUID: f.GUID, Details: f.Details})
		}); j >= 0 {
			setHash(i, strings.ToLower(saved[j].InfoHash))
			continue
		}
		k := -1
		for j, o := range rels {
			if (j == i || same(rel, o)) && hc.Integrated(o.HashSource()) {
				k = j
				break
			}
		}
		if k < 0 {
			log.Info("copy of a torrent of the item not checked: not on an integrated indexer", "indexer", rel.Indexer, "release", rel.Title)
			continue
		}
		if checks == MaxHashChecks {
			left++
			continue
		}
		checks++
		src := rels[k].HashSource()
		began := time.Now()
		cctx, cancel := context.WithTimeout(ctx, hashCheckTimeout)
		h, err := hc.CheckHash(cctx, src)
		cancel()
		took := time.Since(began).Round(time.Millisecond).String()
		if err != nil {
			log.Warn("copy of a torrent of the item not checked", "indexer", src.Indexer, "release", src.Title, "took", took, "reason", err.Error())
			continue
		}
		// The hash the grab is known by, when it is its torrent: a hybrid
		// one has more than one, and the grab may know only some.
		hash, isOf := strings.ToLower(h.Primary()), int64(0)
		for _, g := range grabs {
			if id := sharedID(g, h.All()); id != "" {
				hash, isOf = id, g.ID
				break
			}
		}
		log.Info("copy of a torrent of the item checked by its .torrent", "indexer", src.Indexer, "release", src.Title, "took", took, "same torrent", isOf != 0, "grab", isOf)
		if hash != "" {
			setHash(i, hash)
		}
	}
	if left > 0 {
		log.Info("copies of the torrents of the item left unchecked: too many for one search", "max", MaxHashChecks, "left", left)
	}
}

// sharedID is the first hash of ids the torrent of g is known by, lower
// case; empty when it is another torrent.
func sharedID(g store.Grab, ids []string) string {
	known := g.IDs()
	for _, id := range ids {
		if id = strings.ToLower(id); id != "" && slices.Contains(known, id) {
			return id
		}
	}
	return ""
}
