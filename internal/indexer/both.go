package indexer

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"sync"
)

// TextQueries are the text searches of q, in order and within the cap: what
// Prowlarr is asked with t=search, without the search by id. The embedded
// engine of definitions searches these.
func TextQueries(q Query) []string {
	var out []string
	for _, v := range plan(q, caps{}) {
		out = append(out, v.Get("q"))
	}
	return out
}

// Marker is the season or the episode that the text searches of q have after
// the title («S02», «S02E05»): a word the app adds, not one of the title. ""
// when none is added: a movie, every season, a text typed by hand.
func Marker(q Query) string {
	switch {
	case strings.TrimSpace(q.Text) != "" || !q.TV:
		return ""
	case q.Episode > 0:
		return fmt.Sprintf("S%02dE%02d", q.Season, q.Episode) // Season 0: a special, S00E05
	case q.Season > 0:
		return fmt.Sprintf("S%02d", q.Season)
	}
	return ""
}

// EmbeddedSuffix follows the name of an indexer of the embedded engine when
// both sources search (INDEXERS=both): «Alfa · integrato».
const EmbeddedSuffix = " · integrato"

// IsEmbedded tells whether a release comes from the embedded engine in a
// search of both sources.
func IsEmbedded(r Release) bool { return strings.HasSuffix(r.Indexer, EmbeddedSuffix) }

// Both searches Prowlarr and the embedded engine together (INDEXERS=both).
// The releases of Embedded must carry EmbeddedSuffix in their indexer name:
// Download sends each release to the source it came from.
type Both struct {
	Prowlarr Indexer
	Embedded Indexer
}

// Name implements Indexer.
func (b *Both) Name() string { return "prowlarr+integrato" }

// Search implements Indexer.
func (b *Both) Search(ctx context.Context, q Query) ([]Release, []Status, error) {
	return b.SearchEach(ctx, q, nil)
}

// SearchEach implements Each. The two sources search at once; a source that
// fails as a whole becomes a status with its error and the other's releases
// are kept. The releases are merged by ID; an embedded release without an
// info hash takes the one of the release of Prowlarr from the same indexer
// with the same page, so the two copies of a release are one.
func (b *Both) SearchEach(ctx context.Context, q Query, each func(rs []Release, st Status)) ([]Release, []Status, error) {
	ctx = WithAsked(ctx, nil) // each source knows its own, and one that fails counts as one
	var eachMu sync.Mutex
	safe := func(rs []Release, st Status) {
		if each != nil {
			eachMu.Lock()
			defer eachMu.Unlock()
			each(rs, st)
		}
	}
	type result struct {
		rels []Release
		sts  []Status
		err  error
	}
	run := func(ix Indexer) result {
		var r result
		if e, ok := ix.(Each); ok {
			r.rels, r.sts, r.err = e.SearchEach(ctx, q, safe)
		} else {
			r.rels, r.sts, r.err = ix.Search(ctx, q)
			for _, st := range r.sts {
				var mine []Release
				for _, rel := range r.rels {
					if rel.Indexer == st.Indexer {
						mine = append(mine, rel)
					}
				}
				safe(mine, st)
			}
		}
		return r
	}
	var px, em result
	var wg sync.WaitGroup
	wg.Go(func() { px = run(b.Prowlarr) })
	wg.Go(func() { em = run(b.Embedded) })
	wg.Wait()
	if px.err != nil && em.err != nil {
		return nil, nil, errors.Join(px.err, em.err)
	}
	var statuses []Status
	for _, r := range []struct {
		res  result
		name string
	}{{px, "prowlarr"}, {em, "integrato"}} {
		statuses = append(statuses, r.res.sts...)
		if r.res.err != nil {
			st := Status{Indexer: r.name, Errors: []error{r.res.err}}
			statuses = append(statuses, st)
			safe(nil, st)
		}
	}
	fillHashes(em.rels, px.rels)
	return Merge(append(slices.Clone(px.rels), em.rels...), statuses), statuses, nil
}

// Unite merges releases that arrive indexer by indexer from both sources,
// as SearchEach does at the end of a search: an embedded release without an
// info hash takes the one of the release of Prowlarr from the same indexer
// with the same page, then Merge. The page «Cerca torrent» unites with it
// what it has so far; rs is not changed.
func Unite(rs []Release) []Release {
	var px, em []Release
	for _, r := range rs {
		if IsEmbedded(r) {
			em = append(em, r)
		} else {
			px = append(px, r)
		}
	}
	fillHashes(em, px)
	return Merge(append(px, em...), nil)
}

// Merge merges the releases of several indexers by ID, as Dedup, keeping the
// indexers of AlsoOn they already carry, and adds each release left out to
// the Dropped of the status of its indexer.
func Merge(rs []Release, statuses []Status) []Release {
	kept, dups := mergeSources(rs)
	byName := map[string]*Status{}
	for i := range statuses {
		byName[statuses[i].Indexer] = &statuses[i]
	}
	for _, d := range dups {
		if st := byName[d.lost.Indexer]; st != nil {
			st.Dropped = append(st.Dropped, Dropped{Title: d.lost.Title, Reason: DropDuplicate, KeptBy: d.kept.Title + " [" + d.kept.Indexer + "]"})
		}
	}
	return kept
}

// Download implements Indexer: the source the release came from.
func (b *Both) Download(ctx context.Context, r Release) (Payload, error) {
	if IsEmbedded(r) {
		return b.Embedded.Download(ctx, r)
	}
	return b.Prowlarr.Download(ctx, r)
}

// pageKey is the indexer (without the suffix), the path and the query of the
// page of a release: the same on the two sources even when they use two
// domains of the site. The query tells two pages apart where the path is one
// for all («/description.php?id=…», message 498): its parameters are in
// order, and the ones named as a key (keyName) are left out. The path is
// written in one way whatever the page had: «(2025)» and «%282025%29» are
// the same (message 500).
func pageKey(r Release) string {
	page := r.Details
	if page == "" {
		page = r.GUID
	}
	u, err := url.Parse(page)
	if err != nil || u.Host == "" || u.Path == "" || u.Path == "/" {
		return ""
	}
	key := strings.ToLower(strings.TrimSuffix(r.Indexer, EmbeddedSuffix)) + "|" + strings.TrimSuffix((&url.URL{Path: u.Path}).EscapedPath(), "/")
	q := u.Query()
	for k := range q {
		if keyName(k) {
			q.Del(k)
		}
	}
	if len(q) > 0 {
		key += "?" + q.Encode() // sorted by name
	}
	return key
}

// fillHashes gives the embedded releases without an info hash the one of
// the release of Prowlarr with the same page.
func fillHashes(embedded, prowlarr []Release) {
	hashes := map[string]string{}
	for _, r := range prowlarr {
		if k := pageKey(r); k != "" && r.InfoHash != "" {
			hashes[k] = r.InfoHash
		}
	}
	for i, r := range embedded {
		if r.InfoHash != "" {
			continue
		}
		if h := hashes[pageKey(r)]; h != "" {
			embedded[i].InfoHash = h
		}
	}
}

// mergeSources is dedup of releases that may already carry AlsoOn (each
// source deduplicated its own): each kept one is completed with its group.
func mergeSources(rs []Release) ([]Release, []duplicate) {
	kept, dups := dedup(rs)
	members := map[string][]Release{}
	for _, r := range rs {
		members[r.ID()] = append(members[r.ID()], r)
	}
	for i, k := range kept {
		kept[i] = completed(k, members[k.ID()])
	}
	return kept, dups
}

// completed is the release k with what its group, the releases of the same
// torrent, gives it. It lists every other indexer of the group, those of
// AlsoOn included. One of Prowlarr carries the first integrated one that has
// a link (Twin, message 496), and takes the size of the one of its own
// indexer: the two are the same row of the same site, and Prowlarr may read
// more than the size there (the seeders of the same cell). Between two
// indexers the size stays.
func completed(k Release, group []Release) Release {
	var also []string
	for _, m := range group {
		k = filled(k, m)
		for _, name := range m.Indexers() {
			if name != k.Indexer && !slices.Contains(also, name) {
				also = append(also, name)
			}
		}
	}
	k.AlsoOn = also
	if IsEmbedded(k) {
		return k
	}
	for _, m := range group {
		if k.Twin == nil {
			k.Twin = integratedOf(m)
		}
	}
	for _, m := range group {
		if m.Indexer == k.Indexer+EmbeddedSuffix && m.Size > 0 {
			k.Size = m.Size
			break
		}
	}
	return k
}

// integratedOf is the integrated release m is, or carries, to read a hash
// from: nil when there is none, or it has no link.
func integratedOf(m Release) *Release {
	if !IsEmbedded(m) {
		return m.Twin
	}
	if m.DownloadURL == "" && m.MagnetURL == "" {
		return nil
	}
	m.Others = nil
	return &m
}
